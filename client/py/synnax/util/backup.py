#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import os
from pathlib import Path

from x.fs import FilePath


def check_backup_path(dest: FilePath) -> None:
    """Raises a ValueError if dest, the path to write a backup to, does not end in
    ``.tar``."""
    if Path(dest).suffix.lower() != ".tar":
        raise ValueError(
            f"the path of a backup must end in .tar, not {os.fspath(dest)!r}"
        )
