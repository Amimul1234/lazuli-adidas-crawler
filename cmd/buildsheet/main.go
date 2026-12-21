// buildsheet: build the submission spreadsheet from data/ (no network access).
//
//	go run ./cmd/buildsheet   ->  output/adidas_mens_products.xlsx
//
// Layout: one row per product on "Products"; every one-to-many field (images,
// size chart, stock, reviews, review aspects, coordinated products) has its own
// sheet in long format keyed by product_id, with an explicit order column so
// sequences (e.g. the size order of the size chart) survive sorting/filtering.
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/xuri/excelize/v2"

	"adidascrawler/internal/firecrawl"
	"adidascrawler/internal/store"
)

const Out = "output/adidas_mens_products.xlsx"

// attribute_list fields that form the product's tag set. The old site's tag cloud
// linked to exactly these facets (category / type / sport / collection ...).
var keywordFields = []string{"brand", "category", "productType", "sport", "sportSub", "functions",
	"productfit", "base_material", "pattern", "closure", "back_length"}

type label struct {
	Value string `json:"value"`
}

type secondary struct {
	Name          string  `json:"name"`
	Label         string  `json:"label"`
	AverageRating float64 `json:"averageRating"`
	ValueRange    int     `json:"valueRange"`
	MinLabel      label   `json:"minLabel"`
	MaxLabel      label   `json:"maxLabel"`
}

// ratingSummary is one Bazaarvoice rating summary (/api/ratings) for one review feed.
type ratingSummary struct {
	OverallRating      float64     `json:"overallRating"`
	ReviewCount        int         `json:"reviewCount"`
	RecommendationPct  *float64    `json:"recommendationPercentage"`
	SecondaryRatings   []secondary `json:"secondaryRatings"`
	RatingDistribution []struct {
		Rating int `json:"rating"`
		Count  int `json:"count"`
	} `json:"ratingDistribution"`
}

// ratingsSnapshot: data/ratings/<id>.json, both feeds from one page load.
type ratingsSnapshot struct {
	Ratings map[string]*ratingSummary `json:"ratings"` // "ja*", "en*"
}

// pageRatings combines the Japanese (ja*) and global (en*) summaries exactly as the
// product page does (adidas PDP bundle, module 54788 and the ratingsReviews selectors):
//   - review count  = ja + en
//   - overall       = ja ? (ja + (en || ja)) / 2 : en        (plain mean, not weighted)
//   - aspects       = ja's list, each averaged with the en aspect at the same position
//
// If one feed is missing, the page shows the Japanese summary alone.
func pageRatings(ja, en *ratingSummary) (overall float64, count int, aspects []secondary) {
	if ja == nil {
		ja = &ratingSummary{}
	}
	if en == nil {
		return ja.OverallRating, ja.ReviewCount, ja.SecondaryRatings
	}
	count = ja.ReviewCount + en.ReviewCount
	r := en.OverallRating
	if r == 0 {
		r = ja.OverallRating
	}
	if ja.OverallRating != 0 {
		overall = (ja.OverallRating + r) / 2
	} else {
		overall = en.OverallRating
	}
	for i, a := range ja.SecondaryRatings {
		n := a.AverageRating
		if i < len(en.SecondaryRatings) {
			n = en.SecondaryRatings[i].AverageRating
		}
		if a.AverageRating != 0 {
			a.AverageRating = (a.AverageRating + n) / 2
		} else if i < len(en.SecondaryRatings) {
			a.AverageRating = en.SecondaryRatings[i].AverageRating
		}
		aspects = append(aspects, a)
	}
	return overall, count, aspects
}

// recommendedPct: the page does not combine this figure; this is the
// review-count-weighted mean over the feeds that report it.
func recommendedPct(feeds ...*ratingSummary) any {
	var sum float64
	var n int
	for _, f := range feeds {
		if f != nil && f.RecommendationPct != nil && f.ReviewCount > 0 {
			sum += *f.RecommendationPct * float64(f.ReviewCount)
			n += f.ReviewCount
		}
	}
	if n == 0 {
		return nil
	}
	return round2(sum / float64(n))
}

