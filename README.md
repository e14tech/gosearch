# gosearch

Small CLI for the [ollama-door](https://github.com/e14tech/ollama-door) BBS door.
The door runs `gosearch` as a command and reads one JSON object from stdout.

## Purpose

- Query a SearXNG instance's JSON API (`/search` with `format=json`).
- Print a few trimmed hits as one JSON object for an LLM tool.
- Keep raw SearXNG output out of the model's context window.

## Usage

```
gosearch -url URL [-n 3] [-page 1] [-safesearch 2] "query"
```

Flags come before the query. The words after the flags are joined with spaces.

```sh
gosearch -url https://searx.example.com "bbs doors"
gosearch -url https://searx.example.com -n 5 -page 2 -safesearch 1 "bbs doors"
```

`-url` is required. There is no built-in instance and no environment variable.
`https://searx.example.com` in this file is a placeholder, not a real server.

`-h` prints usage on stderr and exits 2. Usage is not tool output.
Any other problem prints `{"error":"..."}` on stdout and exits 1.

| Flag | Default | Meaning |
| --- | --- | --- |
| `-url` | (required) | SearXNG base URL. The request goes to `{url}/search`. |
| `-n` | `3` | Results per page. Must be from 1 to 20. |
| `-page` | `1` | Page number, 1 or greater. Sliced locally from one response. |
| `-safesearch` | `2` | `0` off, `1` moderate, `2` strict. Sent to SearXNG. |

The instance needs `json` under `search: formats:` in `settings.yml`.
A 403 from `format=json` usually means that line is missing:

```yaml
search:
  formats:
    - html
    - json
```

Most public instances disable JSON. Self-hosting is expected.
The instance itself may be `http://` on localhost. Result links are https only.

## Output

Success, one JSON object on stdout, then a newline:

```json
{"results":[{"title":"Example","url":"https://example.com/","content":"A short snippet."}]}
```

- Only `title`, `url`, and `content` are kept.
- `url` must be https. Other schemes are dropped before paging.
- The same URL is kept once. Whitespace around each field is trimmed.
- `content` longer than 300 characters is cut on a character boundary and ends with `...`.
- `-page` slices that filtered list. It does not ask SearXNG for another page.
- With `-n 3`: page 1 is results 1-3, page 2 is results 4-6.
- The slice is bounds-checked. A short list does not panic.
- A page past the end is `{"results":[]}`, not an error.
- Failure: `{"error":"..."}` on stdout and exit 1.
- Stay far under ollama-door's 64KB tool stdout cap. `-n` stops at 20 and each snippet is cut at 300 characters.

## ollama-door tool entry

Same fields as ollama-door's tool config:

| Field | Required | Meaning |
| --- | --- | --- |
| `name` | yes | `[a-z0-9_]+`, unique in the file |
| `description` | yes | What the model is told the tool does |
| `params` | yes | Arguments. A string value is a required string param. An object can set `type` (`string`, `number`, or `boolean`), `description`, `required` (default true), and `enum` |
| `command` | yes | Argv array. The door runs it with `exec`, not a shell. `{param}` is replaced with that argument |
| `timeout` | no | Go duration. Default `10s`. Maximum `60s` |
| `status` | no | Line the caller sees while the tool runs. Default `Checking...` |

`{param}` substitution is literal. An optional param the model leaves out drops that whole argv element. `page` is required so `-page` always has a value next to it. If `page` were optional and the model skipped it, `{page}` would disappear and the query would be read as the page number.

A number param is sent as digits (`1`, `2`, ...). Tell the model to start at page 1 and ask for the next page when the hits are poor.

```json
{
  "name": "web_search",
  "description": "Search the web. Returns a few trimmed https results. Pass page 1 first. If those results are poor, call again with the next page.",
  "params": {
    "query": "words to search for",
    "page": {"type": "number", "description": "page of results, starting at 1"}
  },
  "command": ["/sbbs/xtrn/ollama-door/tools/gosearch", "-url", "https://searx.example.com", "-page", "{page}", "{query}"],
  "timeout": "15s",
  "status": "Searching the web..."
}
```

Put the real path to the binary in `command`, and your own SearXNG base URL in `-url`.
The door's tool timeout is 15s here. The HTTP client gives up at 10s, so the process can still print an error JSON before the door kills it.

## Checklist

- [x] flags (`-url`, `-n`, `-page`, `-safesearch`, query argument)
- [x] build URL with `net/url`
- [x] GET with timeout via `net/http`
- [x] decode JSON into a struct
- [x] keep https
- [x] slice by page with bounds check
- [x] trim
- [x] encode output
- [x] tests with `net/http/httptest`

## Build and test

```sh
make
go test ./...
```

`make` builds a static `gosearch` (`CGO_ENABLED=0`). Also `make fmt`, `make vet`, and `make test`.

Standard library only. No third-party modules.

## License

BSD-3-Clause. See [LICENSE](LICENSE).
