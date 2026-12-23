# End-to-end tests

These suites drive the **built app** (`bin\Lumen.exe`, the production build in its native WebView2) the way a person does: they click, type and press keys through the WebView's DevTools port, call the same bound services the frontend calls, and check the files on disk. They complement the Go tests (engine and services) and the Vitest tests (components in jsdom), which cannot show that a codec plays, a dialog takes the pointer or a file really moved.

Every run uses a scratch library (`LUMEN_DATA_DIR`). The suites never open your own library. They read the repository’s fixtures and ignored test caches unless you name an outside input yourself: a corpus for the Go tests (`LUMEN_RAW_SAMPLES`, `LUMEN_FACE_PHOTOS`) or a previous build (`LUMEN_PREVIOUS_EXE`).

## Running

```bash
wails3 build                      # the suites test bin\Lumen.exe
cd e2e && npm ci                  # once: the locked puppeteer-core dependencies
node run.mjs                      # every suite, then a summary
node run.mjs viewer formats       # only these
node run.mjs --list               # what there is
node run.mjs --clean              # delete generated fixtures, libraries and results
node suites/interface.mjs         # one suite on its own
SECTIONS=themes,video node suites/interface.mjs
```

From the repository root, `wails3 task e2e` runs them all and `wails3 task e2e SUITES="viewer formats"` runs those two.

A suite prints `PASS`/`FAIL` for each check with what it observed, writes `report.json` and its screenshots to `.work/results/<suite>/`, and exits non-zero if a check failed. Suites run one after another: they share the GPU, and timing checks need a quiet PC. Leave the window alone while one runs; a click in it is a click in the test. Working in another window is fine: the page behaves as the focused window, and a step that enters fullscreen brings Lumen to the front first.

Needs: Node (as `package.json` says), Python with Pillow, and `deps/` from `scripts/deps.sh` (the fixtures are made with its FFmpeg). `PYTHON` names another interpreter, `LUMEN_EXE` another build.
Install the pinned fixture tooling with `python -m pip install -r e2e/requirements.txt` from the repository root.

## The suites, by use case

