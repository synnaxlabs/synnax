// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <bit>
#include <cmath>
#include <cstdint>
#include <cstdlib>
#include <limits>
#include <random>
#include <string>

#include "gtest/gtest.h"

#include "x/cpp/strings/strings.h"

TEST(Put, Width2Zero) {
    char buf[2];
    x::strings::write_number(buf, 0, 2);
    EXPECT_EQ(std::string(buf, 2), "00");
}

TEST(Put, Width2SingleDigit) {
    char buf[2];
    x::strings::write_number(buf, 7, 2);
    EXPECT_EQ(std::string(buf, 2), "07");
}

TEST(Put, Width2TwoDigits) {
    char buf[2];
    x::strings::write_number(buf, 42, 2);
    EXPECT_EQ(std::string(buf, 2), "42");
}

TEST(Put, Width2Max) {
    char buf[2];
    x::strings::write_number(buf, 99, 2);
    EXPECT_EQ(std::string(buf, 2), "99");
}

TEST(Put, Width4Zero) {
    char buf[4];
    x::strings::write_number(buf, 0, 4);
    EXPECT_EQ(std::string(buf, 4), "0000");
}

TEST(Put, Width4Year) {
    char buf[4];
    x::strings::write_number(buf, 2026, 4);
    EXPECT_EQ(std::string(buf, 4), "2026");
}

TEST(Put, Width4SmallValue) {
    char buf[4];
    x::strings::write_number(buf, 5, 4);
    EXPECT_EQ(std::string(buf, 4), "0005");
}

TEST(Put, Width4Max) {
    char buf[4];
    x::strings::write_number(buf, 9999, 4);
    EXPECT_EQ(std::string(buf, 4), "9999");
}

TEST(Put, Width9Zero) {
    char buf[9];
    x::strings::write_number(buf, 0, 9);
    EXPECT_EQ(std::string(buf, 9), "000000000");
}

TEST(Put, Width9One) {
    char buf[9];
    x::strings::write_number(buf, 1, 9);
    EXPECT_EQ(std::string(buf, 9), "000000001");
}

TEST(Put, Width9Nanoseconds) {
    char buf[9];
    x::strings::write_number(buf, 123456789, 9);
    EXPECT_EQ(std::string(buf, 9), "123456789");
}

TEST(Put, Width9Max) {
    char buf[9];
    x::strings::write_number(buf, 999999999, 9);
    EXPECT_EQ(std::string(buf, 9), "999999999");
}

TEST(Put, Width1) {
    char buf[1];
    x::strings::write_number(buf, 5, 1);
    EXPECT_EQ(buf[0], '5');
}

TEST(Join, Empty) {
    EXPECT_EQ(x::strings::join({}, "; "), "");
}

TEST(Join, Single) {
    EXPECT_EQ(x::strings::join({"hello"}, "; "), "hello");
}

TEST(Join, Multiple) {
    EXPECT_EQ(x::strings::join({"a", "b", "c"}, "; "), "a; b; c");
}

TEST(Join, CommaSeparator) {
    EXPECT_EQ(x::strings::join({"x", "y"}, ", "), "x, y");
}

TEST(Join, EmptyStringsInParts) {
    EXPECT_EQ(x::strings::join({"", "b", ""}, "; "), "; b; ");
}

/// @brief it should read true, yes, 1, false, no, and 0 in any case and with
/// surrounding spaces.
TEST(ParseBool, Valid) {
    for (const auto *s: {"true", "TRUE", "Yes", "1", " true\t"})
        EXPECT_EQ(x::strings::parse_bool(s), true) << s;
    for (const auto *s: {"false", "False", "NO", "0", " 0 "})
        EXPECT_EQ(x::strings::parse_bool(s), false) << s;
}

/// @brief it should return nullopt for any other text, an empty one included.
TEST(ParseBool, Invalid) {
    for (const auto *s: {"", "  ", "off", "on", "2", "tru"})
        EXPECT_EQ(x::strings::parse_bool(s), std::nullopt) << s;
}

TEST(Trim, RemovesSurroundingWhitespace) {
    EXPECT_EQ(x::strings::trim("  hello \t"), "hello");
    EXPECT_EQ(x::strings::trim("hello"), "hello");
    EXPECT_EQ(x::strings::trim("value\r"), "value");
}

TEST(Trim, KeepsInteriorWhitespace) {
    EXPECT_EQ(x::strings::trim("  two words  "), "two words");
}

TEST(Trim, AllWhitespaceIsEmpty) {
    EXPECT_EQ(x::strings::trim(" \t\r"), "");
    EXPECT_EQ(x::strings::trim(""), "");
}

/// @brief it should trim spaces, tabs, and carriage returns, and keep every other
/// whitespace character.
TEST(Trim, TrimmedCharacters) {
    for (const char c: x::strings::TRIMMED) {
        const std::string s = std::string(1, c) + "a" + std::string(1, c);
        EXPECT_EQ(x::strings::trim(s), "a") << static_cast<int>(c);
    }
    EXPECT_EQ(x::strings::TRIMMED, " \t\r");
    for (const std::string s: {"\na\n", "\va\v", "\fa\f"})
        EXPECT_EQ(x::strings::trim(s), s);
}

