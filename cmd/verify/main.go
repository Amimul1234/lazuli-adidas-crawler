// verify: consistency checks on the crawled data and on the built spreadsheet.
//
//	go run ./cmd/verify      (exit code 1 if any hard check fails)
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"

	"adidascrawler/internal/firecrawl"
	"adidascrawler/internal/store"
)

const sheet = "output/adidas_mens_products.xlsx"

var errs, warns []string

func check(ok bool, hard bool, format string, a ...any) {
	if ok {
		return
	}
	if hard {
		errs = append(errs, fmt.Sprintf(format, a...))
	} else {
		warns = append(warns, fmt.Sprintf(format, a...))
	}
}

type bundle struct {
	ProductID string `json:"product_id"`
	Product   struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Pricing struct {
			CurrentPrice *float64 `json:"currentPrice"`
		} `json:"pricing_information"`
		Breadcrumb    []any `json:"breadcrumb_list"`
		ViewList      []any `json:"view_list"`
		AttributeList struct {
			SizeChartID string `json:"size_chart_id"`
		} `json:"attribute_list"`
		Variations []struct {
			Size string `json:"size"`
		} `json:"variation_list"`
	} `json:"product"`
	Ratings *struct {
		ReviewCount int `json:"reviewCount"`
	} `json:"ratings"`
	Availability *struct {
		Variations []struct {
			Size string `json:"size"`
		} `json:"variation_list"`
	} `json:"availability"`
	Detail          json.RawMessage `json:"detail"`
	Recommendations json.RawMessage `json:"recommendations"`
	Reviews         map[string]struct {
		TotalResults int   `json:"totalResults"`
		Reviews      []any `json:"reviews"`
	} `json:"reviews"`
}

type snapshot struct {
	ProductID string `json:"product_id"`
	Ratings   map[string]struct {
		ReviewCount int `json:"reviewCount"`
	} `json:"ratings"`
}

func null(r json.RawMessage) bool { s := strings.TrimSpace(string(r)); return s == "" || s == "null" }

