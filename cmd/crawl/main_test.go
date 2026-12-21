package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"adidascrawler/internal/extract"
	"adidascrawler/internal/site"
	"adidascrawler/internal/store"
)

// These tests run the whole crawl (listing -> products -> ratings -> size charts
// -> data/) on two real products from data/. A fake fetcher hands back the pages
// in the same shape Firecrawl returns them, so the crawl, the parser and the
// store all run as they do live.

var testIDs = []string{"JW0109", "KE1379"}

type saved struct {
	Product, Availability, Detail, Recommendations json.RawMessage
	Reviews                                        map[string]json.RawMessage
	Ratings                                        map[string]json.RawMessage
	Chart                                          map[string]any
	model                                          string
}

func load(t *testing.T, id string) saved {
	t.Helper()
	var s saved
	read := func(path string, v any) {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, v); err != nil {
			t.Fatal(err)
		}
	}
	read(filepath.Join("..", "..", "data", "products", id+".json"), &s)
	var r struct{ Ratings map[string]json.RawMessage }
	read(filepath.Join("..", "..", "data", "ratings", id+".json"), &r)
	s.Ratings = r.Ratings
	read(filepath.Join("..", "..", "data", "sizecharts", id+".json"), &s.Chart)
	var head struct {
		Model string `json:"model_number"`
	}
	json.Unmarshal(s.Product, &head)
	s.model = head.Model
	return s
}

// fakeSite answers like Firecrawl does for adidas.jp.
type fakeSite struct {
	products   map[string]saved
	incomplete bool // product pages come back without their JSON calls
}

const base = "https://www.adidas.jp"

func nextData(pageProps any) string {
	b, _ := json.Marshal(map[string]any{"props": map[string]any{"pageProps": pageProps}})
	return `<html><body><script id="__NEXT_DATA__" type="application/json">` + string(b) + `</script></body></html>`
}

func page(u, html string) *extract.Response {
	return &extract.Response{RawHTML: html, Metadata: extract.Metadata{SourceURL: u, URL: u, StatusCode: 200}}
}

func pageURL(id string) string { return base + "/item/" + id + ".html" }

func (f *fakeSite) pdp(id string) string {
	s := f.products[id]
	queries := []map[string]any{{"queryKey": []any{"/api/products/" + id}, "state": map[string]any{"data": s.Product}}}
	for loc, data := range s.Ratings {
		queries = append(queries, map[string]any{
			"queryKey": []any{"/api/ratings", s.model, "includeLocales=" + loc + "&bazaarVoiceLocale=ja_JP"},
			"state":    map[string]any{"data": data}})
	}
	return nextData(map[string]any{"dehydratedState": map[string]any{"queries": queries}})
}

func (f *fakeSite) Listing(start int) (*extract.Response, error) {
	var items []map[string]string
	for _, id := range testIDs {
		items = append(items, map[string]string{"id": id, "url": pageURL(id)})
	}
	u := site.ListingURL(base, start)
	return page(u, nextData(map[string]any{"info": map[string]int{"count": len(items), "viewSize": 48}, "products": items})), nil
}

func (f *fakeSite) Product(u, id string) (*extract.Response, error) {
	s := f.products[id]
	resp := &extract.Response{Metadata: extract.Metadata{SourceURL: u, URL: u, StatusCode: 200}}
	add := func(u, ctype string, body []byte) {
		resp.Network = append(resp.Network, extract.NetworkEntry{URL: u, Status: 200, ContentType: ctype, Body: string(body)})
	}
	add(u, "text/html", []byte(f.pdp(id)))
	if f.incomplete {
		return resp, nil
	}
	reviews := base + "/api/models/" + s.model + "/reviews?limit=7&offset=0&sort=newest&ratings=&includeLocales="
	add(base+"/api/products/"+id+"/availability", "application/json", s.Availability)
	add(base+"/gw/prd/details/"+id+"/detail", "application/json", s.Detail)
	for loc, body := range s.Reviews {
		add(reviews+loc+"&bazaarVoiceLocale=ja_JP", "application/json", body)
	}
	add(base+"/gw/prd/recommendations/products/"+id+"/ctl,ymal", "application/json", s.Recommendations)
	return resp, nil
}

func (f *fakeSite) Document(u string) (*extract.Response, error) {
	return page(u, f.pdp(extract.ProductIDFromURL(u))), nil
}

func (f *fakeSite) SizeChart(chartID, id string) (*extract.Response, error) {
	b, _ := json.Marshal(f.products[id].Chart)
	html := `<script data-mf-id="size-charts-microfrontend" data-mf-role="data" type="application/json">` + string(b) + `</script>`
	return page(site.SizeChartURL(base, chartID, id), html), nil
}

func newFake(t *testing.T) *fakeSite {
	f := &fakeSite{products: map[string]saved{}}
	for _, id := range testIDs {
		f.products[id] = load(t, id) // reads ../../data, so before moving to a temp dir
	}
	return f
}

func sameJSON(a, b any) bool {
	norm := func(v any) any {
		raw, _ := json.Marshal(v)
		var out any
		json.Unmarshal(raw, &out)
		return out
	}
	return reflect.DeepEqual(norm(a), norm(b))
}

func TestCrawlSavesSameData(t *testing.T) {
	f := newFake(t)
	t.Chdir(t.TempDir()) // the store writes to ./data

	failed, err := run(f, 2, 2)
	if err != nil || failed != 0 {
		t.Fatalf("run: failed=%d err=%v", failed, err)
	}
	for _, id := range testIDs {
		var got saved
		raw, err := os.ReadFile(filepath.Join("data", "products", id+".json"))
		if err != nil {
			t.Fatal(err)
		}
		json.Unmarshal(raw, &got)
		w := f.products[id]
		for name, pair := range map[string][2]any{
			"product":         {got.Product, w.Product},
			"availability":    {got.Availability, w.Availability},
			"detail":          {got.Detail, w.Detail},
			"reviews":         {got.Reviews, w.Reviews},
			"recommendations": {got.Recommendations, w.Recommendations},
		} {
			if !sameJSON(pair[0], pair[1]) {
				t.Errorf("%s: %s differs from the original crawl", id, name)
			}
		}
		var r struct{ Ratings map[string]json.RawMessage }
		raw, _ = os.ReadFile(filepath.Join("data", "ratings", id+".json"))
		json.Unmarshal(raw, &r)
		if !sameJSON(r.Ratings, w.Ratings) {
			t.Errorf("%s: rating summaries differ", id)
		}
		var c map[string]any
		raw, err = os.ReadFile(filepath.Join("data", "sizecharts", id+".json"))
		if err != nil {
			t.Fatalf("%s: size chart not saved: %v", id, err)
		}
		json.Unmarshal(raw, &c)
		if !sameJSON(c["sections"], w.Chart["sections"]) {
			t.Errorf("%s: size chart differs", id)
		}
	}
}

func TestIncompletePageIsNotSaved(t *testing.T) {
	f := newFake(t)
	f.incomplete = true
	t.Chdir(t.TempDir())

	failed, err := run(f, 2, 2)
	if err != nil || failed != 2 {
		t.Fatalf("want 2 failures, got failed=%d err=%v", failed, err)
	}
	for _, id := range testIDs {
		if store.Exists(store.ProductPath(id)) {
			t.Errorf("%s: incomplete page was saved", id)
		}
	}
	log, _ := os.ReadFile(store.Failed)
	if !strings.Contains(string(log), "incomplete capture") {
		t.Errorf("failure log does not say why: %s", log)
	}
}
