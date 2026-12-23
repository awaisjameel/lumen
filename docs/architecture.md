# Architecture and design decisions

This is the implemented layout and the decisions that differ from the original
plan. [CONVENTIONS.md](../CONVENTIONS.md) defines coding and contract rules;
[Development](development.md) owns setup and command recipes.

## Repository layout

```text
main.go              wiring: single-instance hand-over, paths, logging, store, AI, indexer, services, window
cmd/lumen-launcher   the stable Lumen.exe the installer creates; selects the installed runtime generation
cmd/lumen-update     the update helper: activates a prepared runtime, never touches the library
cmd/lumen-trust      offline release tool: role keys and a quorum-signed update root
cmd/lumen-feed       release tool: prepares authenticated update metadata locally, never publishes
internal/core        domain and wire types, paths, the format catalogue, the wall-clock date convention, case folding, name order, preferences
internal/store       SQLite schema (migrations/), all queries, job queue, tags, embeddings, kept counts
internal/scanner     folder walk, hashing, Windows folder watcher
internal/media       EXIF, filename dates, decoders, thumbnails and their cache, perceptual hash, rendering
internal/media/vips  the libvips calls (cgo), one C function per job
internal/media/wic   Windows Imaging Component decoding (HEIC)
internal/compress    verified lossless candidates, durable compression coordination and restoration
internal/ai          ONNX Runtime sessions, SigLIP 2 image/text encoders, tokenizer, face detection/alignment/recognition, OCR
internal/search      in-memory int8 vector index, search, Things vocabulary and tagging
internal/people      face clustering (incremental, constrained by the user's corrections), names in searches
internal/places      offline reverse geocoding: the bundled GeoNames cities (cities.tsv.gz)
internal/index       background pipeline: scan loop, stage workers (OCR, XMP export, cache eviction too), model loading, CPU budget, politeness, events
internal/fileops     every change to files in the user's folders: Recycle Bin, organise plans and journalled moves, sidecars
internal/update      updater policy, authenticated discovery and delivery, staging, activation and recovery (inert without release trust)
internal/diag        crash reports, the problem report, the PC's description, Lumen's version
internal/signin      Windows sign-in check for a forgotten PIN (Windows Hello, or the account password)
internal/xmp         the XMP sidecar packet (pure Go)
internal/parallel    the worker pool loops run on
internal/testenv     finds deps/runtime for tests, skipping cleanly without it
native/lumen-raw     the camera RAW worker (C++, LibRaw linked statically); scripts/deps.sh builds it into deps/runtime
services/            Wails services (Library, Search, People, Media, System, Compression, Update), the block gate, the loopback video server, error codes
frontend/src/bridge  the only place the UI calls the engine
frontend/src/design  design tokens (tokens.css), the icon manifest, how the appearance preferences are applied
frontend/src/shared  compositions (Page, PageHeader, FeatureState, CollectionCard, MediaTile, SelectionDock…), preferences, commands, shortcuts, overlays, notifications, i18n
frontend/src/app     the shell: navigation, global overlays, command palette, shortcut reference; a development-only component showcase
frontend/src/{library,search,media}   timeline, viewer, search, file tools and filmstrip
frontend/src/{people,things,places,events,albums}   the collections
frontend/src/{duplicates,compression,trash,organise}   the tools
frontend/src/{settings,onboarding,about,updates}   Settings, first run, About Lumen and crash notice, application updates
e2e/                 end-to-end suites on the built app, their fixture generators, installer acceptance, perf scripts and the screenshot capture (e2e/docs)
scripts/             deps.sh and its parts, prepare_models.py, env.sh, lint.sh, bench.sh, version.sh, the hook checks, notices.py, installer and update payloads, release.ps1, data builders
.github/             CI and release workflows, and the shared toolchain set-up they use
.githooks/           commit-msg, pre-commit and pre-push (scripts/install-hooks.sh turns them on)
build/               Wails build config (config.yml holds the version), icons, the NSIS installer in build/windows/nsis
docs/                the feature tour, beta guide, production signing, branding, GeoNames provenance, the original plan, the screenshots and their capture; docs/README.md maps them; docs/history holds the dated records
spikes/              Phase 0 experiments and later feasibility probes (own Go module; models in spikes/.cache)
```

