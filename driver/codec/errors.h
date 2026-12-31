// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <string>

#include "x/cpp/errors/errors.h"

#include "driver/errors/errors.h"

namespace driver::codec {
/// @brief a message layout the codec cannot compile.
inline const x::errors::Error CONFIG_ERROR = driver::errors::CONFIGURATION_ERROR.sub(
    "codec"
);

/// @brief a field that an encoder sends with no binding and no default.
inline const x::errors::Error UNFILLED = CONFIG_ERROR.sub("unfilled");

/// @returns the UNFILLED error of the field named field of the message named message,
/// which filler fills when it has no default.
inline x::errors::Error unfilled(
    const std::string &message,
    const std::string &field,
    const std::string &filler
) {
    return {
        UNFILLED,
        "message " + message + ": field " + field + ": needs " + filler +
            " or a default",
    };
}
}
