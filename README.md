# Go Markdown Server with Mermaid

A small Go web server that renders Markdown files as HTML and renders fenced
`mermaid` code blocks as SVG diagrams in the browser.

This project is forked from
[`mountain-pass/go-markdown-server`](https://github.com/mountain-pass/go-markdown-server).
It keeps the original `gomarkdown` parser and adds self-hosted Mermaid rendering.

## Features

- File management on reading pages: upload, create folders, move items to trash and restore them
- Immediate-child navigation, with files first and folders last
- Files sorted by modification time; no additional format badges
- Standalone image reading/share pages and raw-image URLs for Markdown embedding
- Plain-text previews for `.txt`, `.csv`, `.log`, `.json`, `.yaml` and `.yml`
- Management login with server-side bcrypt hashes, HttpOnly sessions and CSRF checks
- Markdown replacement/append APIs accept relative paths in existing directories, with revision tracking and optional idempotency keys
- Refresh beside upload, queued API/UI writes, opening/closing alignment and optional periodic NAS/AWS sync
- Hidden JSON state with atomic updates, conflict preservation and exact-batch trash cleanup; no database or file watcher
- Markdown-to-HTML conversion with `github.com/gomarkdown/markdown`
- Mermaid flowcharts and other Mermaid diagram types
- Mermaid 11.16.0 bundled with the binary; no CDN or internet connection required
- Automatic Mermaid 10.9.6 fallback for legacy WebViews such as Chromium 83
- Mermaid assets loaded only on pages that contain a `mermaid` code block
- Self-hosted KaTeX 0.16.47 rendering for inline and display formulas
- KaTeX assets loaded only on pages that contain recognized math delimiters
- Source-code fallback when JavaScript is disabled or a diagram is invalid
- Clean file-based routes such as `/about` for `content/about.md`
- Responsive light and dark styling
- Minimal `scratch` runtime container
- Optional HTTP security headers, enabled by default

See [SYNC.md](SYNC.md) for NAS/AWS deployment and [SYNC_API.md](SYNC_API.md) for the
machine-authenticated interface contract. Both sides use the same image with
different roles and persistent content volumes. No online text editor is added.

## Mermaid usage

Use a normal fenced code block with the language set to `mermaid`:

````markdown
```mermaid
flowchart LR
    Markdown --> HTML
    HTML --> SVG
```
````

`gomarkdown` converts the fence into a `language-mermaid` code block. The page
then loads the embedded Mermaid library and replaces that block with an SVG.
Other pages do not load Mermaid.

Rendering happens in the browser, so a reasonably modern browser with
JavaScript enabled is required. If rendering fails, the original diagram
source remains visible.

### Legacy WebView compatibility

The server selects the Mermaid bundle in the browser, without relying on a
user-agent string:

- Modern browsers use Mermaid 11.16.0.
- Older browsers that cannot parse Mermaid 11 use Mermaid 10.9.6 and receive
  tiny compatibility shims for `structuredClone`, `Object.hasOwn`, and
  `String.prototype.replaceAll` only when those APIs are missing.

This has been tested with Chromium 83 using a flowchart with Chinese labels,
subgraphs, nested directions, branches, and joined edges. Normal flowchart
syntax—including `flowchart`, `subgraph`, `direction`, node labels, arrows,
classes, and link styles—works in both paths. On the legacy path, Mermaid 11
features are not available, including the `A@{ shape: ... }` expanded-shape
syntax, image/icon nodes, and edge IDs or animations. Modern devices retain
all Mermaid 11 features.

For legacy WebViews only, horizontal Mermaid layouts are adjusted for narrow
e-ink screens:

- `flowchart LR` / `flowchart RL` and `graph LR` / `graph RL` render as `TB`.
- `classDiagram` and `stateDiagram` change an explicit `direction LR` or
  `direction RL` to `TB`.
- Sequence, Gantt, timeline, ER, mind-map, pie, and other diagram types are
  left unchanged because horizontal or radial layout is part of their meaning.
- Add `%% reader-keep-horizontal %%` on its own line in a Mermaid block to
  keep one diagram horizontal on a legacy device.

Nested `subgraph` directions are intentionally preserved.

## Math usage

Inline formulas can use dollar or LaTeX delimiters:

```markdown
$y = \sum_{e=1}^{E} p_e f_e(x)$

\(y = \sum_{e=1}^{E} p_e f_e(x)\)
```

Display formulas can use either form:

```markdown
$$
y = \sum_{e=1}^{E} p_e f_e(x)
$$

\[
y = \sum_{e=1}^{E} p_e f_e(x)
\]
```

KaTeX, its auto-render helper, CSS, and fonts are embedded in the server
binary and loaded only when a page contains math. Rendering uses untrusted
mode and leaves the original formula readable if the browser cannot load the
renderer. Code spans and fenced code blocks are ignored.

## Quick start with Docker

```bash
cp config/deployment.env.example .env
cp config/runtime.env.example .runtime.env
# Set existing content/account paths in .env and private machine settings in .runtime.env.
docker compose up --build -d
```

Open `<SERVER_BASE_URL>` using the address configured for this deployment.

The single Compose template uses `.env` for deployment paths, image and port,
and `.runtime.env` for private application settings. The existing content and
management account mounts must exist; missing mounts are not created. NAS and
AWS containers use the same template with different settings. The native AWS
service deployment remains under `deploy/aws/`. Add Markdown files and an optional
`style.css` using the existing file manager.

To stop the service:

```bash
docker compose down
```

### Docker without Compose

```bash
docker build -t go-markdown-server-with-mermaid:local .
docker run --rm -p 8080:8080 \
  -v ./content:/content \
  go-markdown-server-with-mermaid:local
```

### Multi-platform image

Use Docker buildx when both `linux/amd64` and `linux/arm64` are needed:

```bash
docker buildx build --platform linux/amd64,linux/arm64 \
  -t your-user/go-markdown-server-with-mermaid:latest --push .
```

## Run with Go

Go 1.27 or later is required. The Docker build pins Go 1.27.5.

```bash
go run .
```

## Configuration

- `PORT` (default `8080`): HTTP listen port.
- `CONTENT_DIR` (default `./content`): persistent read/write document directory.
- `HTTP_SECURITY_HEADERS` (default enabled): `disable` turns headers off.
- `API_WRITE_TOKEN`: incoming machine token for publishing and sync endpoints.
- `MANAGEMENT_ACCOUNTS_FILE`: JSON account map containing bcrypt hashes.
- `READER_TIMEZONE` (default `Asia/Shanghai`): dates/display, independent of host.
- `READER_PUBLIC_HOME_URL`, `READER_LAN_HOME_URL`: optional HTTP(S) home links on
  the 404 page. Set deployment addresses in the private runtime file; source code
  has no NAS IP or cloud hostname. The current site's `/` link always works.
- `SYNC_ROLE` (`nas` / `aws`, default `nas`): same code, different replica role.
- `SYNC_STORAGE_ID`: pinned volume identity after one-shot initialization.
- `SYNC_AUTO_ON_WRITE=1`: asynchronously align NAS service changes, including
  changes discovered by the refresh button; no filesystem watcher.
- `SYNC_INTERVAL=2h`: initial periodic alignment during the remote online window,
  independent of nightly time. The GUI can override it without a restart; the
  override is persisted in `.sync-state.json`. Zero disables only periodic runs.
- The sync GUI also accepts an opening time and an optional closing time, for
  example 07:10 and 22:45 in Asia/Shanghai. Each has a persisted daily receipt;
  a restart does not repeat a completed job. Opening/event jobs retain trash;
  closing/manual full alignment clears only jointly acknowledged entries.
- Idle worker checks use metadata, not repeated filesystem scans. API/UI writes
  queue events immediately; direct filesystem changes do not trigger an event.
  Writes and actual synchronization still read files for revisions/checksums.
- For outgoing machine authentication and GUI nightly configuration, see
  [SYNC.md](SYNC.md). Private runtime files and state are excluded from Git/builds.

Example:

```bash
PORT=3000 CONTENT_DIR=/path/to/content go run .
```

## Writing Markdown through the API

Set a long, random `API_WRITE_TOKEN` to enable the two write endpoints. With
no token configured, the write API returns `503` and cannot change files.
For the public service, send the token as `X-API-Write-Token`; the
`Authorization` header is already used by the outer HTTP Basic Auth layer.
The service also accepts `Authorization: Bearer ...` for direct/internal use.
Do not put the token in a URL or commit it to this repository.

The `{filename}` part is a relative `.md` path under `CONTENT_DIR`, for example
`skill-compass.md` or `notes/today.md` when `notes/` already exists. Traversal
such as `../secret.md` remains rejected.

### Replace a complete document

`PUT /api/v1/documents/{filename}` replaces the file with the UTF-8 Markdown
in the request body. It writes a temporary file first and replaces the target
only after the complete write succeeds.

```bash
curl --fail-with-body -X PUT '<SERVER_BASE_URL>/api/v1/documents/notes/today.md' \
  -H 'X-API-Write-Token: YOUR_LONG_RANDOM_TOKEN' \
  -H 'Content-Type: text/markdown; charset=utf-8' \
  --data-binary @today.md
```

### Append a dated section

`POST /api/v1/documents/{filename}/append` preserves the existing file and
adds a new section in this form:

```markdown
## 2026-08-15 · Your title

Your content
```

```bash
curl --fail-with-body -X POST '<SERVER_BASE_URL>/api/v1/documents/notes/today.md/append' \
  -H 'X-API-Write-Token: YOUR_LONG_RANDOM_TOKEN' \
  -H 'Content-Type: application/json' \
  --data '{"title":"Today’s notes","content":"The new Markdown text."}'
```

Writes return ETag. Optional `If-None-Match: *`, `If-Match` and `X-Operation-ID`
protect creation, version checks and retries. See [SYNC_API.md](SYNC_API.md).

Replace `<SERVER_BASE_URL>` and token placeholders with runtime configuration;
never commit credentials. Create `notes/` first. Missing parents return 404,
invalid paths 400, missing/wrong tokens 401, and mismatched versions 412. Read
back `/raw/notes/today.md` to verify the saved Markdown. A successful NAS write
queues synchronization; the sync page reports whether cloud alignment completed.

Each request is limited to 2 MiB. `POST /append` accepts only `title` and
`content`, and the server serializes writes so two simultaneous requests do
not interleave their content.

## Routes

- `/` serves `content/index.md`
- `/about` and `/about.md` serve `content/about.md`
- `/docs/` serves `content/docs/index.md`
- `/style.css` serves a custom `content/style.css` when present, otherwise the
  single default stylesheet embedded from `web/reader-default.css`
- versioned `/assets/` URLs serve the Mermaid files and compatibility loader
  embedded in the Go binary
- `PUT /api/v1/documents/{filename}` replaces one Markdown document when
  `API_WRITE_TOKEN` is configured
- `POST /api/v1/documents/{filename}/append` appends a dated Markdown section
  when `API_WRITE_TOKEN` is configured

Each reading page lists the current directory's files, newest modification first,
followed by folders. A folder's children appear after opening it. `index.md` is
shown as `Home`; Markdown items show their filename and first `#` heading with
compact modification time. The original title styling is retained. The top bar
has jump-to-content, refresh and upload, and each item has delete-to-trash.
Standalone images have shareable reading pages; `/raw/{path}` serves image bytes.
Management pages provide upload, folder creation, trash/restore and sync settings.

### Trusted LAN management

Browser management requires the configured account by default. For a standalone
NAS LAN deployment, set `MANAGEMENT_TRUSTED_NETWORKS` to a comma-separated list of
private or loopback CIDRs, for example
`<LAN_CIDR>,<LOOPBACK_CIDR>`. Replace these placeholders with the intended private
network ranges. Matching clients can upload, delete, restore,
refresh and manage synchronization without signing in. CSRF and same-origin
checks still apply. Keep this setting empty on public/AWS deployments.

The policy checks the direct TCP peer, never `X-Forwarded-For` or `Forwarded`.
Use the NAS's private IP URL (or localhost); foreign/public Host names do not
receive the exemption, preventing browser DNS rebinding into management actions.
Do not trust a public-facing reverse proxy through this setting. If local host
requests arrive through Docker's bridge gateway, its exact private `/32` may be
added for that standalone NAS. Nonmatching clients retain the existing account
requirement; without configured accounts, their management requests stay disabled.
Invalid or public CIDRs are rejected at startup.

This option does not exempt `/api/v1/documents/` or `/api/v1/sync/` from the API
write token, does not change outgoing Basic/token machine authentication, and
does not bypass the deployment HTTP Basic or CloudFront origin guard.

The publishing API accepts paths such as `progress/report.md`. The parent must
already exist. Absolute paths, traversal, hidden/reserved paths and symlinks are
rejected; root filenames still work. PUT, append, revision conditions, operation
receipts and the write token apply equally to root and nested documents.

Unknown document routes return HTTP 404 after checking the corresponding `.md`
filename. A small navigation page offers the current homepage and any configured
public/LAN home links; it does not silently render another article or auto-redirect.
API and raw-file errors retain their existing response formats. An empty content directory shows an empty file list; the server does
not create a welcome article. An optional example lives in `examples/welcome.md`.

## Personal Via script library

`/__scripts/` lists top-level `.js` files in the configured directory (default
`content/js_backup`), plus a small reader injection probe. Userscript metadata supplies names, versions, website
rules and grants. Maintain files through the existing NAS file manager. The
reading toolbar and `/__diag/` link to the library; article title styling stays
unchanged. The library does not execute stored script bodies.
The compact table at the top links directly to each script's details, installation
and test page; each detail card links back to the table. Search/category filters
apply to both views so small-screen users need fewer page turns.

The overview, detail cards and test pages can move a library source file into the
existing application trash, where it can be restored. Deletion requires management
authorization, CSRF and the current source checksum; the built-in probe cannot be
deleted. Each entry shows its actual relative storage path. Configuration stores
directory/category settings, while independent `.js` files store script bodies.
Installed device copies remain under Via's control. The uninstall guide points to
Via's Settings → Scripts; no unverified internal navigation scheme is used.

Put `.script-library.json` in the persistent content directory to select a script
directory and override categories and optional DOM markers by exact filename. It is reread on each request;
editing it through the NAS file manager needs only a page refresh. See
[`config/script-library.example.json`](config/script-library.example.json).
Without an override, `@category:zh-CN` or `@category` supplies the category; an
undeclared category defaults to reading. The category filter follows the catalog.
Invalid configuration is reported rather than silently switching directories.
Marker `selectors` must all match an element. Optional `attribute` and `value`
must match on each selected element. These are DOM checks, not JavaScript code;
stored scripts are never executed by the library. Without a marker, testing stays
manual. Renamed script files should update their configuration keys. Invalid CSS
selectors are reported on the test page without claiming that installation failed.
The script test page and device diagnostics share one ES5 capability collector.
The built-in probe's match rule is generated from the current reader URL, so no
personal NAS IP or public domain is compiled into its source. Installing it from
a different reader host gives a rule for that host.

First-party scripts/styles use content-revision query strings plus `no-cache`
and strong ETags. Changed pages obtain current resources even if a previous fixed
URL was cached as immutable; unchanged resources can return 304. Fixed-version
third-party libraries retain long-lived caching. Only the current implementation
is served at each route.

Install links end in `.user.js` so Via can offer its native install confirmation.
If a Via version displays source instead, the same URL can be imported through
its script settings. Native installation must be checked on the actual Android
device; opening a link is not reported as successful installation. Source is
served as exact UTF-8 plain text with `nosniff`, and symlink paths are rejected.

Each script has a long-reading test page with manual instructions, API availability
checks, an optional DOM marker and links to the full diagnostics. User-confirmed
results are saved in `.script-tests.json` (up to 100 entries), including device
label, script version/hash and optional WebView version. The hidden store survives
container recreation and is not an article or synchronized document. Writes use
the existing management authorization and CSRF checks; corrupt history is not
overwritten. No GPS, camera, microphone or browser account data is collected.

This first version uses scripts present on the current service. Existing document
sync does not include `.js`; enabling the same catalog on the AWS replica requires
separate resource/sync support rather than assuming NAS scripts are already there.

## Folder visibility filter

With `FOLDER_FILTER` unset, directory navigation uses the list in
`config/folder-filter-default.txt`: `js_backup`, `images`, and `lost+found`.
Set `FOLDER_FILTER=archive,drafts` to replace that complete ordinary-folder list;
names are literal, case-sensitive basenames and apply at every directory level.
Set `FOLDER_FILTER=` to show all ordinary folders. Dot-prefixed folders remain
hidden in all cases. Restart the application after changing this setting.

The filter changes directory listings only. It does not delete files, block
direct article/image links or remove image resources from synchronization. A
file such as `images.md` stays visible. Dot-prefixed internal state remains
protected by the existing path checks and is not synchronized.

## Browser diagnostics

`/__diag/` is a self-contained browser capability probe for troubleshooting
devices that show Mermaid or formula source instead of rendered output. It
tests progressively newer JavaScript syntax, same-origin asset access, basic
SVG, Mermaid rendering, the production Mermaid fallback, and KaTeX inline and
display formulas. Results are posted back to the server and kept in an
in-memory queue of at most 50 reports; restarting the process clears it.

The diagnostic first loads its rendering scripts and styles, with a separate
five-minute preparation limit and a two-minute limit per asset. Only after
preparation settles does the 120-second rendering deadline begin. The page
shows a download-complete indicator; JSON reports expose
`resources.downloadComplete`, `resources.settled`, per-resource status and
separate download/render durations. Failed downloads are reported as resource
failures. KaTeX tests run independently of Mermaid, and production initializers
wait for the diagnostic to explicitly start them. Ordinary reader pages still
initialize automatically.

The diagnostic sequencing regression checks run with Node.js:
`node web/diagnostic-bootstrap.test.cjs`.

Use an explicit role in the URL when comparing devices:

- `/__diag/?role=reader_builtin`
- `/__diag/?role=reader_via`
- `/__diag/?role=phone_via`
- `/__diag/?role=desktop`

The latest reports are available as JSON at `/__diag/reports`. The probe does
not request geolocation, camera, microphone, files, or account access. It does
record the browser user-agent because the WebView/Chromium version is directly
relevant to Mermaid compatibility.

## Security notes

- Mermaid uses `securityLevel: "strict"`.
- KaTeX uses `trust: false` and does not enable URL or HTML-producing commands.
- Mermaid JavaScript and CSS are served from the same origin, which works with
  the default `script-src 'self'` Content Security Policy.
- No inline JavaScript or third-party CDN is used.
- The Markdown renderer allows raw HTML and does not sanitize untrusted input.
  Only serve trusted Markdown, or add an HTML sanitizer before exposing
  user-supplied content.
- Very large or deliberately complex diagrams can consume significant browser
  CPU and memory.

## Project structure

```text
go-markdown-server-with-mermaid/
├── main.go
├── main_test.go
├── go.mod
├── Dockerfile
├── docker-compose.yml
├── examples/welcome.md # Optional example, never created automatically
├── config/script-library.example.json
├── web/
│   ├── reader-default.css
│   ├── mermaid-11.16.0.min.js
│   ├── mermaid-10.9.6.min.js
│   ├── mermaid-modern-syntax-probe.js
│   ├── mermaid-loader.js
│   ├── mermaid-init.js
│   ├── mermaid.css
│   ├── katex-init.js
│   ├── katex-reader.css
│   └── katex-0.16.47/
├── testdata/browser/    # Valid and invalid diagrams for browser testing
└── third_party/mermaid/LICENSE
```

## Development and tests

```bash
go test ./...
go build ./...
```

The tests verify conditional asset loading, embedded asset responses, caching,
404 behavior, and compatibility with the default Content Security Policy.

When updating Mermaid, replace the versioned bundle, update the corresponding
paths in the compatibility loader, update the third-party license if necessary,
and run both the Go tests and real-browser rendering tests for a modern browser
and Chromium 83.

## Licenses

The server is distributed under the MIT License in [`LICENSE`](LICENSE).
The embedded Mermaid and KaTeX distributions are also MIT-licensed; their
licenses are kept under [`third_party/`](third_party/).