## How it works

**Indexing.** Files are identified by an xxh3-128 hash of their contents (files over 64 MB hash their size and three 4 MB windows). Each asset goes through metadata, thumbnails (256 and 1024 px, plus a 64-bit perceptual hash), the image embedding, faces, text recognition and XMP export, through a durable job queue in SQLite: newest first, on-screen days first, resumed after a crash. Changing what a stage produces bumps its version, which re-runs only that stage. Indexing runs below normal priority on half the processor's threads by default, rests the GPU a third of the time, and waits on battery, behind a game or full-screen video, and while other programs keep the processor busy.

For a watched folder change the scanner looks up the folder's descendants
in the folded path index. This keeps the lookup local to the folder even
when its name contains non-ASCII letters. Full scans read by source.
The scanner reuses each hash worker's buffer for whole files and sampled
windows. Within the CPU budget it uses up to eight readers on a drive
without a seek penalty and up to four if the drive cannot say. A drive
that seeks or an unreadable budget leaves it with one reader.

The thumbnail stage reserves a bounded slot before decoding pixels
for faces and offers them after the thumbnail write succeeds. Photos and
video frames share the image encoder one batch run at a time: inputs are
prepared and frames decoded without holding it, so the two stages' runs take
turns. The video stage takes the face models for one video at a time, so a
photo batch waits for at most one video. A model's turn is always taken
before the CPU threads its work needs. New SigLIP
bundles describe both towers' input and output names in their manifest,
so the engine can open the actual session directly. Older bundles discover
their names from the graph.

Face detection and OCR resize RGB pixels directly into the models' planar
BGR inputs. They round to bytes before converting to each model's scale.
Text lines use the original image's row stride and the line's own edges,
so neither cropping nor resizing needs a temporary image.
The OCR stage checks eligible batches in the
reader pool and uses the writer to recheck and remove stale jobs.

**Misnamed photos.** The extension says whether a file is media, and the first bytes say which decoder reads a photo (`contentFamily` in `internal/media`): a JPEG saved as `.heic` or a JPEG XL named `.jpg` is read as what it is. Camera RAW is believed by name, because it is a TIFF inside. Photos indexed before this are read again only where the name had chosen the wrong decoder.

Photo metadata and inspection reuse the handle that identified the format
when reading headers and EXIF. Specialised decoders and libvips still open
the file when their own metadata is needed.

**Damaged cache files.** A thumbnail or viewing copy that a power cut left empty or zeroed counts as missing and is made again from the original.

**Missing thumbnails.** A thumbnail the cache does not hold is made when a page
asks for it. Full-size originals are decoded a few at a time (`rebuildLimit` in
`internal/media/cache.go`: half the CPU budget, at most four), so a page of
missing covers cannot take every core and gigabytes of memory. A request the
page abandons gives up its place in the queue.

**Viewing copies.** A cache hit validates the JPEG header and opens the same
file for serving or export. Hits do not take the render worker's turn. A
miss rechecks the current source and cached copy after admission. The
worker and cache mutations stay serialised. Publishing tracks the bytes
written, and eviction measures the directory and removes the oldest copies
when space is needed. An open copy remains readable during eviction or
clearing. Media admission checks current visibility independently of cache
state. The viewer reads one bounded neighbourhood for navigation, the
filmstrip and comparison, and retires it immediately on a privacy change.

**Dates.** EXIF dates have no time zone, so every date is stored as "wall-clock seconds": the camera's clock time encoded as UTC (`core.WallClock`). The UI formats everything in UTC, so a photo taken at 23:30 stays on its own day.

