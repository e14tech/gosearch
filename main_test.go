package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// requestLog records what the fake SearXNG server received.
type requestLog struct {
	mu     sync.Mutex
	method string
	path   string
	query  url.Values
	n      int
}

func (l *requestLog) record(r *http.Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.method = r.Method
	l.path = r.URL.Path
	l.query = r.URL.Query()
	l.n++
}

func (l *requestLog) snapshot() (method, path string, query url.Values, n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.method, l.path, l.query, l.n
}

// searxServer is a local stand-in for SearXNG. No test dials a real host.
func searxServer(t *testing.T, status int, body string) (string, *requestLog) {
	t.Helper()
	log := &requestLog{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.record(r)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, log
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func mustRun(t *testing.T, args []string) (string, []result) {
	t.Helper()
	var buf bytes.Buffer
	if err := run(args, &buf); err != nil {
		t.Fatalf("run: %v\nstdout: %s", err, buf.String())
	}
	out := buf.String()
	if strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") {
		t.Fatalf("want one JSON line ending in newline, got %q", out)
	}
	var parsed searchOutput
	if err := json.Unmarshal(buf.Bytes(), &parsed); err != nil {
		t.Fatalf("json: %v\n%s", err, out)
	}
	if parsed.Results == nil {
		t.Fatalf("results decoded as null: %s", out)
	}
	return out, parsed.Results
}

func mustErr(t *testing.T, args []string, want string) {
	t.Helper()
	var buf bytes.Buffer
	err := run(args, &buf)
	if err == nil {
		t.Fatalf("expected error, stdout %s", buf.String())
	}
	if errors.Is(err, flag.ErrHelp) {
		t.Fatalf("help is not a search error; stdout %q", buf.String())
	}
	var parsed errorOutput
	if jerr := json.Unmarshal(buf.Bytes(), &parsed); jerr != nil {
		t.Fatalf("error json: %v\nstdout %q", jerr, buf.String())
	}
	if !strings.Contains(parsed.Error, want) {
		t.Fatalf("error %q, want substring %q", parsed.Error, want)
	}
	if strings.Count(buf.String(), "\n") != 1 || !strings.HasSuffix(buf.String(), "\n") {
		t.Fatalf("want one JSON line, got %q", buf.String())
	}
}

func TestRequestParams(t *testing.T) {
	body := mustJSON(t, map[string]any{
		"results": []result{{
			Title:   "Example",
			URL:     "https://example.com/",
			Content: "snippet",
		}},
	})
	tests := []struct {
		name string
		args []string // -url and the server base are added by the test
		q    string
		safe string
	}{
		{name: "defaults", args: []string{"bbs", "doors"}, q: "bbs doors", safe: "2"},
		{name: "safesearch off", args: []string{"-safesearch", "0", "cats"}, q: "cats", safe: "0"},
		{name: "safesearch moderate", args: []string{"-safesearch", "1", "-n", "3", "-page", "1", "cats"}, q: "cats", safe: "1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base, log := searxServer(t, http.StatusOK, body)
			args := append([]string{"-url", base}, tt.args...)
			_, hits := mustRun(t, args)
			if len(hits) != 1 || hits[0].Title != "Example" {
				t.Fatalf("hits %+v", hits)
			}
			method, reqPath, query, n := log.snapshot()
			if n != 1 {
				t.Fatalf("requests = %d, want 1", n)
			}
			if method != http.MethodGet {
				t.Fatalf("method %s", method)
			}
			if reqPath != "/search" {
				t.Fatalf("path %s", reqPath)
			}
			if query.Get("q") != tt.q || query.Get("format") != "json" || query.Get("safesearch") != tt.safe {
				t.Fatalf("query %s", query.Encode())
			}
			if query.Has("pageno") || query.Has("page") {
				t.Fatalf("paging must stay local, query %s", query.Encode())
			}
		})
	}
}

