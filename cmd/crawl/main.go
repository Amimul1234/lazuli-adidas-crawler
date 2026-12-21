// crawl: adidas.jp men's wear listing -> product pages -> size charts -> data/.
//
//	export FIRECRAWL_API_KEY=fc-...
//	go run ./cmd/crawl               # 260 products, saved under data/
//	go run ./cmd/buildsheet          # data/ -> output/adidas_mens_products.xlsx
//
// adidas.jp blocks automated clients (Akamai bot protection), from Japan too, so
// pages are loaded through Firecrawl: a real browser on a Japanese IP. Re-running
// skips what is already saved.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"sync"

	"adidascrawler/internal/extract"
	"adidascrawler/internal/firecrawl"
	"adidascrawler/internal/site"
	"adidascrawler/internal/store"
)

// Fetcher gets the four kinds of page the crawl needs.
type Fetcher interface {
	Listing(start int) (*extract.Response, error)
	Product(pageURL, id string) (*extract.Response, error)
	Document(pageURL string) (*extract.Response, error)
	SizeChart(chartID, id string) (*extract.Response, error)
}

const keyHelp = `FIRECRAWL_API_KEY is not set.

adidas.jp blocks automated clients: plain HTTP, headless and automated Chrome all
get a 403 from its bot protection, even from a Japanese home connection. The
crawler therefore loads pages through Firecrawl, a real browser on a Japanese IP.

Get a key at https://www.firecrawl.dev/app/api-keys, then:
  export FIRECRAWL_API_KEY=fc-...

The data from the last crawl is already in data/, so go run ./cmd/buildsheet works
without a key.`

func main() {
	limit := flag.Int("limit", 260, "products to crawl (the test asks for 200-300)")
	workers := flag.Int("workers", 4, "parallel requests")
	flag.Parse()

	fc, err := firecrawl.New()
	if err != nil {
		fmt.Fprintln(os.Stderr, keyHelp)
		os.Exit(2)
	}
	failed, err := run(fc, *limit, *workers)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("done, %d failed (see %s)", failed, store.Failed)
	if failed > 0 {
		os.Exit(1)
	}
}

// run crawls the listing, then each product with a pool of workers.
func run(f Fetcher, limit, workers int) (failed int, err error) {
	items, err := crawlListing(f, limit)
	if err != nil {
		return 0, err
	}
	log.Printf("%d products from the listing", len(items))

	jobs := make(chan extract.ListingItem)
	var wg sync.WaitGroup
	var mu sync.Mutex
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := range jobs {
				err := crawlProduct(f, it)
				mu.Lock()
				if err != nil {
					store.LogFailure(it.URL, err.Error())
					failed++
					log.Printf("FAIL %s: %v", it.ID, err)
				} else {
					log.Printf("ok   %s", it.ID)
				}
				mu.Unlock()
			}
		}()
	}
	for _, it := range items {
		jobs <- it
	}
	close(jobs)
	wg.Wait()
	return failed, nil
}

func crawlListing(f Fetcher, limit int) ([]extract.ListingItem, error) {
	for start := 0; ; start += site.PageSize {
		items, _ := store.ListingItems()
		if len(items) >= limit {
			return items[:limit], nil
		}
		resp, err := f.Listing(start)
		if err != nil {
			return nil, err
		}
		if _, err := store.SaveListing(resp, start); err != nil {
			return nil, fmt.Errorf("listing start=%d: %w", start, err)
		}
		lp, _ := extract.Listing(resp)
		if len(lp.Products) == 0 || start+site.PageSize >= lp.Info.Count {
			items, _ := store.ListingItems()
			return items[:min(limit, len(items))], nil
		}
	}
}

// crawlProduct saves a product (retrying incomplete pages), its rating
// summaries and its size chart.
func crawlProduct(f Fetcher, it extract.ListingItem) error {
	if !store.Exists(store.ProductPath(it.ID)) {
		var last error
		for attempt := 0; attempt < 3; attempt++ {
			resp, err := f.Product(it.URL, it.ID)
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
	if !store.Exists(store.RatingsPath(it.ID)) {
		resp, err := f.Document(it.URL)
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
	if chart == site.NoChart || store.Exists(store.SizeChartPath(it.ID)) {
		return nil
	}
	resp, err := f.SizeChart(chart, it.ID)
	if err != nil {
		return err
	}
	_, err = store.SaveSizeChart(resp, it.ID)
	return err
}
