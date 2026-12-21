// spotcheck: compare the spreadsheet with independently fetched live pages.
//
// Input files are Firecrawl scrape responses with formats=["markdown"], fetched
// separately from the crawl: a product page (…/<ID>.html) or a size chart page
// (…/size-chart/<chart>?productId=<ID>). The rendered text is a different path
// from the JSON the crawler reads, so agreement is real cross-evidence.
//
//	go run ./cmd/tools/spotcheck page1.json page2.json ...   (exit 1 on any mismatch)
package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"

	"adidascrawler/internal/extract"
)

const sheet = "output/adidas_mens_products.xlsx"

type page struct {
	Markdown string `json:"markdown"`
	Metadata struct {
		SourceURL string           `json:"sourceURL"`
		JSONLD    []map[string]any `json:"jsonLd"`
	} `json:"metadata"`
}

func rows(f *excelize.File, name string) (hdr map[string]int, out [][]string) {
	all, _ := f.GetRows(name)
	hdr = map[string]int{}
	for i, h := range all[0] {
		hdr[h] = i
	}
	return hdr, all[1:]
}

func get(r []string, hdr map[string]int, col string) string {
	if i, ok := hdr[col]; ok && i < len(r) {
		return r[i]
	}
	return ""
}

func yen(v string) string { // "16500" -> "¥16,500"
	n, err := strconv.Atoi(strings.TrimSuffix(v, ".0"))
	if err != nil {
		return "¥" + v
	}
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return "¥" + s
}

var pass, fail int

func check(id, what string, ok bool, detail string) {
	status := "ok  "
	if ok {
		pass++
	} else {
		fail++
		status = "FAIL"
	}
	fmt.Printf("%s %s  %-34s %s\n", status, id, what, detail)
}

func main() {
	f, err := excelize.OpenFile(sheet)
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	defer f.Close()
	ph, prows := rows(f, "Products")
	ch, crows := rows(f, "Coordinated")
	sh, srows := rows(f, "SizeChart")
	byID := map[string][]string{}
	for _, r := range prows {
		byID[get(r, ph, "product_id")] = r
	}

	for _, file := range os.Args[1:] {
		raw, err := os.ReadFile(file)
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		var p page
		if err := json.Unmarshal(raw, &p); err != nil {
			fmt.Printf("%s: %v\n", file, err)
			os.Exit(1)
		}
		md := p.Markdown
		u, _ := url.Parse(p.Metadata.SourceURL)

		if strings.HasPrefix(u.Path, "/size-chart/") { // every 実寸サイズ cell must be on the live chart page
			id := u.Query().Get("productId")
			n, missing := 0, []string{}
			for _, r := range srows {
				if get(r, sh, "product_id") != id {
					continue
				}
				n++
				if v := get(r, sh, "value"); !strings.Contains(md, v) || !strings.Contains(md, get(r, sh, "measurement")) {
					missing = append(missing, get(r, sh, "measurement")+"/"+get(r, sh, "size")+"="+v)
				}
			}
			check(id, "size chart cells on live chart page", n > 0 && len(missing) == 0,
				fmt.Sprintf("%d cells, missing %v", n, missing))
			continue
		}

		id := extract.ProductIDFromURL(p.Metadata.SourceURL)
		r, ok := byID[id]
		check(id, "product in spreadsheet", ok, "")
		if !ok {
			continue
		}
		name := get(r, ph, "product_name")
		check(id, "name on live page", strings.Contains(md, name), name)
		price := yen(get(r, ph, "price_jpy"))
		check(id, "price on live page", strings.Contains(md, price), price)
		// description_title (the site's headline copy) is no longer rendered on the
		// redesigned page, so the visible description text and bullets are checked.
		if d := []rune(get(r, ph, "description")); len(d) > 0 {
			head := string(d[:min(40, len(d))])
			check(id, "description text on live page", strings.Contains(md, head), head+"…")
		}
		for _, it := range strings.Split(get(r, ph, "description_items"), "\n") {
			if it != "" {
				check(id, "description item on live page", strings.Contains(md, it), it)
			}
		}
		for _, c := range strings.Split(get(r, ph, "breadcrumb"), " / ") {
			check(id, "breadcrumb item on live page", strings.Contains(md, "["+c+"]"), c)
		}
		// rating + review count: the page's own JSON-LD (aggregateRating), which the
		// page builds from the combined ja + global summary
		want, wantRating := get(r, ph, "review_count"), get(r, ph, "rating")
		got, gotRating := "0", ""
		for _, ld := range p.Metadata.JSONLD {
			if ar, ok := ld["aggregateRating"].(map[string]any); ok {
				got, gotRating = fmt.Sprint(ar["reviewCount"]), fmt.Sprint(ar["ratingValue"])
			}
		}
		check(id, "review count = page JSON-LD", got == want, fmt.Sprintf("sheet %s, page %s", want, got))
		if gotRating != "" {
			a, _ := strconv.ParseFloat(wantRating, 64)
			b, _ := strconv.ParseFloat(gotRating, 64)
			check(id, "rating = page JSON-LD", math.Abs(a-b) < 0.051, fmt.Sprintf("sheet %s, page %s", wantRating, gotRating))
		}
		// coordinated items: each linked with its price in the rendered "complete the look" strip
		for _, c := range crows {
			if get(c, ch, "product_id") != id {
				continue
			}
			cid := get(c, ch, "coordinated_product_id")
			cp := yen(get(c, ch, "price_jpy"))
			i := strings.Index(md, "/"+cid+".html")
			found := i >= 0 && strings.Contains(md[max(0, i-1500):i], cp)
			check(id, "coordinated item + price on page", found, cid+" "+cp)
		}
	}
	fmt.Printf("%d checks passed, %d failed\n", pass, fail)
	if fail > 0 {
		os.Exit(1)
	}
}
