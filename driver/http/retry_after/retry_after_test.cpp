// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <ostream>
#include <string>

#include "gtest/gtest.h"

#include "driver/http/retry_after/retry_after.h"

namespace driver::http::retry_after {
namespace {
/// @brief Sun, 06 Nov 1994 08:49:37 GMT, the time of this computer in each case.
const x::telem::Timestamp NOW(784111777 * x::telem::SECOND.nanoseconds());

struct Case {
    std::string name;
    std::string value;
    /// @brief the wait in seconds.
    int wait = 0;
    /// @brief the Date header of the reply.
    std::string date;
};

void PrintTo(const Case &c, std::ostream *os) {
    *os << c.name;
}

class ParseTest : public ::testing::TestWithParam<Case> {};
}

/// @brief it should return the wait that the header asks for, from zero to MAX_WAIT.
TEST_P(ParseTest, ReturnsWait) {
    const auto &c = GetParam();
    EXPECT_EQ(parse(c.value, c.date, NOW), x::telem::SECOND * c.wait);
}

INSTANTIATE_TEST_SUITE_P(
    RetryAfter,
    ParseTest,
    ::testing::Values(
        Case{"Seconds", "5", 5},
        Case{"SecondsWithSpaces", " 5 ", 5},
        Case{"Zero", "0", 0},
        Case{"AtCap", "60", 60},
        Case{"AboveCap", "3600", 60},
        Case{"TooLargeForInteger", "99999999999999999999999", 60},
        Case{"Empty", "", 0},
        Case{"Negative", "-5", 0},
        Case{"Signed", "+5", 0},
        Case{"Fraction", "5.5", 0},
        Case{"Unit", "5s", 0},
        Case{"Word", "soon", 0},
        // curl reads this form as a date.
        Case{"DateWithNoDayName", "06 Nov 1994 08:49:42 GMT", 0},
        Case{"Date", "Sun, 06 Nov 1994 08:49:42 GMT", 5},
        Case{"RFC850Date", "Sunday, 06-Nov-94 08:49:42 GMT", 5},
        Case{"AsctimeDate", "Sun Nov  6 08:49:42 1994", 5},
        Case{"DateNow", "Sun, 06 Nov 1994 08:49:37 GMT", 0},
        Case{"DateInPast", "Sun, 06 Nov 1994 08:49:32 GMT", 0},
        Case{"DateAboveCap", "Mon, 07 Nov 1994 08:49:37 GMT", 60},
        Case{"DateFarAhead", "Fri, 31 Dec 9999 23:59:59 GMT", 60},
        Case{"DateNotValid", "Sun, 99 Nov 1994 08:49:42 GMT", 0},
        // The clock of the server is one hour ahead.
        Case{
            "DateOfFastServer",
            "Sun, 06 Nov 1994 09:49:42 GMT",
            5,
            "Sun, 06 Nov 1994 09:49:37 GMT"
        },
        // The clock of the server is one hour behind.
        Case{
            "DateOfSlowServer",
            "Sun, 06 Nov 1994 07:49:42 GMT",
            5,
            "Sun, 06 Nov 1994 07:49:37 GMT"
        },
        Case{"ReplyDateNotValid", "Sun, 06 Nov 1994 08:49:42 GMT", 5, "0"},
        Case{"SecondsIgnoreReplyDate", "5", 5, "Sun, 06 Nov 1994 09:49:37 GMT"}
    ),
    [](const auto &info) { return info.param.name; }
);
}
