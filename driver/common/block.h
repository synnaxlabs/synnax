// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <cstddef>
#include <cstdint>
#include <vector>

namespace driver::common {
/// @brief a contiguous range of addresses read or written in one request.
struct Block {
    /// @brief the first address in the block.
    std::uint32_t start = 0;
    /// @brief the number of addresses in the block.
    std::size_t count = 0;
    /// @brief the index of the first channel in the block.
    std::size_t first = 0;
    /// @brief one past the index of the last channel in the block.
    std::size_t last = 0;
};

/// @brief groups channels into blocks of at most limit addresses.
/// @param channels channels sorted by address, each with an address and a width.
/// @param limit the most addresses one request can hold.
/// @param max_gap the most addresses that no channel covers between two channels of a
/// block. A block with a max_gap of 0 holds only channels that touch end to end.
/// @returns the blocks in address order. Each channel is in exactly one block.
template<typename Channel>
std::vector<Block> plan_blocks(
    const std::vector<Channel> &channels,
    const std::size_t limit,
    const std::size_t max_gap
) {
    std::vector<Block> blocks;
    std::size_t end = 0;
    for (std::size_t i = 0; i < channels.size(); i++) {
        const auto &ch = channels[i];
        const std::size_t ch_end = ch.address + ch.width();
        if (!blocks.empty()) {
            auto &b = blocks.back();
            const bool reachable = ch.address <= end + max_gap;
            const auto merged_end = std::max(end, ch_end);
            if (reachable && merged_end - b.start <= limit) {
                end = merged_end;
                b.count = end - b.start;
                b.last = i + 1;
                continue;
            }
        }
        end = ch_end;
        blocks.push_back({ch.address, ch.width(), i, i + 1});
    }
    return blocks;
}
}
