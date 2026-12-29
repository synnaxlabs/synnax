// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <set>

#include "gtest/gtest.h"

#include "x/cpp/thread/rt/irq.h"

namespace x::thread::rt {
/// @brief it should hold every CPU but the excluded ones in one word for 32 CPUs or
/// fewer.
TEST(IRQAffinityMaskTest, OneWord) {
    EXPECT_EQ(irq_affinity_mask({7}, 8), "7f");
    EXPECT_EQ(irq_affinity_mask({0}, 8), "fe");
    EXPECT_EQ(irq_affinity_mask({}, 16), "ffff");
    EXPECT_EQ(irq_affinity_mask({}, 32), "ffffffff");
}

/// @brief it should split the mask into 32-bit words, since the kernel rejects a word
/// of more than 8 hex digits.
TEST(IRQAffinityMaskTest, SplitsWords) {
    EXPECT_EQ(irq_affinity_mask({39}, 40), "7f,ffffffff");
    EXPECT_EQ(irq_affinity_mask({}, 64), "ffffffff,ffffffff");
    EXPECT_EQ(irq_affinity_mask({0, 63}, 64), "7fffffff,fffffffe");
    EXPECT_EQ(irq_affinity_mask({}, 72), "ff,ffffffff,ffffffff");
}

/// @brief it should pad each word after the first to 8 hex digits.
TEST(IRQAffinityMaskTest, PadsLowerWords) {
    std::set<int> excluded;
    for (int i = 4; i < 32; i++)
        excluded.insert(i);
    EXPECT_EQ(irq_affinity_mask(excluded, 33), "1,0000000f");
}

/// @brief it should drop leading words that hold no CPU.
TEST(IRQAffinityMaskTest, DropsEmptyHighWords) {
    std::set<int> excluded;
    for (int i = 32; i < 64; i++)
        excluded.insert(i);
    EXPECT_EQ(irq_affinity_mask(excluded, 64), "ffffffff");
}

/// @brief it should return 0 when every CPU is excluded.
TEST(IRQAffinityMaskTest, AllExcluded) {
    EXPECT_EQ(irq_affinity_mask({0, 1}, 2), "0");
}
}
