package extract

import (
	"encoding/json"
	"strings"
	"testing"
)

const pid = "AB1234"

func doc(productID string) NetworkEntry {
	nd := map[string]any{"props": map[string]any{"pageProps": map[string]any{"dehydratedState": map[string]any{
		"queries": []any{
			map[string]any{"queryKey": []any{"/api/products/" + pid}, "state": map[string]any{"data": map[string]any{"id": productID, "name": "テスト"}}},
			map[string]any{"queryKey": []any{"/api/ratings", "MODEL", "includeLocales=ja*"}, "state": map[string]any{"data": map[string]any{"reviewCount": 3}}},
			map[string]any{"queryKey": []any{"/api/ratings", "MODEL", "includeLocales=en*"}, "state": map[string]any{"data": map[string]any{"reviewCount": 99}}},
		},
	}}}}
	b, _ := json.Marshal(nd)
	return NetworkEntry{URL: "https://www.adidas.jp/%E3%83%86/" + pid + ".html", Status: 200,
		ContentType: "text/html; charset=utf-8",
		Body:        `<html><script id="__NEXT_DATA__" type="application/json">` + string(b) + `</script></html>`}
}

func api(path, body string) NetworkEntry {
	return NetworkEntry{URL: "https://www.adidas.jp" + path, Status: 200, ContentType: "application/json", Body: body}
}

func full() *Response {
	return &Response{Network: []NetworkEntry{
		doc(pid),
		api("/api/products/"+pid+"/availability", `{"variation_list":[]}`),
		api("/gw/prd/details/"+pid+"/detail", `{"subtitle":"メンズ"}`),
		api("/api/models/MODEL/reviews?limit=7&includeLocales=ja%2A", `{"totalResults":3,"reviews":[]}`),
		api("/api/models/MODEL/reviews?limit=7&includeLocales=en%2A", `{"totalResults":9,"reviews":[]}`),
		api("/gw/prd/recommendations/products/"+pid+"/ctl,ymal", `{"_embedded":{"products":[]}}`),
	}, Metadata: Metadata{StatusCode: 200}}
}

func TestProductBundle(t *testing.T) {
	b, err := ProductBundle(full(), pid)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b.Ratings), `"reviewCount":3`) {
		t.Errorf("ratings should be the ja* summary, got %s", b.Ratings)
	}
	if len(b.Reviews) != 2 || b.Reviews["ja*"] == nil || b.Reviews["en*"] == nil {
		t.Errorf("review feeds = %v", b.Reviews)
	}
	if b.Recommendations == nil || len(b.CapturedURLs) != 6 {
		t.Errorf("recommendations / captured urls missing")
	}
}

func TestProductBundleRejectsDocumentOnly(t *testing.T) {
	r := &Response{Network: []NetworkEntry{doc(pid)}}
	_, err := ProductBundle(r, pid)
	if err == nil || !strings.Contains(err.Error(), "incomplete capture") {
		t.Fatalf("want incomplete-capture error, got %v", err)
	}
}

func TestProductBundleRejectsWrongProduct(t *testing.T) {
	r := full()
	r.Network[0] = doc("ZZ9999")
	if _, err := ProductBundle(r, pid); err == nil {
		t.Fatal("a page that returns another product must be rejected")
	}
}

func TestChallengeIsSkipped(t *testing.T) {
	r := full()
	r.Network[1] = api("/api/products/"+pid+"/availability", `{"cpr_chlge":"true"}`)
	if _, err := ProductBundle(r, pid); err == nil || !strings.Contains(err.Error(), "availability") {
		t.Fatalf("an Akamai challenge body must not count as data, got %v", err)
	}
}

func TestSizeChart(t *testing.T) {
	data := `{"productId":"` + pid + `","sizeChartId":"size-chart-size-m_tops","translations":{"x":"y"},` +
		`"sections":[{"name":"garment-measurement","component":{"table":[["","S","M"],["胸囲","98cm","104cm"]]}}]}`
	r := &Response{RawHTML: `<div>` + sizeChartTag + ` type="application/json">` + data + `</script></div>`,
		Metadata: Metadata{StatusCode: 200, SourceURL: "https://www.adidas.jp/size-chart/size-chart-size-m_tops?productId=" + pid}}
	c, err := SizeChart(r, pid)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c["translations"]; ok {
		t.Error("translations should be dropped")
	}
	if c["sizeChartId"] != "size-chart-size-m_tops" || c["url"] == "" {
		t.Errorf("chart = %v", c)
	}
	if _, err := SizeChart(r, "ZZ9999"); err == nil {
		t.Error("a chart for another product must be rejected")
	}
}

func TestProductIDFromURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://www.adidas.jp/%E3%83%86%E3%82%B9%E3%83%88/KU4964.html": "KU4964",
		"https://shop.adidas.jp/products/HB9386/":                       "",
		"https://www.adidas.jp/x/LD0920.html?foo=1":                     "LD0920",
	} {
		if got := ProductIDFromURL(in); got != want {
			t.Errorf("%s -> %q, want %q", in, got, want)
		}
	}
}
