// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "x/cpp/testutil/testutil.h"

#include "driver/serial/line.h"
#include "driver/transport/errors.h"

namespace driver::serial::line {
Settings dirty() {
    Settings s{};
    s.c_iflag = IGNBRK | BRKINT | IGNPAR | ISTRIP | INLCR | IGNCR | ICRNL | IXON |
                IXOFF;
    s.c_oflag = OPOST;
    s.c_cflag = B9600 | (B9600 << IBSHIFT) | CS5 | PARENB | PARODD | CMSPAR | CSTOPB |
                CRTSCTS;
    s.c_lflag = ECHO | ECHONL | ICANON | ISIG | IEXTEN;
    s.c_cc[VTIME] = 5;
    s.c_ispeed = 9600;
    s.c_ospeed = 9600;
    return s;
}

/// @brief it should apply seven data bits, odd parity, two stop bits, and hardware flow
/// control.
TEST(Line, AppliesSevenDataBitsOddParityTwoStopBitsAndHardwareFlowControl) {
    synnax::serial::port::Line p;
    p.baud_rate = 19200;
    p.data_bits = 7;
    p.parity = synnax::serial::port::PARITY_ODD_;
    p.stop_bits = synnax::serial::port::STOP_BITS_TWO;
    p.flow_control = synnax::serial::port::FLOW_CONTROL_HARDWARE;
    Settings s{};
    ASSERT_NIL(apply(p, s));
    EXPECT_EQ(
        s.c_cflag,
        static_cast<tcflag_t>(
            BOTHER | (BOTHER << IBSHIFT) | CS7 | PARENB | PARODD | CSTOPB | CRTSCTS |
            CREAD | CLOCAL
        )
    );
    EXPECT_EQ(s.c_iflag, static_cast<tcflag_t>(INPCK | PARMRK));
    EXPECT_EQ(s.c_ispeed, 19200u);
    EXPECT_EQ(s.c_ospeed, 19200u);
}

/// @brief it should clear parity, the second stop bit, and flow control for the
/// defaults.
TEST(Line, ClearsParityStopBitsAndFlowControlForTheDefaults) {
    auto s = dirty();
    ASSERT_NIL(apply(synnax::serial::port::Line{}, s));
    EXPECT_EQ(
        s.c_cflag,
        static_cast<tcflag_t>(BOTHER | (BOTHER << IBSHIFT) | CS8 | CREAD | CLOCAL)
    );
    EXPECT_EQ(s.c_iflag, static_cast<tcflag_t>(INPCK | PARMRK));
    EXPECT_EQ(s.c_ospeed, 9600u);
}

/// @brief it should apply software flow control.
TEST(Line, AppliesSoftwareFlowControl) {
    synnax::serial::port::Line p;
    p.flow_control = synnax::serial::port::FLOW_CONTROL_SOFTWARE;
    auto s = dirty();
    ASSERT_NIL(apply(p, s));
    EXPECT_EQ(s.c_iflag, static_cast<tcflag_t>(INPCK | PARMRK | IXON | IXOFF));
    EXPECT_FALSE(s.c_cflag & CRTSCTS);
}

/// @brief it should apply even parity.
TEST(Line, AppliesEvenParity) {
    synnax::serial::port::Line p;
    p.parity = synnax::serial::port::PARITY_EVEN_;
    auto s = dirty();
    ASSERT_NIL(apply(p, s));
    EXPECT_EQ(s.c_cflag & (PARENB | PARODD | CMSPAR), static_cast<tcflag_t>(PARENB));
}

/// @brief it should apply mark parity.
TEST(Line, AppliesMarkParity) {
    synnax::serial::port::Line p;
    p.parity = synnax::serial::port::PARITY_MARK_;
    Settings s{};
    ASSERT_NIL(apply(p, s));
    EXPECT_EQ(
        s.c_cflag & (PARENB | PARODD | CMSPAR),
        static_cast<tcflag_t>(PARENB | PARODD | CMSPAR)
    );
    EXPECT_EQ(s.c_iflag, static_cast<tcflag_t>(INPCK | PARMRK));
}

/// @brief it should apply space parity.
TEST(Line, AppliesSpaceParity) {
    synnax::serial::port::Line p;
    p.parity = synnax::serial::port::PARITY_SPACE_;
    auto s = dirty();
    ASSERT_NIL(apply(p, s));
    EXPECT_EQ(
        s.c_cflag & (PARENB | PARODD | CMSPAR),
        static_cast<tcflag_t>(PARENB | CMSPAR)
    );
}

/// @brief it should carry a baud rate that the termios table does not hold.
TEST(Line, CarriesABaudRateOutsideTheTermiosTable) {
    synnax::serial::port::Line p;
    p.baud_rate = 250000;
    auto s = dirty();
    ASSERT_NIL(apply(p, s));
    EXPECT_EQ(
        s.c_cflag & (CBAUD | (CBAUD << IBSHIFT)),
        static_cast<tcflag_t>(BOTHER | (BOTHER << IBSHIFT))
    );
    EXPECT_EQ(s.c_ispeed, 250000u);
    EXPECT_EQ(s.c_ospeed, 250000u);
}

/// @brief it should refuse 1.5 stop bits.
TEST(Line, RejectsOneAndAHalfStopBits) {
    synnax::serial::port::Line p;
    p.stop_bits = synnax::serial::port::STOP_BITS_ONE_AND_HALF;
    Settings s{};
    const auto err = apply(p, s);
    ASSERT_MATCHES(err, transport::CONFIG_ERROR);
    EXPECT_EQ(err.data(), "Linux does not support 1.5 stop bits");
}
}
