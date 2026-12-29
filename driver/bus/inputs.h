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
#include <vector>

#include "client/cpp/bus/types.gen.h"

#include "driver/common/input.h"
#include "driver/icd/retrieve.h"

namespace driver::bus {
/// @returns the input of each binding of entries, as icd::Resources::inputs_of gives
/// it. Its settings also hold device, and what the entries of its ICD send to get its
/// message: each start request, and each request that the message answers. A request
/// that names no reply counts for every message.
[[nodiscard]] std::vector<common::Input> inputs_of(
    const std::vector<synnax::bus::ReadEntry> &entries,
    const icd::Resources &resources,
    const std::string &device
);
}
