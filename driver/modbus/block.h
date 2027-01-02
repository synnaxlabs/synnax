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
#include <vector>

#include "x/cpp/errors/errors.h"

#include "driver/common/block.h"
#include "driver/errors/errors.h"

namespace driver::modbus::block {
/// @returns the address range of a block as "start" or "start-end".
inline std::string addresses(const common::Block &b) {
    const std::size_t end = b.start + b.count - 1;
    if (end == b.start) return std::to_string(b.start);
    return std::to_string(b.start) + "-" + std::to_string(end);
}

/// @brief names the channels and addresses of a failed request in its error.
/// @param err the error the request returned.
/// @param table the plural name of the table, such as "holding registers".
/// @param b the block the request covered.
/// @param names the names of the channels in the block.
inline x::errors::Error wrap(
    const x::errors::Error &err,
    const std::string &table,
    const common::Block &b,
    const std::vector<std::string> &names
) {
    std::string joined = names.size() == 1 ? "Channel " : "Channels ";
    for (std::size_t i = 0; i < names.size(); i++) {
        if (i > 0) joined += ", ";
        joined += names[i];
    }
    return errors::wrap_channel_error(err, joined, table + " " + addresses(b));
}
}
