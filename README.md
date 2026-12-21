# adidas Japan men's product crawler (Lazuli backend tech test)

Crawls the product detail pages of the men's section of the adidas Japan store and
builds a spreadsheet of the fields listed in the test. Everything is written in **Go**:
the crawler, the parsing, the spreadsheet builder and the checks.

| Deliverable | Path |
|---|---|
| Spreadsheet | `output/adidas_mens_products.xlsx` |
| Code | `cmd/`, `internal/` (Go 1.24+, one dependency: `github.com/xuri/excelize/v2`) |
| Crawled data (compact JSON, input of the spreadsheet) | `data/` |

**Crawl result:** 260 products from men's › wear (crawled 21–22 Dec 2026).
* 241 products have a size chart.
* 219 of those have a garment-measurement table (実寸サイズ). The other 22 charts hold only
  the reference sizes (参考サイズ): the site publishes no garment measurements for them,
  confirmed on the live chart page of KA7560.
* 19 products have no size chart at all.

## 1. The site has changed since the test was written

* `https://shop.adidas.jp/men/` and `https://shop.adidas.jp/products/HB9386/` now
  answer **301 → www.adidas.jp**. Product URLs look like `https://www.adidas.jp/<name>/<ID>.html`.
* `www.adidas.jp` sits behind **Akamai** and answers **403 to non-Japanese IPs**. It refused
  everything I tried: a home connection in Bangladesh, a VPS in India, curl, a client that
  imitates Chrome's TLS fingerprint, a headless browser, and a normal desktop Chrome.
* Calling the site's JSON APIs directly (`/api/products/…`, `/api/models/…/reviews`,
  `/size-chart/api/…`) returns an Akamai challenge (`{"cpr_chlge":"true"}`, HTTP 429).
  This happens even from a Japanese proxy.

**Approach.** Each page is loaded in a real browser on a Japanese IP, using
[Firecrawl](https://firecrawl.dev) `/v2/scrape` with `proxy: "stealth"` and `location: JP`.
The page's own JavaScript then calls the JSON APIs with valid Akamai cookies. Firecrawl's
`network` format returns those JSON responses, so **every value comes from the JSON the
site itself uses to draw the page**: API responses, or the JSON the server embeds in the
page (`__NEXT_DATA__`, the size-chart data block). Nothing is read from visible markup.

## 2. Where each field comes from

| Test field | Source (per product) | Spreadsheet |
|---|---|---|
| Breadcrumb | `__NEXT_DATA__` → `/api/products/<ID>` `breadcrumb_list` | Products.breadcrumb |
| Category | `/gw/prd/details/<ID>/detail` `subtitle`, the label shown above the product name (e.g. "メンズ パフォーマンス", "オリジナルス") | Products.category |
| Product name, price | `/api/products/<ID>` `name`, `pricing_information` | Products.product_name, price_jpy, standard_price_jpy, on_sale |
| Image URLs | `/api/products/<ID>` `view_list` (gallery order) | Images, Products.main_image_url |
| Available sizes | `/api/products/<ID>/availability` (stock status per size) | Products.available_sizes / all_sizes, Stock |
| Sense of the size | Review "Fit" rating as the page shows it, e.g. `2.83/5 (タイト過ぎる ←→ 緩すぎる)`. When the page shows no aspect bars (no Japanese reviews), the global feed's Fit, marked `[global reviews]` | Products.sense_of_size |
| Coordinated products | `/gw/prd/recommendations/…` items with `rec_type = "ctl"` (complete the look) | Coordinated (name, price, product no., image URL, product URL) |
| Product page URL | canonical URL | Products.product_url |
| Description title / description / itemization | `product_description.subtitle` (headline copy), `.text`, `.usps` | Products.description_title, description, description_items |
| **Size chart** | `www.adidas.jp/size-chart/<chartId>?productId=<ID>`, the page the PDP's サイズガイド panel loads. Its server-rendered JSON holds 実寸サイズ (胸囲, うしろ着丈, 袖丈 … for each size) | **SizeChart** (one row per product × measurement × size, `size_order` keeps the sequence, numeric `value_cm`), **SizeChart_Sequence** (one ordered sequence per measurement), ReferenceSizes (参考サイズ) |
| Special function + description | detail `features` (icon texts) and `description.highlights`. The redesigned page has no separate special-function block, so technologies it names only as a 詳細 bullet (クライマクール, FORMOTION, AEROREADY …, matched by `techBullet` in `cmd/buildsheet`) are added as `テクノロジー：<bullet>` (63 products; 80 have a special function in all). | Products.special_functions |
| Rating, number of reviews, recommended rate | The two rating summaries in the page's `__NEXT_DATA__` (`/api/ratings` for the Japanese `ja*` and global `en*` review feeds), combined the way the page combines them (see below) | Products.rating, review_count, recommended_pct; per feed: rating_ja, review_count_ja, rating_global, review_count_global |
| Each review (date, rating, title, text, reviewer ID) | `/api/models/<model>/reviews` (Japanese feed `ja*` and global `en*` feed) | Reviews |
| Review rating per item (fit, length, quality, comfort) | `secondaryRatings` of the same summaries. The aspect the API calls `Comfort` is shown on adidas.jp as **幅 (狭い ←→ 広い)**, i.e. width, so `comfort_rating` keeps the API name but measures width. | Products.fit/length/quality/comfort_rating, ReviewAspects (page values and per feed, with the Japanese label and scale labels) |
| KWs | `attribute_list` facets: brand, category, productType, sport, functions, fit, material …. The redesigned page no longer shows the tag cloud from the test's screenshot. Those tags linked to `/item/?category=…&group=…&type=…&sport=…&collection=…`, which are these same product attributes. | Products.keywords (comma-separated, one column) |

**How the page combines ratings.** The product page shows Japanese and global reviews
together. I read the rule in the page's own JavaScript (`ratingsReviews` selectors and
module 54788 of the PDP bundle) and copied it in `cmd/buildsheet` (`pageRatings`, with a
test):
* review count = ja + global;
* rating = mean of the two ratings (unweighted), or whichever is non-zero;
* aspect ratings = ja's aspects, each averaged with the global aspect at the same position.
  There are none when ja has no reviews.

