# NAS / AWS document synchronization

NAS and the cloud replica use compatible builds of this application. The NAS
actively calls the independent replica over HTTPS; the replica does not fetch
files from the home network. AWS deployment configuration and protection code
are isolated under `deploy/aws/`; the synchronization protocol stays in the
application.

## Reading and managing documents

The reading layout, title list, jump-to-content, uploads, image pages, folders,
delete-to-trash and restore are retained. There is no online text editor.

Add or edit files using fnOS as before. Click **刷新**, to the left of **上传文件**,
to scan local changes. Authenticated management actions and legacy PUT/append
writes also record their resulting versions. Set `SYNC_AUTO_ON_WRITE=1` on NAS to
queue successful upload, PUT/append, deletion, restoration and directory changes
for asynchronous alignment. Clicking refresh queues changes found through fnOS.
There is no filesystem watcher. Periodic and nightly alignments scan again, so an
edit is still found if refresh was forgotten.

Set `SYNC_INTERVAL=2h` for alignment every two hours while the configured cloud
window is online. The first periodic interval starts when enabled; a successful
alignment restarts its timer. Retain the independent 21:30 nightly setting in the
GUI. The GUI interval field overrides the initial environment setting and persists
in `.sync-state.json`; zero disables periodic alignment while keeping write-triggered
and nightly jobs independently configured. Saving a changed interval starts a new
timer without restarting the container. Automatic operations never wait for cloud completion before returning the
local result. Queued generations survive restart; writes arriving during a batch
remain pending for the next one. Cloud failures honor backoff and Retry-After.
Daytime event/periodic alignment acknowledges revisions but retains trash. Nightly
alignment and the explicit manual alignment clear only jointly confirmed entries.

**同步设置** provides preview, manual alignment, last successful run, estimated next
automatic run, pending count, conflict count, a periodic interval, and an optional
nightly time and IANA timezone. Status labels are Chinese; displayed timestamps
use the configured timezone while stored timestamps remain UTC. The nightly default
is disabled, with no chosen time and `Asia/Shanghai` as its timezone. A failed
nightly task honors Retry-After (five-minute backoff when absent), persists its
next attempt, and waits for the configured remote online window. Manual and nightly jobs share a
mutex. One server process must own each content volume; do not run replicas on
the same JSON state file.

For two fixed alignments, set opening time 07:10, closing time 22:45, timezone
Asia/Shanghai, and periodic interval 0 in the GUI. With the 07:00–23:00 cloud
window and ten-minute startup delay, these run after startup and before shutdown.
Opening and closing have separate persisted day/attempt receipts. A newly enabled
opening time already passed today starts tomorrow; failures retry within the online
window, and unfinished work survives restart. Opening jobs retain trash; closing
jobs perform the existing confirmed cleanup. API/UI write events remain enabled
independently of those clocks. No file watcher or idle filesystem scan is added;
direct fnOS changes may be discovered by a later explicit or scheduled alignment.

## Persistent files, without a database

The content volume contains hidden metadata which is not exposed by reading or
raw-file routes:

- `.sync-state.json` and `.sync-state.json.bak`: node identity, stable file IDs,
  random revisions, per-peer baselines, tombstones, operation receipts, batch
  acknowledgments, unfinished progress and GUI settings.
- `.sync-root-id`: volume identity; pin it in `SYNC_STORAGE_ID` after bootstrap.
- `.sync-blobs/`: immutable checksummed file snapshots for retries and conflicts.
- `.sync-incoming/`: temporary chunk uploads.
- `.sync-conflicts/`: preserved remote conflict versions. Local conflict content
  remains at its original path or in the existing service trash.
- `.trash/`: existing document-service trash, including version associations.

Keep these directories on persistent storage and back them up with documents.
They contain no authentication values. Successful acknowledged cleanup can collect snapshots older than seven days
only when they are unreferenced by live files and peer/backup baselines, and
there is no unfinished work, trash, conflict or incoming upload. Tombstones and
idempotency receipts remain; trash cleanup must not erase recovery metadata. State writes use a temporary file, fsync and atomic rename.

Initialize NAS and AWS independently. When copying existing articles to AWS,
copy article/resource files and `style.css`, **not NAS node metadata**. The initial
merge can associate identical same-path files with the same stable ID. Different
content at the same path is a conflict, not an overwrite.

For an established volume, a missing identity or unreadable scan fails the job;
it does not mean an empty directory. Lost/corrupt state requires restoring its
backup. Never delete the JSON files to resolve a conflict.

## Configuration

Use `docker-compose.yml` with a private `.runtime.env` and an existing
content directory. The image and configuration are shared; roles differ:

- `SYNC_ROLE=nas`: enables the active manual/nightly client.
- `SYNC_AUTO_ON_WRITE=1`: queue local service writes; defaults off and only applies
  to NAS. It never queues writes received through the peer's sync apply API.
- `SYNC_INTERVAL=2h`: periodic alignment while the remote is online; unset/`0`
  disables it. Valid intervals are between one minute and 24 hours.
