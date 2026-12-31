// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdio>
#include <string>
#include <utility>

#include "x/cpp/errors/errors.h"
#include "x/cpp/fs/fs.h"
#include "x/cpp/fs/open.h"

namespace x::fs {
namespace {
std::pair<std::string, errors::Error> read(std::FILE *f, const std::string &path) {
    if (!is_regular(f))
        return {
            "",
            errors::Error(INVALID_PATH, "the path " + path + " is not a regular file")
        };
    std::string data;
    char buf[4096];
    // The size of the file can change during the read, so only the bytes read count.
    while (const auto n = std::fread(buf, 1, sizeof(buf), f)) {
        if (data.size() + n > MAX_READ_SIZE)
            return {
                "",
                errors::Error(
                    READ_ERROR,
                    "the file " + path + " is larger than " +
                        std::to_string(MAX_READ_SIZE >> 20) + " MiB"
                )
            };
        data.append(buf, n);
    }
    if (std::ferror(f) != 0)
        return {"", errors::Error(READ_ERROR, "failed to read " + path)};
    return {std::move(data), errors::NIL};
}
}

std::pair<std::string, errors::Error> read_file(const std::string &path) {
    std::FILE *f = open_file(path);
    if (f == nullptr) return {"", errors::Error(NOT_FOUND, "failed to open " + path)};
    auto res = read(f, path);
    std::fclose(f);
    return res;
}
}
