// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cstdint>
#include <optional>
#include <string>
#include <string_view>

#ifdef _WIN32
#include <winsock2.h>
#endif
#include "absl/strings/ascii.h"
#include "absl/strings/numbers.h"
#include <curl/curl.h>

#include "driver/http/retry_after/retry_after.h"

namespace driver::http::retry_after {
namespace {
/// @returns the Unix seconds of an HTTP date, or nullopt when value is not one.
std::optional<std::int64_t> parse_date(const std::string_view value) {
    // Each form of an HTTP date starts with a day name. curl also reads other values as
    // dates, such as 20261231.
    if (value.empty() || !absl::ascii_isalpha(static_cast<unsigned char>(value[0])))
        return std::nullopt;
    const auto seconds = curl_getdate(std::string(value).c_str(), nullptr);
    if (seconds < 0) return std::nullopt;
    return seconds;
}

/// @returns a wait of seconds, from zero to MAX_WAIT.
x::telem::TimeSpan wait_of(const std::int64_t seconds) {
    const auto max = static_cast<std::int64_t>(MAX_WAIT.seconds());
    return x::telem::SECOND * std::clamp<std::int64_t>(seconds, 0, max);
}
}

x::telem::TimeSpan
parse(std::string_view value, std::string_view date, const x::telem::Timestamp now) {
    value = absl::StripAsciiWhitespace(value);
    if (!value.empty() && std::ranges::all_of(value, [](const unsigned char c) {
            return absl::ascii_isdigit(c);
        })) {
        std::int64_t seconds = 0;
        // Only a number that is too large fails here.
        return absl::SimpleAtoi(value, &seconds) ? wait_of(seconds) : MAX_WAIT;
    }
    const auto until = parse_date(value);
    if (!until.has_value()) return x::telem::TimeSpan::ZERO();
    const auto now_seconds = now.nanoseconds() / x::telem::SECOND.nanoseconds();
    return wait_of(
        *until - parse_date(absl::StripAsciiWhitespace(date)).value_or(now_seconds)
    );
}
}
