// Package extract turns one Firecrawl scrape response into a compact bundle.
//
// A Firecrawl scrape with formats=["network"] returns every browser response
// whose URL matched networkOptions.urls while the page loaded:
//
//	{"network": [{"url","status","contentType","body","encoding"}, ...], "metadata": {...}}
//
// For a product detail page (PDP) we keep:
//   - the server-rendered HTML document -> __NEXT_DATA__ -> /api/products/<id> and /api/ratings
//   - /api/products/<id>/availability     -> stock per size
//   - /api/models/<model>/reviews?...      -> newest reviews (one response per locale feed)
//   - /gw/prd/details/<id>/detail          -> gallery, description bullets, feature icons, care
//   - /gw/prd/recommendations/.../ctl,ymal -> "complete the look" (ctl) + "you may also like" (ymal)
//
// The HTML document is dropped once parsed, so bundles stay small. No data is
// read from rendered markup: everything comes from the JSON the site itself uses.
package extract

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// Response is the "data" object of a Firecrawl /v2/scrape response.
type Response struct {
	Network  []NetworkEntry `json:"network"`
	RawHTML  string         `json:"rawHtml"`
	Metadata Metadata       `json:"metadata"`
}

type NetworkEntry struct {
	URL         string `json:"url"`
	Status      int    `json:"status"`
	ContentType string `json:"contentType"`
	Body        string `json:"body"`
}

type Metadata struct {
	SourceURL  string `json:"sourceURL"`
	URL        string `json:"url"`
	StatusCode int    `json:"statusCode"`
	ScrapeID   string `json:"scrapeId"`
	CacheState string `json:"cacheState"` // "hit" when Firecrawl served its cached copy
	CachedAt   string `json:"cachedAt"`
}

// Bundle is what gets saved per product (data/products/<id>.json).
type Bundle struct {
	ProductID       string                     `json:"product_id"`
	PageURL         string                     `json:"page_url"`
	PageStatus      int                        `json:"page_status"`
	ScrapeID        string                     `json:"scrape_id"`
	Product         json.RawMessage            `json:"product"`
	Ratings         json.RawMessage            `json:"ratings"`
	Availability    json.RawMessage            `json:"availability"`
	Detail          json.RawMessage            `json:"detail"`
	Reviews         map[string]json.RawMessage `json:"reviews"` // includeLocales feed ("ja*", "en*") -> response
	Recommendations json.RawMessage            `json:"recommendations"`
	CapturedURLs    []CapturedURL              `json:"captured_urls"`
}

type CapturedURL struct {
	URL    string `json:"url"`
	Status int    `json:"status"`
}

var (
	nextDataRE  = regexp.MustCompile(`(?s)<script id="__NEXT_DATA__"[^>]*>(.*?)</script>`)
	productIDRE = regexp.MustCompile(`/([A-Z0-9]{6})\.html`)
)

type nextData struct {
	Props struct {
		PageProps json.RawMessage `json:"pageProps"`
	} `json:"props"`
}

type pdpPageProps struct {
	DehydratedState struct {
		Queries []struct {
			QueryKey []any `json:"queryKey"`
			State    struct {
				Data json.RawMessage `json:"data"`
			} `json:"state"`
		} `json:"queries"`
	} `json:"dehydratedState"`
}

func pageProps(html string) (json.RawMessage, bool) {
	m := nextDataRE.FindStringSubmatch(html)
	if m == nil {
		return nil, false
	}
	var nd nextData
	if json.Unmarshal([]byte(m[1]), &nd) != nil || len(nd.Props.PageProps) == 0 {
		return nil, false
	}
	return nd.Props.PageProps, true
}

func path(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return ""
	}
	return p.Path // already unescaped
}

// isChallenge: Akamai answers blocked API calls with {"cpr_chlge": "true", ...}.
func isChallenge(body []byte) bool {
	var m map[string]any
	if json.Unmarshal(body, &m) != nil {
		return false
	}
	_, ok := m["cpr_chlge"]
	return ok
}

func validJSON(s string) (json.RawMessage, bool) {
	b := []byte(s)
	if len(b) == 0 || !json.Valid(b) || isChallenge(b) {
		return nil, false
	}
	return json.RawMessage(b), true
}

// RatingsSnapshot holds every rating summary the PDP document carries, keyed by
// review feed: "ja*" (Japanese reviews) and "en*" (global reviews). The page shows
// their combination (see cmd/buildsheet), so both are kept, from one snapshot.
type RatingsSnapshot struct {
	ProductID string                     `json:"product_id"`
	PageURL   string                     `json:"page_url"`
	ScrapeID  string                     `json:"scrape_id"`
	Fetch     map[string]string          `json:"fetch"` // cache_state "hit" = served from Firecrawl's cache
	Ratings   map[string]json.RawMessage `json:"ratings"`
}

