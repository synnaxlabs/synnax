// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <array>
#include <string>

#ifdef _WIN32
#include <windows.h>
#else
#include <unistd.h>
#endif

namespace x::os {
/// @brief resolves hostname of the machine. If the hostname could not be resolved,
/// returns an empty string and false.
inline std::pair<std::string, bool> get_hostname() {
    std::array<char, 256> hostname{};
    bool ok = false;
#ifdef _WIN32
    DWORD size = hostname.size();
    ok = GetComputerNameA(hostname.data(), &size) != 0;
#else
    ok = gethostname(hostname.data(), hostname.size()) == 0;
#endif
    return {hostname.data(), ok};
}

inline const std::string WINDOWS_NAME = "Windows";
inline const std::string MACOS_NAME = "macOS";
inline const std::string LINUX_NAME = "Linux";
inline const std::string UNKNOWN_NAME = "unknown";

/// @brief returns the name of the operating system, if the operating system could
/// not be determined, returns "unknown".
inline std::string get() {
#if defined(_WIN32) || defined(_WIN64)
    return WINDOWS_NAME;
#elif defined(__APPLE__)
    return MACOS_NAME;
#elif defined(__linux__)
    return LINUX_NAME;
#else
    return UNKNOWN_NAME;
#endif
}
}
