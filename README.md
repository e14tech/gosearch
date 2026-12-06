# gosearch

Small CLI for the [ollama-door](https://github.com/e14tech/ollama-door) BBS door.
The door runs it as a command and reads one JSON object from stdout.

## Purpose

- Ask a search engine for hits and print a few trimmed ones for an LLM tool.
- Keep raw engine output out of the model's context window.
- Keep engine details behind a `Searcher` interface, so a second engine does not copy the filter, the pager, or the JSON output.

There is no built-in instance. Docs use the placeholder `https://searx.example.com` only. Do not point the tool at a public host you do not run: most of them disable the JSON API.

## Usage

```
gosearch -url URL [-engine searxng] [-n 3] [-page 1] [-safesearch 2] [-key KEY] "query"
```

The query is every argument after the flags, joined with spaces. A query that starts with `-` needs `--` first, so the flag parser does not eat it:

```
gosearch -url https://searx.example.com -- "-odd query"
```

| Flag | Default | Meaning |
| --- | --- | --- |
| `-url` | required | Base URL of the engine. No default and no environment variable. |
| `-engine` | `searxng` | Which backend to use. An unknown name is an error that lists the engines that exist. |
| `-n` | `3` | Results per page. Must be from 1 to 20. Raise it for a model with a larger context. |
| `-page` | `1` | Page number, 1 or more. Sliced locally from the one response. Past the end is an empty list, not an error. |
| `-safesearch` | `2` | `0`, `1`, or `2` (strict). Each engine maps this however it can. SearXNG sends it as the `safesearch` parameter. |
| `-key` | empty | API key for an engine that needs one. SearXNG ignores it. It is never logged or printed. |

`-url` has to be an absolute `http` or `https` URL. `http` is allowed because a SearXNG on localhost is normal. Links in the results are a separate rule and must be `https`.

Success prints one JSON object and a newline, then exits 0. Failure prints `{"error":"..."}` and a newline, then exits 1. `-h` prints usage to stderr and writes nothing to stdout, so help text is not tool output.

## Example output

```json
{"results":[{"title":"Example","url":"https://example.test/a","content":"A short snippet."}]}
```

An empty page is `{"results":[]}`, not `{"results":null}`.

`content` is trimmed. Longer than 300 runes, the first 300 are kept and `...` is added. Counting runes, not bytes, so a character like `é` is not cut in half.

## How a search runs

`main` calls `execute`, which calls `run`. `run` parses flags, asks the registry for a `Searcher`, and calls `runSearch`.

`runSearch` is the part that does not care which engine answered:

1. `Search` returns raw hits.
2. `filterResults` keeps `https` URLs, drops duplicates, trims fields, and shortens `content`.
3. `pageResults` slices that list. One engine request, then `start = (page-1)*n`. The slice is bounds-checked so a short list cannot panic.
4. `writeResults` prints the JSON.

The shared types live in `main.go`:

```go
type Result struct {
    Title   string `json:"title"`
    URL     string `json:"url"`
    Content string `json:"content"`
}

type Searcher interface {
    Search(ctx context.Context, query string) ([]Result, error)
}
```

`Search` does not take a page or a count. Paging is local, so the model can ask for the next batch when the first hits are poor. With `-n 3`, page 1 is results 1–3 and page 2 is results 4–6 of the filtered list.

SearXNG is implemented in `searxng.go`. It GETs `{url}/search` with `q`, `format=json`, and `safesearch`, built with `net/url` (`url.Values`), not string concatenation. The HTTP client times out after about 10 seconds, the request carries a context, and the body is capped with `io.LimitReader` at about 2 MB. Only `results[].title`, `url`, and `content` are decoded.

The instance needs `json` under `search.formats` in `settings.yml`. A 403 mentions that, because that is what SearXNG returns when JSON is disabled:

```yaml
search:
  formats:
    - html
    - json
```

## Adding a search engine

A new engine is one file and one map entry. It does not filter, page, or print JSON.

1. Add a file, next to `searxng.go`, with a type that implements `Searcher`.
2. Write a constructor `func newWhatever(cfg engineConfig) (Searcher, error)`. `engineConfig` carries the base URL, the safe-search level, and the optional API key.
3. Register it with one line in the `engines` map in `main.go`:

```go
var engines = map[string]func(engineConfig) (Searcher, error){
    "searxng": newSearXNG,
    "whatever": newWhatever,
}
```

Map `-safesearch` the way that engine can. Read the API key only inside that file, and do not log it or include it in an error. Return every raw hit from `Search`. `runSearch` keeps the https ones, drops duplicate URLs, trims and shortens them, then slices the page.

`-engine` defaults to `searxng`. A name that is not in the map exits 1 with `{"error":"unknown engine ... (supported: ...)"}`.

## ollama-door tool entry

Same fields as [ollama-door's tool config](https://github.com/e14tech/ollama-door#adding-tools):

| Field | Required | Meaning |
| --- | --- | --- |
| `name` | yes | `[a-z0-9_]+`, unique in the file |
| `description` | yes | What the model is told the tool does |
| `params` | yes | Arguments. A string value is a required string param. An object can set `type` (`string`, `number`, or `boolean`), `description`, `required` (default true), and `enum` |
| `command` | yes | Argv array. The door runs it with `exec`, not a shell. `{param}` is replaced with that argument |
| `timeout` | no | Go duration. Default `10s`. Maximum `60s` |
| `status` | no | Line the caller sees while the tool runs. Default `Checking...` |

Stdout must be one JSON value. The door caps it at 64 KB. This tool prints one small object, so it stays under that cap. Stderr is not sent to the model.

`page` is a required number. The door turns a whole number into digits (`1`, `2`, …) and substitutes `{page}`. It has to be required: an omitted optional param drops that whole argv element, and `-page` would then take `--` as its value and fail. Tell the model to start at page 1 and ask for the next page when the hits are not useful.

```json
{
  "name": "web_search",
  "description": "Search the web. Returns a few trimmed https results. Pass page 1 first. Ask for the next page when these results are not useful.",
  "params": {
    "query": "words to search for",
    "page": {
      "type": "number",
      "description": "Page number starting at 1. Use the next page when these results are not useful."
    }
  },
  "command": ["/sbbs/xtrn/ollama-door/tools/gosearch", "-url", "https://searx.example.com", "-page", "{page}", "--", "{query}"],
  "timeout": "15s",
  "status": "Searching the web..."
}
```

Put the real path to the binary in `command`. `15s` sits outside gosearch's 10 second HTTP timeout. `-n` and `-safesearch` can be added as extra argv elements when the defaults are wrong. `-key` is omitted here because SearXNG does not use it. Keep `--` immediately before `{query}`.

## Security

ollama-door runs `command` with `exec`, not a shell, and substitutes `{query}` as one argv element. The model chooses that text. Go's `flag` package treats an argument such as `-safesearch=0` or `-url=http://other` as a real flag when it appears before `--`. Caller-controlled text must never be parsed as flags: a query could turn safe search off or send the request to a different host.

`--` ends flag parsing. Everything after it, including `{query}`, is the search text.

`{page}` stays in front of `--`, as the value of `-page`. That flag accepts only an integer, and a non-integer value is rejected, so `page` cannot smuggle another flag.

## Checklist

- [x] flags (`-url`, `-engine`, `-n`, `-page`, `-safesearch`, `-key`, query argument)
- [x] `Searcher` interface, with SearXNG in its own file
- [x] build URL with `net/url`
- [x] GET with timeout via `net/http`, plus a context and a body limit
- [x] decode JSON into a struct
- [x] keep https
- [x] dedupe, trim, and shorten content
- [x] slice by page with bounds check
- [x] encode output
- [x] tests with `net/http/httptest` and a fake `Searcher`

## Build and test

```sh
make
go test ./...
```

`make` builds a static `gosearch` (`CGO_ENABLED=0`). Also `make fmt`, `make vet`, and `make test` (`go test -race`).

Standard library only. No third-party modules.

## License

BSD-3-Clause. See [LICENSE](LICENSE).
