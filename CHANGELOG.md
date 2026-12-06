# Changelog

## Unreleased

## [1.0.0] - 2026-12-06

- ollama-door tool examples put `--` immediately before `{query}`. The model chooses that argument, and without `--` Go's flag parser would treat a query such as `-safesearch=0` as a real flag.
- gosearch v1 queries a search engine and prints a few trimmed https results as JSON for ollama-door.
- Engines implement `Searcher`. `-engine` selects one (default `searxng`). Filtering, dedupe, truncation, and paging stay outside the engine and run on the interface.
- Flags: required `-url` (no built-in instance and no environment-variable fallback), `-n` (default 3, range 1–20), `-page` (default 1, sliced locally from one response), `-safesearch` (default 2), and optional `-key` (never printed; SearXNG does not use it).
- Success prints `{"results":[...]}` and exits 0. Any error prints `{"error":"..."}` and exits 1. An empty page is `[]`, not null. A page past the end is an empty list, not an error.
- SearXNG is the first engine (`searxng.go`). It GETs `/search` with `q`, `format=json`, and `safesearch`. The instance must enable `json` in `search.formats`. A 403 says so.
