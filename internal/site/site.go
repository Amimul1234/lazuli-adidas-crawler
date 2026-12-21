// Package site holds the adidas.jp addresses the crawler visits.
package site

import (
	"fmt"
	"net/url"
)

const (
	Base        = "https://www.adidas.jp"
	MenWearPath = "/メンズ-ウェア・服" // men's section › wear (the products that have size charts)
	NoChart     = "size-chart-NA"
	PageSize    = 48 // products per listing page
)

// esc percent-encodes a path the way the site's own links are written.
func esc(p string) string { return (&url.URL{Path: p}).EscapedPath() }

// ListingURL is one page of the men's wear listing.
func ListingURL(base string, start int) string {
	u := base + esc(MenWearPath)
	if start > 0 {
		u += fmt.Sprintf("?start=%d", start)
	}
	return u
}

// ListingGlob matches the listing pages (for Firecrawl's network capture).
func ListingGlob() string { return "*://www.adidas.jp" + esc("/メンズ-") + "*" }

// SizeChartURL is the page the product page's サイズガイド panel loads.
func SizeChartURL(base, chartID, id string) string {
	return fmt.Sprintf("%s/size-chart/%s?locale=ja_JP&productId=%s", base, chartID, id)
}

// ProductAPIs are the JSON calls a product page makes after it loads.
func ProductAPIs(base, id, model string) []string {
	reviews := base + "/api/models/" + model + "/reviews?limit=7&offset=0&sort=newest&ratings=&includeLocales=%s&bazaarVoiceLocale=ja_JP"
	return []string{
		base + "/api/products/" + id + "/availability",
		base + "/gw/prd/details/" + id + "/detail",
		fmt.Sprintf(reviews, "ja*"),
		fmt.Sprintf(reviews, "en*"),
		base + "/gw/prd/recommendations/products/" + id + "/ctl,ymal?product_limit_min=2&product_limit_max=52",
	}
}