- `SYNC_ROLE=aws`: independent cloud document service and authenticated sync API;
  its internal scheduler does not run.
- `READER_TIMEZONE=Asia/Shanghai`: article date/display timezone, independent of
  the host. All synchronization timestamps are UTC. Versions/baselines decide
  conflicts, never which machine has the later clock.
- `SYNC_STORAGE_ID`: expected `.sync-root-id` value for this volume.
- `API_WRITE_TOKEN`: incoming API token. All new sync endpoints require it.
- `MANAGEMENT_ACCOUNTS_FILE`: existing bcrypt-account JSON for GUI management.
- `SYNC_REMOTE_URL`: NAS-only HTTPS base URL of the independent AWS service.
- `BASIC_USER`, `BASIC_PASSWORD`, `WRITE_TOKEN`: NAS-only outgoing machine
  credentials, loaded at runtime. `WRITE_TOKEN` must match the remote incoming
  API token. Do not put these values in a browser, Git, command arguments or logs.
- `SYNC_INIT_ONLY=1`: one-shot state initialization/validation, followed by exit;
  remove it from the normal running service configuration.

Bootstrap once against the actual persistent content directory before pinning
its identity. Do not leave `SYNC_INIT_ONLY` in the production environment. A new
empty volume starts with an empty file list. The server never creates a sample
article, including after deliberate deletions. Default styling is embedded and
does not need to be written into the document volume.

Do not enable nightly work until AWS really stores its own documents. A
CloudFront URL still forwarding to NAS fails the peer node/role checks. Start
with **预览同步**, inspect any path conflicts, then **立即对齐**; choose a nightly time
in the GUI only after testing. The NAS needs outbound HTTPS only.

## Conflict and deletion rules

Each successful batch is based on both manifests and their previous common
revisions. Changes on only one side propagate; independent creations merge.
Both sides changing the same document, deletion versus new editing/restoration,
or distinct identities colliding at a path preserve content and report conflicts.
Resolve using the existing upload/overwrite/delete/restore UI or fnOS, then
preview again. The client accepts two identical resulting versions as a resolved
state. It never appends content as a synchronization operation.

Native same-filesystem renames are recognized using inode identity at scan time.
Copy-and-delete renames or several transient fnOS actions between scans cannot
always be reconstructed; resulting files are retained and conflicting paths are
reported. A transient create-and-delete before the first scan has no effective
article to synchronize. This is the deliberate tradeoff of manual scanning.

Resources are transferred before referencing article versions; relative paths
and directory structure are kept. A resource still referenced by a live Markdown
article cannot be deleted by sync. Nonempty directories cannot be removed by a
frozen batch, so new children are preserved. Only trash entries whose exact
revisions appear in the acknowledged batch on both sides are cleaned. A new edit
or deletion during a job belongs to the next batch. Tombstones survive cleanup,
preventing an old file from silently resurrecting a deleted article.

Interrupted jobs persist each operation and resume unfinished work. An optional
`X-Operation-ID` on legacy PUT/append makes their retries idempotent, including
across process restart. Reuse that ID only for the exact same request body.

## Proxy and machine authentication

The NAS client does not use browser cookies or AWS CLI SSO. The front proxy must
forward methods, bodies, query strings, Basic authentication and the API write
token for `/api/v1/sync/*` and `/api/v1/documents/*`, without login redirects or
response caching. The current deployment adds a separate origin identity header
automatically; it is not a credential that the NAS needs to obtain or send.

Use an online synchronization time for a scheduled replica. The current service
is available 07:00-23:00 in Asia/Shanghai; 21:30 is the recommended NAS schedule.
A scheduled-shutdown 503 is an unavailable peer, never an empty manifest or a
delete instruction. The basic scheduler retries failures every five minutes;
The NAS client defers a scheduled-shutdown retry until the next online window,
respecting Retry-After. Configure `SYNC_REMOTE_OPEN=08:00`,
`SYNC_REMOTE_CLOSE=22:00`, `SYNC_REMOTE_TIMEZONE=Asia/Shanghai`, and
`SYNC_REMOTE_READY_DELAY=10m` for the current replica. Without an explicit window,
other deployments retain always-online behavior. A morning retry completes the
previous night without skipping the coming evening. Manual/preview errors never
turn an unavailable peer into an empty manifest; preview failures do not authorize
a background publishing retry. See `deploy/aws/NAS-HANDOFF.md` for the
NAS agent's integration and acceptance tasks.

## Validation

Tests use isolated temporary documents and a TLS mock AWS service. They cover
bidirectional creation/update/image transfer, both deletion directions, exact
trash cleanup, concurrent edits, deletion versus editing, interrupted batches,
next-batch writes, Chinese renames, dry-run, authentication, unsafe paths, version
checks, state restart/backup, missing volume identity, shared images, timezone,
operation-ID retries and interrupted filesystem replacement recovery.

Actual AWS/NAS-offline/CloudFront-login acceptance must be run against the AWS
agent's independent backend; a TLS test peer is not an AWS migration.
