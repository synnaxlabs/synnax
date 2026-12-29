// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <system_error>
#include <vector>

#include <mach-o/dyld.h>

#include "x/cpp/process/process.h"

namespace x::process {
std::pair<std::filesystem::path, errors::Error> executable() {
    std::uint32_t size = 0;
    _NSGetExecutablePath(nullptr, &size);
    std::vector<char> buf(size);
    std::error_code ec;
    std::filesystem::path path;
    if (_NSGetExecutablePath(buf.data(), &size) != 0)
        ec = std::make_error_code(std::errc::filename_too_long);
    else
        path = std::filesystem::canonical(buf.data(), ec);
    if (ec)
        return {
            {},
            {PROCESS_ERROR, "failed to get the path of this program: " + ec.message()}
        };
    return {path, errors::NIL};
}
}
