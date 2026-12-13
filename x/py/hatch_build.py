#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import shutil
from pathlib import Path
from typing import Any, override

from hatchling.metadata.plugin.interface import MetadataHookInterface

_LICENSE_FILES = ("LICENSE", "licenses/BSL.txt", "licenses/APL.txt")


class LicenseHook(MetadataHookInterface):
    """Copies the license notice and texts of the repository into the package and
    sets project.license-files to them. Hatchling resolves license-files before any
    build hook runs, and runs a metadata hook only for a dynamic field, so the hook
    owns that field. An sdist already holds the copies.
    """

    PLUGIN_NAME = "custom"

    @override
    def update(self, metadata: dict[str, Any]) -> None:
        root = Path(self.root)
        in_sdist = (root / "PKG-INFO").is_file()
        for name in _LICENSE_FILES:
            target = root / name
            if in_sdist:
                if not target.is_file():
                    raise FileNotFoundError(f"The sdist has no {name}")
                continue
            source = root.parent.parent / name
            if not source.is_file():
                raise FileNotFoundError(
                    f"{source} is missing. Build the package from a tree that holds "
                    "the LICENSE file and the licenses folder of the repository."
                )
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(source, target)
        metadata["license-files"] = list(_LICENSE_FILES)
