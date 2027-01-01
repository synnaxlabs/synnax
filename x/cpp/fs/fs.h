// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstddef>
#include <string>
#include <utility>

#include "x/cpp/errors/errors.h"

namespace x::fs {
inline const auto FS_ERROR = errors::Error("fs", "");
inline const errors::Error NOT_FOUND = FS_ERROR.sub("not_found");
inline const errors::Error INVALID_PATH = FS_ERROR.sub("invalid_path");
inline const errors::Error PERMISSION_DENIED = FS_ERROR.sub("permission_denied");
inline const errors::Error READ_ERROR = FS_ERROR.sub("read_error");

/// @brief the largest file that read_file reads.
constexpr std::size_t MAX_READ_SIZE = std::size_t{16} << 20;

/// @brief reads the whole regular file at path. It follows links, and never waits for
/// data, as an open of a FIFO does.
/// @returns NOT_FOUND when the file does not open, INVALID_PATH when it is not a
/// regular file, such as a device, or READ_ERROR when it is larger than MAX_READ_SIZE
/// or a read fails.
std::pair<std::string, errors::Error> read_file(const std::string &path);
}
