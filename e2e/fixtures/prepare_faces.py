"""Reproduce the offline London Set portraits from the six pinned Figshare v5 archives.

    python e2e/fixtures/prepare_faces.py

Only fixture preparation uses the network. Source archives and original photographs
stay in e2e/.cache/faces; the desktop and Go suites use the small JPEGs in fixtures/faces.
"""

import hashlib
import shutil
import tempfile
import urllib.request
import zipfile
from pathlib import Path

from PIL import Image

FIXTURES = Path(__file__).resolve().parent
CACHE = FIXTURES.parent / ".cache" / "faces" / "london-v5"
# Archive ID, view, original photo suffix, SHA-256. Subjects 001..012 in every view.
ARCHIVES = (
    (8541961, "neutral_front", "03", "9fe8aa6f722008edfdec2dd956572316a107590573b1239c080ae0a89d2fa001"),
    (8541964, "smiling_front", "08", "69d3d80023345e358b9a5eac47ad9481dbb98985c84b5c56214b149f05690fca"),
    (8545675, "neutral_left_3quarter", "02", "bd9868d810672cf099217fa9da6df58c3b94ef7584aa5443cd3c18ed7ec49503"),
    (8545681, "neutral_right_3quarter", "04", "d2f41656824e3cc4c31c1a528059864c4dc5521383877286529c7640d8797a97"),
    (8545741, "smiling_left_3quarter", "07", "97293d93f0933ef5d81423beb013fbe216786cfa95e1f25ece6f6642ce20fdec"),
    (8545747, "smiling_right_3quarter", "09", "a284368d2d60235a1213185ebb8097d51d4a11434f57ebe65e8f2bdf14f47c0d"),
)


def digest(path: Path) -> str:
    with path.open("rb") as file:
        return hashlib.file_digest(file, "sha256").hexdigest()


def archive(file_id: int, expected: str) -> Path:
    path = CACHE / "archives" / f"{file_id}.zip"
    if path.exists() and digest(path) == expected:
        return path
    with tempfile.TemporaryDirectory(dir=path.parent) as tmp:
        download = Path(tmp) / path.name
        with (
            urllib.request.urlopen(f"https://ndownloader.figshare.com/files/{file_id}", timeout=120) as src,
            download.open("wb") as dst,
        ):
            shutil.copyfileobj(src, dst)
        if digest(download) != expected:
            raise ValueError(f"Unexpected SHA-256 for Figshare file {file_id}")
        download.replace(path)
    return path


def main() -> None:
    originals = CACHE / "originals"
    output = FIXTURES / "faces"
    for folder in (CACHE / "archives", originals, output):
        folder.mkdir(parents=True, exist_ok=True)
    for file_id, view, suffix, expected in ARCHIVES:
        with zipfile.ZipFile(archive(file_id, expected)) as source:
            for subject in range(1, 13):
                name = f"{subject:03}_{suffix}.jpg"
                original = originals / name
                original.write_bytes(source.read(f"{view}/{name}"))
                with Image.open(original) as image:
                    image.thumbnail((640, 640), Image.Resampling.LANCZOS)
                    image.convert("RGB").save(output / name, quality=85, optimize=True)


if __name__ == "__main__":
    main()