**Tags.** A Thing applies to a photo when SigLIP's probability for its best prompt passes the confidence setting (default 0.02; scores from 0.002 up are stored, so the slider needs no re-scan). Generic concepts rarely pass on probability alone, because SigLIP learned from specific web captions, so ten broad kinds of photo are also assigned by best fit. On one real library this found 94% of the people photos, against 16% on probability alone. Prompts were chosen by measuring them on that library.

On startup the search engine prepares Thing prompts for indexing. Existing
photo and video vectors stay in SQLite until search is focused or requested,
or a new Thing needs to score existing assets. An upgrade or interrupted
Thing can use a temporary snapshot to finish re-tagging before the embedding
stage starts. Embedding commits save to SQLite and update the search snapshot
while one is in use. Loading and commits share one lock, so an arriving batch
is covered on either side of the snapshot. Five minutes without search or
re-scoring releases the in-memory vectors, which can be loaded again from the
same durable data.

Search ranks each video once using its best sampled moment. Photos and
videos share the same score and asset ID order, with the first sampled
moment winning ties within a video. Broad searches scan packed vectors.
Selective people searches look up only the eligible IDs returned by the
store. Workers check cancellation while scanning and keep only their best
candidates. OCR checks the selected document IDs before hydrating assets and
keeps its text-first ordering. Pending counters use the kept count when one
stage has work and count distinct visible assets when stages overlap.

Single and bulk manual tagging share a post-commit outcome policy: an OCR
scheduling failure cannot change a committed annotation into a failed edit.
The indexer serialises OCR scheduling with opt-in changes and owns one
coalesced recovery loop. It reconciles saved eligibility at startup and retries
database failures every five seconds until recovery or shutdown. Healthy idle
libraries perform no periodic scheduling query. Recovery applies current store
eligibility and settings, never replays annotations, and hands actual work to
the existing durable OCR jobs. Optional progress feedback distinguishes pending
scheduling recovery from a counted stage job; pause still controls processing.

**Application navigation.** `shared/navigation/contract.ts` owns registration
identities, path shapes, query/parameter codecs, timeline metadata and parent
groups. Root `router.ts` binds every production view exhaustively, keeps the
Library eager, loads other views lazily, and excludes Showcase in production.
The shared navigation provider wraps Vue Router; links, buttons and menus expose
only typed destinations. Validated reads are discriminated by identity before
forming engine scopes. Malformed identifiers render a generic unavailable
state instead of a whole-library request; valid missing/blocked entities retain
their engine checks. Incoming settings aliases normalise with replace, and an
unknown path retains the deliberate Library fallback.

Vite derives the embedded `navigation.json` path-shape manifest from that same
contract. The Go SPA handler uses it to serve malformed dotted IDs to the
frontend validator while leaving real files and development modules alone.
Production component tests share these registration records through isolated
memory histories. AST lint, positive/negative Vue/TypeScript compilation and
mutation checks prevent bypasses and drift. Navigation diagnostics contain a
fixed message, never a private URL or query. Each new frontend lifetime first
closes the previous PIN session, including a hard reload that bypasses Vue
unmount hooks. Existing preferences, commands,
notifications, overlays, selection, scroll and PIN owners remain responsible
for their state. See [the navigation guide](navigation-contract.md).

**Smart-album previews.** `Store.PreviewAlbum` evaluates the same validated
`albumFilter` as saved smart albums. Reference visibility, exact count and the
newest three grid items share one read-only snapshot. The thin service applies
the current tag confidence, and the bridge normalises the generated result.
The editor debounces and cancels these bounded reads, rejects superseded
results, and clears samples before privacy refreshes or failed reads. It never
counts or filters timeline days itself. Preview retry does not save an album
or replace the editor's draft.

**Album list.** The store groups visible manual memberships in one query.
Counts include assets awaiting thumbnails. The cover comes from the newest
thumbnailed timestamp, with the higher asset ID breaking ties. Smart albums
evaluate each distinct rule once per list read using the timeline predicate.
Definitions, counts and covers share one SQLite snapshot.

