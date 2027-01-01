// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>

#include "driver/http/errors/errors.h"

namespace driver::http::errors {
constexpr int REQUEST_TIMEOUT = 408;
constexpr int TOO_EARLY = 425;
constexpr int TOO_MANY_REQUESTS = 429;
constexpr int NOT_IMPLEMENTED = 501;
constexpr int HTTP_VERSION_NOT_SUPPORTED = 505;

x::errors::Error from_status(const int status_code) {
    if (status_code >= 200 && status_code <= 299) return x::errors::NIL;
    if (status_code == NOT_IMPLEMENTED || status_code == HTTP_VERSION_NOT_SUPPORTED)
        return UNSUPPORTED_ERROR.sub(std::to_string(status_code));
    if (status_code == REQUEST_TIMEOUT || status_code == TOO_EARLY ||
        status_code == TOO_MANY_REQUESTS || (status_code >= 500 && status_code <= 599))
        return TEMPORARY_ERROR.sub(std::to_string(status_code));
    return CRITICAL_ERROR.sub(std::to_string(status_code));
}
}
