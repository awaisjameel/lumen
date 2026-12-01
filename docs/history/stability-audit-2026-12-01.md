# Windows application stability audit, 1 December 2026

The audit started from the collection-preview changes in [PR #100](https://github.com/awaisjameel/lumen/pull/100). Native checks used independent scratch libraries, Windows 11 and the production build in WebView2. The installer acceptance attempt used a Windows 11 Sandbox with networking disabled.

## Repairs

| Finding | Repair and coverage |
| --- | --- |
| The photo zoom and More actions menus would stay closed when clicked. The compression workspace could not be opened from the viewer. | The navigation dropdown passes open-state changes to its caller. A component test opens the controlled menu and checks that selecting an item closes it. The viewer and compression suites exercise the actual controls. |
| A recognised camera file with neither a thumbnail nor a usable decoder could request an impossible render. | The viewer shows an unavailable-preview state with the existing Open action. Photos with only a thumbnail keep that preview and show the applicable message. The format suite visits both cases and checks the bridge log for unexpected errors. |
| The paused video could say autoplay was off with that preference enabled. Bright video could make the autoplay caption hard to read. | Keep Play available after pausing, show the caption only when autoplay is disabled, and give it the same dark backing as other video overlays. |
| Blocking the final item in a collection could retire its card while a preview was reading it. | The collection service returns an empty preview for a retired scope. A Go regression and native privacy recovery cover the transition. The repair is in PR #100. |
| Several native checks could run before the control or data they exercised was ready. The upgrade also treated its own privacy probe as an error. | Navigation and recovery wait for collection rows or the app shell. Playback waits for inspection to populate the selected track. Branding and compression settle active requests before reload or restart. The settings suite waits for the decoded GIF source. Places measures refresh spacing and holds Undo using the notification's hover behaviour. Upgrade enters the PIN through the running app and expects a refusal only for its dedicated blocked-thumbnail probe. |
| The frontend lockfile resolved a version of `cross-spawn` affected by Windows command-injection advisories. | The lockfile resolves 7.1.2 within the existing dependency ranges. [Upstream security release](https://github.com/moxystudio/node-cross-spawn/releases/tag/v7.1.1) |

## Native coverage

All 23 standard native suites passed on the extracted package, for 647 checks. The application processes used only Windows system locations on `PATH`. The final workspace production build produced the same frontend file hashes as the package.

| Area | What was exercised |
| --- | --- |
| Image and video | Thumbnails, inspector and preview updates, 13 camera RAW families, HEIC, TIFF pages, animated images, JPEG XL, zoom and rotation, comparison, slideshow, playback, older video containers, audio and subtitles, frame and image export |
| Library and organisation | Onboarding and folder indexing, albums and smart rules, tagging, Places and Events, People, search history, selection and file actions, move and Undo, Trash, restart and recovery, privacy and blocked media |
| AI and text | The GPU indexed a seven-image fixture with zero queue errors. Semantic search ranked the expected photo first for two queries and automatically labelled the matching assets Cats and Coffee. Both Thing queries returned their labelled photo. Three variants of a real portrait clustered together, and face identities survived restart. A labelled screenshot ranked first for its recognised text before and after restart. A local CPU/GPU comparison found the same three faces across four photos. |
| Interface and settings | Keyboard and command navigation, both themes, narrow windows, preferences and presets, cache controls and reset, compression, offline update settings and local update safeguards |

The HEIC check used the [libheif sample](https://github.com/strukturag/libheif/blob/master/examples/example.heic) and rendered it at 1280 × 854. See [installer acceptance](../../e2e/installer/README.md#extracted-payload-and-native-workflows) for the normal package verification command.

## Package and upgrade

- The unsigned installer built successfully. All 49 extracted-payload checks passed, and the 13 scratch installation layout checks passed. The audited installer SHA-256 is `66de75bdfc4a26066dd61194ad1292b93c0a166d455cd1ff8d7147e989b78978`. Rebuilding the same frontend source after the lockfile repair produced identical file hashes.
- The previous executable came from the published v0.13.0 installer, verified against its release checksum. All 16 scratch library upgrade checks passed, covering user corrections, tags, albums, preferences, privacy, and visible and blocked photos' queued OCR work.
- Windows Application Control blocked execution of the published v0.13.0 installer in the clean Sandbox after the clean-account check. Installed upgrade, reinstall, uninstall and clean-machine AI startup stayed open.

## Source and latency checks

- All 1,216 frontend tests passed. The Go race suite passed with the native image and model runtime present. The optional RAW directory contained 32 samples. The Go check found no reachable vulnerabilities. npm reported zero high or critical findings and twelve moderate transitive advisories after the lockfile repair.
- All 135 figures met their ceilings in the isolated local 100,000-photo benchmark. The first local run exceeded several ceilings while other builds and tests were active. The [hosted benchmark](https://github.com/awaisjameel/lumen/actions/runs/46702037914/job/142838206626) also met every configured ceiling on the navigation-readiness commit.

The [release status](../release-status.md) records the outstanding release gates for the flat beta upgrade, real face and camera corpora, additional Windows and GPU combinations, and signed public delivery.