**Album draft admission.** Shared privacy invalidation still clears cached
lists immediately. The existing album editor retains local fields but removes
its form and preview until authoritative album/reference reads admit them.
Failed reads offer a read-only retry; confirmed disappearance or a different
creation identity closes and clears the editor. Missing references lose their
IDs and require an explicit choice rather than silently broadening the rule.
A changed saved definition blocks saving until an explicit confirmed reload.
If a current preview reports a hidden/deleted reference before its library
refresh arrives, its existing read owner exposes that classified failure.
The editor invalidates its selected reference lists immediately and uses the
same visibility admission; an obsolete preview cannot retire newer choices.
Reference retry reads current choices without restoring a retired selection.
A pending reference read is unknown even if an earlier cache was loaded;
missing-ID reconciliation waits until that read settles. Confirmed definition
reload refreshes album and reference data together before adopting a rule.
Deferred first rendering retains the intended field focus.

Album definitions carry an immutable creation identity (migration 0040) and a
derived revision over their name, kind and rule; counts/covers do not conflict
with a draft. `Store.SaveAlbum` checks that version in the writer transaction,
returns the committed version and acknowledges an identical retry without
another write. Name-only saves retain the server rule; header name Undo uses
the version returned by its forward save. Both interactive definition writers
use this guarded contract. The legacy three-argument update remains only for
compiled clients and native fixtures, sharing the same store implementation.
No persisted draft owner or membership-turn registry is added.

Collection header writes capture their collection lifetime and refresh owner.
They publish committed name/pin outcomes before the fallible refresh, retaining
Undo when that read fails. Identity changes synchronously retire local save
state; an older completion cannot close a replacement draft or clear its busy
state. A detached completion reconciles the current library without changing
its selection.

**Collection place metadata.** The library's existing admitted content revision
invalidates header places even when counts and day buckets are unchanged.
The header adds no library-event subscription: background revisions share a
three-second trailing read, while the existing mutation reconciliation owner
refreshes corrections and Undo immediately. Both use one `coalescedLoad` owner:
same-view invalidations let its active read settle and reject obsolete results;
identity/privacy changes and unmount cancel I/O. An ordinary change keeps the
names shown until the next are read, so indexing does not make the header
flicker. Identity follows the wire
view, so temporarily losing a cached smart/manual presentation does not change
the target. Privacy invalidation clears names and destinations before I/O;
failed reads clear them too,
expose retry and never restore old metadata. Place links use the existing place route.

