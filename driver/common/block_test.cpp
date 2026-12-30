// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstddef>
#include <cstdint>
#include <vector>

#include "gtest/gtest.h"

#include "driver/common/block.h"

namespace driver::common {
namespace {
struct Range {
    std::uint32_t address;
    std::size_t w;

    [[nodiscard]] std::size_t width() const { return this->w; }
};

void expect_block(
    const Block &b,
    const std::uint32_t start,
    const std::size_t count,
    const std::size_t first,
    const std::size_t last
) {
    EXPECT_EQ(b.start, start);
    EXPECT_EQ(b.count, count);
    EXPECT_EQ(b.first, first);
    EXPECT_EQ(b.last, last);
}
}

/// @brief it should return no blocks for no channels.
TEST(PlanBlocks, Empty) {
    EXPECT_TRUE(plan_blocks(std::vector<Range>{}, 125, 125).empty());
}

/// @brief it should span gaps between channels that fit the gap limit.
TEST(PlanBlocks, SpansGaps) {
    const std::vector<Range> chs{{0, 1}, {10, 2}, {50, 4}};
    const auto blocks = plan_blocks(chs, 125, 125);
    ASSERT_EQ(blocks.size(), 1);
    expect_block(blocks[0], 0, 54, 0, 3);
}

/// @brief it should split a block that would pass the limit.
TEST(PlanBlocks, SplitsAtLimit) {
    const std::vector<Range> chs{{0, 1}, {124, 1}, {125, 1}, {300, 2}};
    const auto blocks = plan_blocks(chs, 125, 125);
    ASSERT_EQ(blocks.size(), 3);
    expect_block(blocks[0], 0, 125, 0, 2);
    expect_block(blocks[1], 125, 1, 2, 3);
    expect_block(blocks[2], 300, 2, 3, 4);
}

/// @brief it should split a block when a multi-register channel crosses the limit.
TEST(PlanBlocks, SplitsWideChannelAtLimit) {
    const std::vector<Range> chs{{0, 1}, {123, 4}};
    const auto blocks = plan_blocks(chs, 125, 125);
    ASSERT_EQ(blocks.size(), 2);
    expect_block(blocks[0], 0, 1, 0, 1);
    expect_block(blocks[1], 123, 4, 1, 2);
}

/// @brief it should size a block by the channel that ends last, not the one that starts
/// last.
TEST(PlanBlocks, SizesByFurthestEnd) {
    const std::vector<Range> chs{{10, 4}, {11, 1}};
    const auto blocks = plan_blocks(chs, 125, 125);
    ASSERT_EQ(blocks.size(), 1);
    expect_block(blocks[0], 10, 4, 0, 2);
}

/// @brief it should merge only channels that touch end to end with a gap limit of 0.
TEST(PlanBlocks, NoGaps) {
    const std::vector<Range> chs{{0, 2}, {2, 1}, {3, 4}, {8, 1}, {9, 1}};
    const auto blocks = plan_blocks(chs, 123, 0);
    ASSERT_EQ(blocks.size(), 2);
    expect_block(blocks[0], 0, 7, 0, 3);
    expect_block(blocks[1], 8, 2, 3, 5);
}

/// @brief it should split adjacent channels at the limit with a gap limit of 0.
TEST(PlanBlocks, NoGapsSplitsAtLimit) {
    std::vector<Range> chs;
    chs.reserve(1970);
    for (std::uint32_t i = 0; i < 1970; i++)
        chs.push_back({i, 1});
    const auto blocks = plan_blocks(chs, 1968, 0);
    ASSERT_EQ(blocks.size(), 2);
    expect_block(blocks[0], 0, 1968, 0, 1968);
    expect_block(blocks[1], 1968, 2, 1968, 1970);
}

/// @brief it should start a new block at a gap wider than the gap limit.
TEST(PlanBlocks, SplitsAtGapLimit) {
    const std::vector<Range> chs{{0, 2}, {5, 1}, {20, 1}, {24, 2}};
    const auto blocks = plan_blocks(chs, 125, 3);
    ASSERT_EQ(blocks.size(), 2);
    expect_block(blocks[0], 0, 6, 0, 2);
    expect_block(blocks[1], 20, 6, 2, 4);
}

/// @brief it should split a span of channels at the limit even when every gap fits.
TEST(PlanBlocks, SplitsAtLimitWithinGapLimit) {
    const std::vector<Range> chs{{0, 1}, {9, 1}, {18, 1}};
    const auto blocks = plan_blocks(chs, 10, 10);
    ASSERT_EQ(blocks.size(), 2);
    expect_block(blocks[0], 0, 10, 0, 2);
    expect_block(blocks[1], 18, 1, 2, 3);
}

/// @brief it should plan blocks past the last 16-bit address.
TEST(PlanBlocks, WideAddresses) {
    const std::vector<Range> chs{{65535, 1}, {65536, 1}, {200000, 1}};
    const auto blocks = plan_blocks(chs, 125, 16);
    ASSERT_EQ(blocks.size(), 2);
    expect_block(blocks[0], 65535, 2, 0, 2);
    expect_block(blocks[1], 200000, 1, 2, 3);
}
}
