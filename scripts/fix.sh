#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Adds copyright headers to files and formats them with the tools CI checks.
#
#   scripts/fix.sh            files changed against the merge base with origin/main,
#                             untracked files included
#   scripts/fix.sh --staged   staged files, then stages the fixes again; in a merge,
#                             only those that differ from every parent
#   scripts/fix.sh <file...>  the files given
#
# A missing Prettier fails the run for a file CI checks with it: one that is not Go,
# Python, C++, or go.sum, and that no .prettierignore or .gitignore ignores. Another
# missing formatter is skipped with a warning. With --staged, a partially staged file
# has its staged copy fixed and staged, and its working copy fixed but not staged. A
# fixer that fails on the working copy does not fail the run.

set -euo pipefail

PREFIX=$(git rev-parse --show-prefix)
cd "$(git rev-parse --show-toplevel)"

FILES=()
add_files() {
    local f
    while IFS= read -r -d '' f; do
        [ -f "$f" ] && FILES+=("$f")
    done
}

# Lists staged files in byte order. -O/dev/null keeps diff.orderFile from changing it.
staged_diff() {
    git diff --cached --name-only -O/dev/null -z "$@" --
}

# Drops the files whose staged content matches the given commit. FILES and the Git output
# are both in byte order, so one pass over each finds the common names.
drop_unchanged_from() {
    local LC_ALL=C kept=() i=0 f
    while IFS= read -r -d '' f; do
        while [ $i -lt ${#FILES[@]} ] && [[ ${FILES[i]} < $f ]]; do
            i=$((i + 1))
        done
        [ $i -lt ${#FILES[@]} ] || break
        [ "${FILES[i]}" != "$f" ] || kept+=("$f")
    done < <(staged_diff --no-renames "$1")
    FILES=(${kept[@]+"${kept[@]}"})
}

STAGED=0
if [ "${1:-}" = "--staged" ]; then
    STAGED=1
    add_files < <(staged_diff --diff-filter=ACMR)
    MERGE_HEADS=$(git rev-parse --git-path MERGE_HEAD)
    if [ -f "$MERGE_HEADS" ]; then
        while read -r parent; do
            drop_unchanged_from "$parent"
        done < "$MERGE_HEADS"
    fi
elif [ $# -gt 0 ]; then
    for f in "$@"; do
        [[ $f == /* ]] || f="$PREFIX$f"
        [ -f "$f" ] && FILES+=("$f")
    done
else
    base=$(git merge-base HEAD origin/main)
    add_files < <(git diff --name-only --diff-filter=ACMR -z "$base")
    add_files < <(git ls-files --others --exclude-standard -z)
fi

if [ ${#FILES[@]} -eq 0 ]; then
    exit 0
fi

WARNED=0
skip() {
    [ "$WARNED" = "1" ] || echo "fix.sh: $1 not found; $2 files are not formatted." >&2
}

# Fixers write through a symlink to its target, so links are not fixed.
fix() {
    local f files=() pretty=() go=() py=() cpp=()
    for f in "$@"; do
        [ -L "$f" ] && continue
        files+=("$f")
        case "$f" in
            # A module run of golangci-lint fmt skips testdata, but a file argument does
            # not. Analyzer fixtures need their long lines for their want comments.
            testdata/*.go | */testdata/*.go) ;;
            *.go) go+=("$f") ;;
            *.py | *.pyi) py+=("$f") ;;
            *.cpp | *.hpp | *.h | *.cc) cpp+=("$f") ;;
            go.sum | */go.sum | go.work.sum | */go.work.sum) ;;
            *) pretty+=("$f") ;;
        esac
    done
    [ ${#files[@]} -gt 0 ] || return 0
    scripts/update_copyrights.sh "${files[@]}" > /dev/null
    if [ -x node_modules/.bin/prettier ]; then
        node_modules/.bin/prettier --write --ignore-unknown --log-level warn -- \
            "${files[@]}"
    elif [ ${#pretty[@]} -gt 0 ]; then
        local source pattern path
        while IFS= read -r -d '' source && IFS= read -r -d '' _ \
            && IFS= read -r -d '' pattern && IFS= read -r -d '' path; do
            [ -z "$source" ] || [[ $pattern == '!'* ]] || continue
            echo "fix.sh: Prettier not found. Run pnpm install to format $path." >&2
            return 1
        done < <(printf '%s\0' "${pretty[@]}" \
            | git -c core.excludesFile=.prettierignore check-ignore --no-index -z -n -v \
                --stdin || true)
    fi
    if [ ${#go[@]} -gt 0 ]; then
        if command -v golangci-lint > /dev/null; then
            golangci-lint fmt "${go[@]}"
        else
            skip "golangci-lint" "Go"
        fi
    fi
    if [ ${#py[@]} -gt 0 ]; then
        if command -v uv > /dev/null; then
            local ruff=(uv run --quiet --frozen --package synnax-scripts ruff)
            "${ruff[@]}" check --quiet --force-exclude --select I --fix --exit-zero \
                -- "${py[@]}"
            "${ruff[@]}" format --quiet --force-exclude -- "${py[@]}"
        else
            skip "uv" "Python"
        fi
    fi
    if [ ${#cpp[@]} -gt 0 ]; then
        if command -v clang-format > /dev/null; then
            scripts/clang_format.sh --files "${cpp[@]}" > /dev/null
        else
            skip "clang-format (run scripts/install_clang_format.sh)" "C++"
        fi
    fi
    WARNED=1
}

# The working copies of partially staged files wait in SAVED while their staged copies
# are fixed. The trap puts them back if a fixer fails.
PARTIAL=()
SAVED=$(mktemp -d "$(git rev-parse --git-dir)/fix.XXXXXX")
restore() {
    local i
    for ((i = 0; i < ${#PARTIAL[@]}; i++)); do
        rm -f -- "${PARTIAL[i]}"
        mv -- "$SAVED/$i" "${PARTIAL[i]}"
    done
    rm -r "$SAVED"
}
trap restore EXIT

if [ "$STAGED" = "1" ]; then
    for f in "${FILES[@]}"; do
        git diff --quiet -- "$f" && continue
        mv -- "$f" "$SAVED/${#PARTIAL[@]}"
        PARTIAL+=("$f")
        git checkout -- "$f"
    done
fi

BEFORE=$(git hash-object -- "${FILES[@]}")
fix "${FILES[@]}"
AFTER=$(git hash-object -- "${FILES[@]}")

i=0
while IFS=$'\t' read -r before after; do
    f="${FILES[i]}"
    i=$((i + 1))
    [ "$before" = "$after" ] && continue
    echo "fix.sh: fixed $f"
    if [ "$STAGED" = "1" ]; then
        git add -- "$f"
    fi
done < <(paste <(echo "$BEFORE") <(echo "$AFTER"))

if [ ${#PARTIAL[@]} -gt 0 ]; then
    trap - EXIT
    restore
    fix "${PARTIAL[@]}" || true
fi
