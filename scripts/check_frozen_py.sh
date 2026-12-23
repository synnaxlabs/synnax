#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Usage: check_frozen_py.sh <directory> <python>
#
# Builds an app that uses the wheels in <directory>/dist with a plain `pyinstaller
# app.py`, as the docs tell users to, then runs it. The app checks its version, makes a
# DataFrame, loads the keyring backends, and checks that a client with no Core fails as
# unreachable. Run check_wheels_py.sh first, which builds the wheels. It runs on Linux,
# macOS, and Windows, and reads no keychain entry.

set -euo pipefail

work=$(cd "$1" && pwd)/frozen
python=$2
rm -rf "$work"
mkdir "$work"

cat > "$work/app.py" << 'EOF'
import importlib
import sys
from importlib.metadata import entry_points

import keyring

import synnax as sy

if sy.__version__ != sys.argv[1]:
    sys.exit(f"synnax.__version__ is {sy.__version__}, not {sys.argv[1]}")

# pandas loads here on Python 3.15.
if len(sy.Frame({"data": [1.0, 2.0]}).to_df()) != 2:
    sys.exit("The DataFrame does not have 2 rows")

# keyring finds its backends through the entry points in its metadata.
backends = entry_points(group="keyring.backends")
if not backends:
    sys.exit("The app has no keyring metadata")
for backend in backends:
    backend.load()

# A Linux runner has no Secret Service, so only the library of the backend can load. The
# computed name keeps PyInstaller from finding the import here.
if sys.platform == "linux":
    importlib.import_module("".join(["secret", "storage"]))
else:
    want = {"darwin": "macOS", "win32": "Windows"}[sys.platform]
    got = type(keyring.get_keyring()).__module__
    if got != f"keyring.backends.{want}":
        sys.exit(f"keyring chose {got}, not the {want} backend")

try:
    sy.Synnax()
except sy.Unreachable:
    pass
else:
    sys.exit("The client connected to a Core that does not exist")
EOF

bin=bin
exe=
case "$(uname -s)" in
    MINGW* | MSYS* | CYGWIN*)
        bin=Scripts
        exe=.exe
        ;;
esac

# uv reads its settings from the working directory, so it runs away from the workspace.
cd "$work"
uv venv --quiet --python "$python" venv
uv pip install --quiet --python "venv/$bin/python$exe" ../dist/*.whl pyinstaller==6.22.3
version=$("venv/$bin/python$exe" -I -c \
    'from importlib.metadata import version; print(version("synnax"), end="")')
"venv/$bin/pyinstaller$exe" --log-level WARN app.py
# Nothing listens on the port.
SYNNAX_CLIENT_HOST=localhost SYNNAX_CLIENT_PORT=9090 SYNNAX_CLIENT_API_KEY=key \
    "dist/app/app$exe" "$version"
echo "The frozen app works on Python $python"