// pdpQueries reads the product JSON and the rating summaries from a PDP document.
func pdpQueries(html, productID string) (product json.RawMessage, ratings map[string]json.RawMessage, ok bool) {
	pp, ok := pageProps(html)
	if !ok {
		return nil, nil, false
	}
	var props pdpPageProps
	if json.Unmarshal(pp, &props) != nil {
		return nil, nil, false
	}
	ratings = map[string]json.RawMessage{}
	for _, q := range props.DehydratedState.Queries {
		if len(q.QueryKey) == 0 {
			continue
		}
		k0, _ := q.QueryKey[0].(string)
		switch {
		case k0 == "/api/products/"+productID:
			product = q.State.Data
		case k0 == "/api/ratings" && len(q.QueryKey) >= 3:
			// key: ["/api/ratings", <model>, "includeLocales=ja*&bazaarVoiceLocale=ja_JP"]
			params, _ := q.QueryKey[2].(string)
			if v, err := url.ParseQuery(params); err == nil && v.Get("includeLocales") != "" && !isNull(q.State.Data) {
				ratings[v.Get("includeLocales")] = q.State.Data
			}
		}
	}
	return product, ratings, true
}

// PageRatings extracts both rating summaries from a PDP document, captured either
// through the network format or as rawHtml.
func PageRatings(resp *Response, productID string) (*RatingsSnapshot, error) {
	docs := []NetworkEntry{}
	for _, n := range resp.Network {
		if n.Status == 200 && strings.Contains(n.ContentType, "text/html") && strings.HasSuffix(path(n.URL), "/"+productID+".html") {
			docs = append(docs, n)
		}
	}
	if resp.RawHTML != "" && resp.Metadata.StatusCode == 200 {
		docs = append(docs, NetworkEntry{URL: firstNonEmpty(resp.Metadata.URL, resp.Metadata.SourceURL), Body: resp.RawHTML})
	}
	for _, d := range docs {
		product, ratings, ok := pdpQueries(d.Body, productID)
		if !ok {
			continue
		}
		var head struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(product, &head)
		if head.ID != productID {
			return nil, fmt.Errorf("%s: page returned product %q", productID, head.ID)
		}
		if ratings["ja*"] == nil {
			return nil, fmt.Errorf("%s: no ja* rating summary in the page", productID)
		}
		return &RatingsSnapshot{ProductID: productID, PageURL: d.URL, ScrapeID: resp.Metadata.ScrapeID,
			Fetch:   map[string]string{"cache_state": resp.Metadata.CacheState, "cached_at": resp.Metadata.CachedAt},
			Ratings: ratings}, nil
	}
	return nil, fmt.Errorf("%s: no product page document with __NEXT_DATA__", productID)
}

func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

// ProductBundle extracts the compact bundle for one PDP. It fails when the
// product JSON is absent or when the page's client-side calls did not happen
// (a capture holding only the HTML document is incomplete and must be retried).
func ProductBundle(resp *Response, productID string) (*Bundle, error) {
	b := &Bundle{
		ProductID:  productID,
		PageURL:    resp.Metadata.URL,
		PageStatus: resp.Metadata.StatusCode,
		ScrapeID:   resp.Metadata.ScrapeID,
		Reviews:    map[string]json.RawMessage{},
	}
	for _, n := range resp.Network {
		b.CapturedURLs = append(b.CapturedURLs, CapturedURL{n.URL, n.Status})
		if n.Status != 200 {
			continue
		}
		p := path(n.URL)
		if strings.Contains(n.ContentType, "text/html") && strings.HasSuffix(p, "/"+productID+".html") {
			if product, ratings, ok := pdpQueries(n.Body, productID); ok {
				b.Product, b.Ratings = product, ratings["ja*"]
			}
			continue
		}
		body, ok := validJSON(n.Body)
		if !ok {
			continue
		}
		switch {
		case p == "/api/products/"+productID+"/availability":
			b.Availability = body
		case p == "/api/products/"+productID+"/cached/availability" && b.Availability == nil:
			b.Availability = body
		case p == "/gw/prd/details/"+productID+"/detail":
			b.Detail = body
		case strings.HasPrefix(p, "/api/models/") && strings.HasSuffix(p, "/reviews"):
			loc := "?"
			if u, err := url.Parse(n.URL); err == nil && u.Query().Get("includeLocales") != "" {
				loc = u.Query().Get("includeLocales")
			}
			b.Reviews[loc] = body
		case strings.HasPrefix(p, "/gw/prd/recommendations/products/"+productID+"/"):
			b.Recommendations = body
		}
	}
	if isNull(b.Product) {
		return nil, fmt.Errorf("%s: product JSON (__NEXT_DATA__) not captured", productID)
	}
	var head struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(b.Product, &head)
	if head.ID != productID {
		return nil, fmt.Errorf("%s: page returned product %q", productID, head.ID)
	}
	var missing []string
	if isNull(b.Availability) {
		missing = append(missing, "availability")
	}
	if isNull(b.Detail) {
		missing = append(missing, "detail")
	}
	hasJA := false
	for k := range b.Reviews {
		if strings.HasPrefix(k, "ja") {
			hasJA = true
		}
	}
	if !hasJA {
		missing = append(missing, "reviews")
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%s: incomplete capture, missing %s", productID, strings.Join(missing, ", "))
	}
	return b, nil
}

