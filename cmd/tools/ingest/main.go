// ingest: store Firecrawl scrape responses that were fetched outside cmd/crawl
// (same parsing code path).
//
//	go run ./cmd/tools/ingest [-delete] resp1.json resp2.json ...   # one scrape response per file
//	curl -s "$EXPORT_URL" | go run ./cmd/tools/ingest -stdin         # Firecrawl job export (JSONL)
//
// A file may hold the scrape "data" object itself or any JSON wrapping it.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"adidascrawler/internal/extract"
	"adidascrawler/internal/store"
)

// findScrape locates the object holding {"network"|"rawHtml", "metadata"}.
func findScrape(v any) map[string]any {
	switch t := v.(type) {
	case map[string]any:
		_, hasMeta := t["metadata"]
		_, hasNet := t["network"]
		_, hasRaw := t["rawHtml"]
		if hasMeta && (hasNet || hasRaw) {
			return t
		}
		for _, x := range t {
			if r := findScrape(x); r != nil {
				return r
			}
		}
	case []any:
		for _, x := range t {
			if r := findScrape(x); r != nil {
				return r
			}
		}
	case string:
		// job exports carry each scrape result as a JSON-encoded string ("content")
		if s := strings.TrimSpace(t); strings.HasPrefix(s, "{") {
			var inner any
			if json.Unmarshal([]byte(s), &inner) == nil {
				return findScrape(inner)
			}
		}
	}
	return nil
}

func handle(v any, label string) bool {
	obj := findScrape(v)
	if obj == nil {
		fmt.Printf("FAIL %s: no scrape data\n", label)
		return false
	}
	raw, _ := json.Marshal(obj)
	var resp extract.Response
	if err := json.Unmarshal(raw, &resp); err != nil {
		fmt.Printf("FAIL %s: %v\n", label, err)
		return false
	}
	out, err := store.Save(&resp)
	if err != nil {
		store.LogFailure(resp.Metadata.SourceURL, err.Error())
		fmt.Printf("FAIL %s: %v\n", label, err)
		return false
	}
	fmt.Printf("ok   %s\n", out)
	return true
}

func main() {
	del := flag.Bool("delete", false, "delete each input file after ingesting it")
	stdin := flag.Bool("stdin", false, "read a JSONL job export from stdin")
	flag.Parse()
	ok, bad := 0, 0
	count := func(good bool) {
		if good {
			ok++
		} else {
			bad++
		}
	}
	if *stdin {
		dec := json.NewDecoder(bufio.NewReaderSize(os.Stdin, 1<<20))
		for i := 1; ; i++ {
			var v any
			if err := dec.Decode(&v); err == io.EOF {
				break
			} else if err != nil {
				fmt.Println("FAIL decode:", err)
				os.Exit(1)
			}
			count(handle(v, fmt.Sprintf("line %d", i)))
		}
	}
	for _, f := range flag.Args() {
		raw, err := os.ReadFile(f)
		if err != nil {
			fmt.Println("FAIL", err)
			bad++
			continue
		}
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			fmt.Printf("FAIL %s: %v\n", f, err)
			bad++
		} else {
			count(handle(v, f))
		}
		if *del {
			os.Remove(f)
		}
	}
	fmt.Printf("%d ok, %d failed\n", ok, bad)
	if bad > 0 {
		os.Exit(1)
	}
}
