// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstdio>
#include <string>

namespace x::fs {
/// @brief opens the file at path to read its bytes, without waiting for the writer of
/// a FIFO.
/// @returns nullptr when the open fails.
std::FILE *open_file(const std::string &path);

/// @returns whether the open file f is a regular file, and not a device, a FIFO, or a
/// folder.
bool is_regular(std::FILE *f);
}
