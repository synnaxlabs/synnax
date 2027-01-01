// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <string_view>

#include "x/cpp/telem/telem.h"

namespace driver::http::retry_after {
/// @brief the longest wait that parse returns. Most servers count requests per minute,
/// so a longer wait is rare. A server that needs one refuses the next request too, so a
/// bad header costs at most this long.
inline const auto MAX_WAIT = x::telem::TimeSpan(60 * x::telem::SECOND);

/// @brief returns how long a Retry-After header asks a client to wait. An HTTP date
/// counts from the Date header of the same reply, so a wrong clock on the server or on
/// this computer does not change the wait.
/// @param value the Retry-After header: whole seconds or an HTTP date.
/// @param date the Date header of the reply, or empty when it has none.
/// @param now the time of this computer. An HTTP date counts from it when date is not
/// an HTTP date.
/// @returns the wait in whole seconds, at most MAX_WAIT. Zero when the header asks for
/// no wait: zero seconds, a date that is not in the future, or a value that is not
/// valid, such as a negative number.
[[nodiscard]] x::telem::TimeSpan
parse(std::string_view value, std::string_view date, x::telem::Timestamp now);
}
