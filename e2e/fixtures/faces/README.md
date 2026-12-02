# Real portraits for People acceptance

These are photographs by Lisa DeBruine and Benedict Jones from the [Face Research Lab London Set, version 5](https://doi.org/10.6084/m9.figshare.5047666.v5), licensed under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/). The authors provide the consent statement and acquisition details with the dataset.

The 72 JPEGs show participants 001–012 from six different camera captures each. The first three digits are the source participant identifier. Suffixes 02, 03 and 04 denote neutral left three-quarter, front and right three-quarter views. Suffixes 07, 08 and 09 denote the corresponding smiling views. The fixture retains the source filenames, resizes each photograph to 640 pixels and re-encodes it as a JPEG without source metadata.

At the fixture resolution, ten participants have at least three photographs passing Lumen's face clarity rules. Participants 010 and 012 each have two. The suite checks all twelve identities, including manual naming of the two groups the model leaves unplaced.

Run `node e2e/run.mjs real-faces` against a production build. Go face tests use this folder by default. To exercise another corpus, set `LUMEN_FACE_PHOTOS`. The images stay in the test tree and are excluded from the application and installer.

To reproduce the fixture from the published originals with the repository's pinned Pillow version, run `python e2e/fixtures/prepare_faces.py` from the repository root. The [preparation script](../prepare_faces.py) checks the six Figshare archive SHA-256 digests and retains those archives and the full-resolution selected originals under `e2e/.cache/faces/london-v5/`. Both test suites run from the included JPEGs offline.
