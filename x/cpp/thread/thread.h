// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#ifdef _WIN32
#include <cstdlib> // For std::mbstowcs, std::wcstombs

#include <windows.h>
#else
#include <pthread.h>
#endif

#include <cstddef>
#include <string>

namespace x::thread {
/// @brief the size of a thread name buffer, null included. Linux keeps 15 bytes of a
/// name, while macOS and Windows keep 63.
#if defined(__linux__)
constexpr size_t MAX_NAME_LEN = 16;
#else
constexpr size_t MAX_NAME_LEN = 64;
#endif

/// @brief returns the longest prefix of name that has at most max_len bytes and does
/// not split a UTF-8 character.
inline std::string truncate_name(const std::string &name, const size_t max_len) {
    if (name.size() <= max_len) return name;
    size_t end = max_len;
    while (end > 0 && (static_cast<unsigned char>(name[end]) & 0xC0) == 0x80)
        end--;
    return name.substr(0, end);
}

/// @brief sets the name of the current thread. This name will be visible in debuggers
/// (CLion, Visual Studio, lldb, gdb) and system tools. The name keeps only the first
/// MAX_NAME_LEN - 1 bytes, cut at a UTF-8 character boundary.
/// @param name the name to assign to the current thread.
inline void set_name(const std::string &name) {
    const auto truncated = truncate_name(name, MAX_NAME_LEN - 1);
#ifdef _WIN32
    wchar_t wname[MAX_NAME_LEN]{};
    std::mbstowcs(wname, truncated.c_str(), MAX_NAME_LEN - 1);
    SetThreadDescription(GetCurrentThread(), wname);
#elif defined(__APPLE__)
    pthread_setname_np(truncated.c_str());
#else
    pthread_setname_np(pthread_self(), truncated.c_str());
#endif
}

/// @brief returns a thread name of base followed by suffix. When the name is too long,
/// base is cut so that suffix stays whole and threads that share a base keep different
/// names.
inline std::string suffixed_name(const std::string &base, const std::string &suffix) {
    const size_t max_len = MAX_NAME_LEN - 1;
    if (suffix.size() >= max_len) return truncate_name(suffix, max_len);
    return truncate_name(base, max_len - suffix.size()) + suffix;
}

/// @brief gets the name of the current thread.
/// @param buf buffer to store the thread name.
/// @param len length of the buffer.
/// @return true if the name was retrieved successfully, false otherwise.
inline bool get_name(char *buf, size_t len) {
#ifdef _WIN32
    PWSTR wname = nullptr;
    if (SUCCEEDED(GetThreadDescription(GetCurrentThread(), &wname))) {
        std::wcstombs(buf, wname, len);
        // Ensure null termination for truncated names on Windows
        if (len > 0) buf[len - 1] = '\0';
        LocalFree(wname);
        return true;
    }
    return false;
#else
    return pthread_getname_np(pthread_self(), buf, len) == 0;
#endif
}
}