func main() {
	items, err := store.ListingItems()
	if err != nil {
		fmt.Println("ERROR", err)
		os.Exit(1)
	}
	listed := map[string]bool{}
	for _, it := range items {
		listed[it.ID] = true
	}
	files, _ := filepath.Glob(filepath.Join(store.Products, "*.json"))
	check(len(files) >= 200 && len(files) <= 300, true, "product count %d not within 200-300", len(files))

	bundles := map[string]bundle{}
	pageCount := map[string]int{} // review count the product page shows: ja + global
	needChart := 0
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			check(false, true, "%s: %v", f, err)
			continue
		}
		var b bundle
		if err := json.Unmarshal(raw, &b); err != nil {
			check(false, true, "%s: %v", f, err)
			continue
		}
		pid, p := b.ProductID, b.Product
		check(strings.TrimSuffix(filepath.Base(f), ".json") == pid, true, "%s: file holds %s", f, pid)
		check(listed[pid], true, "%s: not from the men's wear listing", pid)
		check(p.ID == pid, true, "%s: product JSON is for %s", pid, p.ID)
		check(p.Name != "", true, "%s: no name", pid)
		check(p.Pricing.CurrentPrice != nil, true, "%s: no price", pid)
		check(len(p.Breadcrumb) > 0, false, "%s: no breadcrumb", pid)
		check(len(p.ViewList) > 0, true, "%s: no images", pid)
		check(b.Ratings != nil, true, "%s: no rating summary", pid)
		check(b.Availability != nil, true, "%s: stock (availability) not captured", pid)
		check(!null(b.Detail), true, "%s: detail not captured", pid)
		ja, hasJA := b.Reviews["ja*"]
		check(hasJA, true, "%s: Japanese review feed not captured", pid)
		check(!null(b.Recommendations), false, "%s: recommendations not captured", pid)
		if hasJA {
			check(len(ja.Reviews) == min(7, ja.TotalResults), false, "%s: %d ja reviews captured of %d",
				pid, len(ja.Reviews), ja.TotalResults)
		}
		// rating summaries (ja* + en*) from one page load
		var snap snapshot
		raw, err = os.ReadFile(store.RatingsPath(pid))
		check(err == nil, true, "%s: no ratings snapshot", pid)
		if err == nil {
			if err := json.Unmarshal(raw, &snap); err != nil {
				check(false, true, "%s: ratings snapshot: %v", pid, err)
			}
			check(snap.ProductID == pid, true, "%s: ratings snapshot is for %s", pid, snap.ProductID)
			sja, okJA := snap.Ratings["ja*"]
			sen, okEN := snap.Ratings["en*"]
			check(okJA, true, "%s: ratings snapshot has no ja* summary", pid)
			check(okEN, false, "%s: ratings snapshot has no en* (global) summary", pid)
			pageCount[pid] = sja.ReviewCount + sen.ReviewCount
			// review lists (crawl) and rating summaries (separate page load, separate
			// endpoint) can differ by a few reviews: reported, not an error
			if hasJA {
				check(sja.ReviewCount == ja.TotalResults, false, "%s: ja review list total %d, rating summary %d", pid, ja.TotalResults, sja.ReviewCount)
			}
			if en, ok := b.Reviews["en*"]; ok && okEN {
				check(sen.ReviewCount == en.TotalResults, false, "%s: global review list total %d, rating summary %d", pid, en.TotalResults, sen.ReviewCount)
			}
		}
		if b.Availability != nil && len(b.Availability.Variations) > 0 {
			av := map[string]bool{}
			for _, v := range b.Availability.Variations {
				av[v.Size] = true
			}
			for _, v := range p.Variations {
				check(av[v.Size], false, "%s: size %s missing from stock list", pid, v.Size)
			}
		}
		cid := p.AttributeList.SizeChartID
		if cid == "" {
			cid = firecrawl.NoChart
		}
		if cid != firecrawl.NoChart {
			needChart++
			raw, err := os.ReadFile(store.SizeChartPath(pid))
			check(err == nil, true, "%s: size chart %s not fetched", pid, cid)
			if err == nil {
				var sc struct {
					ProductID   string `json:"productId"`
					SizeChartID string `json:"sizeChartId"`
					Sections    []struct {
						Name      string `json:"name"`
						Component struct {
							Table [][]string `json:"table"`
						} `json:"component"`
					} `json:"sections"`
				}
				if err := json.Unmarshal(raw, &sc); err != nil {
					check(false, true, "%s: size chart file: %v", pid, err)
				}
				check(sc.ProductID == pid && sc.SizeChartID == cid, true, "%s: size chart file is for %s/%s", pid, sc.ProductID, sc.SizeChartID)
				gm := 0
				for _, s := range sc.Sections {
					if s.Name != "garment-measurement" {
						continue
					}
					gm++
					t := s.Component.Table
					check(len(t) > 1, true, "%s: empty 実寸サイズ table", pid)
					for _, row := range t {
						check(len(row) == len(t[0]), true, "%s: ragged size table", pid)
					}
				}
				check(gm > 0, false, "%s: chart %s has no 実寸サイズ table", pid, cid)
			}
		}
		bundles[pid] = b
	}

	// the spreadsheet mirrors the data
	f, err := excelize.OpenFile(sheet)
	if err != nil {
		fmt.Println("ERROR", err)
		os.Exit(1)
	}
	defer f.Close()
	rows, _ := f.GetRows("Products")
	hdr := map[string]int{}
	for i, h := range rows[0] {
		hdr[h] = i
	}
	cell := func(r []string, col string) string {
		if i, ok := hdr[col]; ok && i < len(r) {
			return r[i]
		}
		return ""
	}
	body := rows[1:]
	check(len(body) == len(bundles), true, "Products sheet has %d rows, data has %d", len(body), len(bundles))
	seen := map[string]bool{}
	for _, r := range body {
		pid := cell(r, "product_id")
		check(!seen[pid], true, "duplicate product_id %s in Products sheet", pid)
		seen[pid] = true
		b, ok := bundles[pid]
		check(ok, true, "Products sheet row %s has no data file", pid)
		for _, col := range []string{"product_url", "product_name", "price_jpy", "keywords", "main_image_url"} {
			check(cell(r, col) != "", true, "Products.%s empty for %s", col, pid)
		}
		check(cell(r, "breadcrumb") != "", false, "Products.breadcrumb empty for %s", pid)
		if !ok {
			continue
		}
		check(cell(r, "product_name") == b.Product.Name, true, "%s: sheet name %q != data %q", pid, cell(r, "product_name"), b.Product.Name)
		if b.Product.Pricing.CurrentPrice != nil {
			v, _ := strconv.ParseFloat(cell(r, "price_jpy"), 64)
			check(v == *b.Product.Pricing.CurrentPrice, true, "%s: sheet price %s != data %v", pid, cell(r, "price_jpy"), *b.Product.Pricing.CurrentPrice)
		}
		if n, ok := pageCount[pid]; ok {
			check(cell(r, "review_count") == strconv.Itoa(n), true, "%s: sheet review_count %s != ja + global %d",
				pid, cell(r, "review_count"), n)
		}
		check(strings.Contains(cell(r, "product_url"), "/"+pid+".html"), true, "%s: product_url %s", pid, cell(r, "product_url"))
	}

	// size order kept: per product+measurement, size_order runs 1..n without gaps
	chart, _ := f.GetRows("SizeChart")
	orders := map[[2]string][]string{}
	var keys [][2]string
	for _, r := range chart[1:] {
		k := [2]string{r[0], r[3]}
		if _, ok := orders[k]; !ok {
			keys = append(keys, k)
		}
		orders[k] = append(orders[k], r[4])
	}
	charted := map[string]bool{}
	for _, k := range keys {
		charted[k[0]] = true
		for i, o := range orders[k] {
			check(o == strconv.Itoa(i+1), true, "size order broken for %v", k)
		}
	}

	fmt.Printf("products: %d   with size_chart_id: %d   with 実寸サイズ rows: %d\n", len(bundles), needChart, len(charted))
	for _, w := range warns {
		fmt.Println("WARN ", w)
	}
	for _, e := range errs {
		fmt.Println("ERROR", e)
	}
	fmt.Printf("%d errors, %d warnings\n", len(errs), len(warns))
	if len(errs) > 0 {
		os.Exit(1)
	}
}