func isNull(r json.RawMessage) bool {
	s := strings.TrimSpace(string(r))
	return s == "" || s == "null"
}

// ListingPage holds the product cards of one category listing page.
type ListingPage struct {
	URL         string          `json:"url"`
	Info        ListingInfo     `json:"info"`
	Breadcrumbs json.RawMessage `json:"breadcrumbs"`
	Products    []ListingItem   `json:"products"`
}

type ListingInfo struct {
	Count      int `json:"count"`
	ViewSize   int `json:"viewSize"`
	StartIndex int `json:"startIndex"`
}

type ListingItem struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	SubTitle    string `json:"subTitle"`
	URL         string `json:"url"`
	ModelNumber string `json:"modelNumber"`
}

// Listing extracts the product cards from a listing page's __NEXT_DATA__.
func Listing(resp *Response) (*ListingPage, error) {
	docs := resp.Network
	if resp.RawHTML != "" {
		docs = append(docs, NetworkEntry{URL: resp.Metadata.SourceURL, Status: resp.Metadata.StatusCode,
			ContentType: "text/html", Body: resp.RawHTML})
	}
	for _, n := range docs {
		if n.Status != 200 || !strings.Contains(n.ContentType, "text/html") {
			continue
		}
		pp, ok := pageProps(n.Body)
		if !ok {
			continue
		}
		var lp ListingPage
		if json.Unmarshal(pp, &lp) != nil || lp.Products == nil {
			continue
		}
		lp.URL = n.URL
		return &lp, nil
	}
	return nil, errors.New("listing page: no product list in __NEXT_DATA__")
}

const sizeChartTag = `<script data-mf-id="size-charts-microfrontend" data-mf-role="data"`

// SizeChart extracts the chart JSON server-rendered into
// www.adidas.jp/size-chart/<chartId>?productId=<id> — the page the PDP's
// "サイズガイド" panel loads. Its sections include "garment-measurement"
// (実寸サイズ: 胸囲 / うしろ着丈 / ... per size) and "size-guide" (参考サイズ).
func SizeChart(resp *Response, productID string) (map[string]any, error) {
	docs := []NetworkEntry{}
	for _, n := range resp.Network {
		if n.Status == 200 && strings.Contains(n.ContentType, "text/html") {
			docs = append(docs, n)
		}
	}
	if resp.RawHTML != "" && resp.Metadata.StatusCode == 200 {
		docs = append(docs, NetworkEntry{URL: resp.Metadata.SourceURL, Body: resp.RawHTML})
	}
	for _, n := range docs {
		i := strings.Index(n.Body, sizeChartTag)
		if i < 0 {
			continue
		}
		start := i + strings.Index(n.Body[i:], ">") + 1
		var data map[string]any
		if err := json.NewDecoder(strings.NewReader(n.Body[start:])).Decode(&data); err != nil {
			return nil, fmt.Errorf("%s: size chart JSON: %w", productID, err)
		}
		delete(data, "translations") // UI strings, not product data
		if data["productId"] != productID {
			return nil, fmt.Errorf("%s: size chart is for %v", productID, data["productId"])
		}
		data["url"] = n.URL
		data["fetch"] = map[string]string{"scrape_id": resp.Metadata.ScrapeID,
			"cache_state": resp.Metadata.CacheState, "cached_at": resp.Metadata.CachedAt}
		return data, nil
	}
	return nil, fmt.Errorf("%s: size chart data block not found", productID)
}

// ProductIDFromURL returns the 6-character article number in a PDP URL.
func ProductIDFromURL(u string) string {
	if s, err := url.PathUnescape(u); err == nil {
		u = s
	}
	if m := productIDRE.FindStringSubmatch(u); m != nil {
		return m[1]
	}
	return ""
}

// ModelNumber reads the model number (used by the reviews API) from a product
// page's __NEXT_DATA__.
func ModelNumber(html, productID string) string {
	product, _, ok := pdpQueries(html, productID)
	if !ok {
		return ""
	}
	var p struct {
		ModelNumber string `json:"model_number"`
	}
	_ = json.Unmarshal(product, &p)
	return p.ModelNumber
}

// IsChallenge reports whether a body is Akamai's bot challenge.
func IsChallenge(body string) bool { return isChallenge([]byte(body)) }
