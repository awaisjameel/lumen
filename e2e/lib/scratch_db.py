"""Read a closed scratch library without evaluating its path and name indexes."""

import sqlite3
from collections.abc import Iterator
from contextlib import contextmanager
from pathlib import Path
from typing import Never


def schema_fold(_value: object) -> Never:
    raise RuntimeError("scratch inspection must not evaluate fold()")


@contextmanager
def read_scratch(data_dir: Path) -> Iterator[sqlite3.Connection]:
    uri = (data_dir / "library.db").resolve().as_uri() + "?mode=ro"
    connection = sqlite3.connect(uri, uri=True, timeout=5)
    try:
        # SQLite validates the expression indexes when opening the schema.
        connection.create_function("fold", 1, schema_fold, deterministic=True)
        connection.row_factory = sqlite3.Row
        yield connection
    finally:
        connection.close()