type review struct {
	ID             string `json:"id"`
	UserNickname   string `json:"userNickname"`
	Title          string `json:"title"`
	Text           string `json:"text"`
	SubmissionTime string `json:"submissionTime"`
	IsRecommended  *bool  `json:"isRecommended"`
	Rating         int    `json:"rating"`
	Positive       int    `json:"positiveFeedbackCount"`
	Negative       int    `json:"negativeFeedbackCount"`
	Locale         string `json:"locale"`
	Color          string `json:"color"`
}

type bundle struct {
	ProductID string `json:"product_id"`
	PageURL   string `json:"page_url"`
	Product   struct {
		ID          string `json:"id"`
		ModelNumber string `json:"model_number"`
		Name        string `json:"name"`
		MetaData    struct {
			Canonical string `json:"canonical"`
		} `json:"meta_data"`
		ViewList []struct {
			ImageURL string `json:"image_url"`
			Metadata struct {
				View       string `json:"view"`
				ImageStyle string `json:"imageStyle"`
			} `json:"metadata"`
		} `json:"view_list"`
		AttributeList map[string]any `json:"attribute_list"`
		Breadcrumb    []struct {
			Text string `json:"text"`
		} `json:"breadcrumb_list"`
		Pricing struct {
			CurrentPrice  *float64 `json:"currentPrice"`
			StandardPrice *float64 `json:"standard_price"`
		} `json:"pricing_information"`
		Description struct {
			Subtitle string   `json:"subtitle"`
			Text     string   `json:"text"`
			USPs     []string `json:"usps"`
			Care     struct {
				Instructions []struct {
					Description string `json:"description"`
				} `json:"care_instructions"`
			} `json:"wash_care_instructions"`
		} `json:"product_description"`
		Variations []struct {
			Size string `json:"size"`
		} `json:"variation_list"`
		Certificates struct {
			Origin string `json:"legalCountryofOrigin"`
		} `json:"product_certificates"`
	} `json:"product"`
	Ratings *struct {
		OverallRating    float64     `json:"overallRating"`
		ReviewCount      int         `json:"reviewCount"`
		RecommendedPct   *float64    `json:"recommendationPercentage"`
		SecondaryRatings []secondary `json:"secondaryRatings"`
	} `json:"ratings"`
	Availability *struct {
		Variations []struct {
			SKU          string `json:"sku"`
			Size         string `json:"size"`
			Status       string `json:"availability_status"`
			Availability int    `json:"availability"`
		} `json:"variation_list"`
	} `json:"availability"`
	Detail *struct {
		Subtitle string `json:"subtitle"`
		Features []struct {
			Texts []string `json:"texts"`
		} `json:"features"`
		Description struct {
			Highlights []any `json:"highlights"`
			Legal      []struct {
				ID   string `json:"id"`
				Text string `json:"text"`
			} `json:"legal_information"`
		} `json:"description"`
	} `json:"detail"`
	Reviews map[string]struct {
		TotalResults int      `json:"totalResults"`
		Reviews      []review `json:"reviews"`
	} `json:"reviews"`
	Recommendations *struct {
		Embedded struct {
			Products []struct {
				ProductID     string   `json:"product_id"`
				ProductName   string   `json:"product_name"`
				ProductURL    string   `json:"product_url"`
				RecType       string   `json:"rec_type"`
				OriginalPrice *float64 `json:"original_price"`
				DiscountPrice *float64 `json:"discount_price"`
				Pricing       struct {
					Info []struct {
						Value float64 `json:"value"`
						Style string  `json:"style"`
					} `json:"info"`
				} `json:"pricing"`
				Embedded struct {
					Thumb struct {
						Href string `json:"href"`
					} `json:"thumbnail_image"`
				} `json:"_embedded"`
			} `json:"products"`
		} `json:"_embedded"`
	} `json:"recommendations"`
}

