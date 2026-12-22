# Core workflow performance, 22 December 2026

This closes [issue #75](https://github.com/awaisjameel/lumen/issues/75), which
set out to shorten browsing, searching and viewing on Windows while keeping
indexing responsive and memory predictable. Its fourteen sub-issues were each
measured against the code they changed. This record compares the whole result
with the build the issue started from, on the same photos and PC, and lists
what each sub-issue came to.

**Builds:** `387a9b2` (30 November) and `6cfb486` (22 December), both built
from clean checkouts with the same tools. The older build ran with the text
model as it was packaged then, one file with no recorded input names. The
CPU-only runs, and one GPU import beside them, include the correction below.

**Machine:** i7-13700H (20 logical processors), Intel UHD graphics, 32 GB,
Windows 11 build 26300, NVMe SSD, mains power, WebView2 159. Builds took turns
and turned about who went first. The PC was in ordinary use and its speed
varied by up to two times between runs, so small differences here mean nothing.

## Before and after

600 synthetic JPEGs, indexed afresh by each build. Eight cold starts, three
idle samples and five sessions each. Percentiles are over the pooled samples.

| Workflow | 30 November | 22 December |
| --- | ---: | ---: |
| Cold start to a usable grid, median | 1.10 s | 0.92 s |
| Smart album showing Photos: day reads | 77 | 1 |
| Smart album showing Photos: bridge bytes | 33,362 | 5,420 |
| Smart album showing Photos: usable grid, median / p95 | 434 / 1,085 ms | 214 / 619 ms |
| Scrolling: p95 frame gap, median session | 33.4 ms | 16.8 ms |
| Scrolling: frames over 33 ms in 10 s, median session | 28 | 0 |
| First search of a session, median / slowest | 1,348 / 4,834 ms | 359 / 701 ms |
| Later searches, median / p95 | 142 / 310 ms | 125 / 271 ms |
| Opening a photo, median | 88 ms | 88 ms |
| Next photo, median / p95 | 66 / 112 ms | 54 / 87 ms |
| Private memory at idle | 290 MiB | 284 MiB |
| Private memory after search and the viewer | 2,456 MiB | 2,012 MiB |

The album's 77 reads and 33 kB are the figures the issue recorded. Idle memory
and opening a photo did not change at this size.

Three imports each of the same 300 mixed files (281 JPEGs, 18 PNGs and a
video, text recognition on) took a median of 37.8 s before and 34.4 s after,
within the spread of the runs. Every run finished the same 1,240 jobs with no
failures. Peak private memory stayed near 2.2 GiB.

## Scale

**Store.** `BenchmarkLargeLibraryStore`, 100,000 photos, three alternating runs
of all 135 cases. The newer build met every ceiling in all three. The older one
exceeded five: Things in all three block configurations, and SaveFaces64 in
two. No ceiling has changed since 30 November. Runs under load made some reads
look slower, so sixteen calls that covered the largest differences were
repeated in two block configurations, sixteen alternating samples in all for
each build and call. The reads then agreed within noise. Things went from about
12 ms to 1.4–1.7 ms, and SaveFaces64 from about 4.3 to 2.6 ms.

**Starting a large import.** The first ten seconds after adding 100,000 mixed
files, three runs each. The newer build showed eight thumbnails after 2.2, 2.7
and 9.9 s; the older one never did within the ten seconds. The p95 frame gap
was 33–34 ms against 67–100 ms. Files read per second depended mainly on what
Windows had cached and is not compared.

**An indexed library.** The newer build on 100,000 mixed assets indexed to the
end: 1.13 s to a usable grid, 319 MiB of private memory at idle, 33.4 ms p95
frame gap, 96 ms to the next photo, and one day read (40 kB) for an album
showing only photos. The first search took 0.46–0.63 s in five launches and the
next 0.18–0.20 s. In an earlier session loading the search vectors alone took
3.9 s, probably because the library's file was not cached yet; the cause was
not isolated. The older build cannot open this library, so there is no
comparison.

## CPU only and slower storage

| Import of the 300 mixed files | Assets/s | First eight thumbnails | p95 frame gap | Peak private memory |
| --- | ---: | ---: | ---: | ---: |
| 22 December, SSD, GPU | 10.0 | 1.9 s | 17 ms | 2,140 MiB |
| 22 December, SSD, CPU only | 4.0 | 2.4 s | 17 ms | 3,762 MiB |
| 22 December, USB flash drive, two runs | 10.1–10.3 | 2.5–3.5 s | 17 ms | 2,171–2,184 MiB |
| 30 November, USB flash drive, two runs | 9.5–10.2 | 3.4–5.5 s | 17–34 ms | 2,213–2,264 MiB |

Each USB run read its own copy, written past Windows' cache. All jobs finished
in every run. The CPU gave four more photos a tag that makes Lumen read their
text, as in [#146](https://github.com/awaisjameel/lumen/pull/146).

**A fault found on the way.** The first CPU-only run used the GPU. When the
DirectML shipped with Lumen could not be loaded, Lumen logged that models would
run on the CPU, but ONNX Runtime then found the older `DirectML.dll` in
System32 and used that. Lumen now refuses the GPU in that case, and every model
falls back to the CPU as the log says
(`TestModelsRunOnTheCPUWithoutTheShippedDirectML`).

## What each sub-issue came to

| Issue | Outcome |
| --- | --- |
| [#76](https://github.com/awaisjameel/lumen/issues/76) | Media filters run in the timeline query ([#90](https://github.com/awaisjameel/lumen/pull/90)) |
| [#77](https://github.com/awaisjameel/lumen/issues/77) | The text model opens once and maps its weights ([#91](https://github.com/awaisjameel/lumen/pull/91), [#108](https://github.com/awaisjameel/lumen/pull/108)) |
| [#78](https://github.com/awaisjameel/lumen/issues/78) | Things reads counts and covers together ([#92](https://github.com/awaisjameel/lumen/pull/92)) |
| [#79](https://github.com/awaisjameel/lumen/issues/79) | Speculative reads are bounded and very large days are paged ([#93](https://github.com/awaisjameel/lumen/pull/93), [#109](https://github.com/awaisjameel/lumen/pull/109)) |
| [#80](https://github.com/awaisjameel/lumen/issues/80) | Search vectors and rarely used dialogs load on demand ([#94](https://github.com/awaisjameel/lumen/pull/94), [#110](https://github.com/awaisjameel/lumen/pull/110)). Accepted cost: the first search on a very large library may wait for the vectors |
| [#81](https://github.com/awaisjameel/lumen/issues/81) | Ranking, text matches and pending counts are bounded ([#95](https://github.com/awaisjameel/lumen/pull/95), [#111](https://github.com/awaisjameel/lumen/pull/111)). No vector index was needed |
| [#82](https://github.com/awaisjameel/lumen/issues/82) | Indexing reads, writes and decodes less, and keeps the visible day in place ([#150](https://github.com/awaisjameel/lumen/pull/150) lists the parts). 100,000 mixed assets went through every stage in [#139](https://github.com/awaisjameel/lumen/pull/139) |
| [#83](https://github.com/awaisjameel/lumen/issues/83) | Cached viewing copies skip the render queue ([#97](https://github.com/awaisjameel/lumen/pull/97), [#113](https://github.com/awaisjameel/lumen/pull/113)). First opening did not clearly improve |
| [#84](https://github.com/awaisjameel/lumen/issues/84) | One probe serves playback and indexing ([#98](https://github.com/awaisjameel/lumen/pull/98), [#114](https://github.com/awaisjameel/lumen/pull/114)). Sampling in one pass was rejected: it changed the frames |
| [#85](https://github.com/awaisjameel/lumen/issues/85) | Face review is paged and its ranking reused ([#99](https://github.com/awaisjameel/lumen/pull/99), [#115](https://github.com/awaisjameel/lumen/pull/115)) |
| [#86](https://github.com/awaisjameel/lumen/issues/86) | Previews are bounded and album lists batched ([#100](https://github.com/awaisjameel/lumen/pull/100), [#119](https://github.com/awaisjameel/lumen/pull/119)). Places was already grouped |
| [#87](https://github.com/awaisjameel/lumen/issues/87) | Dense duplicate groups are skipped and event regrouping allocates less ([#103](https://github.com/awaisjameel/lumen/pull/103)) |
| [#88](https://github.com/awaisjameel/lumen/issues/88) | Blocked media is paged and Shift ranges resolve in the store ([#104](https://github.com/awaisjameel/lumen/pull/104)) |
| [#89](https://github.com/awaisjameel/lumen/issues/89) | File batches plan, prepare and publish within bounds; a slow drive is written one file at a time ([#151](https://github.com/awaisjameel/lumen/pull/151) is the last part) |

## Not measured

- A spinning hard disk: none was available. The rules that keep such a drive to
  one reader and one writer have automated tests, not timings.
- A complete AI index of 100,000 assets on the CPU, which at the rate above
  would take about seven hours. CPU-only operation was measured on 300.
- A PC with little memory or few processors, and running on battery.

## Repeating it

The [end-to-end guide](../../e2e/README.md#performance) has the commands.
`perf/compare.mjs` now takes every workflow in the first table on two builds;
until this round it measured only their starts and idle memory.