/// @brief it should return a view into its argument, not a copy.
TEST(Trim, ViewIntoArgument) {
    const std::string s = "  a b \t";
    const auto trimmed = x::strings::trim(s);
    EXPECT_EQ(trimmed.data(), s.data() + 2);
    EXPECT_EQ(trimmed.size(), 3);
}

/// @brief it should remove each Unicode whitespace character from both ends.
TEST(TrimUnicode, RemovesWhitespaceAtTheEnds) {
    for (const auto c: x::strings::UNICODE_WHITESPACE) {
        const std::string pad(c);
        EXPECT_EQ(x::strings::trim_unicode(pad + pad + "a b" + pad + "\t"), "a b");
        EXPECT_EQ(x::strings::trim_unicode(pad), "");
    }
}

/// @brief it should keep inner whitespace and other characters of more than one byte.
TEST(TrimUnicode, KeepsOtherCharacters) {
    for (const std::string s: {"", "a", "a\xC2\xA0z", "\xC3\xA0", "\xE2\x80\x8B"})
        EXPECT_EQ(x::strings::trim_unicode(s), s);
}

/// @brief it should remove a trailing line feed.
TEST(TrimTrailingLineBreaks, RemovesLineFeed) {
    EXPECT_EQ(x::strings::trim_trailing_line_breaks("value\n"), "value");
}

/// @brief it should remove every trailing carriage return and line feed.
TEST(TrimTrailingLineBreaks, RemovesCarriageReturnLineFeed) {
    EXPECT_EQ(x::strings::trim_trailing_line_breaks("value\r\n"), "value");
    EXPECT_EQ(x::strings::trim_trailing_line_breaks("value\r\n\n"), "value");
}

/// @brief it should keep spaces and the line breaks before the end.
TEST(TrimTrailingLineBreaks, KeepsSpacesAndInnerLineBreaks) {
    EXPECT_EQ(x::strings::trim_trailing_line_breaks(" a\nb \n"), " a\nb ");
}

/// @brief it should return an empty string for a string of only line breaks.
TEST(TrimTrailingLineBreaks, AllLineBreaksIsEmpty) {
    EXPECT_EQ(x::strings::trim_trailing_line_breaks("\r\n"), "");
    EXPECT_EQ(x::strings::trim_trailing_line_breaks(""), "");
}

TEST(Unquote, RemovesOneLayer) {
    EXPECT_EQ(x::strings::unquote("\"hello\""), "hello");
    EXPECT_EQ(x::strings::unquote("'hello'"), "hello");
    EXPECT_EQ(x::strings::unquote("\"\"hello\"\""), "\"hello\"");
}

TEST(Unquote, KeepsUnquoted) {
    EXPECT_EQ(x::strings::unquote("hello"), "hello");
    EXPECT_EQ(x::strings::unquote("\"hello"), "\"hello");
    EXPECT_EQ(x::strings::unquote("'hello\""), "'hello\"");
    EXPECT_EQ(x::strings::unquote("\""), "\"");
    EXPECT_EQ(x::strings::unquote(""), "");
}

/// @brief a string without line breaks should come back unchanged.
TEST(EscapeLineBreaks, KeepsSingleLine) {
    EXPECT_EQ(x::strings::escape_line_breaks("hello  world\t"), "hello  world\t");
    EXPECT_EQ(x::strings::escape_line_breaks(""), "");
}

/// @brief every '\n' and '\r' should become its two-character escape.
TEST(EscapeLineBreaks, EscapesEveryLineBreak) {
    EXPECT_EQ(
        x::strings::escape_line_breaks("<html>\n  <body>\r\n</body>\n"),
        "<html>\\n  <body>\\r\\n</body>\\n"
    );
}

/// @brief it should accept ASCII and well-formed multi-byte sequences.
TEST(ValidUTF8, AcceptsWellFormed) {
    EXPECT_TRUE(x::strings::valid_utf8(""));
    EXPECT_TRUE(x::strings::valid_utf8("plain"));
    EXPECT_TRUE(x::strings::valid_utf8("caf\xC3\xA9 \xE2\x82\xAC \xF0\x9F\x98\x80"));
}

/// @brief it should reject bad lead and continuation bytes and cut sequences.
TEST(ValidUTF8, RejectsMalformed) {
    EXPECT_FALSE(x::strings::valid_utf8("caf\xE9"));
    EXPECT_FALSE(x::strings::valid_utf8("\x80"));
    EXPECT_FALSE(x::strings::valid_utf8("\xC3"));
    EXPECT_FALSE(x::strings::valid_utf8("\xE2\x82"));
    EXPECT_FALSE(x::strings::valid_utf8("\xC3\x28"));
    EXPECT_FALSE(x::strings::valid_utf8("\xFF"));
}

