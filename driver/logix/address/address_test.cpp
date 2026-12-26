// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/testutil/testutil.h"

#include "driver/logix/address/address.h"

namespace driver::logix::address {
/// @brief it should split an address into its base, its last element, and its bit.
TEST(Address, Parse) {
    const std::vector<std::pair<std::string, Address>> cases{
        {"Speed", {.base = "Speed"}},
        {"_tag9", {.base = "_tag9"}},
        {"Program:Main.Pump.Speed", {.base = "Program:Main.Pump.Speed"}},
        {"Local:1:I.Data", {.base = "Local:1:I.Data"}},
        {"Flags.4", {.base = "Flags", .bit = 4}},
        {"Flags.63", {.base = "Flags", .bit = 63}},
        {"Speeds[12]", {.base = "Speeds[", .element = 12}},
        {"Grid[1,2]", {.base = "Grid[1,", .element = 2}},
        {"Cube[1,2,3].4", {.base = "Cube[1,2,", .element = 3, .bit = 4}},
        {"Motors[2].Speed", {.base = "Motors[2].Speed"}},
        {"Motors[2].Temps[0].7", {.base = "Motors[2].Temps[", .element = 0, .bit = 7}},
        {"Speeds[2147483647]", {.base = "Speeds[", .element = 2147483647}},
    };
    for (const auto &[text, expected]: cases) {
        SCOPED_TRACE(text);
        EXPECT_EQ(ASSERT_NIL_P(parse(text)), expected);
    }
}

/// @brief it should say what is wrong with a text that names no tag.
TEST(Address, ParseErrors) {
    const std::string name = " is not a tag name: use letters, digits, and "
                             "underscores, and start with a letter or underscore";
    const std::string index = " has a bad index: use whole numbers, such as [4] or "
                              "[1,2]";
    const std::vector<std::pair<std::string, std::string>> cases{
        {"", "a tag name is required"},
        {"4", "\"4\"" + name},
        {"9Speed", "\"9Speed\"" + name},
        {"Pump Speed", "\"Pump Speed\"" + name},
        {"Speed&gateway=10.0.0.9", "\"Speed&gateway=10\"" + name},
        {"@tags", "\"@tags\"" + name},
        {"[4]", "\"[4]\"" + name},
        {"Pump..Speed", "has an empty part: remove the extra period"},
        {"Pump.", "has an empty part: remove the extra period"},
        {"Speeds[4", "\"Speeds[4\" needs a ] at its end"},
        {"Speeds[4]x", "\"Speeds[4]x\" needs a ] at its end"},
        {"Speeds[]", "\"Speeds[]\"" + index},
        {"Speeds[-1]", "\"Speeds[-1]\"" + index},
        {"Speeds[1,]", "\"Speeds[1,]\"" + index},
        {"Speeds[1][2]", "\"Speeds[1][2]\"" + index},
        {"Speeds[2147483648]", "\"Speeds[2147483648]\"" + index},
        {"Cube[1,2,3,4]", "\"Cube[1,2,3,4]\" has more than 3 numbers in its index"},
        {"Flags.64",
         "bit 64 does not exist: a tag has at most 64 bits, numbered from 0"},
        {"Flags.4.5", "\"4\"" + name},
    };
    for (const auto &[text, problem]: cases) {
        SCOPED_TRACE(text);
        const auto err = parse(text).second;
        EXPECT_TRUE(err.matches(x::errors::VALIDATION));
        EXPECT_EQ(err.data(), problem);
    }
}

/// @brief it should name another element of the same array.
TEST(Address, At) {
    EXPECT_EQ(ASSERT_NIL_P(parse("Grid[1,2].4")).at(7), "Grid[1,7]");
    EXPECT_EQ(ASSERT_NIL_P(parse("Pump.Flags.4")).at(7), "Pump.Flags");
}

/// @brief it should give addresses that differ only in case, element, or bit one key.
TEST(Address, Key) {
    const auto key = ASSERT_NIL_P(parse("Program:Main.Temps[3].1")).key();
    EXPECT_EQ(key, "program:main.temps[");
    EXPECT_EQ(ASSERT_NIL_P(parse("PROGRAM:main.TEMPS[9]")).key(), key);
    EXPECT_NE(ASSERT_NIL_P(parse("Program:Main.Temps")).key(), key);
}
}
