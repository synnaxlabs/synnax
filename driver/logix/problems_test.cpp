// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>

#include "gtest/gtest.h"

#include "x/cpp/errors/errors.h"

#include "driver/common/common.h"
#include "driver/logix/problems.h"

namespace driver::logix {
namespace {
const x::errors::Error MISSING("logix", "the controller has no such tag");
}

/// @brief it should give no warning when there is no problem.
TEST(Problems, Empty) {
    EXPECT_TRUE(Problems().warning("Received bad values").empty());
}

/// @brief it should name the channel and the tag of each problem.
TEST(Problems, Describes) {
    Problems problems;
    problems.add("pressure", "Program:Main.P1", MISSING);
    problems.add("temp", "Temps[3]", {"logix", "it is a structure."});
    EXPECT_EQ(
        problems.warning("Received bad values"),
        (common::Warning{
            .message = "Received bad values",
            .description =
                "Channel pressure (Program:Main.P1): the controller has no such "
                "tag. Channel temp (Temps[3]): it is a structure.",
        })
    );
}

/// @brief it should describe ten problems and count the others.
TEST(Problems, Counts) {
    Problems problems;
    for (int i = 0; i < 11; i++)
        problems.add("ch" + std::to_string(i), "Tag", MISSING);
    const std::string last = "Channel ch9 (Tag): the controller has no such tag.";
    EXPECT_TRUE(problems.warning("").description.ends_with(
        last + " 1 more channel has a problem."
    ));
    problems.add("ch11", "Tag", MISSING);
    EXPECT_TRUE(problems.warning("").description.ends_with(
        last + " 2 more channels have problems."
    ));
}
}
