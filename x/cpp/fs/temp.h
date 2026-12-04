// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <filesystem>
#include <string_view>

#include "x/cpp/fs/file.h"

namespace x::fs::temp {
/// @brief creates the file tmp with data and mode, gives it the owner and mode of a
/// regular file at target, calls on_create with tmp, and syncs it.
x::errors::Error write(
    const std::filesystem::path &tmp,
    const std::filesystem::path &target,
    std::string_view data,
    std::filesystem::perms mode,
    const OnCreate &on_create
);
}
