package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"adidascrawler/internal/direct"
	"adidascrawler/internal/site"
)

// The tests run the crawler against a fake adidas.jp that serves two real
// products from data/ the way the live site does: server-rendered pages with
// __NEXT_DATA__, the JSON calls a product page makes, and the size-chart page.

var testIDs = []string{"JW0109", "KE1379"}

type saved struct {
	Product, Availability, Detail, Recommendations json.RawMessage
	Reviews                                        map[string]json.RawMessage
	Ratings                                        map[string]json.RawMessage
	Chart                                          map[string]any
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
	return s
}

type mode int

const (
	open         mode = iota
	blockAll          // 403 for everything, as adidas.jp does outside Japan
	challengeAPI      // pages load, JSON calls get Akamai's challenge
)

func fakeSite(t *testing.T, m mode) *httptest.Server {
	t.Helper()
	products := map[string]saved{}
	for _, id := range testIDs {
		products[id] = load(t, id)
	}
	var srv *httptest.Server
	nextData := func(pageProps any) string {
		b, _ := json.Marshal(map[string]any{"props": map[string]any{"pageProps": pageProps}})
		return `<html><body><script id="__NEXT_DATA__" type="application/json">` + string(b) + `</script></body></html>`
	}
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if m == blockAll {
			http.Error(w, "Access Denied", http.StatusForbidden)
			return
		}
		isAPI := strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/gw/")
		if m == challengeAPI && isAPI {
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"cpr_chlge":"true"}`)
			return
		}
		html := func(s string) { w.Header().Set("Content-Type", "text/html; charset=utf-8"); fmt.Fprint(w, s) }
		js := func(b []byte) { w.Header().Set("Content-Type", "application/json"); w.Write(b) }
		switch {
		case p == site.MenWearPath:
			var items []map[string]string
			for _, id := range testIDs {
				items = append(items, map[string]string{"id": id, "url": srv.URL + "/item/" + id + ".html"})
			}
			html(nextData(map[string]any{"info": map[string]int{"count": len(items), "viewSize": 48}, "products": items}))
		case strings.HasPrefix(p, "/item/"):
			id := strings.TrimSuffix(strings.TrimPrefix(p, "/item/"), ".html")
			s := products[id]
			var head struct {
				Model string `json:"model_number"`
			}
			json.Unmarshal(s.Product, &head)
			queries := []map[string]any{{"queryKey": []any{"/api/products/" + id}, "state": map[string]any{"data": s.Product}}}
			for loc, data := range s.Ratings {
				queries = append(queries, map[string]any{
					"queryKey": []any{"/api/ratings", head.Model, "includeLocales=" + loc + "&bazaarVoiceLocale=ja_JP"},
					"state":    map[string]any{"data": data}})
			}
			html(nextData(map[string]any{"dehydratedState": map[string]any{"queries": queries}}))
		case strings.HasPrefix(p, "/size-chart/"):
			b, _ := json.Marshal(products[r.URL.Query().Get("productId")].Chart)
			html(`<script data-mf-id="size-charts-microfrontend" data-mf-role="data" type="application/json">` + string(b) + `</script>`)
		case strings.HasSuffix(p, "/availability"):
			js(products[strings.Split(p, "/")[3]].Availability)
		case strings.HasPrefix(p, "/gw/prd/details/"):
			js(products[strings.Split(p, "/")[4]].Detail)
		case strings.HasPrefix(p, "/gw/prd/recommendations/products/"):
			js(products[strings.Split(p, "/")[5]].Recommendations)
		case strings.HasPrefix(p, "/api/models/"):
			for _, s := range products {
				var head struct {
					Model string `json:"model_number"`
				}
				json.Unmarshal(s.Product, &head)
				if strings.Split(p, "/")[3] == head.Model {
					js(s.Reviews[r.URL.Query().Get("includeLocales")])
					return
				}
			}
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func client(srv *httptest.Server) *direct.Client {
	c := direct.New()
	c.Base = srv.URL
	return c
}

// inTempDir runs the crawl in an empty folder (the store writes to ./data).
func inTempDir(t *testing.T) {
	t.Helper()
	t.Chdir(t.TempDir())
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

func TestDirectCrawlSavesSameData(t *testing.T) {
	want := map[string]saved{}
	for _, id := range testIDs {
		want[id] = load(t, id)
	}
	srv := fakeSite(t, open)
	inTempDir(t)

	failed, err := run(client(srv), 2, 2)
	if err != nil || failed != 0 {
		t.Fatalf("run: failed=%d err=%v", failed, err)
	}
	for _, id := range testIDs {
		got := saved{}
		raw, err := os.ReadFile(filepath.Join("data", "products", id+".json"))
		if err != nil {
			t.Fatal(err)
		}
		json.Unmarshal(raw, &got)
		w := want[id]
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

func TestBlockedConnectionStops(t *testing.T) {
	for _, m := range []mode{blockAll, challengeAPI} {
		t.Run(fmt.Sprint(m), func(t *testing.T) {
			srv := fakeSite(t, m) // reads ../../data, so before moving to the temp dir
			inTempDir(t)
			_, err := run(client(srv), 2, 2)
			if !errors.Is(err, direct.ErrBlocked) {
				t.Errorf("want ErrBlocked, got %v", err)
			}
		})
	}
}

func TestAutoSwitchesWhenBlocked(t *testing.T) {
	blocked, working := fakeSite(t, blockAll), fakeSite(t, open)
	inTempDir(t)
	// the backup stands in for Firecrawl: any fetcher that gets through
	f := &fallback{primary: client(blocked), backup: client(working)}
	failed, err := run(f, 2, 2)
	if err != nil || failed != 0 {
		t.Fatalf("run: failed=%d err=%v", failed, err)
	}
	if !f.blocked {
		t.Error("fallback did not record the block")
	}
	for _, id := range testIDs {
		if _, err := os.Stat(filepath.Join("data", "products", id+".json")); err != nil {
			t.Errorf("%s not saved after switching", id)
		}
	}
}
