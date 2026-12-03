"""Add a 10,000-item day to the timeline suite's closed scratch library."""

import json
import os
import sqlite3
import sys
from pathlib import Path

DAY_SIZE = 10_000
PAGE_SIZE = 128
DAY_START = 1_893_456_000  # 2030-01-01 UTC


def seed(data: Path) -> None:
    with sqlite3.connect(data / "library.db") as db:
        db.execute("PRAGMA foreign_keys = ON")
        db.create_function("fold", 1, lambda value: str(value).casefold(), deterministic=True)
        templates = db.execute(
            """SELECT assets.id, files.path FROM assets JOIN files ON files.asset_id = assets.id
            WHERE kind = 'photo' AND thumb_version > 0 AND trashed_at IS NULL ORDER BY assets.id LIMIT 16"""
        ).fetchall()
        newest = db.execute("SELECT max(id) FROM assets").fetchone()[0] + DAY_SIZE
        db.execute(
            """WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x < ?)
            INSERT INTO assets (id, content_hash, kind, ext, taken_at, added_at, width, height,
                thumb_version, date_from)
            SELECT ? - x + 1, printf('timeline-%016x', x), 'photo', '.jpg', ? + ? - x, 0, 300, 200, x <= 512, 'exif'
            FROM n""",
            (DAY_SIZE, newest, DAY_START, DAY_SIZE),
        )
        originals = data / "originals"
        originals.mkdir()
        source = db.execute("INSERT INTO sources (path, enabled, added_at) VALUES (?, 0, 0)", (str(originals),))
        for offset in range(512):
            asset = newest - offset
            template, path = templates[offset % len(templates)]
            for size in (256, 1024):
                cache = data / "thumbs" / str(size)
                dest = cache / f"{asset % 256:02x}" / f"{asset}.jpg"
                dest.parent.mkdir(exist_ok=True)
                os.link(cache / f"{template % 256:02x}" / f"{template}.jpg", dest)
            if PAGE_SIZE - 2 <= offset <= PAGE_SIZE + 1:
                target = originals / f"{asset}.jpg"
                os.link(path, target)
                stat = target.stat()
                db.execute(
                    "INSERT INTO files (asset_id, source_id, path, size, mtime) VALUES (?, ?, ?, ?, ?)",
                    (asset, source.lastrowid, str(target), stat.st_size, stat.st_mtime_ns),
                )
    print(json.dumps({"day": "2030-01-01", "count": DAY_SIZE, "newest": newest, "pageSize": PAGE_SIZE}))


if __name__ == "__main__":
    seed(Path(sys.argv[1]).resolve())
