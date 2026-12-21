# adidas Japan crawler

A Go crawler for the Lazuli backend tech test. It collects 260 product pages from the
men's section (wear) of adidas Japan and writes every requested field to a spreadsheet.

**Spreadsheet:** [`output/adidas_mens_products.xlsx`](output/adidas_mens_products.xlsx)

## Run it

Needs Go 1.24 or newer and a [Firecrawl](https://www.firecrawl.dev) API key.

```bash
export FIRECRAWL_API_KEY=fc-...
go run ./cmd/crawl         # fetch 260 products into data/
go run ./cmd/buildsheet    # write output/adidas_mens_products.xlsx
```

The crawled data is already in `data/`, so `buildsheet` works straight away, without a
key. The crawl skips anything already saved, so delete `data/` to start fresh.

**Why Firecrawl:** adidas.jp's bot protection (Akamai) refuses every automated client
with a 403. That includes plain HTTP, Chrome-like HTTP clients, and headless or
automated Chrome, even from a Japanese home connection (tested on 22 Dec 2026). Only a
real browser gets in, so the crawler loads each page through Firecrawl, a browser on a
Japanese IP.

## What's in the spreadsheet

| Sheet | Contents |
|---|---|
| Products | One row per product: breadcrumb, category, name, price, sizes, sense of size, description (title, text, bullets), special functions, rating, review count, recommended rate, rating per item, keywords |
| SizeChart | The size table, one row per product × measurement × size, in size order |
| SizeChart_Sequence | The same table as one ordered list per measurement, e.g. 胸囲: J/XS: 111cm, J/S: 114cm … |
| Images | Every image URL, in gallery order |
| Coordinated | "Complete the look" items: name, price, product number, image URL, page URL |
| Reviews | Each review: date, rating, title, text, reviewer ID |
| ReviewAspects | Ratings per item (fit, length, quality, width) |
| Stock, ReferenceSizes | Stock per size, and adidas's reference body sizes |
| About | What each sheet holds |

## Good to know

* The site has moved since the test was written: `shop.adidas.jp` now redirects to
  `www.adidas.jp`, and the page layout is new. All values come from the JSON the site
  uses to draw each page, not from the HTML layout.
* I chose men's **wear** because the size chart matters most in this test, and only
  clothing has a measurement chart.
* Checks: `go test ./...` passes, `go run ./cmd/tools/verify` finds 0 errors, and a
  comparison with live pages passed 106 of 106 checks (`output/spot_check.txt`).

[NOTES.md](NOTES.md) has the details: where each field comes from, the decisions I made,
and the limits.