func TestFilterDedupeTruncate(t *testing.T) {
	long := strings.Repeat("a", 299) + "é" + "ZZZ"
	exact := strings.Repeat("b", maxContentRunes)
	body := mustJSON(t, map[string]any{
		"results": []map[string]any{
			{"title": "  Spaced  ", "url": "  https://example.com/a  ", "content": "  hi  ", "engine": "ignore-me"},
			{"title": "plain http", "url": "http://example.com/a", "content": "no"},
			{"title": "Second", "url": "https://example.com/a", "content": "dup"},
			{"title": "FTP", "url": "ftp://example.com/file", "content": "no"},
			{"title": "relative", "url": "/local", "content": "no"},
			{"title": "empty", "url": "", "content": "no"},
			{"title": "Upper scheme", "url": "HTTPS://example.com/upper", "content": exact},
			{"title": "A & B", "url": "https://example.com/long", "content": long},
			{"title": "Other path", "url": "https://example.com/b", "content": "kept"},
		},
	})
	base, _ := searxServer(t, http.StatusOK, body)
	raw, hits := mustRun(t, []string{"-url", base, "-n", "20", "q"})

	want := []result{
		{Title: "Spaced", URL: "https://example.com/a", Content: "hi"},
		{Title: "Upper scheme", URL: "HTTPS://example.com/upper", Content: exact},
		{Title: "A & B", URL: "https://example.com/long", Content: strings.Repeat("a", 299) + "é" + "..."},
		{Title: "Other path", URL: "https://example.com/b", Content: "kept"},
	}
	if len(hits) != len(want) {
		t.Fatalf("got %d hits %+v", len(hits), hits)
	}
	for i := range want {
		if hits[i] != want[i] {
			t.Fatalf("hit %d\n got %+v\nwant %+v", i, hits[i], want[i])
		}
	}
	// The clipped snippet must still be valid text, not a split rune.
	if strings.Contains(hits[2].Content, "ZZZ") || strings.ContainsRune(hits[2].Content, '\uFFFD') {
		t.Fatalf("bad truncation %q", hits[2].Content)
	}
	if !strings.Contains(raw, `"title":"A & B"`) {
		t.Fatalf("expected raw & in JSON, got %s", raw)
	}
	if strings.Contains(raw, `\u0026`) || strings.Contains(raw, `\u003c`) {
		t.Fatalf("HTML was escaped: %s", raw)
	}
}

func TestPaging(t *testing.T) {
	hits := make([]result, 5)
	for i := range hits {
		hits[i] = result{
			Title:   strings.Repeat("T", i+1),
			URL:     "https://example.com/" + string(rune('a'+i)),
			Content: "c",
		}
	}
	// An http hit in the middle must be dropped before the window moves,
	// so page 1 is three https rows, not two https plus a hole.
	mixed := make([]map[string]string, 0, len(hits)+1)
	for i, h := range hits {
		mixed = append(mixed, map[string]string{"title": h.Title, "url": h.URL, "content": h.Content})
		if i == 1 {
			mixed = append(mixed, map[string]string{
				"title": "drop", "url": "http://example.com/nope", "content": "x",
			})
		}
	}
	body := mustJSON(t, map[string]any{"results": mixed})

	tests := []struct {
		name   string
		n      string
		page   string
		titles []string
	}{
		{name: "page 1", n: "3", page: "1", titles: []string{"T", "TT", "TTT"}},
		{name: "page 2 partial", n: "3", page: "2", titles: []string{"TTTT", "TTTTT"}},
		{name: "past end", n: "3", page: "3", titles: []string{}},
		{name: "full last page", n: "5", page: "1", titles: []string{"T", "TT", "TTT", "TTTT", "TTTTT"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base, log := searxServer(t, http.StatusOK, body)
			raw, got := mustRun(t, []string{"-url", base, "-n", tt.n, "-page", tt.page, "q"})
			if len(got) != len(tt.titles) {
				t.Fatalf("got %+v", got)
			}
			for i, title := range tt.titles {
				if got[i].Title != title {
					t.Fatalf("hit %d title %q, want %q", i, got[i].Title, title)
				}
			}
			if len(tt.titles) == 0 && !strings.Contains(raw, `"results":[]`) {
				t.Fatalf("empty page should be [], got %s", raw)
			}
			_, _, query, n := log.snapshot()
			if n != 1 {
				t.Fatalf("requests = %d, want 1", n)
			}
			if query.Has("pageno") || query.Get("q") != "q" {
				t.Fatalf("query %s", query.Encode())
			}
		})
	}
}

func TestPageResultsBounds(t *testing.T) {
	in := []result{{URL: "https://example.com/a"}, {URL: "https://example.com/b"}}
	tests := []struct {
		name    string
		page, n int
		want    int
	}{
		{name: "page 1", page: 1, n: 1, want: 1},
		{name: "partial", page: 2, n: 1, want: 1},
		{name: "past end", page: 3, n: 1, want: 0},
		{name: "empty input", page: 1, n: 3, want: 0},
		{name: "huge page", page: math.MaxInt, n: 20, want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := in
			if tt.name == "empty input" {
				src = nil
			}
			got := pageResults(src, tt.page, tt.n)
			if got == nil {
				t.Fatal("nil slice encodes as null")
			}
			if len(got) != tt.want {
				t.Fatalf("len %d, want %d", len(got), tt.want)
			}
		})
	}
}

func TestNBoundsAccepted(t *testing.T) {
	body := mustJSON(t, map[string]any{
		"results": []result{{Title: "T", URL: "https://example.com/", Content: "c"}},
	})
	for _, n := range []string{"1", "20"} {
		t.Run(n, func(t *testing.T) {
			base, _ := searxServer(t, http.StatusOK, body)
			_, hits := mustRun(t, []string{"-url", base, "-n", n, "cats"})
			if len(hits) != 1 || hits[0].Title != "T" {
				t.Fatalf("n=%s hits %+v", n, hits)
			}
		})
	}
}

