// crawl: adidas.jp men's wear listing -> product pages -> size charts -> data/.
//
//	go run ./cmd/crawl               # 260 products, saved under data/
//	go run ./cmd/buildsheet          # data/ -> output/adidas_mens_products.xlsx
//
// It fetches adidas.jp directly. adidas.jp only serves Japanese connections; if
// it blocks yours and FIRECRAWL_API_KEY is set, the crawl continues through
// Firecrawl (a browser on a Japanese IP). Re-running skips what is already saved.
package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"sync"

	"adidascrawler/internal/direct"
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

const blockedHelp = `adidas.jp blocked this connection (it only serves visitors in Japan).
Run the crawler from a Japanese network, or set FIRECRAWL_API_KEY to go through Firecrawl:
  export FIRECRAWL_API_KEY=fc-...   (https://www.firecrawl.dev/app/api-keys)`

func main() {
	limit := flag.Int("limit", 260, "products to crawl (the test asks for 200-300)")
	workers := flag.Int("workers", 4, "parallel requests")
	via := flag.String("via", "auto", "auto (direct, Firecrawl if blocked), direct, or firecrawl")
	flag.Parse()

	f, err := pick(*via)
	if err != nil {
		log.Fatal(err)
	}
	failed, err := run(f, *limit, *workers)
	if errors.Is(err, direct.ErrBlocked) {
		log.Fatalf("%v\n\n%s", err, blockedHelp)
	}
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("done, %d failed (see %s)", failed, store.Failed)
	if failed > 0 {
		os.Exit(1)
	}
}

func pick(via string) (Fetcher, error) {
	fc, fcErr := firecrawl.New()
	switch via {
	case "direct":
		return direct.New(), nil
	case "firecrawl":
		return fc, fcErr
	case "auto":
		if fcErr != nil {
			return direct.New(), nil
		}
		return &fallback{primary: direct.New(), backup: fc}, nil
	}
	return nil, fmt.Errorf("-via must be auto, direct or firecrawl, not %q", via)
}

// fallback uses the direct client until adidas.jp blocks it, then Firecrawl.
type fallback struct {
	primary, backup Fetcher
	mu              sync.Mutex
	blocked         bool
}

func (f *fallback) do(call func(Fetcher) (*extract.Response, error)) (*extract.Response, error) {
	f.mu.Lock()
	blocked := f.blocked
	f.mu.Unlock()
	if !blocked {
		resp, err := call(f.primary)
		if !errors.Is(err, direct.ErrBlocked) {
			return resp, err
		}
		f.mu.Lock()
		if !f.blocked {
			log.Printf("%v -> switching to Firecrawl", err)
			f.blocked = true
		}
		f.mu.Unlock()
	}
	return call(f.backup)
}

func (f *fallback) Listing(start int) (*extract.Response, error) {
	return f.do(func(x Fetcher) (*extract.Response, error) { return x.Listing(start) })
}
func (f *fallback) Product(u, id string) (*extract.Response, error) {
	return f.do(func(x Fetcher) (*extract.Response, error) { return x.Product(u, id) })
}
func (f *fallback) Document(u string) (*extract.Response, error) {
	return f.do(func(x Fetcher) (*extract.Response, error) { return x.Document(u) })
}
func (f *fallback) SizeChart(c, id string) (*extract.Response, error) {
	return f.do(func(x Fetcher) (*extract.Response, error) { return x.SizeChart(c, id) })
}

// run crawls the listing, then each product. It stops early if adidas.jp
// blocks the connection, since every other request would fail the same way.
func run(f Fetcher, limit, workers int) (failed int, err error) {
	items, err := crawlListing(f, limit)
	if err != nil {
		return 0, err
	}
	log.Printf("%d products from the listing", len(items))

	jobs := make(chan extract.ListingItem)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var blocked error
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := range jobs {
				err := crawlProduct(f, it)
				mu.Lock()
				switch {
				case errors.Is(err, direct.ErrBlocked):
					blocked = err
				case err != nil:
					store.LogFailure(it.URL, err.Error())
					failed++
					log.Printf("FAIL %s: %v", it.ID, err)
				default:
					log.Printf("ok   %s", it.ID)
				}
				mu.Unlock()
			}
		}()
	}
	for _, it := range items {
		mu.Lock()
		stop := blocked != nil
		mu.Unlock()
		if stop {
			break
		}
		jobs <- it
	}
	close(jobs)
	wg.Wait()
	return failed, blocked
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
			if errors.Is(err, direct.ErrBlocked) {
				return err
			}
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
