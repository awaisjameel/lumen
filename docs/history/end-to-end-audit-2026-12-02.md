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

## Follow-up on the merged application

The follow-up started from `4c9547b`. The EXIF reader now checks the camera's date fields before converting them to wall-clock seconds. A valid digitisation date can supply the capture date when the original is impossible. The index and the inspector read the same primary-image tags, including the exposure, lens, aperture and ISO on PNG. The metadata upgrade repairs affected photo dates and the original date retained beneath a user correction. Videos and previously compatible camera RAW keep their metadata. LibRaw still converts a RAW file's date to a timestamp before Lumen sees it, so an impossible date in a RAW file still moves into March.

A review of the branch kept the old reader's tolerance of text after the fixed-width date, such as fractional seconds or a zone, and its reading of an ISO tag written with several values. Exposure and aperture now read the same in the inspector whether LibRaw or the EXIF reader found them.

On 1,066 inputs, the before-and-after metadata comparison changed the impossible February date and removed a control character from one camera name. The other 1,064 results agreed. JPEG and PNG regression files exercise the leap-day fallback through the decoder, the store and the native application.

The upgrade suite opened a library created with the previous executable. A JPEG that had appeared on 2 March 2023 moved to its valid capture time on 29 February 2024. A second photo kept its user-chosen date while its retained original changed to the valid leap day. All 19 upgrade checks passed, including durable OCR work and the visibility of blocked files.

The [offline portrait fixture](../../e2e/fixtures/faces/README.md) adds 72 licensed photographs of twelve participants with six poses and expressions each. Regenerating the JPEGs from the pinned source archives reproduced every file byte for byte. The packaged app found one face in each portrait. It placed 60 photographs into ten groups that agreed with the source participant IDs. For each of the remaining two participants, two photos passed the clarity filter. Lumen requires three to form a group. Manual naming placed all twelve remaining faces correctly. Names, membership and user-confirmed placements survived a restart. CPU and DirectML agreed on all 24 comparison photos on the test PC.

### Verification on this Windows PC

- All 719 checks in the 26 packaged desktop suites passed across the full run and a focused rerun. The People relationship fixture had reloaded the page during its own setup request. It now waits for its seeded data before reloading. The formats suite waits for the current filename, decoded photo or unavailable state, and the end of each converted video. All 59 format checks passed. A separate HEIC check decoded the thumbnail and the 1280×854 viewing copy in WebView2. The development showcase passed all six checks after its harness waited for the rendered shell before opening the showcase.
- The Go race run passed 1,663 tests and subtests, including 32 real camera files. The Windows account could not create the symbolic link for one export subtest. Two subprocess helper tests skipped when called directly. The frontend passed all 1,241 tests. The full static checks passed. The frontend dependency audit reported twelve moderate findings and zero high or critical findings.
- On a seven-image library, the packaged app ranked the correct cat and coffee photos first, assigned the Cats and Coffee labels and grouped three portrait variants. The OCR model read all three lines of a synthetic receipt. The text was searchable after restart.
- All 49 installer payload checks and 13 scratch installation-layout checks passed. Windows Sandbox confirmed a clean account, then Application Control refused the unsigned installer. Clean installation, installed upgrade and uninstall remain unverified on this build.
- The thumbnail probe indexed 3,600 generated originals, then 1,800 more, with zero indexing errors. On this PC the 95th-percentile frame interval was 16.9 ms scrolling normally, 66.7 ms while indexing, and 100.2 ms in a fifty-screen fling. The untraced fling measured 100.1 ms. The blocked-thumbnail checks passed and the scratch WebView cache scan found no copy of the tested thumbnail.
- The 100,000-photo store benchmark passed all 135 latency ceilings on a full repeat. On the first run one 64-face write took 7.353 ms against its 7.000 ms ceiling. On the repeat it took 3.502 ms. The budgets are unchanged.
- Across two runs on a 600-photo library, median launch to a usable grid was 1.26–1.53 seconds, warm search was 164–281 ms and stepping to the next photo was 83–90 ms. The previous executable measured 1.18 seconds, 184 ms and 84 ms respectively. After development-mode testing, the production executable rebuilt byte for byte to the one extracted from the installer.
