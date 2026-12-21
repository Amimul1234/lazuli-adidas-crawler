// crawl: adidas.jp men's wear listing -> product pages -> size charts -> data/.
//
//	export FIRECRAWL_API_KEY=fc-...
//	go run ./cmd/crawl -limit 260 -workers 4
//	go run ./cmd/buildsheet
//
// Re-running skips everything already saved under data/.
package main

import (
	"flag"
	"fmt"
	"log"
	"sync"

	"adidascrawler/internal/extract"
	"adidascrawler/internal/firecrawl"
	"adidascrawler/internal/store"
)

func main() {
	limit := flag.Int("limit", 260, "products to crawl (the test asks for 200-300)")
	workers := flag.Int("workers", 4, "parallel requests")
	flag.Parse()

	fc, err := firecrawl.New()
	if err != nil {
		log.Fatal(err)
	}
	items, err := crawlListing(fc, *limit)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("%d products from the listing", len(items))

	jobs := make(chan extract.ListingItem)
	var wg sync.WaitGroup
	var mu sync.Mutex
	failed := 0
	for w := 0; w < *workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := range jobs {
				if err := crawlProduct(fc, it); err != nil {
					store.LogFailure(it.URL, err.Error())
					mu.Lock()
					failed++
					mu.Unlock()
					log.Printf("FAIL %s: %v", it.ID, err)
				} else {
					log.Printf("ok   %s", it.ID)
				}
			}
		}()
	}
	for _, it := range items {
		jobs <- it
	}
	close(jobs)
	wg.Wait()
	log.Printf("done, %d failed (see %s)", failed, store.Failed)
}

func crawlListing(fc *firecrawl.Client, limit int) ([]extract.ListingItem, error) {
	for start := 0; ; start += firecrawl.PageSize {
		items, _ := store.ListingItems()
		if len(items) >= limit {
			return items[:limit], nil
		}
		resp, err := fc.Scrape(firecrawl.ListingParams(start))
		if err != nil {
			return nil, err
		}
		if _, err := store.SaveListing(resp, start); err != nil {
			return nil, fmt.Errorf("listing start=%d: %w", start, err)
		}
		lp, _ := extract.Listing(resp)
		if len(lp.Products) == 0 || start+firecrawl.PageSize >= lp.Info.Count {
			items, _ := store.ListingItems()
			return items[:min(limit, len(items))], nil
		}
	}
}

// crawlProduct fetches a PDP (retrying incomplete captures) and then its size chart.
func crawlProduct(fc *firecrawl.Client, it extract.ListingItem) error {
	if !store.Exists(store.ProductPath(it.ID)) {
		var last error
		for attempt := 0; attempt < 3; attempt++ {
			resp, err := fc.Scrape(firecrawl.ProductParams(it.URL, it.ID))
			if err == nil {
				_, err = store.SaveProduct(resp, it.ID)
			}
			if last = err; err == nil {
				break
			}
		}
		if last != nil {
			return last
		}
	}
	if !store.Exists(store.RatingsPath(it.ID)) { // product saved before ratings snapshots existed
		resp, err := fc.Scrape(firecrawl.DocumentParams(it.URL))
		if err != nil {
			return err
		}
		if _, err := store.SaveRatings(resp, it.ID); err != nil {
			return err
		}
	}
	chart, err := store.SizeChartID(it.ID)
	if err != nil {
		return err
	}
	if chart == firecrawl.NoChart || store.Exists(store.SizeChartPath(it.ID)) {
		return nil
	}
	resp, err := fc.Scrape(firecrawl.SizeChartParams(chart, it.ID))
	if err != nil {
		return err
	}
	_, err = store.SaveSizeChart(resp, it.ID)
	return err
}
