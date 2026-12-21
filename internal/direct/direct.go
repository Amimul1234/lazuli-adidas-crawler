// Package direct fetches adidas.jp with plain HTTP requests, the way a browser
// in Japan would: the product page first, then the JSON calls the page makes.
//
// adidas.jp only serves Japanese connections. From anywhere else it answers 403
// and this client returns ErrBlocked, so the crawler can switch to Firecrawl.
package direct

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"time"

	"adidascrawler/internal/extract"
	"adidascrawler/internal/site"
)

// ErrBlocked means adidas.jp refused this connection (outside Japan, or a bot check).
var ErrBlocked = errors.New("adidas.jp blocked the request")

type Client struct {
	Base string
	http *http.Client
}

func New() *Client {
	jar, _ := cookiejar.New(nil) // keep the cookies the site sets, like a browser
	return &Client{Base: site.Base, http: &http.Client{Jar: jar, Timeout: 30 * time.Second}}
}

type page struct {
	url, contentType, body string
	status                 int
}

// get fetches one URL, retrying network errors and 5xx answers.
func (c *Client) get(u, referer string, wantJSON bool) (*page, error) {
	var last error
	for attempt := 1; attempt <= 3; attempt++ {
		p, err := c.once(u, referer, wantJSON)
		if err == nil || errors.Is(err, ErrBlocked) {
			return p, err
		}
		last = err
		time.Sleep(time.Duration(2*attempt) * time.Second)
	}
	return nil, last
}

func (c *Client) once(u, referer string, wantJSON bool) (*page, error) {
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Accept-Language", "ja-JP,ja;q=0.9")
	if wantJSON {
		req.Header.Set("Accept", "application/json")
	} else {
		req.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
	}
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	r, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	p := &page{url: r.Request.URL.String(), contentType: r.Header.Get("Content-Type"), body: string(raw), status: r.StatusCode}
	switch {
	case r.StatusCode == http.StatusForbidden || extract.IsChallenge(p.body):
		return nil, fmt.Errorf("%w: HTTP %d for %s", ErrBlocked, r.StatusCode, u)
	case r.StatusCode >= 500:
		return nil, fmt.Errorf("HTTP %d for %s", r.StatusCode, u)
	case r.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("%w: HTTP %d for %s", errNotFound, r.StatusCode, u)
	}
	return p, nil
}

var errNotFound = errors.New("unexpected status")

// html returns a single page as a response with rawHtml, like Firecrawl's rawHtml format.
func (c *Client) html(u string) (*extract.Response, error) {
	p, err := c.get(u, "", false)
	if err != nil {
		return nil, err
	}
	return &extract.Response{RawHTML: p.body, Metadata: meta(u, p)}, nil
}

func meta(u string, p *page) extract.Metadata {
	return extract.Metadata{SourceURL: u, URL: p.url, StatusCode: p.status, ScrapeID: "direct", CacheState: "live"}
}

func (c *Client) Listing(start int) (*extract.Response, error) {
	return c.html(site.ListingURL(c.Base, start))
}

func (c *Client) Document(pageURL string) (*extract.Response, error) { return c.html(pageURL) }

func (c *Client) SizeChart(chartID, id string) (*extract.Response, error) {
	return c.html(site.SizeChartURL(c.Base, chartID, id))
}

// Product loads the product page and then the JSON calls it makes (stock,
// details, reviews, coordinated items). They are returned together, in the same
// shape as Firecrawl's network capture, so one parser handles both.
func (c *Client) Product(pageURL, id string) (*extract.Response, error) {
	doc, err := c.get(pageURL, "", false)
	if err != nil {
		return nil, err
	}
	resp := &extract.Response{Metadata: meta(pageURL, doc)}
	resp.Network = append(resp.Network, extract.NetworkEntry{URL: doc.url, Status: doc.status, ContentType: "text/html", Body: doc.body})
	model := extract.ModelNumber(doc.body, id)
	if model == "" {
		return nil, fmt.Errorf("%s: no product data in the page", id)
	}
	for _, api := range site.ProductAPIs(c.Base, id, model) {
		p, err := c.get(api, doc.url, true)
		if errors.Is(err, ErrBlocked) {
			return nil, err
		}
		if err != nil { // e.g. no recommendations: the parser decides what is required
			continue
		}
		ct := p.contentType
		if !strings.Contains(ct, "json") {
			ct = "application/json"
		}
		resp.Network = append(resp.Network, extract.NetworkEntry{URL: api, Status: p.status, ContentType: ct, Body: p.body})
	}
	return resp, nil
}
