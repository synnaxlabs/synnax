#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Relocks the Python workspace so the package in the current directory gets the newest
# release or pre-release of each runtime dependency, transitive ones too. An override
# removes every bound on the direct runtime dependencies of the published packages, so
# a cap in an unpublished member or a dev tool does not hide a next major. Releases
# under a day old are skipped, as one can still be uploading its wheels. Dev tools keep
# their locked versions. It rewrites the root pyproject.toml and uv.lock, so run it
# only in a CI checkout.

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
PUBLISHED=(alamos/py client/py freighter/py x/py)

uv run --no-project python - "$ROOT_DIR" "${PUBLISHED[@]}" << 'EOF'
import re
import sys
import tomllib
from pathlib import Path

root = Path(sys.argv[1])
workspace = tomllib.loads((root / "pyproject.toml").read_text())["tool"]["uv"]
internal = set(workspace["sources"])
names = set()
for package in sys.argv[2:]:
    project = tomllib.loads((root / package / "pyproject.toml").read_text())
    for dependency in project["project"]["dependencies"]:
        name = re.match(r"[A-Za-z0-9._-]+", dependency)[0]
        if name not in internal:
            names.add(name)
if not names:
    sys.exit("The published packages list no runtime dependencies.")
if "override-dependencies" in workspace:
    sys.exit("The root pyproject.toml already sets override-dependencies.")
overrides = ", ".join(f'"{name}"' for name in sorted(names))
pyproject = (root / "pyproject.toml").read_text()
if pyproject.count("\n[tool.uv]\n") != 1:
    sys.exit("The root pyproject.toml needs exactly one [tool.uv] table.")
pyproject = pyproject.replace(
    "\n[tool.uv]\n", f"\n[tool.uv]\noverride-dependencies = [{overrides}]\n"
)
(root / "pyproject.toml").write_text(pyproject)
print(f"Removed the bounds on {overrides}.")
EOF

names=$(uv export --frozen --no-dev --no-emit-workspace --no-hashes --no-header \
    --no-annotate | sed 's/[=; ].*//')
if [[ -z $names ]]; then
    echo "uv export listed no runtime dependencies." >&2
    exit 1
fi
upgrades=()
while read -r name; do
    upgrades+=(--upgrade-package "$name" --prerelease-package "$name=allow")
done <<< "$names"
uv lock --exclude-newer "1 day" "${upgrades[@]}"
