// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include "x/cpp/errors/errors.h"

#include "driver/errors/errors.h"

namespace driver::http::errors {
/// @brief base critical error for the HTTP integration.
inline const x::errors::Error CRITICAL_ERROR = driver::errors::CRITICAL_HARDWARE_ERROR
                                                   .sub("http");
/// @brief base temporary error for the HTTP integration.
inline const x::errors::Error TEMPORARY_ERROR = driver::errors::TEMPORARY_HARDWARE_ERROR
                                                    .sub("http");
/// @brief HTTP server unreachable (connection refused, DNS failure, or timeout).
inline const x::errors::Error UNREACHABLE_ERROR = TEMPORARY_ERROR.sub("unreachable");
/// @brief request dropped after an earlier request to the same device was unreachable.
inline const x::errors::Error SKIPPED_ERROR = UNREACHABLE_ERROR.sub("skipped");
/// @brief the error of a request that was not sent because its server asked for a wait.
inline const x::errors::Error HELD_ERROR = TEMPORARY_ERROR.sub("held");
/// @brief response body larger than the max_response_size of its request.
inline const x::errors::Error TOO_LARGE_ERROR = CRITICAL_ERROR.sub("too_large");
/// @brief the server does not support the method or the HTTP version of the request
/// (501 or 505), so a later request fails the same way.
inline const x::errors::Error UNSUPPORTED_ERROR = CRITICAL_ERROR.sub("unsupported");

/// @brief classifies an HTTP status code into an error.
/// @param status_code the HTTP response status code.
/// @returns nil for 2xx, TEMPORARY_ERROR for retryable codes (408, 425, 429, and 5xx
/// other than 501 and 505), UNSUPPORTED_ERROR for 501 and 505, and CRITICAL_ERROR for
/// other permanent failures (3xx, other 4xx, etc.).
[[nodiscard]] x::errors::Error from_status(int status_code);
}
