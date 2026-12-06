// Command gosearch queries a SearXNG instance and prints a few trimmed
// https results as JSON for the ollama-door BBS door.
//
// The door runs this program and reads one JSON object from stdout.
// Success looks like {"results":[...]}. A search failure is
// {"error":"..."} and exit 1. -h prints usage on stderr and exits 2.
// Raw SearXNG output never reaches the model.
//
// Usage:
//
//	gosearch -url URL [-n 3] [-page 1] [-safesearch 2] "query"
//
// -url is required. There is no built-in instance and no environment
// variable. Docs use https://searx.example.com only as a placeholder.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

const (
	// httpTimeout bounds one SearXNG call. The door kills a tool on a
	// similar clock, and a hung instance should not sit there.
	httpTimeout = 10 * time.Second

	// maxBody is how much of the response we will read (2 MB). A normal
	// search page is small. The cap stops a huge body from using RAM
	// before we throw most of it away.
	maxBody = 2 * 1024 * 1024

	// maxContentRunes is the longest snippet handed to the model.
	// The door also caps tool stdout at 64 KB, and a few short hits
	// stay far under that.
	maxContentRunes = 300

	defaultN          = 3
	maxN              = 20
	defaultPage       = 1
	defaultSafeSearch = 2
)

// result is one hit we are willing to show the model. Only these three
// fields are decoded. Engine names, scores, and the rest of the SearXNG
// object stay out of the context window.
type result struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Content string `json:"content"`
}

// searchOutput is the success object. Results is never null: an empty
// page is [] so the model can tell "nothing on this page" from a crash.
type searchOutput struct {
	Results []result `json:"results"`
}

type errorOutput struct {
	Error string `json:"error"`
}

// options is everything parseArgs checked. Later steps can trust it.
type options struct {
	baseURL    string
	n          int
	page       int
	safeSearch int
	query      string
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		// -h already printed usage on stderr. That text is not tool
		// output, so it is not wrapped in {"error":...}.
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(2)
		}
		os.Exit(1)
	}
}

// run is the whole program except the exit code, so tests can call it
// without stopping the process. It writes one JSON object to stdout.
func run(args []string, stdout io.Writer) error {
	opt, err := parseArgs(args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return fail(stdout, err)
	}

	endpoint, err := buildSearchURL(opt.baseURL, opt.query, opt.safeSearch)
	if err != nil {
		return fail(stdout, err)
	}

	// The Client timeout covers dial, headers, and the body. The context
	// is tied to this request so the same deadline cancels the read.
	ctx, cancel := context.WithTimeout(context.Background(), httpTimeout)
	defer cancel()
	client := &http.Client{Timeout: httpTimeout}

	hits, err := fetchResults(ctx, client, endpoint)
	if err != nil {
		return fail(stdout, err)
	}
	hits = filterResults(hits)
	hits = pageResults(hits, opt.page, opt.n)
	if err := writeJSON(stdout, searchOutput{Results: hits}); err != nil {
		return err
	}
	return nil
}

// parseArgs reads flags with a private FlagSet so tests do not share
// the global one, and so a bad flag returns an error instead of exiting.
func parseArgs(args []string) (options, error) {
	fs := flag.NewFlagSet("gosearch", flag.ContinueOnError)
	// Discard the flag package's own messages. Callers get one JSON
	// error on stdout. -h prints usage itself, below.
	fs.SetOutput(io.Discard)
	// The flag package calls Usage for a bad flag as well as for -h.
	// Leave it empty so a bad flag stays a single JSON error. -h prints
	// the real usage just below.
	fs.Usage = func() {}

	urlFlag := fs.String("url", "", "SearXNG base URL (required; no default)")
	nFlag := fs.Int("n", defaultN, "results per page, from 1 to 20")
	pageFlag := fs.Int("page", defaultPage, "page number, 1 or greater; sliced from one response")
	safeFlag := fs.Int("safesearch", defaultSafeSearch, "0 off, 1 moderate, 2 strict")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printUsage(fs)
		}
		return options{}, err
	}

	base := strings.TrimSpace(*urlFlag)
	if base == "" {
		return options{}, errors.New("-url is required")
	}
	if *nFlag < 1 || *nFlag > maxN {
		return options{}, fmt.Errorf("-n must be from 1 to %d", maxN)
	}
	if *pageFlag < 1 {
		return options{}, errors.New("-page must be 1 or greater")
	}
	if *safeFlag < 0 || *safeFlag > 2 {
		return options{}, errors.New("-safesearch must be 0, 1, or 2")
	}

	// Flags stop at the first non-flag word. The rest is the query,
	// so `gosearch -url URL bbs doors` searches for "bbs doors".
	query := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if query == "" {
		return options{}, errors.New("query is required")
	}

	return options{
		baseURL:    base,
		n:          *nFlag,
		page:       *pageFlag,
		safeSearch: *safeFlag,
		query:      query,
	}, nil
}

