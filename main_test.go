package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSearXNGRequest(t *testing.T) {
	const secret = "super-secret-key"
	var seen struct {
		path   string
		raw    string
		query  url.Values
		header http.Header
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.path = r.URL.Path
		seen.raw = r.URL.String()
		seen.query = r.URL.Query()
		seen.header = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[]}`))
	}))
	defer srv.Close()

	tests := []struct {
		name     string
		extra    []string
		wantQ    string
		wantSafe string
	}{
		{name: "defaults", extra: []string{"hello", "world"}, wantQ: "hello world", wantSafe: "2"},
		{name: "safesearch off", extra: []string{"-safesearch", "0", "hello", "world"}, wantQ: "hello world", wantSafe: "0"},
		{name: "safesearch moderate", extra: []string{"-safesearch", "1", "cats"}, wantQ: "cats", wantSafe: "1"},
		{name: "engine name folded", extra: []string{"-engine", "SearXNG", "cats"}, wantQ: "cats", wantSafe: "2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := append([]string{"-url", srv.URL, "-key", secret}, tt.extra...)
			code, out := runCLI(args...)
			if code != 0 {
				t.Fatalf("exit %d, output %s", code, out)
			}
			if seen.path != "/search" {
				t.Fatalf("path %s, want /search", seen.path)
			}
			if seen.query.Get("q") != tt.wantQ || seen.query.Get("format") != "json" || seen.query.Get("safesearch") != tt.wantSafe {
				t.Fatalf("query = %v", seen.query)
			}
			if len(seen.query) != 3 {
				t.Fatalf("query has extra params: %v", seen.query)
			}
			if strings.Contains(seen.raw, secret) || strings.Contains(out, secret) {
				t.Fatalf("API key leaked in request %s or output %s", seen.raw, out)
			}
			for name, values := range seen.header {
				for _, v := range values {
					if strings.Contains(name, secret) || strings.Contains(v, secret) {
						t.Fatalf("API key leaked in header %s", name)
					}
				}
			}
			got := decodeResults(t, out)
			if len(got) != 0 {
				t.Fatalf("results = %#v, want empty", got)
			}
			if !strings.Contains(out, `"results":[]`) {
				t.Fatalf("empty page encoded wrong: %s", out)
			}
		})
	}
}

// TestDoubleDashKeepsFlagLikeQuery checks the argv shape the door
// config uses. "--" ends flag parsing, so a model-chosen query of
// "-safesearch=0" is search text and the default safe-search level stays.
func TestDoubleDashKeepsFlagLikeQuery(t *testing.T) {
	var gotQ, gotSafe string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQ = r.URL.Query().Get("q")
		gotSafe = r.URL.Query().Get("safesearch")
		_, _ = w.Write([]byte(`{"results":[]}`))
	}))
	defer srv.Close()

	code, out := runCLI("-url", srv.URL, "--", "-safesearch=0")
	if code != 0 {
		t.Fatalf("exit %d, output %s", code, out)
	}
	if gotQ != "-safesearch=0" {
		t.Fatalf("query = %q, want the flag-like text", gotQ)
	}
	if gotSafe != "2" {
		t.Fatalf("safesearch = %q, want default 2", gotSafe)
	}
	decodeResults(t, out)
}

func TestSearXNGURL(t *testing.T) {
	base, err := url.Parse("https://searx.example.com/prefix/")
	if err != nil {
		t.Fatal(err)
	}
	s := &searxngEngine{base: base, safeSearch: 2}
	got := s.searchURL("cats & dogs")
	u, err := url.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	if u.Scheme != "https" || u.Host != "searx.example.com" || u.Path != "/prefix/search" {
		t.Fatalf("url = %s", got)
	}
	if u.Query().Get("q") != "cats & dogs" || u.Query().Get("format") != "json" || u.Query().Get("safesearch") != "2" {
		t.Fatalf("query = %s", u.RawQuery)
	}
	if strings.Contains(got, " ") || strings.Contains(got, "& dogs") {
		t.Fatalf("query was concatenated instead of encoded: %s", got)
	}
}

func TestSearXNGFilter(t *testing.T) {
	long := strings.Repeat("é", 301)
	payload := map[string]any{
		"number_of_results": 99,
		"answers":           []string{"ignore me"},
		"results": []Result{
			{Title: "Drop", URL: "http://insecure.example.test/a", Content: "no"},
			{Title: "  One  ", URL: " https://one.example.test/a ", Content: "  hi  "},
			{Title: "Duplicate", URL: "https://one.example.test/a", Content: "lose"},
			{Title: "Two", URL: "https://two.example.test/b", Content: long},
			{Title: "A & B <C>", URL: "https://three.example.test/c", Content: "ok"},
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	code, out := runCLI("-url", srv.URL, "-n", "10", "cats")
	if code != 0 {
		t.Fatalf("exit %d, output %s", code, out)
	}
	if !strings.Contains(out, "A & B <C>") {
		t.Fatalf("HTML escaped or title dropped: %s", out)
	}
	got := decodeResults(t, out)
	wantLong := strings.Repeat("é", 300) + "..."
	want := []Result{
		{Title: "One", URL: "https://one.example.test/a", Content: "hi"},
		{Title: "Two", URL: "https://two.example.test/b", Content: wantLong},
		{Title: "A & B <C>", URL: "https://three.example.test/c", Content: "ok"},
	}
	equalResults(t, got, want)
	if !utf8.ValidString(got[1].Content) || utf8.RuneCountInString(got[1].Content) != 303 {
		t.Fatalf("content runes = %d, %q", utf8.RuneCountInString(got[1].Content), got[1].Content)
	}
}

func TestSearXNGPaging(t *testing.T) {
	hits := make([]Result, 7)
	for i := range hits {
		n := i + 1
		hits[i] = Result{
			Title:   fmt.Sprintf("r%d", n),
			URL:     fmt.Sprintf("https://example.test/%d", n),
			Content: "c",
		}
	}
	body, err := json.Marshal(map[string]any{"results": hits})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	tests := []struct {
		name  string
		page  string
		wantN int
		first string
	}{
		{name: "page 1", page: "1", wantN: 3, first: "r1"},
		{name: "page 2", page: "2", wantN: 3, first: "r4"},
		{name: "partial last page", page: "3", wantN: 1, first: "r7"},
		{name: "past the end", page: "4", wantN: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, out := runCLI("-url", srv.URL, "-n", "3", "-page", tt.page, "cats")
			if code != 0 {
				t.Fatalf("exit %d, output %s", code, out)
			}
			got := decodeResults(t, out)
			if len(got) != tt.wantN {
				t.Fatalf("got %d results %#v, want %d", len(got), got, tt.wantN)
			}
			if tt.wantN == 0 {
				if !strings.Contains(out, `"results":[]`) {
					t.Fatalf("output %s", out)
				}
				return
			}
			if got[0].Title != tt.first {
				t.Fatalf("first title %s, want %s", got[0].Title, tt.first)
			}
		})
	}
}

func TestFlagValidation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("validation failed but a request was sent to %s", r.URL)
	}))
	defer srv.Close()

	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "missing url", args: []string{"cats"}, want: "-url is required"},
		{name: "blank url", args: []string{"-url", "   ", "cats"}, want: "-url is required"},
		{name: "bad url", args: []string{"-url", "not-a-url", "cats"}, want: "bad -url"},
		{name: "missing query", args: []string{"-url", srv.URL}, want: "query is required"},
		{name: "blank query", args: []string{"-url", srv.URL, "   "}, want: "query is required"},
		{name: "n too small", args: []string{"-url", srv.URL, "-n", "0", "cats"}, want: "-n must be from 1 to 20"},
		{name: "n too big", args: []string{"-url", srv.URL, "-n", "21", "cats"}, want: "-n must be from 1 to 20"},
		{name: "page zero", args: []string{"-url", srv.URL, "-page", "0", "cats"}, want: "-page must be 1 or more"},
		{name: "page negative", args: []string{"-url", srv.URL, "-page", "-3", "cats"}, want: "-page must be 1 or more"},
		{name: "safesearch low", args: []string{"-url", srv.URL, "-safesearch", "-1", "cats"}, want: "-safesearch must be 0, 1, or 2"},
		{name: "safesearch high", args: []string{"-url", srv.URL, "-safesearch", "3", "cats"}, want: "-safesearch must be 0, 1, or 2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, out := runCLI(tt.args...)
			if code != 1 {
				t.Fatalf("exit %d, output %s", code, out)
			}
			msg := decodeError(t, out)
			if !strings.Contains(msg, tt.want) {
				t.Fatalf("error %q, want substring %q", msg, tt.want)
			}
		})
	}
}

func TestUnknownEngine(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unknown engine made a request: %s", r.URL)
	}))
	defer srv.Close()

	code, out := runCLI("-url", srv.URL, "-engine", "ddg", "cats")
	if code != 1 {
		t.Fatalf("exit %d, output %s", code, out)
	}
	msg := decodeError(t, out)
	if !strings.Contains(msg, `"ddg"`) || !strings.Contains(msg, "searxng") {
		t.Fatalf("error %q, want the bad name and the supported list", msg)
	}
}

func TestSearXNGHTTPErrors(t *testing.T) {
	const secret = "super-secret-key"
	tests := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{name: "forbidden", status: http.StatusForbidden, body: "<html>no json</html>", want: "settings.yml"},
		{name: "server error", status: http.StatusInternalServerError, body: "boom", want: "HTTP 500"},
		{name: "malformed json", status: http.StatusOK, body: `{"results":`, want: "reading search JSON"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.Contains(r.URL.String(), secret) {
					t.Errorf("API key in request URL %s", r.URL)
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer srv.Close()

			code, out := runCLI("-url", srv.URL, "-key", secret, "cats")
			if code != 1 {
				t.Fatalf("exit %d, output %s", code, out)
			}
			msg := decodeError(t, out)
			if !strings.Contains(msg, tt.want) {
				t.Fatalf("error %q, want substring %q", msg, tt.want)
			}
			if strings.Contains(out, secret) {
				t.Fatalf("API key printed: %s", out)
			}
			if tt.status == http.StatusForbidden && !strings.Contains(msg, "403") {
				t.Fatalf("403 not mentioned: %s", msg)
			}
		})
	}
}

func TestEmptyResultShapes(t *testing.T) {
	bodies := []string{`{"results":[]}`, `{"results":null}`, `{}`}
	for _, body := range bodies {
		t.Run(body, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(body))
			}))
			defer srv.Close()
			code, out := runCLI("-url", srv.URL, "cats")
			if code != 0 {
				t.Fatalf("exit %d, output %s", code, out)
			}
			if !strings.Contains(out, `"results":[]`) {
				t.Fatalf("output %s", out)
			}
			if decodeResults(t, out) == nil {
				t.Fatal("results decoded as null")
			}
		})
	}
}

// TestFakeSearcherPipeline drives filtering and paging through a
// Searcher that is not SearXNG. The same runSearch path serves every
// engine, so a dropped or duplicate row must not take a page slot.
func TestFakeSearcherPipeline(t *testing.T) {
	long := strings.Repeat("é", 301)
	exact := strings.Repeat("é", 300)
	hits := []Result{
		{Title: "drop", URL: "http://insecure.example.test/a", Content: "no"},
		{Title: "  One  ", URL: " https://one.example.test/a ", Content: "  kept  "},
		{Title: "duplicate", URL: "https://one.example.test/a", Content: "lose"},
		{Title: "Two", URL: "https://two.example.test/b", Content: long},
		{Title: "Three", URL: "https://three.example.test/c", Content: exact},
		{Title: "ftp", URL: "ftp://files.example.test/a", Content: "no"},
		{Title: "Five", URL: "HTTPS://five.example.test/e", Content: "e"},
		{Title: "Four", URL: "https://four.example.test/d", Content: "d"},
	}
	kept := []Result{
		{Title: "One", URL: "https://one.example.test/a", Content: "kept"},
		{Title: "Two", URL: "https://two.example.test/b", Content: strings.Repeat("é", 300) + "..."},
		{Title: "Three", URL: "https://three.example.test/c", Content: exact},
		{Title: "Five", URL: "HTTPS://five.example.test/e", Content: "e"},
		{Title: "Four", URL: "https://four.example.test/d", Content: "d"},
	}
	tests := []struct {
		name string
		page int
		want []Result
	}{
		{name: "page 1", page: 1, want: kept[0:2]},
		{name: "page 2", page: 2, want: kept[2:4]},
		{name: "partial last page", page: 3, want: kept[4:5]},
		{name: "past the end", page: 4, want: []Result{}},
		{name: "huge page does not panic", page: math.MaxInt, want: []Result{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeSearcher{hits: hits}
			var buf bytes.Buffer
			err := runSearch(context.Background(), fake, options{query: "cats and dogs", page: tt.page, n: 2}, &buf)
			if err != nil {
				t.Fatal(err)
			}
			if fake.query != "cats and dogs" {
				t.Fatalf("Search got %q", fake.query)
			}
			out := buf.String()
			got := decodeResults(t, out)
			equalResults(t, got, tt.want)
			if tt.page > 3 && !strings.Contains(out, `"results":[]`) {
				t.Fatalf("output %s", out)
			}
		})
	}
}

func TestHelpWritesNoStdout(t *testing.T) {
	var buf bytes.Buffer
	code := execute([]string{"-h"}, &buf)
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	if buf.Len() != 0 {
		t.Fatalf("stdout = %q, want empty", buf.String())
	}
}

// fakeSearcher is a Searcher with no network. It records the query
// and returns a fixed list, which is how tests show that filtering
// does not live inside a backend.
type fakeSearcher struct {
	hits  []Result
	err   error
	query string
}

func (f *fakeSearcher) Search(_ context.Context, query string) ([]Result, error) {
	f.query = query
	return f.hits, f.err
}

func runCLI(args ...string) (int, string) {
	var buf bytes.Buffer
	code := execute(args, &buf)
	return code, buf.String()
}

func decodeResults(t *testing.T, out string) []Result {
	t.Helper()
	if !strings.HasSuffix(out, "\n") {
		t.Fatalf("missing trailing newline: %q", out)
	}
	var body struct {
		Results []Result `json:"results"`
		Error   string   `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &body); err != nil {
		t.Fatalf("output is not JSON: %q (%v)", out, err)
	}
	if body.Error != "" {
		t.Fatalf("unexpected error: %s", body.Error)
	}
	if strings.Contains(out, `"results":null`) {
		t.Fatalf("results encoded as null: %s", out)
	}
	if body.Results == nil {
		t.Fatal("results decoded as null; want a list")
	}
	return body.Results
}

func decodeError(t *testing.T, out string) string {
	t.Helper()
	if !strings.HasSuffix(out, "\n") {
		t.Fatalf("missing trailing newline: %q", out)
	}
	var body toolError
	if err := json.Unmarshal([]byte(out), &body); err != nil {
		t.Fatalf("error output is not JSON: %q (%v)", out, err)
	}
	if body.Error == "" {
		t.Fatalf("expected an error field, got %s", out)
	}
	return body.Error
}

func equalResults(t *testing.T, got, want []Result) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d results %#v, want %d %#v", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("result %d = %#v, want %#v", i, got[i], want[i])
		}
	}
}
