"""Summarise stage outcomes by format in a closed scratch library."""

import json
import sys
from pathlib import Path

from scratch_db import read_scratch


def outcomes(data_dir: Path) -> list[dict[str, object]]:
    with read_scratch(data_dir) as connection:
        return [
            dict(row)
            for row in connection.execute("""
                SELECT a.kind, lower(a.ext) AS format, j.stage, j.status, count(*) AS count
                FROM asset_jobs j JOIN assets a ON a.id = j.asset_id
                GROUP BY a.kind, lower(a.ext), j.stage, j.status
                ORDER BY a.kind, format, j.stage, j.status
            """)
        ]


if __name__ == "__main__":
    print(json.dumps(outcomes(Path(sys.argv[1]))))
