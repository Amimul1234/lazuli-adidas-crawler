// pending: list what is still to fetch, with the exact Firecrawl request bodies.
//
//	go run ./cmd/tools/pending -limit 260            # product pages not yet saved
//	go run ./cmd/tools/pending -limit 260 -charts    # size charts not yet saved
//	go run ./cmd/tools/pending -limit 260 -ratings   # rating snapshots not yet saved
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"

	"adidascrawler/internal/firecrawl"
	"adidascrawler/internal/site"
	"adidascrawler/internal/store"
)

func main() {
	limit := flag.Int("limit", 260, "products in scope (listing order)")
	charts := flag.Bool("charts", false, "list size charts instead of product pages")
	ratings := flag.Bool("ratings", false, "list product documents (rawHtml) for products without a ratings snapshot")
	flag.Parse()
	items, err := store.ListingItems()
	if err != nil {
		log.Fatal(err)
	}
	items = items[:min(*limit, len(items))]
	var out []firecrawl.Params
	for _, it := range items {
		if *ratings {
			if store.Exists(store.ProductPath(it.ID)) && !store.Exists(store.RatingsPath(it.ID)) {
				out = append(out, firecrawl.DocumentParams(it.URL))
			}
			continue
		}
		if !*charts {
			if !store.Exists(store.ProductPath(it.ID)) {
				out = append(out, firecrawl.ProductParams(it.URL, it.ID))
			}
			continue
		}
		if !store.Exists(store.ProductPath(it.ID)) || store.Exists(store.SizeChartPath(it.ID)) {
			continue
		}
		if c, err := store.SizeChartID(it.ID); err == nil && c != site.NoChart {
			out = append(out, firecrawl.SizeChartParams(c, it.ID))
		}
	}
	fmt.Fprintf(os.Stderr, "%d pending\n", len(out))
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	enc.Encode(out)
}