func printUsage(fs *flag.FlagSet) {
	fmt.Fprintf(os.Stderr, "usage: gosearch -url URL [-n %d] [-page %d] [-safesearch %d] \"query\"\n\n",
		defaultN, defaultPage, defaultSafeSearch)
	fs.SetOutput(os.Stderr)
	fs.PrintDefaults()
}

// buildSearchURL makes GET {base}/search?q=...&format=json&safesearch=...
// Query values go through url.Values so spaces and & are escaped.
// -page is not sent: paging is done later on this one response.
func buildSearchURL(base, query string, safeSearch int) (string, error) {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("-url %q must be an absolute http or https URL", base)
	}
	// path.Join keeps a prefix such as /searx and always uses slashes,
	// including on Windows. The instance may be plain http on localhost.
	// Only the result links are forced to https.
	u.Path = path.Join(u.Path, "search")
	u.Fragment = ""

	v := url.Values{}
	v.Set("q", query)
	v.Set("format", "json")
	v.Set("safesearch", strconv.Itoa(safeSearch))
	u.RawQuery = v.Encode()
	return u.String(), nil
}

// fetchResults performs one search. A non-200 is an error. 403 usually
// means this instance has not turned on JSON.
func fetchResults(ctx context.Context, client *http.Client, endpoint string) ([]result, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, statusError(resp)
	}

	// LimitReader counts bytes and then returns EOF. A cut-off body
	// fails JSON decode instead of filling memory.
	body := io.LimitReader(resp.Body, maxBody)
	var parsed struct {
		Results []result `json:"results"`
	}
	if err := json.NewDecoder(body).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("searxng response was not valid JSON: %w", err)
	}
	return parsed.Results, nil
}

func statusError(resp *http.Response) error {
	if resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("searxng returned %s; enable json under search.formats in settings.yml", resp.Status)
	}
	return fmt.Errorf("searxng returned %s", resp.Status)
}

// filterResults keeps the hits worth showing, in the original order.
// Non-https links are dropped before paging so they do not take a slot.
func filterResults(in []result) []result {
	seen := make(map[string]bool, len(in))
	out := make([]result, 0, len(in))
	for _, r := range in {
		r.Title = strings.TrimSpace(r.Title)
		r.URL = strings.TrimSpace(r.URL)
		r.Content = strings.TrimSpace(r.Content)
		if !httpsURL(r.URL) {
			continue
		}
		// SearXNG merges engines, so the same page often appears twice.
		if seen[r.URL] {
			continue
		}
		seen[r.URL] = true
		r.Content = shorten(r.Content, maxContentRunes)
		out = append(out, r)
	}
	return out
}

// httpsURL reports whether raw is an absolute https URL. http, ftp,
// and scheme-less links are left out. url.Parse lowercases the scheme,
// so HTTPS:// is accepted and the host is required.
func httpsURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return u.Scheme == "https" && u.Host != ""
}

// shorten keeps at most limit runes. A clipped snippet gets "..." so
// the model can see the sentence was cut. Counting runes, not bytes,
// avoids splitting a character such as "é".
func shorten(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit]) + "..."
}

// pageResults slices one filtered list. The model asks for the next
// batch with -page 2 when the first hits are poor. That does not call
// SearXNG again; it moves a window across the response we already have.
// Past the end is an empty list, not an error.
func pageResults(in []result, page, n int) []result {
	if len(in) == 0 || n < 1 || page < 1 {
		return []result{}
	}
	// Compare before multiplying. Page 2 with n 3 starts at index 3.
	// A huge page must not wrap the int and panic on the slice.
	if page-1 > (len(in)-1)/n {
		return []result{}
	}
	start := (page - 1) * n
	end := start + n
	if end > len(in) {
		end = len(in)
	}
	return in[start:end]
}

// writeJSON prints one object and a final newline. Encode adds the newline.
// HTML escaping is off so a snippet can contain & and < as themselves.
func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// fail prints {"error":"..."} and returns err so the caller exits 1.
// The JSON is what the model sees. The error is what main checks.
func fail(w io.Writer, err error) error {
	_ = writeError(w, err)
	return err
}

func writeError(w io.Writer, err error) error {
	return writeJSON(w, errorOutput{Error: err.Error()})
}