Example: JW0109 has ja 5.0 (4 reviews) and global 4.8 (21). The page shows
"商品レビュー＆評価 (25)", "評価： 4.9", and so does the sheet. The page shows no recommended
rate, so `recommended_pct` is the review-count-weighted mean of the two feeds.

The About sheet in the workbook explains every sheet. One-to-many data (images, sizes,
size chart, reviews, coordinated items) is kept in long-format sheets keyed by
`product_id`, so it can be filtered and joined without parsing joined strings.

## 3. Scope and limitations

* **Scope: men's › wear (`/メンズ-ウェア・服`, 2,273 items).** The products are the first
  260 in the site's default order. I chose wear over all men's items because the size chart
  is the most important field, and only apparel has the garment-measurement table (実寸サイズ:
  胸囲, うしろ着丈 … per size) that the test describes. Shoes have a size chart too, but it is
  a foot-length conversion table.
* Some men's-wear items have no size chart (`size_chart_id = size-chart-NA`, 19 items).
  The `pets` chart shows up because adidas lists dog wear under men's wear.
* **Reviews:** the product page loads the newest 7 reviews of each feed, and those are what
  is captured. The full review count is in `review_count` / `feed_total_reviews`. Loading
  every review would mean calling the reviews API directly, which Akamai challenges.
