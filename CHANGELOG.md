# Changelog

## Unreleased

- Search a SearXNG instance and print a few trimmed https results as JSON for ollama-door.
- Flags: `-url` (required), `-n` (default 3, range 1 to 20), `-page` (default 1), `-safesearch` (default 2). No built-in instance and no environment-variable fallback.
- One SearXNG request per run. `-page` slices that response locally. A page past the end is an empty list.
- Drop non-https URLs, dedupe by URL, trim fields, and shorten content to 300 characters.
- Errors print `{"error":"..."}` on stdout and exit 1. A 403 says to enable `json` under `search.formats` in SearXNG `settings.yml`.
