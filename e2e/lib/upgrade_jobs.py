"""Read the upgrade suite's durable OCR jobs without changing its library."""

import json
import sys
from pathlib import Path

from scratch_db import read_scratch


def jobs(data_dir: Path) -> list[dict[str, object]]:
    with read_scratch(data_dir) as connection:
        return [
            dict(row)
            for row in connection.execute(
                "SELECT asset_id, status, model_version, error FROM asset_jobs WHERE stage = 'ocr' ORDER BY asset_id"
            )
        ]


if __name__ == "__main__":
    print(json.dumps(jobs(Path(sys.argv[1]))))
