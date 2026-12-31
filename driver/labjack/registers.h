// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <array>
#include <string>
#include <string_view>

#include "absl/strings/ascii.h"

namespace driver::labjack {
/// @returns name as LJM looks it up: in upper case, and without the spaces and quotes
/// that LJM ignores around a name.
inline std::string register_name(const std::string_view name) {
    constexpr std::string_view IGNORED = " \t\n\v\f\r\"'";
    const auto first = name.find_first_not_of(IGNORED);
    if (first == std::string_view::npos) return "";
    const auto last = name.find_last_not_of(IGNORED);
    return absl::AsciiStrToUpper(name.substr(first, last - first + 1));
}

/// @returns whether a write to the register changes the device itself, such as its
/// power, network, flash, or stream settings, and not an output. LUA_RUN and
/// WATCHDOG_STRICT_CLEAR do not count, since a task can run a script or clear the
/// watchdog. LUA_IO is another name of USER_RAM.
inline bool changes_device(const std::string_view port) {
    constexpr std::array<std::string_view, 16> PREFIXES = {
        "CALIBRATION_",
        "CLEANSE",
        "DEVICE_NAME_",
        "ETHERNET_",
        "FILE_IO_",
        "INTERNAL_FLASH_",
        "IO_CONFIG_",
        "LUA_",
        "POWER_",
        "RTC_",
        "SNTP_",
        "STREAM_",
        "SYSTEM_",
        "WAIT_US_BLOCKING",
        "WATCHDOG_",
        "WIFI_",
    };
    const auto name = register_name(port);
    if (name == "LUA_RUN" || name == "WATCHDOG_STRICT_CLEAR" ||
        name.starts_with("LUA_IO"))
        return false;
    return std::ranges::any_of(PREFIXES, [&name](const std::string_view prefix) {
        return name.starts_with(prefix);
    });
}
}