func TestFlagErrors(t *testing.T) {
	url := "https://searx.example.com"
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "missing url", args: []string{"cats"}, want: "-url"},
		{name: "blank url", args: []string{"-url", "   ", "cats"}, want: "-url"},
		{name: "bad url", args: []string{"-url", "searx.example.com", "cats"}, want: "-url"},
		{name: "missing query", args: []string{"-url", url}, want: "query"},
		{name: "blank query", args: []string{"-url", url, "   "}, want: "query"},
		{name: "n zero", args: []string{"-url", url, "-n", "0", "cats"}, want: "-n"},
		{name: "n too big", args: []string{"-url", url, "-n", "21", "cats"}, want: "-n"},
		{name: "n not a number", args: []string{"-url", url, "-n", "nope", "cats"}, want: "-n"},
		{name: "page zero", args: []string{"-url", url, "-page", "0", "cats"}, want: "-page"},
		{name: "page negative", args: []string{"-url", url, "-page", "-3", "cats"}, want: "-page"},
		{name: "safesearch 3", args: []string{"-url", url, "-safesearch", "3", "cats"}, want: "-safesearch"},
		{name: "safesearch negative", args: []string{"-url", url, "-safesearch", "-1", "cats"}, want: "-safesearch"},
		{name: "safesearch not a number", args: []string{"-url", url, "-safesearch", "strict", "cats"}, want: "-safesearch"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mustErr(t, tt.args, tt.want)
		})
	}
}

func TestHelpWritesNoJSON(t *testing.T) {
	var buf bytes.Buffer
	err := run([]string{"-h"}, &buf)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("err %v", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("stdout should stay empty for -h, got %q", buf.String())
	}
}

func TestRemoteErrors(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{name: "forbidden", status: http.StatusForbidden, body: "<html>no json</html>", want: "settings.yml"},
		{name: "server error", status: http.StatusInternalServerError, body: "nope", want: "500"},
		{name: "malformed", status: http.StatusOK, body: `{"results":`, want: "JSON"},
		{name: "not json", status: http.StatusOK, body: "hello", want: "JSON"},
		{name: "empty", status: http.StatusOK, body: "", want: "JSON"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base, _ := searxServer(t, tt.status, tt.body)
			mustErr(t, []string{"-url", base, "cats"}, tt.want)
		})
	}
}

func TestOversizedBody(t *testing.T) {
	// Valid JSON sits past the read cap, after 2 MB of spaces. If the
	// cap is missing, decode succeeds and this test fails.
	payload := `{"results":[{"title":"T","url":"https://example.com/","content":"C"}]}`
	body := strings.Repeat(" ", maxBody) + payload
	base, _ := searxServer(t, http.StatusOK, body)
	mustErr(t, []string{"-url", base, "cats"}, "JSON")
}

func TestBuildSearchURL(t *testing.T) {
	tests := []struct {
		name    string
		base    string
		query   string
		safe    int
		wantURL string
		wantErr string
	}{
		{
			name:    "root",
			base:    "https://searx.example.com",
			query:   "a b",
			safe:    2,
			wantURL: "https://searx.example.com/search?format=json&q=a+b&safesearch=2",
		},
		{
			name:    "trailing slash",
			base:    "https://searx.example.com/",
			query:   "cats",
			safe:    0,
			wantURL: "https://searx.example.com/search?format=json&q=cats&safesearch=0",
		},
		{
			name:    "path prefix",
			base:    "https://searx.example.com/searx/",
			query:   "cats&dogs",
			safe:    1,
			wantURL: "https://searx.example.com/searx/search?format=json&q=cats%26dogs&safesearch=1",
		},
		{name: "no scheme", base: "searx.example.com", query: "q", safe: 2, wantErr: "-url"},
		{name: "ftp", base: "ftp://searx.example.com", query: "q", safe: 2, wantErr: "-url"},
		{name: "empty host", base: "https://", query: "q", safe: 2, wantErr: "-url"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := buildSearchURL(tt.base, tt.query, tt.safe)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err %v, want substring %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.wantURL {
				t.Fatalf("got %s\nwant %s", got, tt.wantURL)
			}
			u, err := url.Parse(got)
			if err != nil {
				t.Fatal(err)
			}
			if u.Query().Get("pageno") != "" {
				t.Fatalf("pageno leaked into %s", got)
			}
		})
	}
}

func TestEmptyResultsIsSuccess(t *testing.T) {
	base, _ := searxServer(t, http.StatusOK, `{"results":[]}`)
	raw, hits := mustRun(t, []string{"-url", base, "cats"})
	if len(hits) != 0 || !strings.Contains(raw, `"results":[]`) {
		t.Fatalf("got %s", raw)
	}
}
