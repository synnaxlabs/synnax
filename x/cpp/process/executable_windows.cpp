// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <system_error>
#include <vector>

#include <windows.h>

#include "x/cpp/process/process.h"

namespace x::process {
std::pair<std::filesystem::path, errors::Error> executable() {
    std::vector<wchar_t> buf(MAX_PATH);
    while (true) {
        const auto n = GetModuleFileNameW(
            nullptr,
            buf.data(),
            static_cast<DWORD>(buf.size())
        );
        if (n == 0)
            return {
                {},
                {PROCESS_ERROR,
                 "failed to get the path of this program: " +
                     std::system_category().message(static_cast<int>(GetLastError()))}
            };
        if (n < buf.size())
            return {std::filesystem::path(buf.data(), buf.data() + n), errors::NIL};
        buf.resize(buf.size() * 2);
    }
}
}