type sizeChart struct {
	ProductID   string `json:"productId"`
	SizeChartID string `json:"sizeChartId"`
	Sections    []struct {
		Name      string `json:"name"`
		Component struct {
			Title string     `json:"title"`
			Table [][]string `json:"table"`
			Items []struct {
				Title string     `json:"title"`
				Table [][]string `json:"table"`
			} `json:"items"`
		} `json:"component"`
	} `json:"sections"`
}

var cmRE = regexp.MustCompile(`^\s*([0-9]+(?:\.[0-9]+)?)\s*cm\s*$`)

// cm: "98cm" -> 98 ; ranges like "77 - 80cm" stay text only.
func cm(v string) any {
	if m := cmRE.FindStringSubmatch(v); m != nil {
		f, _ := strconv.ParseFloat(m[1], 64)
		return f
	}
	return nil
}

func unq(s string) string {
	if u, err := url.PathUnescape(s); err == nil {
		return u
	}
	return s
}

func absURL(u string) string {
	if u == "" {
		return ""
	}
	if strings.HasPrefix(u, "//") {
		u = "https:" + u
	} else if strings.HasPrefix(u, "/") {
		u = firecrawl.Base + u
	}
	return unq(u)
}

func strs(v any) []string {
	switch t := v.(type) {
	case string:
		return []string{t}
	case []any:
		var out []string
		for _, x := range t {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func keywords(attr map[string]any) []string {
	var out []string
	seen := map[string]bool{}
	for _, k := range keywordFields {
		for _, s := range strs(attr[k]) {
			if s = strings.TrimSpace(s); s != "" && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	return out
}

func round2(f float64) float64 { return float64(int(f*100+0.5)) / 100 }

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func ptr(f *float64) any {
	if f == nil {
		return nil
	}
	return *f
}

type table struct {
	name string
	rows [][]any
}

// techBullet matches adidas technology names in description bullets.
var techBullet = regexp.MustCompile(`(?i)テクノロジー|クライマ|\.RDY|AEROREADY|FORMOTION|PRIMEKNIT|プライムニット|BOOST|COLD\.RDY`)

func main() {
	items, err := store.ListingItems()
	if err != nil {
		log.Fatal(err)
	}
	order := map[string]int{}
	for i, it := range items {
		order[it.ID] = i
	}
	files, _ := filepath.Glob(filepath.Join(store.Products, "*.json"))
	var bundles []bundle
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			log.Fatal(err)
		}
		var b bundle
		if err := json.Unmarshal(raw, &b); err != nil {
			log.Fatalf("%s: %v", f, err)
		}
		bundles = append(bundles, b)
	}
	sort.Slice(bundles, func(i, j int) bool { return order[bundles[i].ProductID] < order[bundles[j].ProductID] })

	products := &table{"Products", [][]any{{"No", "product_id", "model_number", "product_url", "breadcrumb",
		"category", "product_name", "price_jpy", "standard_price_jpy", "on_sale", "color",
		"available_sizes", "all_sizes", "sense_of_size",
		"description_title", "description", "description_items", "special_functions",
		"keywords", "rating", "review_count", "recommended_pct",
		"fit_rating", "length_rating", "quality_rating", "comfort_rating",
		"rating_ja", "review_count_ja", "rating_global", "review_count_global",
		"size_chart_id", "size_chart_measurements", "coordinated_product_ids",
		"main_image_url", "image_count", "model_measurement", "country_of_origin", "care"}}}
	images := &table{"Images", [][]any{{"product_id", "image_no", "image_url", "view", "style"}}}
	chart := &table{"SizeChart", [][]any{{"product_id", "product_name", "chart", "measurement",
		"size_order", "size", "value", "value_cm"}}}
	chartSeq := &table{"SizeChart_Sequence", [][]any{{"product_id", "product_name", "measurement", "sizes", "sequence"}}}
	guide := &table{"ReferenceSizes", [][]any{{"product_id", "group", "measurement", "size_order", "size", "range"}}}
	stock := &table{"Stock", [][]any{{"product_id", "size_order", "size", "sku", "status", "quantity"}}}
	aspectT := &table{"ReviewAspects", [][]any{{"product_id", "source", "aspect", "label", "average_rating", "scale",
		"min_label", "max_label", "feed_review_count"}}}
	reviews := &table{"Reviews", [][]any{{"product_id", "review_id", "feed", "locale", "date", "rating",
		"title", "text", "reviewer_id", "recommended", "helpful_yes", "helpful_no", "color_purchased",
		"feed_total_reviews"}}}
	coord := &table{"Coordinated", [][]any{{"product_id", "order", "coordinated_product_id",
		"coordinated_product_name", "price_jpy", "image_url", "product_url"}}}

	charted := 0
	for no, b := range bundles {
		p, pid := b.Product, b.ProductID
		attr := p.AttributeList

		for i, v := range p.ViewList {
			images.rows = append(images.rows, []any{pid, i + 1, v.ImageURL, v.Metadata.View, v.Metadata.ImageStyle})
		}

		// size chart: 実寸サイズ (garment measurements) kept as an ordered sequence
		var measurements []string
		if raw, err := os.ReadFile(store.SizeChartPath(pid)); err == nil {
			var sc sizeChart
			if err := json.Unmarshal(raw, &sc); err != nil {
				log.Fatalf("size chart %s: %v", pid, err)
			}
			for _, s := range sc.Sections {
				c := s.Component
				switch {
				case s.Name == "garment-measurement" && len(c.Table) > 1:
					sizes := c.Table[0][1:]
					for _, r := range c.Table[1:] {
						measurements = append(measurements, r[0])
						var seq []string
						for j, size := range sizes {
							val := ""
							if j+1 < len(r) {
								val = r[j+1]
							}
							chart.rows = append(chart.rows, []any{pid, p.Name, c.Title, r[0], j + 1, size, val, cm(val)})
							seq = append(seq, size+": "+val)
						}
						chartSeq.rows = append(chartSeq.rows, []any{pid, p.Name, r[0], strings.Join(sizes, ", "), strings.Join(seq, ", ")})
					}
				case s.Name == "size-guide":
					for _, it := range c.Items {
						if len(it.Table) < 2 {
							continue
						}
						for _, r := range it.Table[1:] {
							for j, size := range it.Table[0][1:] {
								if j+1 < len(r) {
									guide.rows = append(guide.rows, []any{pid, it.Title, r[0], j + 1, size, r[j+1]})
								}
							}
						}
					}
				}
			}
			if len(measurements) > 0 {
				charted++
			}
		}

		var avail []string
		if b.Availability != nil {
			for j, v := range b.Availability.Variations {
				stock.rows = append(stock.rows, []any{pid, j + 1, v.Size, v.SKU, v.Status, v.Availability})
				if v.Status == "IN_STOCK" {
					avail = append(avail, v.Size)
				}
			}
		}

		var snap ratingsSnapshot
		raw, err := os.ReadFile(store.RatingsPath(pid))
		if err != nil {
			log.Fatalf("%s: no ratings snapshot (%v); fetch it with go run ./cmd/pending -ratings", pid, err)
		}
		if err := json.Unmarshal(raw, &snap); err != nil {
			log.Fatalf("ratings %s: %v", pid, err)
		}
		ja, en := snap.Ratings["ja*"], snap.Ratings["en*"]
		overall, count, combined := pageRatings(ja, en)
		sec := map[string]secondary{}
		for _, s := range combined {
			sec[s.Name] = s
		}
		addAspects := func(source string, list []secondary, n int) {
			for _, s := range list {
				aspectT.rows = append(aspectT.rows, []any{pid, source, s.Name, s.Label, round2(s.AverageRating),
					s.ValueRange, s.MinLabel.Value, s.MaxLabel.Value, n})
			}
		}
		addAspects("page (ja + global)", combined, count)
		if ja != nil {
			addAspects("ja", ja.SecondaryRatings, ja.ReviewCount)
		}
		if en != nil {
			addAspects("global (en)", en.SecondaryRatings, en.ReviewCount)
		}

		feeds := make([]string, 0, len(b.Reviews))
		for k := range b.Reviews {
			feeds = append(feeds, k)
		}
		sort.Strings(feeds) // en* then ja*
		sort.SliceStable(feeds, func(i, j int) bool { return strings.HasPrefix(feeds[i], "ja") && !strings.HasPrefix(feeds[j], "ja") })
		for _, f := range feeds {
			feed := "global (en)"
			if strings.HasPrefix(f, "ja") {
				feed = "ja"
			}
			r := b.Reviews[f]
			for _, rv := range r.Reviews {
				date := rv.SubmissionTime
				if len(date) >= 10 {
					date = date[:10]
				}
				var rec any
				if rv.IsRecommended != nil {
					rec = *rv.IsRecommended
				}
				reviews.rows = append(reviews.rows, []any{pid, rv.ID, feed, rv.Locale, date, rv.Rating, rv.Title,
					rv.Text, rv.UserNickname, rec, rv.Positive, rv.Negative, nilIfEmpty(rv.Color), r.TotalResults})
			}
		}

		var ctlIDs []string
		if b.Recommendations != nil {
			j := 0
			for _, x := range b.Recommendations.Embedded.Products {
				if x.RecType != "ctl" {
					continue
				}
				j++
				var price any = ptr(x.DiscountPrice)
				for _, in := range x.Pricing.Info {
					if in.Style == "HIGHLIGHTED" {
						price = in.Value
					}
				}
				if price == nil {
					price = ptr(x.OriginalPrice)
				}
				ctlIDs = append(ctlIDs, x.ProductID)
				coord.rows = append(coord.rows, []any{pid, j, x.ProductID, x.ProductName, price,
					x.Embedded.Thumb.Href, unq(x.ProductURL)})
			}
		}

		// sense of size: the Fit rating as the page shows it; when the page shows no
		// aspect bars (no Japanese reviews) the global feed's Fit, labelled as such
		var sense any
		fitOf := func(list []secondary) (secondary, bool) {
			for _, name := range []string{"Fit", "Size"} {
				for _, s := range list {
					if s.Name == name {
						return s, true
					}
				}
			}
			return secondary{}, false
		}
		if fit, ok := fitOf(combined); ok {
			sense = fmt.Sprintf("%.2f/%d (%s ←→ %s)", fit.AverageRating, fit.ValueRange, fit.MinLabel.Value, fit.MaxLabel.Value)
		} else if en != nil && en.ReviewCount > 0 {
			if fit, ok := fitOf(en.SecondaryRatings); ok {
				sense = fmt.Sprintf("%.2f/%d (%s ←→ %s) [global reviews]", fit.AverageRating, fit.ValueRange, fit.MinLabel.Value, fit.MaxLabel.Value)
			}
		}
		var feats []string
		var category, origin any
		if d := b.Detail; d != nil {
			category = nilIfEmpty(d.Subtitle)
			for _, f := range d.Features {
				feats = append(feats, strings.Join(f.Texts, "："))
			}
			for _, h := range d.Description.Highlights {
				if s, ok := h.(string); ok {
					feats = append(feats, s)
				} else {
					j, _ := json.Marshal(h)
					feats = append(feats, string(j))
				}
			}
			for _, l := range d.Description.Legal {
				if l.ID == "COUNTRY_OF_ORIGIN" {
					origin = l.Text
				}
			}
		}
		// technologies the page names only as a 詳細 bullet (no icon block)
		for _, u := range p.Description.USPs {
			if techBullet.MatchString(u) {
				feats = append(feats, "テクノロジー："+u)
			}
		}
		if origin == nil {
			origin = nilIfEmpty(p.Certificates.Origin)
		}
		var care []string
		for _, c := range p.Description.Care.Instructions {
			care = append(care, c.Description)
		}
		var mm []string
		if m, ok := attr["on_model_measurement"].(map[string]any); ok {
			for _, k := range []string{"chest", "waist", "hip", "model_height", "product_size"} {
				if v, ok := m[k]; ok {
					mm = append(mm, fmt.Sprintf("%s: %v", k, v))
				}
			}
		}
		var crumbs, all []string
		for _, c := range p.Breadcrumb {
			crumbs = append(crumbs, c.Text)
		}
		for _, v := range p.Variations {
			all = append(all, v.Size)
		}
		var rating any
		if count > 0 {
			rating = round2(overall)
		}
		feedVals := func(f *ratingSummary) (any, any) {
			if f == nil {
				return nil, nil
			}
			if f.ReviewCount == 0 {
				return nil, 0
			}
			return f.OverallRating, f.ReviewCount
		}
		jaRating, jaCount := feedVals(ja)
		enRating, enCount := feedVals(en)
		aspectVal := func(n string) any {
			if s, ok := sec[n]; ok {
				return round2(s.AverageRating)
			}
			return nil
		}
		var mainImg any
		if len(p.ViewList) > 0 {
			mainImg = p.ViewList[0].ImageURL
		}
		var onSale any
		if p.Pricing.CurrentPrice != nil && p.Pricing.StandardPrice != nil {
			onSale = *p.Pricing.CurrentPrice != *p.Pricing.StandardPrice
		}
		pageURL := absURL(p.MetaData.Canonical)
		if pageURL == "" {
			pageURL = unq(b.PageURL)
		}
		chartID, _ := attr["size_chart_id"].(string)
		color, _ := attr["color"].(string)
		products.rows = append(products.rows, []any{
			no + 1, pid, p.ModelNumber, pageURL, nilIfEmpty(strings.Join(crumbs, " / ")),
			category, p.Name, ptr(p.Pricing.CurrentPrice), ptr(p.Pricing.StandardPrice), onSale, color,
			nilIfEmpty(strings.Join(avail, ", ")), nilIfEmpty(strings.Join(all, ", ")), sense,
			nilIfEmpty(p.Description.Subtitle), nilIfEmpty(p.Description.Text),
			nilIfEmpty(strings.Join(p.Description.USPs, "\n")), nilIfEmpty(strings.Join(feats, "\n")),
			strings.Join(keywords(attr), ", "),
			rating, count, recommendedPct(ja, en),
			aspectVal("Fit"), aspectVal("Length"), aspectVal("Quality"), aspectVal("Comfort"),
			jaRating, jaCount, enRating, enCount,
			nilIfEmpty(chartID), nilIfEmpty(strings.Join(measurements, ", ")), nilIfEmpty(strings.Join(ctlIDs, ", ")),
			mainImg, len(p.ViewList), nilIfEmpty(strings.Join(mm, ", ")), origin, nilIfEmpty(strings.Join(care, "\n")),
		})
	}

	about := [][]any{
		{"adidas Japan – men's wear product details (crawl)"},
		{},
		{"Source", firecrawl.Base + firecrawl.MenWearPath + "  (men's section › wear; shop.adidas.jp now redirects to www.adidas.jp)"},
		{"Sheet built (UTC)", time.Now().UTC().Format("2006-01-02 15:04")},
		{"Products", len(bundles)},
		{"Products with a garment size chart (実寸サイズ)", charted},
		{"Reviews captured", len(reviews.rows) - 1},
		{},
		{"Sheet", "Contents"},
		{"Products", "One row per product. Multi-valued fields are comma-joined (keywords, sizes) or newline-joined (description items, special functions, care)."},
		{"Images", "Every product-page gallery image, in display order."},
		{"SizeChart", "実寸サイズ (garment measurements) in long format: one row per product × measurement × size. size_order keeps the size sequence; value_cm is numeric."},
		{"SizeChart_Sequence", "The same data, one row per product × measurement, with sizes and values kept as an ordered sequence."},
		{"ReferenceSizes", "メンズ参考サイズ: body-measurement ranges per label size, shown under the garment table."},
		{"Stock", "Every size variant with its stock status and quantity at crawl time."},
		{"ReviewAspects", "Review ratings by aspect (Fit, Length, Quality, Comfort, …) with scale labels: as shown on the page (ja + global combined the way the page does it), and per feed. Note: the aspect the API calls Comfort is shown on adidas.jp as 幅 (狭い ←→ 広い), so comfort_rating measures width."},
		{"(note) ratings", "rating / review_count are the figures the product page shows: it combines the Japanese (ja) and global (en) review feeds (count = ja + en, rating = mean of the two). Per-feed figures are in rating_ja / review_count_ja / rating_global / review_count_global. recommended_pct = review-count-weighted mean of the feeds."},
		{"Reviews", "Individual reviews: date, rating, title, text, reviewer ID. These are the newest reviews the product page loads (up to 7 per feed); feed_total_reviews is the full count."},
		{"Coordinated", "“Complete the look” products: name, price, product number, image URL, product URL."},
	}

	f := excelize.NewFile()
	defer f.Close()
	if err := writeAbout(f, about); err != nil {
		log.Fatal(err)
	}
	for _, t := range []*table{products, images, chart, chartSeq, guide, stock, aspectT, reviews, coord} {
		if err := writeTable(f, t); err != nil {
			log.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(Out), 0o755); err != nil {
		log.Fatal(err)
	}
	if err := f.SaveAs(Out); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%d products (%d with 実寸サイズ) -> %s\n", len(bundles), charted, Out)
}

func writeAbout(f *excelize.File, rows [][]any) error {
	if err := f.SetSheetName("Sheet1", "About"); err != nil {
		return err
	}
	for i, r := range rows {
		cell, _ := excelize.CoordinatesToCellName(1, i+1)
		if err := f.SetSheetRow("About", cell, &r); err != nil {
			return err
		}
	}
	bold, _ := f.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true, Size: 14}})
	f.SetCellStyle("About", "A1", "A1", bold)
	f.SetColWidth("About", "A", "A", 44)
	f.SetColWidth("About", "B", "B", 140)
	return f.SetSheetDimension("About", fmt.Sprintf("A1:B%d", len(rows)))
}

func writeTable(f *excelize.File, t *table) error {
	if _, err := f.NewSheet(t.name); err != nil {
		return err
	}
	head, _ := f.NewStyle(&excelize.Style{
		Font: &excelize.Font{Bold: true, Color: "FFFFFF"},
		Fill: excelize.Fill{Type: "pattern", Color: []string{"1F2937"}, Pattern: 1},
	})
	wrap, _ := f.NewStyle(&excelize.Style{Alignment: &excelize.Alignment{Vertical: "top", WrapText: true}})
	ncol := len(t.rows[0])
	for i, r := range t.rows {
		cell, _ := excelize.CoordinatesToCellName(1, i+1)
		row := r
		if err := f.SetSheetRow(t.name, cell, &row); err != nil {
			return err
		}
		for j, v := range r { // wrap long text so rows stay readable
			if s, ok := v.(string); ok && i > 0 && len([]rune(s)) > 60 {
				c, _ := excelize.CoordinatesToCellName(j+1, i+1)
				f.SetCellStyle(t.name, c, c, wrap)
			}
		}
	}
	lastHead, _ := excelize.CoordinatesToCellName(ncol, 1)
	f.SetCellStyle(t.name, "A1", lastHead, head)
	for c := 1; c <= ncol; c++ { // column widths from content (capped)
		w := 8.0
		for i, r := range t.rows {
			if i > 200 {
				break
			}
			if c-1 < len(r) && r[c-1] != nil {
				if l := float64(len([]rune(fmt.Sprint(r[c-1])))) + 2; l > w {
					w = l
				}
			}
		}
		name, _ := excelize.ColumnNumberToName(c)
		f.SetColWidth(t.name, name, name, min(w, 60))
	}
	panes := &excelize.Panes{Freeze: true, YSplit: 1, TopLeftCell: "A2", ActivePane: "bottomLeft"}
	if t.name == "Products" { // keep No + product_id visible while scrolling right
		panes = &excelize.Panes{Freeze: true, XSplit: 2, YSplit: 1, TopLeftCell: "C2", ActivePane: "bottomRight"}
	}
	if err := f.SetPanes(t.name, panes); err != nil {
		return err
	}
	last, _ := excelize.CoordinatesToCellName(ncol, len(t.rows))
	if err := f.SetSheetDimension(t.name, "A1:"+last); err != nil { // readers that trust <dimension> see every row
		return err
	}
	return f.AutoFilter(t.name, "A1:"+last, nil)
}