**People.** The following figures are historical tuning evidence, not a promise of recognition accuracy on another library. Clustering joins groups of faces while their average cosine similarity reaches a threshold: 0.42 at the middle of the Face matching setting (Phase 0 found every group at that threshold held one person), and 0.456 at its default of 65 (`people.ParamsFor`). A new person needs clear faces in three photos by default (`core.PersonMinPhotosDefault`; the engine reads the user's own number on each run, and `Store.People` hides unnamed people below it), or one face the user took out of someone. Clear means sharpness (variance of the Laplacian of the aligned face) at least 15, head turn at most 0.45 eye distances, unless the user asks for more or less. On 204 office photos with 1,000 faces, 92% were placed into 28 people, each checked by eye to hold one person; the rest wait, unplaced, for more photos of them. Clustering never takes a placed face away, so after a stricter choice `Store.DissolveAutoPeople` first lets go of the people only the AI made, and the same run groups their faces afresh; anyone the user named, corrected, blocked, gave a picture or relationship, or chose in a smart album stays whole. The one-row `face_grouping` table holds what the people were last grouped with, so an interrupted change is finished at the next start. The faces stage and clustering never undo the user: see `internal/people/cluster.go`.

The face review keeps up to one MiB of ranked IDs for the most recently
reviewed person. The existing ranking revision covers assignments, vectors,
visibility and dates. Only a matching revision can reuse the order. Each
read checks the current person and first page together in one SQLite
snapshot, and later pages validate the same revision. Select All continues
to use the complete ordered ID list, while detail rows are loaded by page.

Cold and incremental clustering use the same retained face and person
aggregates. When every loose face needs a new neighbour list, disjoint
blocks let workers score each pair once and update both faces' bounded
lists. Stable score and ID ties, existing links, and correction constraints
feed the same merge rules.

**Places.** City names come from [GeoNames](https://www.geonames.org/), licensed under CC BY 4.0. Lumen bundles a reduced 30 September 2026 `cities5000` snapshot (69,760 populated places), with region and country names, so lookups make no network request. A city within 75 km is an approximate label, not an exact administrative boundary. See [data provenance](geonames.md).

**Video probes.** Metadata, posters and sprites, AI sampling, the
inspector, frame export and converted playback share the parsed FFprobe
result for a recent source revision. Windows checks the file identity,
size, write and change times using a deletion-shared handle. A just-written
source is probed without retaining its result until its change time settles.
A cancelled caller leaves the probe turn available to another reader, and changes
during a probe discard its result. The cache retains up to 128 small
results in memory. Each reader still goes through its normal source
and privacy checks, and requested audio and subtitle tracks must match the
current stream table. Thumbnail and AI sampling retain their own frame
counts, sizes and seek rules.

**Copy planning.** Export and compression read visible assets, their ordered
source copies and blocked destination folders together in bounded SQLite pages.
Each page releases its read transaction before checking paths and reserving
names. The runners revalidate visibility and source files before publishing
each output.

**File history.** Export, Organise and compression check each journal row's
source by asset ID against the current visibility rules. Compression also
checks the registered output, when present, and the destination folder.
The checks apply before counting or paging, so reading a short history
does not require a list of every visible asset. Recovery still reads the
private journal, including entries hidden from the user.

**Export.** A run publishes several files at once when none of the drives it
reads from or writes to seeks. `fileops.Drives` asks each drive once through
`core.SeekPenalty`, and the scanner's hash readers use the same check. A run takes up to eight files
within the indexing CPU budget. Converted copies are also limited by what a
quarter of the PC's memory allows at the chosen size. A spinning disk, or a
drive that does not answer (many USB sticks and network folders), takes one
file at a time. Holding the photos, or receiving originals, it keeps the
whole run to that. Receiving converted copies, it only sets the pace of
writing: the run converts several files at once in memory, and each is
journaled, written, flushed and renamed in its turn. Each file
keeps its own checkpoints, so files settle in any order. A cancelled run
cancels the files it never began and keeps the outcomes it recorded.

**Compression analysis.** A run's CPU threads are shared between files
analysed at once and each file's encoder. The JPEG tools and the PNG verifier
use one thread, so a run takes a file per thread, up to the files left and
what a quarter of the PC's memory allows the largest inputs; the default
single thread analyses one file at a time. Each file still waits its turn
for the indexer's CPU budget and politeness, keeps its own checkpoints and
stops alone when a block covers it. Candidates written at once share one
free-space reservation, so together they keep the margin a single file keeps.

**Compression publication.** A commit publishes several reviewed candidates
at once by the export rule: up to eight within the indexing CPU budget when
none of the drives holding the sources, candidates and destinations seeks,
otherwise one at a time. It holds the file-operation owner for the whole
commit, as an export does. Outputs written at once share a free-space
reservation for each drive. A cancelled commit settles from the disk any row
whose output it had begun to write and leaves the other rows ready.

**Visibility.** One rule feeds grids, search, counts, covers, media URLs and the video server, so a blocked item disappears everywhere at once. Blocked media is served only while the PIN-protected Blocked settings are open.

The timeline lays out every day from its count. The grid reads ordinary days
together and asks for aligned pages when a large day reaches the viewport.
Both use the same visible ordering, including the Trash's local calendar.
During a scan the virtualizer tracks the top row by day and position within
that day. When newer days arrive, Vue renders the new grid height before
the scroll adjustment. Only days in the viewport get indexing priority,
even when the grid reads extra rows ahead of a scroll.
One bounded cache retains recent rows and the current selection and viewer
positions. The viewer can locate a photo by ID when a revision changes its
page. Selecting a large day asks for the visible IDs without loading its grid
rows, and privacy changes retire pending reads and clear cached rows at once.

Notifications sit above the work area and below portalled dialogs, using the
shared layer tokens. Escape in a portalled overlay preserves its underlying
recovery notices. Interactive work uses explicit work progress; its toast timer
can change without showing a second countdown.

**Field writes and session Undo.** `shared/mutationWrites.ts` coordinates
bounded writes per Pinia app and field (favourites, date, place or one album).
`shared/favouriteWrites.ts` exposes the favourite owner to grid, viewer, batch
tools and selection actions. A newer explicit request permanently supersedes older
inverse ownership for those targets. `library/favouriteBatch.ts` captures flags
beside each bounded forward write and uses the existing transactional batch
inverse for genuinely changed items. `shared/undo.ts` owns ephemeral inverse
outcomes and notification controls independently of view lifetime. It retains
failed/cancelled rows separately and retries refreshes without replaying
mutations. `UndoDialog` uses the shared paged `OutcomeList`; neither introduces
another persisted library or durable Undo journal. SQL, visibility admission
and transaction outcomes remain with the existing store/service owners.

`albums/changes.ts` captures actual changed memberships from transactional batch
outcomes, avoiding whole-album snapshots and stale checkbox guesses. Every
membership surface shares that owner. Compound album/asset outcome identities
keep separate inverses for a photo in several albums; deleting an album retires
its inverses before SQLite can reuse its ID. The membership transaction checks
album visibility as well as kind; label-blocked albums refuse both forward and
inverse membership writes, with failed inverse targets retained for recovery.
Corrections capture current values
under their field turn and restore a previous user correction or the latest
underlying metadata, including absent GPS. Their inverse keeps opaque original
targets when the correction itself covers an asset. The existing store admission
rules still govern every write. Reconciliation settles the current grid and its
selected day before refreshing a mounted inspector's current metadata; a read
failure is recoverable independently of committed inverse outcomes.
An inspector that loses file/privacy access uses its existing unavailable/retry
state and retires pending metadata reads; obsolete inspection failures cannot
affect a newer selection. Current unexpected inspection failures remain logged.

## Deviations from the plan

[The original plan](plan.md) set the vision and roadmap. These decisions depart from it:

- **Source-available, not open source** (decided 15 October 2026): the plan said open source from day one. Lumen is licensed under the PolyForm Noncommercial License (see [Licence](../README.md#licence)).
- **TypeScript 6.0**, not the plan's 7: the committed Vue toolchain uses `vue-tsc` with TypeScript 6. A compiler upgrade needs a compatibility review of that toolchain.
- **Pinia 4** (the plan said 3), as selected in the frontend manifest and lockfile.
- **Search is an in-memory int8 scan**, not sqlite-vec: SQLite stores the vectors, a flat int8 copy in memory is searched (Phase 0: 17 ms at 300k vs 351 ms). No vector extension is loaded.
- **Search results are ordered by relevance**, not by date: SigLIP's probabilities vary too much between queries for a fixed cut-off to work, and a relevance order keeps weak matches at the end.
- **libvips is the static "web" build** (one DLL, no ImageMagick), called through Lumen's own small cgo wrapper (`internal/media/vips`, one C function per job) rather than govips: BMP goes through Go, HEIC through WIC or FFmpeg (libvips reads its colour profile).
- **Events are grouped when read**, not stored in an `events` table: consecutive visible media split by the time gap or a 100 km jump. The list is kept in memory; triggers record the dates a change touched (migration 0033), and only the runs of photos around them are regrouped, with a whole regroup when the gap changes or the record has been outrun. What the user sets on an event (name, pin, block) is an event tag whose members are the event's photos, kept equal to the event as it regroups (`store/eventtags.go`).
- **Large files are hash-sampled**: files over 64 MB (mostly videos) hash size plus three 4 MB windows instead of every byte.
- **Folder watching** uses `ReadDirectoryChangesW` directly (fsnotify has no recursive watch on Windows yet).
- **One writer connection** instead of a writer goroutine: SQLite writes serialise on it, and callers batch hundreds of rows per transaction.
- **Stages hand work on through SQLite job queues**, not in-memory channels: each stage reads bounded batches of its pending jobs, so work survives crashes and restarts, and the batches bound memory as channels would.
- **People are clusters, named or not** (no separate `cluster_id`): a new group of faces is an unnamed person, and naming is how the user confirms it. Face vectors live in the `faces` table (float32 BLOBs), not a vector extension.
- **New faces cluster with named and unnamed people together**, rather than matching named people first: named people are never merged away automatically, and this order was tuned on real photos.
- **About 180 built-in Things**, not 300–1,000: each was kept because it measured well on a real library. More are added only with measurement.
- **Faces are decoded at 2048 px** for their stage (not the 1024 px preview): nearly every face is then big enough to recognise. Detecting on tiles as well found only 3% more faces, for five times the work.
- **Videos stream from a loopback server**, not the app's asset handler: on Windows, Wails buffers each response until it is complete, which would hold a whole conversion in memory before playback started.
- **Names and paths compare with Unicode case folding** (`core.Fold`, also the SQL function `fold()`), not SQLite's `NOCASE`, which folds only A–Z: "Émile" and "émile" are one person, as Windows treats "ÉTÉ" and "été" as one folder.
- **AI models ship beside `Lumen.exe`** (`models\` in the runtime folder), read-only from the installer, rather than in the per-user app-data folder; the database and thumbnail cache are in `%LOCALAPPDATA%\Lumen`.
- **Text in images is in v1**, not "Later", and only for photos the AI sorts as screenshots or documents. It is searched with SQLite FTS4, which go-sqlite3 includes by default; FTS5 would need a build tag on every build and test.
- **Removing files goes to the Windows Recycle Bin**, never a permanent delete, and only after the user confirms. Duplicates pre-select the best copy (the plan's "quality/best-shot picking" for copies), but nothing moves until the user confirms.
- **Camera RAW is in scope** (the plan parked it) **and runs in a worker Lumen builds itself** (decided 7 October 2026): LibRaw's source is pinned and compiled by `deps.sh` with the same llvm-mingw clang cgo uses, into one static `lumen-raw.exe`. LibRaw's own Windows binaries need the Visual C++ runtime, which a clean PC may lack. It is used under its CDDL-1.0 option. No JPEG or zlib library is compiled in, so lossy-JPEG and deflate-compressed DNG are not read.
- **The FFmpeg build is the pinned stock LGPL one**, rather than a custom codec-minimal build. Trimming it needs a maintained from-source build and toolchain; archive and installer sizes vary with the selected dependency version.
- **Updates are opt-in and inert by default** (decided 4 October 2026, replacing the 3 October decision to have no updater): checks happen only when the user enables them or asks, downloads only when requested, and only against compiled-in release trust, which is empty until production signing is in place. No other feature makes a network request.
- **Installed per user** (decided 3 October 2026), not in Program Files: the library is per user already, and installing or updating needs no administrator.
- **The installer carries the WebView2 runtime** (decided 3 October 2026) rather than Wails' downloading bootstrapper, so installing needs no internet either.
- **The Visual C++ runtime ships beside `Lumen.exe`** (decided 23 October 2026): ONNX Runtime needs it, Windows does not include it, and Microsoft's redistributable installer needs administrator rights, which the per-user install avoids. The four DLLs are unmodified files from the pinned x64 redistributable, distributed under the Visual Studio licence terms. Windows Update does not service app-local copies, so a Lumen update replaces them. `scripts/runtime_imports.py`, run by `scripts/lint.sh`, fails if a shipped file imports a DLL that is neither beside it nor part of Windows.