| Suite | What a user does | Runs on |
| --- | --- | --- |
| `onboarding` | Opens Lumen for the first time: the Welcome screen, nothing added by itself | an empty library |
| `tour` | Visits every screen at four window widths: no sideways overflow, no errors, no request leaving the PC | base library |
| `interface` | Themes and preferences, larger text, command palette, keyboard in grid and viewer, Escape, reduced motion, forced colours, DPI, narrow windows, video playback (direct and converted), PIN-locked blocks | base library + `videos` |
| `collections` | Makes an album, trashes and restores from the viewer, smart albums, custom Things, About | base library |
| `collection-recovery` | Uses empty Things, Places and Events recovery links by keyboard in both themes at 1440 and 800 px, unblocks behind the PIN, undoes event name edits and restarts | twelve generated photos in its own library |
| `real-faces` | Detects 72 labelled faces, checks cluster membership against the participant IDs, names a person, takes a face out of them and finds it waiting for a name, changes the minimum of photos and the face matching in Settings and restarts | offline London Set portraits |
| `people-relationships` | Hovers a card for its own menu alone, chooses Me, sets relationships by keyboard and by typing a label, searches `me`, `my mum` and an ambiguous `my friend`, resolves a merge conflict, declines replacing Me, restarts and hides a person | six generated photos with one seeded face each |
| `search-history` | Clears recent searches, runs a new query and reopens the controls after navigation and restart | an empty source in its own library |
| `favourite-undo` | Restores 500 favourite flags, cancels/resumes across navigation, retries a blocked target, preserves a newer edit and restarts; records bridge calls, payloads and frame gaps | 500 indexed synthetic photos, copied for each measurement |
| `timeline-pages` | Scrolls and scrubs a 10,000-item day, crosses a page by keyboard and in the viewer, selects the whole day, and blocks an item during scrolling | a copied scratch library with a synthetic large day |
| `undo-recovery` | Retries partial selection and multi-album inverses, preserves correction provenance and newer edits, reverses a self-covering place correction, retires deleted-album inverses and restarts | three generated photos in its own library |
| `tagging-recovery` | Injects annotation and OCR queue faults, checks draft retention versus committed tags, and verifies owned scheduling and text recovery in-session and across restart | two generated documents in their own library |
| `smart-album-preview` | Compares parent/candidate request counts, payloads and latency on 100,000 synthetic rows over 100 days; real editor rules, privacy/retry and cancellation | generated photos/videos and an isolated metadata fixture |
| `commands` | Reassigns shortcuts, holds/refuses real adjustment calls, checks pending/retry, item menus, focus, overlays, restart and reset | three generated photos in a scratch library |
| `navigation` | Real onboarding, every production destination, typed shell/collection/command/settings handoffs, aliases/history, malformed IDs, PIN/media relocking, themes/drawer and persisted startup | generated photos/faces in its scratch profile and library |
| `album-draft` | Parent draft-loss reproduction; global privacy Undo with held/refused reads, local retry, reference redaction, guarded save conflicts/ID reuse, cancellation, navigation and restart | two generated photos in copied scratch libraries |
| `collection-places` | Reproduces stale parent metadata, then checks same-count correction/Undo, current place links, coalescing, privacy/read retry and back/forward/lifetime ownership | two generated photos in copied scratch libraries |
| `live-files` | Files renamed (also only in case), moved, copied, replaced, hidden, misnamed, locked, damaged and repaired while watched; a folder that goes away and returns; a viewing copy that stays while photos are indexed behind it; a Lumen killed three times mid-index | copies of its own in a new library |
| `organise` | Organise on disk: preview with repeated names, move and Undo, checked against original bytes and sidecars | base library + three files of its own |
| `viewer` | Zoom, pan, rotate, full screen, filmstrip, compare, slideshow; selection and batch; export and rename with Undo; audio tracks, subtitles, frame export; playback history; blocks | `media` |
| `file-tools` | The File tools dialog and its menu at every width, by keyboard, and inside a full-screen video | `media` |
| `branding` | The Lumen mark on every surface in both themes, and the favicon | one photo |
| `formats` | Camera RAW of every family, JPEG XL, animated PNG, multi-page TIFF, MPEG/TS/Ogg/ASF video, from indexing to the viewer | `formats` |
| `customise` | Changes every preference in Settings and sees it take effect (page, grid, viewer) and survive a restart; changes and resets the AI settings; reassigns a shortcut and uses it; turns a photo format off and on; holds an animation still; clears the viewing copies; saves an export preset; resets a section and everything | base library + three files of its own |
| `compression` | Reviewed JPEG/PNG copies, JPEG XL native rendering and byte-exact JPEG restoration, partial outcomes, pause/cancel, restart, collisions and compression defaults | Generated scratch JPEG/PNG/BMP files, duplicate JPEG and XMP |
| `updates` | Opens Application updates in a build without release trust: automatic checks off, stable channel, public delivery disabled, the privacy text, no request leaving the PC, a narrow window | base library |
| `upgrade` | Reopens favourites, albums, tags, date and location corrections, blocks, settings and queued OCR work. Checks the repaired EXIF date both with and without a user correction. | 24 generated photos and two date fixtures, with `LUMEN_PREVIOUS_EXE` set |
| `showcase` | The component showcase of a development run. Only when named: it starts `wails3 dev`, so it needs the build toolchain in the environment | base library |

## Fixtures

The offline [face corpus](fixtures/faces/README.md) holds 72 real portraits. The `real-faces` suite compares detected groups with the source participant IDs, names one through the UI, opens the face thumbnails and checks persistence after restart.

`fixtures/build.py` generates the following fixtures deterministically on first use, into `.work/fixtures/`:

