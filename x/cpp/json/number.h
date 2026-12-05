// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstdint>
#include <optional>
#include <string>
#include <string_view>
#include <utility>

#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/telem/telem.h"

namespace x::json {
/// @brief Number is a JSON number held without losing precision. An integer that an
/// int64 or a uint64 holds stays exact, and any other number is the nearest double.
class Number {
    enum class Kind : std::uint8_t { Int, Uint, Float };

    Kind kind = Kind::Int;
    std::int64_t i = 0;
    std::uint64_t u = 0;
    double f = 0;
    /// @brief fraction is true when the text of a float had a fraction that f may round
    /// away.
    bool fraction = false;
    /// @brief out_of_range is true when the text of a float is an integer that fits
    /// neither an int64 nor a uint64, even if f rounds into one of them.
    bool out_of_range = false;
    /// @brief text is the JSON text a float was parsed from, so errors show what f
    /// rounds.
    std::string text;

    [[nodiscard]] bool integral() const;
    [[nodiscard]] bool within(std::int64_t lo, std::uint64_t hi) const;

public:
    /// @brief creates the number 0.
    Number() = default;
    /// @brief creates a number equal to v, which errors print without the text of a
    /// JSON number.
    explicit Number(double v);
    /// @brief creates a number equal to v.
    explicit Number(std::int64_t v);
    /// @brief creates a number equal to v.
    explicit Number(std::uint64_t v);

    /// @brief parses the text of a JSON number.
    /// @returns VALIDATION when text is not a decimal number, or is past the range of a
    /// double.
    static std::pair<Number, errors::Error> parse(std::string_view text);

    /// @brief parses text, the content of a JSON string, as C's strtod reads a whole
    /// string: a decimal or 0x hex number, inf, infinity, nan, or nan(chars) in any
    /// case, each with an optional sign. It also trims whitespace from each end. A hex
    /// integer that 64 bits hold stays exact.
    /// @returns VALIDATION when the trimmed text is none of these, or is past the range
    /// of a double.
    static std::pair<Number, errors::Error> parse_quoted(std::string_view text);

    /// @brief returns the number when it is an integer that an int64 holds.
    [[nodiscard]] std::optional<std::int64_t> to_int64() const;
    /// @brief returns the number when it is an integer that a uint64 holds.
    [[nodiscard]] std::optional<std::uint64_t> to_uint64() const;
    /// @brief returns the number times factor, which is positive, truncated toward
    /// zero, when an int64 holds the result.
    [[nodiscard]] std::optional<std::int64_t> to_int64_times(std::int64_t factor) const;
    /// @brief returns the double nearest to the number.
    [[nodiscard]] double to_float64() const;

    /// @brief checks that the number converts into a sample of dt without wrapping,
    /// truncating, or overflowing to infinity.
    /// @returns VALIDATION when it does not. A data type that is not an integer or
    /// float32 takes any number.
    [[nodiscard]] errors::Error check_fits(const telem::DataType &dt) const;

    /// @brief returns the JSON text a float was parsed from, or else the number in the
    /// form the Core prints it. A number that is not finite prints as NaN, Infinity, or
    /// -Infinity.
    [[nodiscard]] std::string to_string() const;
};

/// @brief returns v as a Number, or nothing when v is not numeric.
std::optional<Number> to_number(const telem::SampleValue &v);

/// @brief parses text, which Number::parse accepts, as the nearest double. It keeps no
/// copy of text, so it allocates only for text of 64 characters or more.
/// @returns VALIDATION when text is not a decimal number, or is past the range of a
/// double.
std::pair<double, errors::Error> parse_float64(std::string_view text);

/// @brief appends JSON text to out: v as a JSON number in the shortest form that reads
/// back as v. It is plain decimal for 0 and when 1e-6 <= |v| < 1e21, and otherwise has
/// an exponent with no padding, such as 1e-7 or 1e+21.
/// @returns VALIDATION, appending nothing, when v is NaN or infinite.
[[nodiscard]] errors::Error append_float(double v, std::string &out);
}
