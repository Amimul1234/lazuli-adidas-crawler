// Package store saves compact bundles under data/ and classifies raw responses.
package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"adidascrawler/internal/extract"
)

var (
	Data       = "data"
	Products   = filepath.Join(Data, "products")
	SizeCharts = filepath.Join(Data, "sizecharts")
	RatingsDir = filepath.Join(Data, "ratings")
	ListingDir = filepath.Join(Data, "listing")
	Failed     = filepath.Join(Data, "failed.jsonl")
)

func writeJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path) // never leave a half-written file behind
}

func ProductPath(id string) string   { return filepath.Join(Products, id+".json") }
func SizeChartPath(id string) string { return filepath.Join(SizeCharts, id+".json") }
func RatingsPath(id string) string   { return filepath.Join(RatingsDir, id+".json") }

func Exists(p string) bool { _, err := os.Stat(p); return err == nil }

func SaveProduct(resp *extract.Response, id string) (string, error) {
	if id == "" {
		id = extract.ProductIDFromURL(firstNonEmpty(resp.Metadata.SourceURL, resp.Metadata.URL))
	}
	if id == "" {
		return "", fmt.Errorf("cannot tell product id from %s", resp.Metadata.SourceURL)
	}
	b, err := extract.ProductBundle(resp, id)
	if err != nil {
		return "", err
	}
	r, err := extract.PageRatings(resp, id) // same document, so both feeds' summaries come from this snapshot
	if err != nil {
		return "", err
	}
	if err := writeJSON(RatingsPath(id), r); err != nil {
		return "", err
	}
	return ProductPath(id), writeJSON(ProductPath(id), b)
}

// SaveRatings stores the rating summaries of a PDP document fetched on its own (rawHtml).
func SaveRatings(resp *extract.Response, id string) (string, error) {
	if id == "" {
		id = extract.ProductIDFromURL(firstNonEmpty(resp.Metadata.SourceURL, resp.Metadata.URL))
	}
	r, err := extract.PageRatings(resp, id)
	if err != nil {
		return "", err
	}
	return RatingsPath(id), writeJSON(RatingsPath(id), r)
}

func SaveSizeChart(resp *extract.Response, id string) (string, error) {
	if id == "" {
		if u, err := url.Parse(firstNonEmpty(resp.Metadata.SourceURL, resp.Metadata.URL)); err == nil {
			id = u.Query().Get("productId")
		}
	}
	if id == "" {
		return "", fmt.Errorf("cannot tell product id from %s", resp.Metadata.SourceURL)
	}
	c, err := extract.SizeChart(resp, id)
	if err != nil {
		return "", err
	}
	return SizeChartPath(id), writeJSON(SizeChartPath(id), c)
}

func SaveListing(resp *extract.Response, start int) (string, error) {
	lp, err := extract.Listing(resp)
	if err != nil {
		return "", err
	}
	p := filepath.Join(ListingDir, fmt.Sprintf("start_%04d.json", start))
	return p, writeJSON(p, lp)
}

// Kind classifies a response by the page it came from.
func Kind(resp *extract.Response) (kind string, start int, err error) {
	raw := firstNonEmpty(resp.Metadata.SourceURL, resp.Metadata.URL)
	u, err := url.Parse(raw)
	if err != nil {
		return "", 0, err
	}
	switch {
	case strings.HasPrefix(u.Path, "/size-chart/"):
		return "sizechart", 0, nil
	case strings.HasSuffix(u.Path, ".html") && len(resp.Network) == 0 && resp.RawHTML != "":
		return "ratings", 0, nil // document only (rawHtml): rating summaries
	case strings.HasSuffix(u.Path, ".html"):
		return "product", 0, nil
	case strings.HasPrefix(u.Path, "/メンズ-"):
		start, _ = strconv.Atoi(u.Query().Get("start"))
		return "listing", start, nil
	}
	return "", 0, fmt.Errorf("unknown page type: %s", raw)
}

// Save stores a response of any kind.
func Save(resp *extract.Response) (string, error) {
	kind, start, err := Kind(resp)
	if err != nil {
		return "", err
	}
	switch kind {
	case "product":
		return SaveProduct(resp, "")
	case "sizechart":
		return SaveSizeChart(resp, "")
	case "ratings":
		return SaveRatings(resp, "")
	default:
		return SaveListing(resp, start)
	}
}

var failMu sync.Mutex

func LogFailure(target, reason string) {
	failMu.Lock()
	defer failMu.Unlock()
	_ = os.MkdirAll(Data, 0o755)
	f, err := os.OpenFile(Failed, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	line, _ := json.Marshal(map[string]string{"target": target, "reason": reason})
	f.Write(append(line, '\n'))
}

// ListingItems returns the products of all saved listing pages in site order, de-duplicated.
func ListingItems() ([]extract.ListingItem, error) {
	files, _ := filepath.Glob(filepath.Join(ListingDir, "start_*.json"))
	if len(files) == 0 {
		return nil, errors.New("no listing pages saved")
	}
	sort.Strings(files)
	seen := map[string]bool{}
	var out []extract.ListingItem
	for _, f := range files {
		var lp extract.ListingPage
		raw, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &lp); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		for _, p := range lp.Products {
			if !seen[p.ID] {
				seen[p.ID] = true
				out = append(out, p)
			}
		}
	}
	return out, nil
}

// SizeChartID reads attribute_list.size_chart_id from a saved product bundle.
func SizeChartID(id string) (string, error) {
	raw, err := os.ReadFile(ProductPath(id))
	if err != nil {
		return "", err
	}
	var b struct {
		Product struct {
			AttributeList struct {
				SizeChartID string `json:"size_chart_id"`
			} `json:"attribute_list"`
		} `json:"product"`
	}
	if err := json.Unmarshal(raw, &b); err != nil {
		return "", err
	}
	if b.Product.AttributeList.SizeChartID == "" {
		return "size-chart-NA", nil
	}
	return b.Product.AttributeList.SizeChartID, nil
}

func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}