/// @brief it should reject overlong forms, surrogates, and code points past U+10FFFF.
TEST(ValidUTF8, RejectsOutOfRange) {
    EXPECT_FALSE(x::strings::valid_utf8("\xC0\xAF"));
    EXPECT_FALSE(x::strings::valid_utf8("\xE0\x80\xAF"));
    EXPECT_FALSE(x::strings::valid_utf8("\xED\xA0\x80"));
    EXPECT_FALSE(x::strings::valid_utf8("\xF4\x90\x80\x80"));
}

/// @brief it should write the shortest text in fixed notation inside its range.
TEST(FormatFloat, FixedNotation) {
    EXPECT_EQ(x::strings::format_float(-1.5), "-1.5");
    EXPECT_EQ(x::strings::format_float(1e10), "10000000000");
    EXPECT_EQ(x::strings::format_float(1e20), "100000000000000000000");
    EXPECT_EQ(x::strings::format_float(1e-6), "0.000001");
    EXPECT_EQ(x::strings::format_float(1000000000000000128.0), "1000000000000000100");
    EXPECT_EQ(x::strings::format_float(1e20f), "100000000000000000000");
    EXPECT_EQ(x::strings::format_float(0.1f), "0.1");
    EXPECT_EQ(x::strings::format_float(1e-6f), "0.000001");
    EXPECT_EQ(x::strings::format_float(0.000244140625f), "0.00024414062");
}

/// @brief it should write exponent notation below 1e-6 and from 1e21.
TEST(FormatFloat, ExponentNotation) {
    EXPECT_EQ(x::strings::format_float(1e21), "1e+21");
    EXPECT_EQ(x::strings::format_float(1.5e-7), "1.5e-7");
    EXPECT_EQ(x::strings::format_float(5e-324), "5e-324");
    EXPECT_EQ(
        x::strings::format_float(std::numeric_limits<double>::max()),
        "1.7976931348623157e+308"
    );
    EXPECT_EQ(x::strings::format_float(1e30f), "1e+30");
    EXPECT_EQ(x::strings::format_float(1.5e-7f), "1.5e-7");
}

/// @brief it should write zero, NaN, and the infinities.
TEST(FormatFloat, SpecialValues) {
    EXPECT_EQ(x::strings::format_float(0.0), "0");
    EXPECT_EQ(x::strings::format_float(std::copysign(0.0, -1.0)), "-0");
    EXPECT_EQ(
        x::strings::format_float(std::numeric_limits<double>::quiet_NaN()),
        "NaN"
    );
    EXPECT_EQ(x::strings::format_float(std::numeric_limits<float>::quiet_NaN()), "NaN");
    EXPECT_EQ(
        x::strings::format_float(std::numeric_limits<double>::infinity()),
        "Infinity"
    );
    EXPECT_EQ(
        x::strings::format_float(-std::numeric_limits<float>::infinity()),
        "-Infinity"
    );
}

/// @brief it should write text that parses back to the same bits.
TEST(FormatFloat, RoundTrip) {
    // NOLINTNEXTLINE(bugprone-random-generator-seed): a repeatable set of values.
    std::mt19937_64 rng(1);
    for (int i = 0; i < 100000; ++i) {
        const std::uint64_t bits64 = rng();
        const auto v64 = std::bit_cast<double>(bits64);
        const auto bits32 = static_cast<std::uint32_t>(rng());
        const auto v32 = std::bit_cast<float>(bits32);
        if (std::isnan(v64) || std::isnan(v32)) continue;
        const std::string t64 = x::strings::format_float(v64);
        const double p64 = std::strtod(t64.c_str(), nullptr);
        if (!std::isinf(v64)) {
            ASSERT_EQ(std::bit_cast<std::uint64_t>(p64), bits64) << t64;
        }
        const std::string t32 = x::strings::format_float(v32);
        const float p32 = std::strtof(t32.c_str(), nullptr);
        if (!std::isinf(v32)) {
            ASSERT_EQ(std::bit_cast<std::uint32_t>(p32), bits32) << t32;
        }
    }
}

/// @brief it should capitalize the first word, with or without punctuation after it.
TEST(StartSentence, CapitalizesWord) {
    EXPECT_EQ(x::strings::start_sentence("failed to open"), "Failed to open");
    EXPECT_EQ(x::strings::start_sentence("timeout"), "Timeout");
    EXPECT_EQ(x::strings::start_sentence("timeout."), "Timeout.");
    EXPECT_EQ(x::strings::start_sentence("name: required"), "Name: required");
    EXPECT_EQ(x::strings::start_sentence("can't reach it"), "Can't reach it");
}

/// @brief it should keep text that starts with a value or already has a capital.
TEST(StartSentence, KeepsOtherText) {
    for (const std::string text:
         {"",
          "Already",
          "\"pump\" is taken",
          "can0 is down",
          "/etc does not exist",
          "https://core:9090 did not answer",
          "nginx.exe holds the port",
          "channels.0: required",
          "iOS is not supported",
          "5 is out of range"})
        EXPECT_EQ(x::strings::start_sentence(text), text);
}
