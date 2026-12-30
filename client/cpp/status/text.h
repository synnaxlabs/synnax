// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include "client/cpp/status/types.gen.h"
#include "x/cpp/json/json.h"

namespace synnax::status {
/// @brief makes the name, message, and description of status valid UTF-8, since a
/// request cannot carry a string that is not. The key and the owner stay exact.
/// @param status the status to change.
template<typename Details>
void make_displayable(Status<Details> &status) {
    for (auto *text: {&status.name, &status.message, &status.description})
        *text = x::json::display_text(*text);
}
}
