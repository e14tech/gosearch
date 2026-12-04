// Command gosearch queries a SearXNG instance's JSON API and prints a
// small, trimmed JSON result for an LLM tool, so raw search output does
// not flood the model's context window.
//
// Planned usage:
//
//	gosearch [-url URL] [-n 3] [-page 1] "query"
//
// The base URL comes from -url or the SEARXNG_URL environment variable.
// There is no built-in default instance. This command is not implemented yet.
package main

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	// Declared so -h prints usage. Nothing reads the values yet.
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: gosearch [-url URL] [-n 3] [-page 1] \"query\"\n\n")
		flag.PrintDefaults()
	}
	flag.String("url", "", "SearXNG base URL; overrides SEARXNG_URL")
	flag.Int("n", 3, "results per page")
	flag.Int("page", 1, "page to print, sliced locally from one response")
	flag.Parse()

	fmt.Fprintln(os.Stdout, `{"error":"not implemented yet"}`)
	os.Exit(1)
}
