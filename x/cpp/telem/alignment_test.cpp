// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "x/cpp/telem/alignment.h"

namespace x::telem {
/// @brief it should return the domain index from an alignment.
TEST(AlignmentTests, testDomainIndex) {
    const Alignment a(1, 0);
    ASSERT_EQ(a.domain_index(), 1);
}

/// @brief it should return the sample index from an alignment.
TEST(AlignmentTests, testSampleIndex) {
    const Alignment a(0, 1);
    ASSERT_EQ(a.sample_index(), 1);
}

/// @brief it should construct an alignment from a uint64.
TEST(AlignmentTests, testConstructionFromUint64) {
    const Alignment a(20);
    ASSERT_EQ(a.domain_index(), 0);
    ASSERT_EQ(a.sample_index(), 20);
}

/// @brief it should compare two alignments for equality.
TEST(AlignmentTests, testEquality) {
    const auto a = Alignment(1, 2);
    const auto b = Alignment(1, 2);
    const auto c = Alignment(2, 1);
    ASSERT_TRUE(a == b);
    ASSERT_FALSE(a != b);
    ASSERT_FALSE(a == c);
    ASSERT_TRUE(a != c);
}

/// @brief it should compare an alignment with a uint64 value.
TEST(AlignmentTests, testUint64Equality) {
    const auto a = Alignment(1, 2);
    ASSERT_TRUE(a == 4294967298);
    ASSERT_FALSE(a != 4294967298);
    ASSERT_FALSE(a == 4294967292);
    ASSERT_TRUE(a != 4294967294);
}

TEST(AlignmentTests, testAddition) {
    const auto a = Alignment(100);
    const auto b = Alignment(75);
    const auto c = a + b;
    ASSERT_EQ(c, Alignment(175));
}

TEST(AlignmentTests, testAddAssign) {
    auto a = Alignment(100);
    a += Alignment(75);
    ASSERT_EQ(a, Alignment(175));
}

TEST(AlignmentTests, testSubtraction) {
    const auto a = Alignment(175);
    const auto b = Alignment(75);
    const auto c = a - b;
    ASSERT_EQ(c, Alignment(100));
}

TEST(AlignmentTests, testSubAssign) {
    auto a = Alignment(175);
    a -= Alignment(75);
    ASSERT_EQ(a, Alignment(100));
}
}