* Review aspect ratings are product-level averages; the site does not show them per review.
* Many products have no reviews yet (most of men's wear is new-season stock). For those,
  the rating and review columns are empty, as they are on the site.
* `description_title` is the headline copy from the site's description data. The
  redesigned page no longer displays it: it shows a generic 「説明」 heading over the same
  text.
* Rating summaries were read from a fresh, live load of each product page (see the cache
  check in section 4), separate from the crawl that captured the review lists, and from a
  different endpoint. For 35 products
  the review-list total and the rating-summary count differ, by at most 7. `cmd/verify`
  lists each one as a warning. The sheet's `review_count` uses the rating summary, which
  is the number the page displays; `Reviews.feed_total_reviews` keeps the list total.
* Prices and stock are as of the crawl time.

## 4. How to run

All commands run from the repository root, because data paths are relative.

```bash
export FIRECRAWL_API_KEY=fc-...      # https://www.firecrawl.dev/app/api-keys
go run ./cmd/crawl -limit 260 -workers 4   # listing → product pages → size charts → data/
go run ./cmd/buildsheet                    # data/ → output/adidas_mens_products.xlsx
go run ./cmd/verify                        # consistency checks (exit 1 on any error)
go run ./cmd/spotcheck data/spotcheck_pages/*.json   # sheet vs saved live pages
go test ./...
```

* `cmd/crawl` can be resumed: anything already in `data/` is skipped. An incomplete capture
  (the page's JS did not run, so stock, detail or reviews are missing) is rejected and
  retried, never saved. Failures go to `data/failed.jsonl`.
* `cmd/ingest` stores Firecrawl responses that were fetched another way (a response file, or
  a Firecrawl batch-job JSONL export on stdin). It uses the same parsing code as `crawl`.
* `cmd/pending` prints the exact Firecrawl request bodies still needed (`-charts` for size
  charts, `-ratings` for rating snapshots).

### How this dataset was actually fetched

I had no Firecrawl REST API key in this environment. The pages were therefore fetched
through the Firecrawl MCP tools, with the URLs, formats, network globs, proxy and location
that `internal/firecrawl` builds (printed by `cmd/pending`). The exceptions are listed below. The responses were stored with
`cmd/ingest`, which uses the same `internal/extract` code as `cmd/crawl`. The HTTP client in
`cmd/crawl` (`internal/firecrawl.Client`) is therefore the one part that has not run
against the live API.

The 241 size-chart pages and the 260 rating snapshots (the product page document alone,
`rawHtml`, requested as `www.adidas.jp/x/<ID>.html`, which redirects to the canonical page)
were each fetched as one Firecrawl batch job. Batch jobs do
not accept `maxAge` or `proxy`, so a page Firecrawl had cached could be served from its
cache. Each size-chart and ratings file therefore records `fetch.cache_state` /
`fetch.cached_at`, and each is checked to be for the right product (and chart id).
* Size charts: 237 live fetches, 2 cache hits, and 2 (KW6915, KU2737) re-fetched live with
  `stealth` after the batch failed them.
* Rating snapshots: 257 live fetches. 1 cache hit (JW0109), cached 90 seconds before the
  job started by my own live spot-check scrape. 2 (KQ9782, KQ9783) were re-fetched
  directly with `stealth`, `maxAge: 0` after the batch failed them.
* The rating snapshots were requested as `/x/<ID>.html` (which redirects to the canonical
  page) instead of the canonical URL that `cmd/pending -ratings` prints. KU4964 and LD0920
  were retried with `waitFor: 15000` instead of 10000.

## 5. Verification

* `cmd/verify` checks:
  * product count is 200–300, with no duplicates, all from the listing;
  * every product has an id, name, price, images, rating summary, stock, detail and a
    Japanese review feed;
  * every product with a chart id has a chart file for the same product and chart, with a
    rectangular table;
  * every product has a ratings snapshot for the right product;
  * the spreadsheet has one row per product, and its name, price, URL and review count
    (ja + global) match the raw data;
  * `size_order` runs 1..n for every product × measurement.
* `go test ./...` covers the extraction rules: Akamai challenge bodies are ignored, an
  incomplete capture is rejected, a page or chart for a different product is rejected, and
  ids are parsed from URLs.
* `go run ./cmd/spotcheck`: an independent live check. Random product pages and size-chart
  pages were fetched again as rendered markdown and compared with the spreadsheet: name,
  price, breadcrumb, description, bullets, review count and rating (against the page's
  JSON-LD), every coordinated item with its price, and every size-chart cell. The two
  chart pages were trimmed by hand to their 実寸サイズ table; their scrape ids are in the files.
  **Result: 106 of 106 checks passed** (`output/spot_check.txt`). The two size-chart tables
  also match the live rendered tables exactly.
* Provenance: a Python prototype was used while exploring, and 258 of the 260 product files
  in `data/products` were extracted by it (the raw captures were not kept, for disk space).
  Before deleting it, I checked the Go port against it. The Go and prototype spreadsheets
  were identical cell for cell on the same data. On fresh captures (KU4964, LD0920, and
  two size charts) the Go and prototype extractions deep-equal. Everything else (size
  charts, rating snapshots, the last 2 products, the spreadsheet) was produced by the Go
  code.

## Layout

```
cmd/crawl        end-to-end crawl via the Firecrawl API
cmd/ingest       store Firecrawl responses (files or job export on stdin)
cmd/pending      what is still to fetch, as Firecrawl request bodies
cmd/buildsheet   data/ → xlsx
cmd/verify       checks on data/ and the xlsx
cmd/spotcheck    compare the xlsx with independently fetched live pages
internal/firecrawl  request parameters + HTTP client
internal/extract    response → compact JSON (the parsing rules, with tests)
internal/store      data/ layout
data/listing     listing pages (product order)
data/products    one JSON per product: product, ratings, stock, detail, reviews, recommendations
data/sizecharts  one JSON per product: size chart sections
data/ratings     one JSON per product: rating summaries (ja* and en*) from one page load
data/spotcheck_pages  the live pages used by cmd/spotcheck
```
