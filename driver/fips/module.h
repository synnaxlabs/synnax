// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <span>
#include <string_view>

namespace driver::fips {
/// @brief a file that the program holds.
struct File {
    std::string_view name;
    std::span<const unsigned char> bytes;
};

/// @brief returns the FIPS module and the libraries that must lie beside it. Empty on a
/// system with no module.
std::span<const File> module_files();
}
