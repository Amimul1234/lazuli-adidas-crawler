# Notes

Details behind the README: where each field comes from, the decisions I made, and how the
data was checked.

## 1. The site has changed since the test was written

* `shop.adidas.jp` now redirects (301) to `www.adidas.jp`. Product pages look like
  `https://www.adidas.jp/<name>/<ID>.html`.
* `www.adidas.jp` is behind Akamai's bot protection, which refuses automated clients with a
  403. I tested this through a VPN on a Japanese home connection (exit IP in Japan,
  confirmed by Cloudflare) on 22 Dec 2026:

  | Client, from a Japanese home IP | Result |
  |---|---|
  | Go `net/http`, curl | 403 |
  | Go client that mimics Chrome's TLS handshake | 403 (Akamai "CPR 403") |
  | Headless Chrome driven from Go | 403 (Akamai "CPR 403") |
  | Visible Chrome driven from Go (automated) | 403 (Akamai "CPR 403") |
  | A person's normal browser | 200, product page and every JSON call |

  From outside Japan, everything gets a 403.

So the crawler loads pages through **Firecrawl** ([firecrawl.dev](https://firecrawl.dev)), a
real browser on a Japanese IP (`internal/firecrawl`). For a product page it records the
JSON calls the page makes while it loads (stock, details, reviews, coordinated items), using
Firecrawl's `network` format. Getting past the bot check any other way would mean
disguising the crawler as a person, which I didn't want to do.

The parser (`internal/extract`) reads only that data. Every value comes from the JSON the
site itself uses to draw the page: the data embedded in the HTML (`__NEXT_DATA__`, the
size-chart block) or the API answers. Nothing is scraped from the visible layout.

## 2. Where each field comes from

| Test field | Source | Spreadsheet |
|---|---|---|
| Breadcrumb | `/api/products/<ID>` `breadcrumb_list` (in `__NEXT_DATA__`) | Products.breadcrumb |
| Category | `/gw/prd/details/<ID>/detail` `subtitle`, the label above the product name ("メンズ パフォーマンス", "オリジナルス") | Products.category |
| Product name, price | `/api/products/<ID>` `name`, `pricing_information` | Products.product_name, price_jpy, standard_price_jpy, on_sale |
| Image URLs | `/api/products/<ID>` `view_list`, in gallery order | Images, Products.main_image_url |
| Available sizes | `/api/products/<ID>/availability` | Products.available_sizes, all_sizes; Stock |
| Sense of the size | The review "Fit" bar, e.g. `2.83/5 (タイト過ぎる ←→ 緩すぎる)`. If the page shows no bars (no Japanese reviews), the global Fit, marked `[global reviews]` | Products.sense_of_size |
| Coordinated products | `/gw/prd/recommendations/…` items of type `ctl` ("complete the look") | Coordinated: name, price, product number, image URL, page URL |
| Product page URL | canonical URL | Products.product_url |
| Description title, description, itemization | `product_description.subtitle`, `.text`, `.usps` | Products.description_title, description, description_items |
| **Size chart** | `/size-chart/<chartId>?productId=<ID>`, the page the サイズガイド panel loads. Its embedded JSON holds 実寸サイズ (胸囲, うしろ着丈, 袖丈 … per size) | **SizeChart**: one row per product, measurement and size, with `size_order` for the sequence and a numeric `value_cm`. **SizeChart_Sequence**: one ordered list per measurement. ReferenceSizes (参考サイズ) |
| Special function | Detail `features` (icon texts) and `description.highlights`. The new page has no separate block for these, so technologies it names only as a bullet (クライマクール, FORMOTION, AEROREADY …) are added as `テクノロジー：<bullet>` | Products.special_functions (80 products) |
| Rating, review count, recommended rate | The two rating summaries in `__NEXT_DATA__` (Japanese `ja*` and global `en*` reviews), combined the way the page does it (below) | Products.rating, review_count, recommended_pct, plus each feed on its own |
| Each review | `/api/models/<model>/reviews`, both feeds | Reviews: date, rating, title, text, reviewer ID |
| Rating per item | `secondaryRatings` of the same summaries. adidas.jp labels the API's `Comfort` as **幅 (狭い ←→ 広い)**, so `comfort_rating` really measures width | Products.fit/length/quality/comfort_rating; ReviewAspects |
| Keywords | `attribute_list`: brand, category, product type, sport, functions, fit, material …. The new page has no tag cloud; the old tags linked to `/item/?category=…&group=…&type=…&sport=…`, which are these same attributes | Products.keywords, comma-separated in one column |

**How the page combines ratings.** The page shows Japanese and global reviews together. I
took the rule from the page's own JavaScript and copied it into `cmd/buildsheet`
(`pageRatings`, with a test):

* review count = Japanese + global;
* rating = the mean of the two ratings, or whichever one exists;
* item ratings = the Japanese ones, each averaged with the matching global one (none if
  there are no Japanese reviews).

For example, JW0109 has 4 Japanese reviews at 5.0 and 21 global at 4.8. The page shows
(25) and 4.9, and so does the sheet. The page shows no recommended rate, so
`recommended_pct` is the review-weighted mean of the two feeds.

One-to-many data (images, sizes, size chart, reviews, coordinated items) sits in its own
sheet keyed by `product_id`, so it can be filtered without splitting strings. The About
sheet describes every sheet.

## 3. Scope and limits

* **Men's › wear, the first 260 products in the site's order** (out of 2,273). I picked
  wear because the size chart is the field that matters most, and only clothing has the
  garment measurements the test shows. Shoe charts are just foot-length tables.
* 241 products have a size chart. 219 of those have measurements (実寸サイズ). The other
  22 only have reference sizes (参考サイズ), because adidas publishes no measurements for
  them (checked on the live page of KA7560). 19 products have no chart.
* A product page loads the newest 7 reviews per feed, so that is what is saved. The full
  totals are in `review_count` and `feed_total_reviews`.
* Many products are new and have no reviews yet. Their rating columns are empty, as on
  the site.
* The new page no longer displays `description_title`. It is the headline from the
  site's description data.
* For 35 products, the rating summary and the review list differ by a few reviews (at most
  7). They were read at different times from different endpoints. The sheet uses the
  summary, the number the page shows. `cmd/tools/verify` lists these as warnings.
* Prices and stock are as of 21–22 Dec 2026.

## 4. How this dataset was fetched

I'm outside Japan and had no Firecrawl API key, so I fetched the pages through Firecrawl's
assistant tools, using the same URLs and settings `internal/firecrawl` builds (printed by
`cmd/tools/pending`). I saved them with `cmd/tools/ingest`, which uses the same parser as
the crawler.

What I could not run live: the crawler's Firecrawl client has not run with an API key. It
sends the same requests that fetched this dataset. `cmd/crawl/main_test.go` runs the whole
crawl on two saved products, with pages in the same shape Firecrawl returns them, and the
saved data comes out identical. It also checks that an incomplete page is retried and
never saved.

Some details of the fetch:

* The size charts and rating summaries were fetched in Firecrawl batch jobs, which can
  serve a cached copy. Each file records `fetch.cache_state`. Size charts: 237 live, 2
  from cache. Rating summaries: 259 live, 1 from a cache 90 seconds old.
* While I explored the site I used a Python prototype, and it extracted 258 of the 260
  product files. I then rewrote everything in Go and checked it against the prototype: the
  same data gives the identical spreadsheet, cell for cell, and fresh pages give identical
  extractions. All size charts, rating summaries and the last 2 products were extracted
  by the Go code.

## 5. Checks

* `go test ./...`: the parsing rules, the rating rule, and the whole crawl on two saved
  products.
* `go run ./cmd/tools/verify`: 0 errors. It checks:
  * 200–300 products, no duplicates, all from the listing;
  * every product has its name, price, images, stock, details and reviews;
  * size charts match their product and have a full table;
  * the sheet matches the data, and the size order runs 1..n.
* `go run ./cmd/tools/spotcheck data/spotcheck_pages/*.json`: 106 of 106 checks passed.
  I fetched 6 product pages and 2 size-chart pages again from the live site and compared
  them with the sheet: name, price, breadcrumb, description, bullets, review count and
  rating, each coordinated item and its price, and every size-chart cell. The output is in
  `output/spot_check.txt`.

## 6. Layout

```
cmd/crawl             the crawler
cmd/buildsheet        data/ -> output/adidas_mens_products.xlsx
cmd/tools/verify      consistency checks on data/ and the sheet
cmd/tools/spotcheck   compare the sheet with saved live pages
cmd/tools/ingest      save Firecrawl responses fetched another way
cmd/tools/pending     list what is still to fetch
internal/firecrawl    Firecrawl client
internal/extract      page -> data (the parsing rules)
internal/site         adidas.jp addresses
internal/store        the data/ folder
data/                 the crawled data: listing, products, ratings, sizecharts, spotcheck_pages
```
