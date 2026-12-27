# Sync protocol v1

This is the interface contract for the independent AWS service and its existing
HTTPS machine-auth proxy. The simplest compatible replica
is this application with `SYNC_ROLE=aws` and its own persistent content mount.

## Authentication and transport

All endpoints below require `X-API-Write-Token` (or the existing internal Bearer
alternative) at the Go origin. The NAS additionally sends Basic authentication
in `Authorization` to the outer proxy. No cookies or interactive SSO are used.
Forward query strings, request/response bodies, content type, `X-Blob-Size`, ETag,
and status codes. Do not cache sync responses. The client rejects redirects and
requires valid HTTPS certificates.

Manifests and JSON commands are capped at 2 MiB on ingestion; the client accepts
responses up to 4 MiB. Files are capped at 20 MiB. Blob chunks are at most 1 MiB,
to bound each transfer and make interrupted uploads resumable. The transport
ceiling does not change the smaller browser-upload limits. A future large collection may require manifest pagination; this
version targets small personal Markdown collections.

## File metadata

A manifest has `protocol:1`, `node` (unique 48-character hex ID), `role` (`nas` or
`aws`), monotonic local `cursor`, and `items`. Each item has:

- `id`: stable 48-character hex file/folder ID.
- `path`: UTF-8 relative path with `/` separators; never an absolute path,
  `..`, encoded traversal, hidden segments or a symlink target.
- `kind`: `file` or `directory`.
- `revision`: opaque 48-character hex revision, different after any recorded
  state change. Do not compare revision strings or timestamps by magnitude.
- `hash`: SHA-256 hex of file bytes; absent for directories.
- `size`: file bytes; directories use zero.
- `deleted`: tombstone state.
- `updatedUtc`: UTC RFC3339 timestamp for diagnostics only.

Internal filesystem signatures are not included in manifests. The content hash
allows verification and snapshots; it does not replace revisions or the shared
baseline. `style.css`, service metadata, unsupported files and symbolic links
are excluded from document sync. Deploy custom styling with the application or
copy it separately when seeding AWS.

## Endpoints

`GET /api/v1/sync/info` and `GET /api/v1/sync/manifest` return the manifest described
above. API/UI writes and startup scan update it. Direct filesystem edits require
management refresh or the NAS manual/nightly scan; no file watcher is installed.

`GET /api/v1/sync/blobs/{sha256}?offset=0&limit=1048576` returns raw bytes from an
immutable snapshot and the total `X-Blob-Size`. Continue until that total is
received; verify SHA-256. The final chunk can be smaller, including an empty file.

`PUT /api/v1/sync/blobs/{sha256}?offset=0&size={total}` sends raw bytes, starting at
zero and continuing in order. JSON response is `{"received":N}`. Identical retry
chunks are accepted; differing overlaps/gaps return 409. Completion validates the
hash before making the snapshot available for apply. Uploading a blob does not
publish an article.

`POST /api/v1/sync/apply` accepts JSON with `operation`, `expectedRevision`, optional
`oldId`, and `item`:

- `operation`: deterministic idempotency key for this target/version, max 180
  characters. Repeating the exact command returns its recorded result.
- `expectedRevision`: target revision from the batch manifest, or empty if its
  stable ID does not yet exist. Changed state returns 409.
- `oldId`: only for associating identical initial copies under different IDs;
  requires the expected old revision and identical path/content/deletion state.
- `item`: desired complete metadata. All required file snapshots must already
  be staged. UTF-8 text and image MIME are checked. Apply is an atomic upsert or
  move to service trash, never an append.

`requestHash` is an optional SHA-256 receipt key used by this server's legacy
PUT/append handler; normal sync clients omit it. The server fingerprints omitted
commands itself and refuses an operation key reused with another command.

Apply returns the resulting item or a recorded `{id,revision}` replay result.
Folder deletion/rename requires its old directory to be empty. Image deletion
requires no live Markdown references. These safety conflicts return 409 and
preserve content. Storage/scan/staging errors fail the task for retry.

`POST /api/v1/sync/ack` accepts `{batch,peer,items}` after content verification:

- `batch`: unique 48-character hex batch ID.
- `peer`: other node's ID.
- `items`: exact successfully aligned revisions, excluding conflicts.

The server persists the peer baseline and immutable acknowledgment receipt.
Repeating the same acknowledgment is safe; changing that batch's content is 409.
The NAS persists its own matching acknowledgment before any cleanup.

`POST /api/v1/sync/cleanup` accepts the same `{batch,peer,items}` (or a subset).
Only revisions in that peer's persisted acknowledgment are eligible. A trash
entry is removed only when every associated ID/revision still equals both the
current state and the acknowledged list. New changes/conflicts/unrelated trash
are retained. Response is `{"removed":N}`. This never clears fnOS system trash,
other apps, tombstones or receipts. Only unreferenced snapshots older than seven
days may be collected under the conservative guards documented in SYNC.md.

JSON routes return `application/json`; malformed requests are 400, missing
machine authentication 401, version/safety conflicts 409, and unavailable state
503. Unsupported methods are 405. Blob/storage failures may return 500/404;
the client treats these as failed jobs rather than deletion signals.

## Existing publishing API

Keep `PUT /api/v1/documents/{path}.md` and
`POST /api/v1/documents/{path}.md/append` with their original UTF-8 body and
`{title,content}` JSON formats. They now record revisions/tombstones/snapshots and
return ETag. Relative Markdown paths may include existing directories. Absolute,
traversal, hidden/reserved and symlink paths are rejected. Images/resources use
the sync/blob protocol or the existing upload GUI.

`If-None-Match:*` prevents PUT overwrites. `If-Match` protects an expected ETag
revision (412 on mismatch). Optional `X-Operation-ID` (max 128 characters) makes
PUT/append retries safe across restart; repeated requests must have byte-identical
bodies. Receipt replay occurs before the old precondition is rechecked. A caller
without an operation ID retains the previous append behavior; it must not retry
an uncertain append automatically. Synchronization itself always uses apply,
never the append endpoint.

## Batch order and recovery

1. Validate both persistent mounts/state; freeze both manifests and baselines.
2. Detect conflicts/deletion/restoration before publishing old copies.
3. Transfer directories and resource snapshots, then document versions.
4. Apply using target revision checks and deterministic operation receipts.
5. Persist each completed action; unfinished progress resumes after failure.
6. Acknowledge matching revisions on both sides, then exact batch cleanup.

Writes arriving after the frozen manifests remain new revisions for the next
batch. Timezone differences cannot choose a winner. Initial sync merges lists
and reports path conflicts; run preview before first alignment. Different IDs at
the same path, including a live copy opposite a tombstone, remain conflicts until
explicitly resolved. Identical resolved copies can adopt one identity; only the
exact current trash revision is reassociated, preserving older records. Self-proxy node
or a non-`aws` remote role is rejected. The protocol must target independent AWS
storage before NAS-offline reading can work.
