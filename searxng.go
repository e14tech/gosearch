package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// httpTimeout bounds a hung SearXNG. ollama-door's tool timeout
	// is a backstop; this one should fire first.
	httpTimeout = 10 * time.Second

	// maxBodyBytes stops a runaway response from filling memory.
	// The decoder usually finishes earlier, at the end of the JSON value.
	maxBodyBytes = 2 << 20 // 2 MiB
)

// searxngEngine talks to one SearXNG instance's JSON API.
// This file is the only place that knows that API. It assumes JSON
// output is enabled: settings.yml must list json under search.formats.
// Most public instances turn that off, so this is meant for one you run.
//
// The engine does not store an API key. SearXNG's JSON API does not
// use one, and a key must never be logged or put on the request.
type searxngEngine struct {
	base       *url.URL
	safeSearch int
	client     *http.Client
}

// newSearXNG builds the SearXNG backend from generic engine settings.
// cfg.key is ignored. Safe search is sent as SearXNG's safesearch
// parameter (0, 1, or 2), which matches the flag values.
func newSearXNG(cfg engineConfig) (Searcher, error) {
	base := strings.TrimSpace(cfg.baseURL)
	if base == "" {
		return nil, errors.New("-url is required")
	}
	u, err := url.Parse(base)
	if err != nil || !searxngBaseOK(u) {
		return nil, errors.New("bad -url: need an absolute http or https URL")
	}
	return &searxngEngine{
		base:       u,
		safeSearch: cfg.safeSearch,
		client:     &http.Client{Timeout: httpTimeout},
	}, nil
}

// searxngBaseOK allows http so a SearXNG on localhost works.
// Result links are checked separately and must be https.
func searxngBaseOK(u *url.URL) bool {
	if u == nil || u.Host == "" {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

// Search GETs {base}/search and decodes the hits SearXNG returned.
// It does not filter or page. Those steps are shared by every engine.
func (s *searxngEngine) Search(ctx context.Context, query string) ([]Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// Two limits, on purpose. The context cancels this call, and a
	// test can pass a shorter one. Client.Timeout is the backstop
	// if the connection stalls outside the request context.
	ctx, cancel := context.WithTimeout(ctx, httpTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.searchURL(query), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "gosearch")

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("search request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		// 403 is what SearXNG returns when format=json is disabled.
		if resp.StatusCode == http.StatusForbidden {
			return nil, errors.New("search returned HTTP 403; JSON format must be enabled in SearXNG settings.yml (search.formats)")
		}
		return nil, fmt.Errorf("search returned HTTP %d", resp.StatusCode)
	}

	// LimitReader caps the body. The decoder stops at the end of the
	// JSON value, so a normal response never reads the whole cap.
	dec := json.NewDecoder(io.LimitReader(resp.Body, maxBodyBytes))
	var parsed searxngResponse
	if err := dec.Decode(&parsed); err != nil {
		return nil, fmt.Errorf("reading search JSON: %w", err)
	}

	out := make([]Result, len(parsed.Results))
	for i, hit := range parsed.Results {
		out[i] = Result{Title: hit.Title, URL: hit.URL, Content: hit.Content}
	}
	return out, nil
}

// searchURL builds {base}/search?q=...&format=json&safesearch=...
// url.Values encodes the query. The parameters are never concatenated
// onto the string by hand, so a search for "a&b" cannot break the URL.
func (s *searxngEngine) searchURL(query string) string {
	// JoinPath copies the base URL, appends "search", and cleans the
	// path. A base of https://searx.example.com/prefix becomes
	// https://searx.example.com/prefix/search.
	u := s.base.JoinPath("search")
	q := url.Values{}
	q.Set("q", query)
	q.Set("format", "json")
	q.Set("safesearch", strconv.Itoa(s.safeSearch))
	u.RawQuery = q.Encode()
	return u.String()
}

// searxngResponse is the slice of a SearXNG body this program reads.
// Extra fields (answers, infoboxes, timing) are ignored.
type searxngResponse struct {
	Results []searxngHit `json:"results"`
}

// searxngHit holds the three fields we keep from one raw hit.
type searxngHit struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Content string `json:"content"`
}
