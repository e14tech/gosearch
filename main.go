// Command gosearch queries a search engine and prints a few trimmed
// https results as JSON. ollama-door runs it as a tool and reads stdout,
// so this program stays quiet: one JSON object on stdout, usage on stderr.
//
//	gosearch -url URL [-engine searxng] [-n 3] [-page 1] [-safesearch 2] [-key KEY] "query"
//
// There is no built-in instance and no environment-variable fallback.
// Pass the engine's base URL with -url.
//
// Engines implement Searcher. This file parses flags, calls Search, then
// filters and pages. A backend file does not redo that work.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"sort"
	"strings"
)

const (
	defaultEngine     = "searxng"
	defaultN          = 3
	defaultPage       = 1
	defaultSafeSearch = 2
	maxPerPage        = 20

	// maxContentRunes is how much of a snippet we keep before adding
	// "...". Counting runes, not bytes, so a character like "é" is
	// never split in half.
	maxContentRunes = 300
)

// Result is one search hit. The JSON names are what the model reads.
// Backends fill these fields and leave filtering to this file.
type Result struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Content string `json:"content"`
}

// Searcher is one search engine. Search returns that engine's own hits
// for query, unpaged and unfiltered. The caller keeps https links, drops
// duplicate URLs, and slices a page.
//
// A backend has to honor ctx: when the context is canceled or its
// deadline passes, the request should stop.
type Searcher interface {
	Search(ctx context.Context, query string) ([]Result, error)
}

// engineConfig is the flag values every backend receives.
// A backend uses the fields it understands and ignores the rest.
// key is an API key for engines that need one. It must never be logged
// or placed in an error string.
type engineConfig struct {
	baseURL    string
	safeSearch int
	key        string
}

// engines is the registry. Adding an engine means a new file with a
// constructor of this signature, plus one line in this map. The unknown
// -engine error lists these keys, so the list cannot drift from the map.
var engines = map[string]func(engineConfig) (Searcher, error){
	"searxng": newSearXNG,
}

// options is one parsed invocation. page and n are applied here, after
// Search returns. They are not sent to the engine.
type options struct {
	baseURL    string
	engine     string
	n          int
	page       int
	safeSearch int
	apiKey     string
	query      string
}

// toolResult is the success JSON. Results is never nil, so an empty
// page encodes as [] and not null.
type toolResult struct {
	Results []Result `json:"results"`
}

type toolError struct {
	Error string `json:"error"`
}

func main() {
	os.Exit(execute(os.Args[1:], os.Stdout))
}

// execute runs one search and writes a single JSON object to stdout.
// It returns the process exit code. Tests call this instead of main
// so they can pass a buffer and avoid os.Exit.
func execute(args []string, stdout io.Writer) int {
	if err := run(args, stdout); err != nil {
		// -h already printed usage to stderr. It is for a person at
		// the terminal, so it must not become tool JSON.
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		writeError(stdout, err)
		return 1
	}
	return 0
}

// run parses args, builds the engine, and writes the page.
// On failure it returns the error and writes nothing. execute turns
// that error into {"error":"..."} so every failure has the same shape.
func run(args []string, stdout io.Writer) error {
	opts, err := parseArgs(args)
	if err != nil {
		return err
	}
	backend, err := newSearcher(opts.engine, engineConfig{
		baseURL:    opts.baseURL,
		safeSearch: opts.safeSearch,
		key:        opts.apiKey,
	})
	if err != nil {
		return err
	}
	return runSearch(context.Background(), backend, opts, stdout)
}

// runSearch is the whole engine-independent pipeline. backend is an
// interface, so the real program passes SearXNG and tests pass a fake.
// Nothing below Search knows which engine answered.
func runSearch(ctx context.Context, backend Searcher, opts options, stdout io.Writer) error {
	hits, err := backend.Search(ctx, opts.query)
	if err != nil {
		return err
	}
	// Filter first, then page. Page 2 means the second batch of https
	// hits, not the second batch of raw rows with duplicates still in them.
	kept := filterResults(hits)
	page := pageResults(kept, opts.page, opts.n)
	return writeResults(stdout, page)
}

