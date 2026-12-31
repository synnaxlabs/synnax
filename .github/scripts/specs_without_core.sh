#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Prints the spec files of the TypeScript package in the current directory that need no
# Core, one per line.
#
#   specs_without_core.sh
#
# A helper is a source file that creates a test client. A spec needs a Core when it
# creates a test client, reads the test connection, or imports a helper. A spec also
# needs a Core when it imports a barrel that re-exports a helper with `export *` and
# names one of the helper's exports. The name check keeps the specs that import the
# barrel only for helpers with no Core.

set -euo pipefail

sources=(-- 'src/*.ts' 'src/*.tsx' ':!*.spec.ts' ':!*.spec.tsx')
specs=(-- '*.spec.ts' '*.spec.tsx')

# Prints the import path of a source file.
module() {
    local path=${1#src/}
    path=${path%.*}
    echo "@/${path%/index}"
}

# Prints a pattern that matches an import of the module path in quotes. The pattern holds
# no quote, since Git for Windows drops the quotes from an argument to git.exe.
imports() {
    echo "[^[:alnum:]_/.@-]${1//./\\.}[^[:alnum:]_/.-]"
}

pattern='create(Proxied)?TestClient|test(ClientParams|CoreAddress)|CONNECTION_PARAMS'
helpers=$(git grep -l -E 'create(Proxied)?TestClient' "${sources[@]}" || true)
# Each line holds a module and the names a spec must use to need a Core through it.
queue=
while read -r helper; do
    [ -n "$helper" ] || continue
    pattern+="|$(imports "$(module "$helper")")"
    names=$(sed -n -E \
        's/^export (async )?(const|let|function|class) ([A-Za-z0-9_$]+).*/\3/p' \
        "$helper" | paste -sd '|' -)
    if [ -n "$names" ]; then queue+="$(module "$helper") $names"$'\n'; fi
done <<< "$helpers"

core=$(git grep -l -E "$pattern" "${specs[@]}" || true)$'\n'
while [ -n "$queue" ]; do
    read -r target names <<< "${queue%%$'\n'*}"
    queue=${queue#*$'\n'}
    barrels=$(git grep -l -E "^export \\* from $(imports "$target")" "${sources[@]}" || true)
    while read -r barrel; do
        [ -n "$barrel" ] || continue
        queue+="$(module "$barrel") $names"$'\n'
        core+=$(comm -12 \
            <(git grep -l -E "$(imports "$(module "$barrel")")" "${specs[@]}" | sort) \
            <(git grep -l -w -E "$names" "${specs[@]}" | sort))$'\n'
    done <<< "$barrels"
done

comm -23 <(git ls-files "${specs[@]}" | sort -u) <(echo "$core" | sed '/^$/d' | sort -u)
