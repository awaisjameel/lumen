# End-to-end audit, 2 December 2026

The audit started from `main` at `8f3a06d`. It read the media, scanner, index, search, people, file-operation and frontend paths, probed the production build in WebView2 with scratch libraries, and repaired what it found. Each behavioural repair below has a regression test. A 102-file corpus of awkward media (wrong names, damage, unusual codecs and sizes) and the [live-files suite](../../e2e/README.md) supplied the native evidence.

## Repairs

### Files and indexing

| Finding | Repair and coverage |
| --- | --- |
| A photo whose extension names another format (a JPEG saved as `.heic`, `.bmp` or `.jxl`; a JPEG XL named `.jpg`) failed to open, or was shown on its side because the decoder its name chose did not read its EXIF. | The first bytes choose the decoder (`contentFamily`), camera RAW excepted. Metadata and thumbnail versions moved on with a rule that reads again only what may have been misread. |
| A file or folder renamed only in case (`one.jpg` to `ONE.JPG`) kept its old name in the library. | The scanner records the new spelling without reading the file again, and names a scanned folder as the disk does. Scanner regression and native check. |
| A thumbnail left empty or zeroed by a power cut was served as a broken picture for good. | It counts as missing and is made again from the original. |
| A damaged viewing copy, or one another program held open, stopped the photo from opening. | A copy that cannot be read is rendered again, and trimming skips a file it cannot remove. |
| A libvips failure could report another file's error. | The log lines of the file being read are the ones reported. |

### Viewer and player

| Finding | Repair and coverage |
| --- | --- |
| While photos were indexed, the viewer read the open photo's details again every second and treated them as a new picture. A RAW, HEIC or TIFF fell back to its thumbnail and was rendered again, and a multi-page TIFF returned to its first page. | Only what decides how the picture is shown starts it again. Component regression, and a native check that watches every frame. |
| The filmstrip was taken away at each step and each library change, which could resize the picture. | It stays until the next neighbours have been read, and goes at once when a block changes. The end of an old neighbourhood no longer disables Next or Previous. |
| A saved playback position could be overwritten before it had been read, and a video watched to its end resumed at its last frame. | Positions are saved only once the old one is known. A finished video starts again. |
| Seeking a converted video to its end asked for an empty stream. | A conversion starts no later than a second before the end, in the player and the engine. |
| Long screenshots, panoramas and the largest tiles were blurred in the grid. | They use the large thumbnail. |

### State lost while the library changes

| Finding | Repair and coverage |
| --- | --- |
| In the compression workspace any library change cleared the chosen copies, and a plan that finished meanwhile was never shown. | The run is read again in place. Only a block clears it. |
| An open export history closed about once a second during indexing. | The list stays until the next is read. |
| Reloading the faces of a person could collapse the grid to its first page. | A ranking that changes during the read starts it again at the same length. |
| A list that took longer than three seconds to read was superseded before it could be shown, so it would not appear until indexing ended. | A live reload waits for the one before it. |
| Places, Events and the place names in a collection header blanked or moved the page at each background reload. | What is shown stays until the next read. Only a refresh the user asked for is announced. Privacy changes and failed reads still clear at once. |

### Native suites

- The hosted `collection-places` failure on `main` was the header blanking described above, seen by a check that runs at that moment.
- The hosted `coverage-selection` failure was in the suite. It intercepted requests while the app was still loading, which left the window blank in one of eight local launches and in none of eight without it. It now waits for the first grid.
- `live-files` is new: 33 checks of files that change while they are watched, a folder that goes away and returns, and a Lumen killed three times in the middle of indexing.

## Verification

On the branch's production build:

- `npm --prefix frontend run check` is clean and Vitest passes 1,241 of 1,241.
- The Go race run passes in every named package. `scripts/lint.sh` passes, including the large-library latency budgets, none of which changed.
- All 25 native suites pass. The new `live-files` suite passes 33 of 33. `viewer` and `file-tools` ask WebView2 for full screen, which Windows refuses while another window has just taken the foreground. A busy desktop failed their full-screen checks once, and on a quiet desktop they pass 63 of 63 and 14 of 14. Under the same conditions `search-history` missed a typed search in a few runs. On a quiet desktop it passes eight runs in eight on this branch, as on `main`.

## Left open

- An impossible EXIF date such as 30 February becomes 2 March. The EXIF library normalises it before Lumen sees it.
- The real face and camera corpora, further Windows and GPU combinations, and signed public delivery stay with the [release status](../release-status.md).
