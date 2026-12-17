#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

if ! command -v clang-format &> /dev/null; then
    echo "Error: clang-format is not installed."
    exit 1
fi

echo "Clang format version"
clang-format --version

if [ "$#" -lt 1 ]; then
    echo "Usage: $0 <path>              # Format all C++ files in directory"
    echo "       $0 --files file1 ...   # Format specific files"
    exit 1
fi

jobs=$(getconf _NPROCESSORS_ONLN 2> /dev/null || echo 4)

if [ "$1" = "--files" ]; then
    shift
    if [ "$#" -eq 0 ]; then
        echo "No files provided."
        exit 0
    fi
    printf '%s\0' "$@" | xargs -0 -P "$jobs" -n 32 clang-format -i || exit 1
    echo "Completed! Formatted $# files."
    exit 0
fi

path="$1"

if [ ! -d "$path" ]; then
    echo "Error: Path '$path' does not exist or is not a directory."
    exit 1
fi

files=$(git -C "$path" ls-files -- "*.cpp" "*.hpp" "*.h" "*.cc" | grep -v "vendor/")

if [ -z "$files" ]; then
    echo "No C++ files found in $path."
    exit 0
fi

count=$(echo "$files" | wc -l | tr -d '[:space:]')

# Format in parallel batches. clang-format skips files matched by .clang-format-ignore.
echo "$files" | sed "s|^|$path/|" | xargs -P "$jobs" -n 32 clang-format -i

echo "Completed! Formatted up to $count files."
exit 0
