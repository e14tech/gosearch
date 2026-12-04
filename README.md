# gosearch

Small CLI for the [ollama-door](https://github.com/e14tech/ollama-door) BBS door.
Not implemented yet: `main` prints `{"error":"not implemented yet"}` and exits 1.

## Purpose

- Query a SearXNG instance's JSON API (`/search` with `format=json`).
- Print a few trimmed hits as one JSON object for an LLM tool.
- Keep raw SearXNG output out of the model's context window.

## Planned usage

```
gosearch [-url URL] [-n 3] [-page 1] "query"
```

- Base URL from `-url`, or from the `SEARXNG_URL` environment variable.
- No default instance is built in. Docs use the placeholder `https://searx.example.com` only.
- The instance needs `json` under `search: formats:` in `settings.yml`:

```yaml
search:
  formats:
    - html
    - json
```

- Most public instances disable JSON. Self-hosting is expected.

## Planned output

Success, one JSON object on stdout:

```json
{"results":[{"title":"...","url":"...","content":"..."}]}
```

- `url` is https only. Other schemes are dropped before paging.
- `content` is a trimmed snippet.
- `-page` slices locally from that one SearXNG response. It does not ask SearXNG for another page.
- With `-n 3` (the default): page 1 is results 1-3, page 2 is results 4-6.
- Bounds-check the slice so a short list does not panic.
- Failure: `{"error":"..."}` on stdout and a non-zero exit.
- Stay far under ollama-door's 64KB tool stdout cap.
- Usage (`-h`) goes to stderr, so it is not tool output.

## ollama-door tool entry

Same fields as ollama-door's tool config: `name`, `description`, `params`, `command`, `timeout`, `status`.

```json
{
  "name": "web_search",
  "description": "Search the web. Returns a few trimmed https results.",
  "params": {"query": "words to search for"},
  "command": ["/usr/local/bin/gosearch", "-url", "https://searx.example.com", "-n", "3", "-page", "1", "{query}"],
  "timeout": "15s",
  "status": "Searching the web..."
}
```

`{query}` is replaced with the argument. The door runs `command` with `exec`, not a shell. A string `params` value is a required string.

## Planned steps

- [ ] flags (`-url`, `-n`, `-page`, query argument)
- [ ] build URL with `net/url`
- [ ] GET with timeout via `net/http`
- [ ] decode JSON into a struct
- [ ] keep https
- [ ] slice by page with bounds check
- [ ] trim
- [ ] encode output
- [ ] tests with `net/http/httptest`

## Build and test

```sh
make
go test ./...
```

`make` builds a static `gosearch` (`CGO_ENABLED=0`). Also `make fmt`, `make vet`, and `make test`.

Standard library only. No third-party modules.

## License

BSD-3-Clause. See [LICENSE](LICENSE).
