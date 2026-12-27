// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <array>
#include <cstdint>
#include <utility>

#include "gtest/gtest.h"

#include "x/cpp/testutil/testutil.h"

#include "driver/serial/line.h"

namespace driver::serial::line {
/// @returns settings in which apply must change every flag that it writes, at a speed
/// of 9600 baud. The line test of each platform defines it.
Settings dirty();

/// @brief it should keep the flags that it does not write.
TEST(Line, KeepsTheFlagsItDoesNotOwn) {
    Settings s{};
    s.c_iflag = IMAXBEL;
    s.c_oflag = ONLCR;
    s.c_cflag = HUPCL;
    s.c_lflag = ECHOE;
    ASSERT_NIL(apply(synnax::serial::port::Line{}, s));
    EXPECT_TRUE(s.c_iflag & IMAXBEL);
    EXPECT_EQ(s.c_oflag, static_cast<tcflag_t>(ONLCR));
    EXPECT_TRUE(s.c_cflag & HUPCL);
    EXPECT_EQ(s.c_lflag, static_cast<tcflag_t>(ECHOE));
}

/// @brief it should put the line in raw mode, with no line editing, echo, signals, or
/// output processing.
TEST(Line, PutsTheLineInRawMode) {
    auto s = dirty();
    ASSERT_NIL(apply(synnax::serial::port::Line{}, s));
    EXPECT_EQ(s.c_iflag, static_cast<tcflag_t>(INPCK | PARMRK));
    EXPECT_EQ(s.c_oflag, static_cast<tcflag_t>(0));
    EXPECT_EQ(s.c_lflag, static_cast<tcflag_t>(0));
    EXPECT_TRUE(s.c_cflag & CREAD);
    EXPECT_TRUE(s.c_cflag & CLOCAL);
    EXPECT_EQ(s.c_cc[VMIN], static_cast<cc_t>(1));
    EXPECT_EQ(s.c_cc[VTIME], static_cast<cc_t>(0));
}

/// @brief it should apply software flow control.
TEST(Line, AppliesSoftwareFlowControl) {
    synnax::serial::port::Line p;
    p.flow_control = synnax::serial::port::FLOW_CONTROL_SOFTWARE;
    auto s = dirty();
    ASSERT_NIL(apply(p, s));
    EXPECT_EQ(s.c_iflag, static_cast<tcflag_t>(INPCK | PARMRK | IXON | IXOFF));
    EXPECT_EQ(s.c_cflag & CRTSCTS, static_cast<tcflag_t>(0));
}

/// @brief it should apply each character size from 5 to 8 data bits.
TEST(Line, AppliesEachCharacterSize) {
    const std::array<std::pair<std::uint8_t, tcflag_t>, 4> sizes{
        {{5, CS5}, {6, CS6}, {7, CS7}, {8, CS8}}
    };
    for (const auto &[bits, size]: sizes) {
        synnax::serial::port::Line p;
        p.data_bits = bits;
        auto s = dirty();
        ASSERT_NIL(apply(p, s));
        EXPECT_EQ(s.c_cflag & CSIZE, size);
    }
}
}