// parseArgs reads flags from args. It uses its own FlagSet so tests can
// parse more than once. The global flag set can be parsed only once,
// and its errors would exit the test process.
func parseArgs(args []string) (options, error) {
	fs := flag.NewFlagSet("gosearch", flag.ContinueOnError)
	// The flag package writes its own text while parsing. Discard that
	// so a bad flag is only the JSON object on stdout. -h prints usage
	// itself, on stderr, and does not write JSON.
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}

	urlFlag := fs.String("url", "", "base URL of the search engine (required, no default)")
	engineFlag := fs.String("engine", defaultEngine, "which search engine to use")
	nFlag := fs.Int("n", defaultN, "results per page (1-20)")
	pageFlag := fs.Int("page", defaultPage, "page to print, sliced locally from one response")
	safeFlag := fs.Int("safesearch", defaultSafeSearch, "safe search level: 0, 1, or 2 (strict)")
	keyFlag := fs.String("key", "", "API key for engines that require one (never printed)")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printUsage(fs)
		}
		return options{}, err
	}

	baseURL := strings.TrimSpace(*urlFlag)
	if baseURL == "" {
		return options{}, errors.New("-url is required")
	}
	n := *nFlag
	if n < 1 || n > maxPerPage {
		return options{}, fmt.Errorf("-n must be from 1 to %d", maxPerPage)
	}
	page := *pageFlag
	if page < 1 {
		return options{}, errors.New("-page must be 1 or more")
	}
	safe := *safeFlag
	if safe < 0 || safe > 2 {
		return options{}, errors.New("-safesearch must be 0, 1, or 2")
	}
	// The query is whatever is left after the flags, joined so
	// `gosearch -url URL cats and dogs` is one search, not three.
	query := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if query == "" {
		return options{}, errors.New("query is required")
	}

	return options{
		baseURL:    baseURL,
		engine:     strings.ToLower(strings.TrimSpace(*engineFlag)),
		n:          n,
		page:       page,
		safeSearch: safe,
		apiKey:     *keyFlag,
		query:      query,
	}, nil
}

// printUsage writes the help text to stderr. stdout stays empty so
// help cannot be mistaken for a tool result.
func printUsage(fs *flag.FlagSet) {
	fmt.Fprintf(os.Stderr, "usage: gosearch -url URL [-engine %s] [-n %d] [-page %d] [-safesearch %d] [-key KEY] \"query\"\n\n",
		defaultEngine, defaultN, defaultPage, defaultSafeSearch)
	fs.SetOutput(os.Stderr)
	fs.PrintDefaults()
}

// newSearcher picks a constructor from the registry.
func newSearcher(name string, cfg engineConfig) (Searcher, error) {
	newBackend, ok := engines[name]
	if !ok {
		return nil, fmt.Errorf("unknown engine %q (supported: %s)", name, supportedEngines())
	}
	return newBackend(cfg)
}

// supportedEngines returns the registry names in a stable order.
// Map iteration order is random, and the error string is part of the output.
func supportedEngines() string {
	names := make([]string, 0, len(engines))
	for name := range engines {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// filterResults keeps https hits, drops duplicate URLs, and trims fields.
// The first copy of a URL wins. Order otherwise stays as the engine sent it.
func filterResults(in []Result) []Result {
	out := make([]Result, 0)
	seen := map[string]bool{}
	for _, r := range in {
		r.URL = strings.TrimSpace(r.URL)
		if !isHTTPS(r.URL) {
			continue
		}
		if seen[r.URL] {
			continue
		}
		seen[r.URL] = true
		r.Title = strings.TrimSpace(r.Title)
		r.Content = shorten(strings.TrimSpace(r.Content), maxContentRunes)
		out = append(out, r)
	}
	return out
}

// isHTTPS reports whether raw is an absolute https URL.
// The engine's own base URL may be http (a SearXNG on localhost).
// Result links are a separate rule: the model only receives https,
// so a hit cannot point at a cleartext or relative address.
func isHTTPS(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return u.Scheme == "https" && u.Host != ""
}

// shorten keeps at most maxRunes runes of s. Turning the string into
// a []rune walks characters, not bytes, so "é" stays whole. A cut
// snippet gets "..." added so the model can see it was shortened.
func shorten(s string, maxRunes int) string {
	if maxRunes < 0 {
		maxRunes = 0
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "..."
}

// pageResults returns one local page of hits.
// start is (page-1)*n. A page past the end is an empty list, not an error.
// The indexes are checked before the slice, because a Go slice panics
// when an index is negative or past len. Multiplying a huge page by n
// can wrap an int to a negative number, so that case returns empty first.
func pageResults(in []Result, page, n int) []Result {
	if page < 1 || n < 1 || len(in) == 0 {
		return []Result{}
	}
	if page-1 > (len(in)-1)/n {
		return []Result{}
	}
	start := (page - 1) * n
	end := start + n
	if end > len(in) {
		end = len(in)
	}
	out := make([]Result, end-start)
	copy(out, in[start:end])
	return out
}

// writeResults prints the success object and a trailing newline.
// json.Encoder.Encode adds that newline. SetEscapeHTML(false) leaves
// &, <, and > as themselves; the model reads this text, and \u003c is
// harder to see than <.
func writeResults(w io.Writer, results []Result) error {
	if results == nil {
		results = []Result{}
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(toolResult{Results: results})
}

// writeError prints {"error":"..."} and a trailing newline.
func writeError(w io.Writer, err error) {
	msg := "unknown error"
	if err != nil {
		msg = err.Error()
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(toolError{Error: msg})
}
