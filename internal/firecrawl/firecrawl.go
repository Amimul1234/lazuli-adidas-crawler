// Package firecrawl fetches adidas.jp through Firecrawl (https://firecrawl.dev):
// a real browser on a Japanese IP. Use it when your own connection is outside
// Japan, where adidas.jp answers 403.
//
// For a product page it records the JSON calls the page makes (stock, details,
// reviews, coordinated items) with the "network" format, so the data comes from
// the same JSON the site uses to draw the page.
package firecrawl

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"adidascrawler/internal/extract"
	"adidascrawler/internal/site"
)

const API = "https://api.firecrawl.dev/v2/scrape"

// Params is the JSON body of one /v2/scrape request.
type Params map[string]any

func common(p Params) Params {
	p["proxy"] = "stealth"
	p["location"] = map[string]any{"country": "JP", "languages": []string{"ja"}}
	p["maxAge"] = 0 // always a live fetch, never Firecrawl's cache
	return p
}

func ListingParams(start int) Params {
	return common(Params{
		"url":     site.ListingURL(site.Base, start),
		"formats": []string{"network"},
		// only the HTML document; the product cards are in its __NEXT_DATA__
		"networkOptions": map[string]any{"urls": []string{site.ListingGlob()}},
	})
}

func ProductParams(productURL, id string) Params {
	return common(Params{
		"url":     productURL,
		"formats": []string{"network"},
		"networkOptions": map[string]any{"urls": []string{ // at most 20 responses are kept: filter narrowly
			"*://www.adidas.jp/*/" + id + ".html",                    // SSR document (__NEXT_DATA__)
			"*://www.adidas.jp/api/products/" + id + "/availability", // stock per size
			"*://www.adidas.jp/api/models/*",                         // reviews (ja + en feeds)
			"*://www.adidas.jp/gw/prd/details/" + id + "/detail",     // gallery, bullets, features, care
			"*://www.adidas.jp/gw/prd/recommendations/*",             // complete the look / ymal
		}},
		"waitFor": 10000, // let the client-side calls (reviews, recommendations) finish
	})
}

// DocumentParams fetches only the server-rendered PDP document. Its __NEXT_DATA__
// carries the product JSON and both rating summaries (ja* and en*).
func DocumentParams(productURL string) Params {
	return common(Params{"url": productURL, "formats": []string{"rawHtml"}})
}

// SizeChartParams: the size guide panel is a micro-frontend whose standalone page
// server-renders the chart JSON for one product.
func SizeChartParams(chartID, id string) Params {
	return common(Params{
		"url":     site.SizeChartURL(site.Base, chartID, id),
		"formats": []string{"rawHtml"},
	})
}

type Client struct {
	key  string
	http *http.Client
}

func New() (*Client, error) {
	key := os.Getenv("FIRECRAWL_API_KEY")
	if key == "" {
		return nil, errors.New("FIRECRAWL_API_KEY is not set")
	}
	return &Client{key: key, http: &http.Client{Timeout: 150 * time.Second}}, nil
}

// Scrape POSTs /v2/scrape and returns its "data" object, retrying transient errors.
func (c *Client) Scrape(p Params) (*extract.Response, error) {
	body, _ := json.Marshal(p)
	var last error
	for attempt := 1; attempt <= 3; attempt++ {
		resp, err := c.try(body)
		if err == nil {
			return resp, nil
		}
		last = err
		time.Sleep(time.Duration(5*attempt) * time.Second)
	}
	return nil, fmt.Errorf("scrape %v failed after 3 tries: %w", p["url"], last)
}

func (c *Client) try(body []byte) (*extract.Response, error) {
	req, _ := http.NewRequest(http.MethodPost, API, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("Content-Type", "application/json")
	r, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	if r.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("firecrawl HTTP %d: %s", r.StatusCode, strings.TrimSpace(string(raw[:min(len(raw), 200)])))
	}
	var out struct {
		Success bool              `json:"success"`
		Error   string            `json:"error"`
		Data    *extract.Response `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if !out.Success || out.Data == nil {
		return nil, fmt.Errorf("firecrawl error: %s", out.Error)
	}
	return out.Data, nil
}

// The four page kinds the crawler needs (same methods as direct.Client).

func (c *Client) Listing(start int) (*extract.Response, error) { return c.Scrape(ListingParams(start)) }
func (c *Client) Product(pageURL, id string) (*extract.Response, error) {
	return c.Scrape(ProductParams(pageURL, id))
}
func (c *Client) Document(pageURL string) (*extract.Response, error) {
	return c.Scrape(DocumentParams(pageURL))
}
func (c *Client) SizeChart(chartID, id string) (*extract.Response, error) {
	return c.Scrape(SizeChartParams(chartID, id))
}