- `library`: dated synthetic JPEGs in year/month folders (600; `LUMEN_E2E_PHOTOS` changes it).
- `videos`: one H.264 MP4 that WebView2 plays directly, two MPEG-4 files it cannot.
- `media`: twelve photos (one turned by EXIF), a 6000x4000 TIFF, a Display P3 JPEG, a HEIC where `spikes/fetch.sh` has downloaded one, and two videos with two audio tracks and subtitles.
- `formats`: the downloaded RAW samples below, plus generated JPEG XL, animated PNG, multi-page TIFF and older-container videos, with a RAW cut short (it keeps only its preview) and a TypeScript `main.ts` the scanner must not take for a video.

The **base library** is the `library` fixture indexed to the end by the build under test (thumbnails, embeddings, faces: a few minutes, once), then given favourites, albums, a Thing and some Trash. Each suite works on its own fresh copy, so suites cannot spoil one another and can run in any order.

The camera RAW files are real CC0 samples from [raw.pixls.us](https://raw.pixls.us), pinned by SHA-256 in `fixtures/raw-samples.sha256` and downloaded once into `.cache/raw/` (`.cache` survives `--clean`):

```bash
python fixtures/fetch_raw.py --acceptance .cache/raw   # the 14 the formats suite uses, about 360 MB (it fetches them itself)
python fixtures/fetch_raw.py .cache/raw                # all 32, about 1.2 GB, for the Go tests below
```

## Tests on real files, in Go

Some Go tests run on real files (from the repository root, after `source scripts/env.sh`, with `CGO_ENABLED=1` and `CC` set as for a build). RAW tests skip without the camera samples; face tests use the included portraits unless `LUMEN_FACE_PHOTOS` names another corpus:

```bash
LUMEN_RAW_SAMPLES="$PWD/e2e/.cache/raw" go test -race -p 1 -count=1 -timeout 1800s ./internal/media ./internal/index
LUMEN_FACE_PHOTOS="<optional alternative portrait corpus>" go test -race -p 1 -count=1 -timeout 1800s ./internal/ai ./internal/index
python e2e/perf/raw_matrix.py     # lumen-raw on every sample: time, peak memory, output size
python e2e/perf/compression.py    # pinned encoder time, peak private commit and sizes on generated fixtures
go test -timeout 900s -run '^$' -bench '^BenchmarkFileBatches$' -benchtime=1x -count=3 -benchmem ./services
go test -timeout 900s -run '^$' -bench '^BenchmarkOrganiseCollisions$' -benchtime=1x -count=5 -benchmem ./services
go test -timeout 900s -run '^$' -bench '^BenchmarkOrganiseSelectedSource$' -benchtime=5x -count=3 -benchmem ./services
go test -timeout 900s -run '^$' -bench '^BenchmarkCopyPlanningReads$' -benchtime=4x -count=5 -benchmem ./internal/store
go test -timeout 900s -run '^$' -bench '^BenchmarkFileHistoryReads$' -benchtime=5x -count=4 -benchmem ./internal/store
```

The file batch benchmark reports export planning and publication, organise
planning, moves and Undo, compression planning and publication, PNG encoding
and verification, settlement of a 32 MiB published output, and the cost of
resuming a settled 10,000-row journal. The copy-planning read benchmark isolates
SQLite from file checks and journal writes.
The history benchmark reads 128-row and 10,000-row journals in a library
of 100,000 photos. It loads a whole export batch and Organise run, then
counts compression outcomes and reads the last 100 of each run.
The collision benchmark measures preview and journal writes for 1,024 photos
with the same destination name and an existing sidecar at the first name.
The selected-source benchmark previews a 128-file folder in a 100,128-photo
library with date and event schemes, with and without a warm Events cache.
Set `TMP` and `TEMP` to an empty scratch folder on the physical drive under
test. Two partitions on the same drive use the same storage hardware.
For the file batch benchmark, `LUMEN_BATCH_BENCH_PHOTOS` and
`LUMEN_BATCH_BENCH_EXPORTS` name existing folders on the drives that hold the
photos and receive the exports, while the library stays with `TMP`. Each run
makes its own folder there and removes only that. A USB stick can pause for
seconds to tidy its flash, so alternate the builds over several runs.

Three Go benchmarks measure what chose the scanner's worker count and the search index's loading, and run only when named. Scans read a folder of real photos; use your own, never one holding documents:

```bash
LUMEN_SCAN_BENCH_ROOT="<photos>" go test -run '^$' -bench '^BenchmarkPhotoScanWorkers$' -benchtime=5x -timeout 1800s ./internal/scanner
python e2e/perf/cold_scan_copies.py "<photos>"   # 25 uncached copies in .work/cold-scan; each run reads them once
LUMEN_COLD_SCAN_BENCH_ROOT="$PWD/e2e/.work/cold-scan" go test -run '^$' -bench '^BenchmarkColdPhotoScanWorkers$' -benchtime=1x -timeout 1800s ./internal/scanner
LUMEN_SEARCH_BENCH_DIR="$PWD/e2e/.work/search-bench" go test -run '^$' -bench '^Benchmark(SearchStartupLoad|EmbeddingStartupComparison)$' -benchtime=1x -timeout 1800s ./internal/search
```

The search benchmarks build 100,000- and 300,000-vector libraries; `LUMEN_SEARCH_BENCH_DIR` keeps them between runs (about 600 MB), and without it each run builds them again. `BenchmarkSearchStartupLoad` reports startup without an index read separately from startup followed by the first vector load. `BenchmarkEmbeddingStartupComparison` measures only the vector load, comparing the sized and unsized loaders.

The search scale benchmarks separate ranking from SQLite reads. They compare
broad and selective search with mixed photo/video vectors, and measure
pending counts, OCR and result hydration on 100,000 and 300,000 assets.

```sh
source scripts/env.sh
go test -run '^$' -bench '^BenchmarkSearchRanking$' -benchtime=400ms -count=3 -timeout 900s ./internal/search
go test -run '^$' -bench '^BenchmarkSearchStore$' -benchtime=400ms -count=3 -timeout 900s ./internal/store
```


## Dependency upgrades

Save the previous production executable before rebuilding, then run `LUMEN_PREVIOUS_EXE="<saved executable>" node run.mjs upgrade`. Put its matching native DLLs on `PATH`, or set `LUMEN_PREVIOUS_RUNTIME_DIR` to its saved runtime directory. The suite creates its own scratch library and records before/after state. Manual face corrections also need the Go people/store regressions and the separate real-face corpus checks; this synthetic corpus does not contain faces.

## Performance

Use a fresh scratch directory and the same production build settings and
source files for each indexing comparison. From this directory:

```bash
node perf/index.mjs <exe> <new-data-dir>                     # generated JPEG fixture
LUMEN_PERF_OCR=on node perf/index.mjs <exe> <new-data-dir> <corpus-dir> <distinct-assets>
LUMEN_PERF_OCR=after node perf/index.mjs <exe> <new-data-dir> <corpus-dir> <distinct-assets>
```

The custom corpus enables videos and requires its expected distinct asset
count, at least eight, since duplicate files share an asset. OCR defaults to
off. Set it to `on` to include text recognition during import, or `after` to
report enablement latency and drain time separately. The script performs a
no-change rescan, closes the app and writes `index-report.json` in the scratch
directory. The report includes the first eight decoded thumbnails, complete
import throughput, animation-frame gaps, ten-second process-tree memory
samples reduced to a peak, and durable job outcomes by stage and format. Use
the scanner's logged duration for short rescans, since the harness observes
completion at 500 ms intervals.

The grid has up to ten minutes (or the shorter phase timeout) to show
eight decoded thumbnails. The mixed fixture adds successively newer days,
so it exercises the grid's ability to keep the first screen in view while
indexing catches up. The harness checks the grid across short DevTools
waits. A missed deadline still fails the run after saving frame gaps,
rescan and durable job outcomes.

To run a reproducible mixed import from this directory, choose a new
fixture folder and a new library folder. Keep the fixture for all builds:

```bash
python fixtures/build.py mixed .work/mixed-100k 100000
LUMEN_PERF_OCR=on node perf/index.mjs ../bin/Lumen.exe .work/import-1 .work/mixed-100k 100000
```

The generator accepts 8 to 100,000 assets. At full size it writes 98,900
synthetic JPEGs (640 by 480 or portrait), 1,000 PNG documents and 100 short
H.264 clips across 1,000 days. The small images exercise the detector at
its input size. Include larger photos and real faces in separate comparisons.
As in a real library, only eligible images get OCR jobs.

Use the same contents and run settings on both drives for a storage
comparison. Record whether each run uses warm filesystem caches, the AI
device, and the corpus's format mix. A large library can take hours.
`LUMEN_PERF_TIMEOUT_MS` overrides the default one-day wait per phase.

Set `LUMEN_INDEX_TRACE=1` for a separate diagnostic run, and open its trace
with `go tool trace <new-data-dir>/index-*.trace`.

The trace measures directory walking, fingerprinting, ingest and per-stage
processing. CPU, encoder and GPU waits have separate regions from inference.
SQLite writer acquisition, body, settlement and commit are separate, as are
OCR enablement, startup reconciliation and asset-scoped scheduling. Regions
can overlap across goroutines. Compare their durations alongside wall-clock
throughput. Use untraced runs for frame and memory comparisons.
`LUMEN_PERF_MEMORY=0` omits process-tree sampling when isolating its overhead.

### Foreground frame and input measurements

Use a quiet Windows desktop. Leave the window in front for the whole
measurement. The probe turns off focus emulation, brings its own window
forward and rejects a window that loses focus or visibility. Both indexing
probes allow AI on battery in the scratch library. Record the power source,
power plan, display refresh rate, hardware, other work and filesystem cache
state alongside the results. Keep the same source folders and alternate
production builds A/B then B/A, always with a new data directory.

```bash
python fixtures/build.py mixed .work/small 300
python fixtures/build.py mixed .work/large 100000
node perf/stalls.mjs ../bin/Lumen.exe .work/scan-a .work/large 100000 scan
node perf/stalls.mjs ../bin/Lumen.exe .work/import-a .work/small 300 import
LUMEN_PERF_TRACE=0 node perf/stalls.mjs ../bin/Lumen.exe .work/light-a .work/small 300 browse
node --test perf/indexing.test.mjs perf/stalls-metrics.test.mjs
```

Each window lasts ten seconds. The first starts at navigation after adding
the folder. `scan` stops after passive viewing and reports the rate of
ingestion to the last progress sample. The scan must still be running.
`browse` adds a second window with eight Page Downs, eight Page Ups,
selection, opening the photo and closing it. Use a fixture tall enough to
scroll with a photo first. `import` also waits for every stage to drain,
reports full throughput and repeats both windows on the indexed library.
The second load has warm caches. Check the stage samples before comparing
windows. A small import can finish scanning before the first frame.

For a competing workload, start this command in a second Git Bash before
repeating the same comparisons. It keeps four CPU threads busy until you
press Ctrl+C in that terminal. Record the number of logical processors.

```bash
node -e 'const {Worker}=require("node:worker_threads"); for(let i=0;i<4;i++) new Worker("let x=0;for(;;) x=Math.sin(x+1)",{eval:true})'
```

Read `stalls.json` only when `complete` is true. Times are milliseconds.
Frame gaps belong to the window where they end. Rates per minute count
strictly over 50, 100 and 250 ms, in that order. The first eight decoded
thumbnails are timed from adding the source or reloading the control.
A null first-thumbnail time means the scan wait expired. Key timestamps and Event Timing
durations use the document clock. WebView2 rounds durations in 8 ms steps
and omits short events below the 16 ms reporting threshold. The Enter to
decoded original time includes the driver and is separate from next paint.

By default the probe records long tasks, virtual grid height changes and
DevTools layout and paint slices in addition to progress. Match each
`lumen-start` in `timeline.json` to the corresponding document's `mark`.
Trace rows contain name, start and duration in microseconds, process ID
and thread ID. Each long gap's `context` reports the overlap in milliseconds
by slice type on that document's main thread. Nested slices can overlap.
Add the document's `origin` to renderer milliseconds to
compare with wall-clock host samples. These cover CPU, disk queue length,
the busiest available GPU engine instance and private MiB of the process
tree identified at startup. Short peaks and later child processes may be
missed. Use English Windows counter names. Repeat with
`LUMEN_PERF_TRACE=0` to omit those diagnostics and memory sampling.

### Focused benchmarks

To isolate metadata reads on warm filesystem caches and pixel preparation
for the face and text models, run from the repository root:

```bash
source scripts/env.sh
go test -run '^$' -bench '^BenchmarkPhotoMetadata$' -benchmem -count=6 -timeout 120s ./internal/media
go test -run '^$' -bench '^BenchmarkModelPixels$' -benchmem -count=5 -timeout 120s ./internal/ai
```

The `favourite-undo` suite records forward capture and inverse call counts,
maximum outstanding writes, IDs per request, JSON request bytes, elapsed
restoration time and animation-frame gaps. It asserts bounded work, and reports
timings without inventing a new machine-independent budget. Set
`LUMEN_BASELINE_FRONTEND` to a production frontend's `dist` directory
to compare it with the embedded candidate. The harness serves those compiled
local assets in the native WebView for the baseline; both use the candidate's
favourite service/store and separate copies of the same indexed scratch library.
This isolates the frontend change and does not claim an old executable was run.
PR CI builds that comparison frontend from its base commit. The trace follows
method IDs from generated bindings; a missing binding fails instrumentation.
Failed-row, cancellation and newer-edit acceptance use only the embedded
candidate, through real controls and the existing PIN gate.

`smart-album-preview` uses the same compiled baseline mechanism and records
five samples each for photo-only and favourite-video rules. Its scratch
metadata fixture has 100,000 rows over 100 days, with real generated sample
thumbnails. A newly scanned image provides a startup-scan barrier before
injection; no media files change while the metadata fixture is measured.
Both frontends use copies of the same seed and the candidate's existing
timeline services. The candidate additionally uses the bounded preview read.
Reports contain bridge-call counts, request/response bytes and read/total
latency. This measures synthetic metadata transport, not decoding, scanning,
an old executable or latency on a user's library. Existing hardware budgets
remain separate. Native rule/privacy/retry/cancellation checks use generated
photos and videos, through real editor controls and normal service contracts.
The baseline's sibling generated bindings identify its contract: a checkout
before `PreviewAlbum` must reproduce day amplification; a later parent must
retain the one-call/three-sample bounded contract. Supply the baseline from a
frontend checkout with those bindings, as PR CI does.

`album-draft` uses the same compiled-parent mechanism. Its source contract
(`data-draft-state`) selects legacy draft-loss or repaired admission expectations
before outcomes are observed. It blocks unrelated B, edits A, and uses the real
global Undo while holding the album read. A disposable invalid rule and a
scratch-only trigger refuse actual album reads/writes; the read fault leaves the active album and
its timeline intact, and retry does not replay committed state. Held saves
exercise a conflicting definition, navigation and a deleted/recreated numeric ID.
The conflicting rule selects a Thing created after the editor opened, so its
confirmed reload must fetch current choices before adopting that selection.
The suite removes its fault record/trigger, restarts the app and leaves original
album definitions unchanged. Keep the baseline's sibling `src/` directory, as
PR CI does.

`collection-places` also uses the compiled parent frontend for a native
before/after comparison. Manual/smart albums, Things and single-photo events
keep their membership during correction and Undo. Ten background corrections
exercise bounded refresh work. A scratch-only column rename temporarily refuses
actual backend place-name reads after a block, then restores the schema for
retry. Held reads check privacy clearing and navigation ownership. The original
files are unchanged; only reports and screenshots are uploaded.
The checkout's header revision-prop contract identifies legacy versus live
metadata before the correction outcome is measured. Later parents must retain
the live names/destinations; the historical stale-parent comparison is retained
for checkouts before the repair.

`navigation` records method identity and structured refusal metadata for failed
runtime responses, never arguments or PINs. Expected cancellations, the explicit
stale-person fixture and PIN-gate probes are checked by method/kind/code rather
than allowing all resource errors. Fixture reloads await a rendered, settled
page; interaction deadlines and the no-unexpected-error assertion remain active.

`undo-recovery` shares the bridge instrumentation in `lib/mutation-trace.mjs`
and control helpers in `lib/controls.mjs`. Its held requests make partial
membership failures deterministic without changing service results. Privacy
refusals use the real PIN/block contracts. Reports and screenshots contain only
synthetic scratch data; CI uploads the named result directories, never databases
or WebView profiles. Date/place production controls remain single-photo editors;
array-based correction failures and refresh-only retry also have component tests.

The standalone commands below are not part of `run.mjs`: they need a quiet PC on mains power, and take minutes.

```bash
node perf/perf.mjs [label]                               # the build under test, on a copy of the base library
node perf/index.mjs <exe> <new-data-dir>                 # index the library fixture with a production build
node perf/perf.mjs <label> <exe> <dataDir>               # measure that build on that library
node perf/compare.mjs <exeA> <dataA> <exeB> <dataB>      # the same workflows on two builds, taking turns
node --test perf/stats.test.mjs                          # how both summarise their samples
```

`perf.mjs` measures cold start to a usable grid, idle memory, reload time and bundle size, scroll frame times, first and warm search, viewer open and next, memory after use, and a smart album of the whole library with and without **Photos** selected: time to a usable grid, day reads and bridge bytes. Results go to `.work/results/perf/`.

`compare.mjs` takes the same measurements (`perf/workflows.mjs`) on two builds, `a` then `b` in one round and `b` then `a` in the next: eight cold starts, three idle samples and three sessions each, or the counts given after the four paths. `compare.json` holds every round and, under `medians`, each figure's median for both builds. It is rewritten after every step, so a failed run keeps the rounds before it. An older build cannot open a library a newer one has migrated, so a comparison gives each build its own library, indexed by that build from the same photos. Put each executable in its own folder with the runtime files its revision was prepared with (`deps/runtime`); a build finds its models beside itself. A copy of the runtime without `DirectML.dll` runs every model on the CPU.

`LUMEN_E2E_PHOTOS=3000` makes the library the size the published figures used.

`node perf/thumbs.mjs [photos=3600]` measures thumbnail revalidation in the native WebView after full indexing: first timeline entry, ten-screen scrolling in both directions, a fifty-screen fling and return, leaving and returning, the viewer, scrolling during a separate 1,800-photo import, and scrolling with one folder block. It records every thumbnail and sprite request, raw conditional-response statuses, memory/disk cache flags, bytes, timings, decoded visible tiles without a request, animation-frame gaps over 50 ms and matching DevTools traces. Before scrolling, after the fifty-screen fling, and after a further thirty seconds at rest it sums Windows private bytes and working sets for every WebView process descended from this scratch app; working sets may count shared pages more than once. It also probes ordinary and cache-only access after blocking a previously fetched thumbnail, retained decoded images and blobs, and exact cached JPEG bytes after shutdown. The tile is scrolled out before blocking and the grid is reopened afterwards: the script fails if the blocked thumbnail is painted again or any URL access succeeds. Run the probe helpers' tests with `node --test perf/thumbs-*.test.mjs` from `e2e`. Build first, install the e2e dependencies as above, run on a quiet PC, and leave the window alone. Each invocation generates its own fixtures and library under `.work/thumbs-measure/<timestamp>/`, writes `report.json` and scenario traces there, closes only its own process with `taskkill /PID` without `/F`, and retains all scratch data; it never clears other runs. To reuse generated photos while indexing a fresh library, set `LUMEN_THUMBS_FIXTURES` to an earlier run's absolute path under `.work/thumbs-measure/` and pass the same photo count.

## Documentation screenshots

This folder's `docs/` holds a separate, opt-in capture of the README's face-review screenshot, on a library of pinned public photos; it is not a suite of `run.mjs`. Its steps, the photos' provenance and the review it needs are in [the screenshots guide](../docs/screenshots/README.md#reproducing-the-face-review).

## Error attribution

The shared recorder uses current generated binding identities and retains
structured runtime refusals. Call `await s.settleErrors()` before inspecting
`s.appErrors()` so console arguments and response bodies have settled. An
injection suite supplies its exact method, scenario and error code/message to
`s.watch`; an allowed response accounts for only one matching browser resource
message. Uncaught page errors and unrelated resource failures remain failures.

Base comparisons select controls from the base's actual source contract. Main
predates logical notification attributes and bounded inverse notices; its
comparison must not require candidate-only attributes before reaching the
behaviour under test. Candidate assertions retain the current identity selectors.
The favourite suite also distinguishes the handled `ValidateSelection` refusal
while recapturing a stale selection from an action-admission failure. Only the
exact `selection_changed` response during that recapture is expected; the
current selection must settle before the next action.
Only the optional local `/wails/custom.js` 404 is ignored globally, alongside
coded cancellation of the named cancellable reads. `scripts/lint.sh` exercises
the recorder's negative cases, subprocess exit/report checks and the launch
wait with
`node --test e2e/lib/errors.test.mjs e2e/lib/suite.test.mjs e2e/lib/webview.test.mjs`.
A recorded `failure`, including a cleanup exception after behavioural checks
pass, must produce a failed check and a nonzero exit.

`launch` waits for the WebView to list the app page on its DevTools port for up
to 90 s, the installer sandbox's deadline, with each request limited to 2 s
(`lib/webview.mjs`). The first launch on a fresh CI runner can take over 30 s
while WebView2 creates its profile; later ones take seconds. It fails at once
if Lumen exits, and a timeout says what the port last listed.

## Writing a suite

A suite is one file in `suites/`, registered with its own port in `lib/suite.mjs`:

```js
const s = suite('name')                 // fresh s.run and s.out folders, s.port, s.check, s.must, s.guard
const app = await launch({ exe: s.exe, dataDir: join(s.run, 'data'), port: s.port })
s.watch(app.page)                       // records uncaught errors
s.check('what must be true', observed === expected, observed)
await close(app)                        // a graceful close, as the user's
s.finish()                              // report.json and the exit code
```

- `lib(page, 'Method', ...args)` calls a bound `LibraryService` method (also `media`, `search`, `people`, `system`).
- `fixture(name)` returns a generated folder to read; `fixtureCopy` one to change; `libraryCopy(dir)` a copy of the base library.
- Reload off the Welcome screen as soon as a source is added, so nothing on it can be clicked.
- Reload with `reload(page)`, never `page.reload()`: it first lets the requests in flight finish. One cut short is recorded as an app error, and can keep every later `waitForNetworkIdle` from finishing.
- A new library has videos off and waits for an idle PC: call `SetVideos(true)` and `unthrottle(page)` before expecting an index.
- Call `foreground(app)` just before a step that enters fullscreen: WebView2 refuses fullscreen to a window that is not in front.
- Say what was observed in a check's third argument: a failure should explain itself from the log.
