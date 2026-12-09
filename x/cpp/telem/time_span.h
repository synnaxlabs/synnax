// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <charconv>
#include <chrono>
#include <cmath>
#include <cstdint>
#include <iostream>
#include <limits>
#include <locale>
#include <optional>
#include <sstream>
#include <string>
#include <string_view>
#include <system_error>
#include <type_traits>
#include <utility>

#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"

namespace x::telem {
// private namespace for internal constants
namespace details {
constexpr int64_t NANOSECOND = 1;
constexpr int64_t MICROSECOND = NANOSECOND * 1e3;
constexpr int64_t MILLISECOND = MICROSECOND * 1e3;
constexpr int64_t SECOND = MILLISECOND * 1e3;
constexpr int64_t MINUTE = SECOND * 60;
constexpr int64_t HOUR = MINUTE * 60;
constexpr int64_t DAY = HOUR * 24;

}

/// @brief timespan is a nanosecond-precision time duration.
class TimeSpan {
    /// @property value holds the internal, primitive value of the timespan.
    std::int64_t value;

public:
    TimeSpan(): value(0) {}

    /// @brief returns the absolute value of the timespan.
    [[nodiscard]] TimeSpan abs() const { return TimeSpan(std::abs(value)); }

    /// @brief Constructs a timespan from the given int64, interpreting it as a
    /// nanosecond-precision timespan.
    explicit TimeSpan(const std::int64_t i): value(i) {}

    /// @brief returns a new TimeSpan from the given chrono duration.
    explicit TimeSpan(const std::chrono::duration<std::int64_t, std::nano> &duration):
        value(duration.count()) {}

    /// @brief returns the number of nanoseconds in the timespan.
    [[nodiscard]] std::int64_t nanoseconds() const { return this->value; }

    bool operator==(const std::int64_t &other) const { return value == other; }

    bool operator!=(const std::int64_t &other) const { return value != other; }

    bool operator<(const int64_t &other) const { return value < other; }

    bool operator>(const int64_t &other) const { return value > other; }

    TimeSpan operator+(const std::int64_t &other) const {
        return TimeSpan(value + other);
    }

    friend TimeSpan operator-(const std::int64_t &lhs, const TimeSpan &rhs) {
        return TimeSpan(lhs - rhs.value);
    }

    friend TimeSpan operator+(const std::int64_t &lhs, const TimeSpan &rhs) {
        return TimeSpan(lhs + rhs.value);
    }

    TimeSpan operator-(const std::int64_t &other) const {
        return TimeSpan(value - other);
    }

    friend TimeSpan operator*(const std::int64_t &lhs, const TimeSpan &rhs) {
        return TimeSpan(rhs.value * lhs);
    }

    TimeSpan operator*(const std::int64_t &other) const {
        return TimeSpan(other * value);
    }

    friend TimeSpan operator%(const std::int64_t &lhs, const TimeSpan &rhs) {
        return TimeSpan(lhs % rhs.value);
    }

    TimeSpan operator%(const std::int64_t &other) const {
        return TimeSpan(value % other);
    }

    TimeSpan operator+=(const int64_t &other) {
        this->value += other;
        return *this;
    }

    TimeSpan operator-=(const int64_t &other) {
        this->value -= other;
        return *this;
    }

    TimeSpan operator*=(const int64_t &other) {
        this->value *= other;
        return *this;
    }

    TimeSpan operator/=(const int64_t &other) {
        this->value /= other;
        return *this;
    }

    TimeSpan operator%=(const int64_t &other) {
        this->value %= other;
        return *this;
    }

    friend TimeSpan operator/(const std::int64_t &lhs, const TimeSpan &rhs) {
        return TimeSpan(lhs / rhs.value);
    }

    TimeSpan operator/(const std::int64_t &other) const {
        return TimeSpan(value / other);
    }

    bool operator==(const TimeSpan &other) const { return value == other.value; }
    bool operator!=(const TimeSpan &other) const { return value != other.value; }
    bool operator<(const TimeSpan &other) const { return value < other.value; }
    bool operator>(const TimeSpan &other) const { return value > other.value; }
    bool operator<=(const TimeSpan &other) const { return value <= other.value; }
    bool operator>=(const TimeSpan &other) const { return value >= other.value; }

    TimeSpan operator+(const TimeSpan &other) const {
        return TimeSpan(value + other.value);
    }

    TimeSpan operator+=(const TimeSpan &other) {
        this->value += other.value;
        return *this;
    }

    TimeSpan operator-(const TimeSpan &other) const {
        return TimeSpan(value - other.value);
    }

    TimeSpan operator/(const TimeSpan &other) const {
        return TimeSpan(value / other.value);
    }

    TimeSpan operator*(const TimeSpan &other) const {
        return TimeSpan(value * other.value);
    }

    TimeSpan operator%(const TimeSpan &other) const {
        return TimeSpan(value % other.value);
    }

    TimeSpan operator*(const size_t &other) const {
        return TimeSpan(value * static_cast<std::int64_t>(other));
    }

    TimeSpan operator*(const float &other) const {
        return TimeSpan(static_cast<std::int64_t>(static_cast<double>(value) * other));
    }

    TimeSpan operator*(const int &other) const { return TimeSpan(value * other); }

    TimeSpan operator*(const unsigned int &other) const {
        return TimeSpan(value * other);
    }

    TimeSpan operator*(const double &other) const {
        return TimeSpan(static_cast<std::int64_t>(static_cast<double>(value) * other));
    }

    [[nodiscard]] TimeSpan truncate(const TimeSpan &other) const {
        if (other == 0) return *this;
        return TimeSpan(value / other.value * other.value);
    }

    [[nodiscard]] TimeSpan delta(const TimeSpan &other) const {
        if (other > *this) return other - *this;
        return *this - other;
    }

    /// @brief returns the exact number of days in the timespan as double-precision
    /// floating point.
    [[nodiscard]] double days() const {
        return static_cast<double>(value) / details::DAY;
    }

    /// @brief returns the exact number of hours in the timespan as double-precision
    /// floating point value.
    [[nodiscard]] double hours() const {
        return static_cast<double>(value) / details::HOUR;
    }

    /// @brief returns the exact number of minutes in the timespan as double-precision
    /// floating point value.
    [[nodiscard]] double minutes() const {
        return static_cast<double>(value) / details::MINUTE;
    }

    /// @brief returns the exact number of seconds in the timespan as double-precision
    /// floating point value.
    [[nodiscard]] double seconds() const {
        return static_cast<double>(value) / details::SECOND;
    }

    /// @brief returns the exact number of milliseconds in the timespan as a
    /// double-precision floating point value.
    [[nodiscard]] double milliseconds() const {
        return static_cast<double>(value) / details::MILLISECOND;
    }

    /// @brief returns the exact number of microseconds in the timespan as a double
    /// precision floating point value.
    [[nodiscard]] double microseconds() const {
        return static_cast<double>(value) / details::MICROSECOND;
    }

    /// @brief returns a pretty-printed string representation of the timespan.
    [[nodiscard]] std::string to_string() const {
        const auto total_days = this->truncate(TimeSpan(details::DAY));
        const auto total_hours = this->truncate(TimeSpan(details::HOUR));
        const auto total_minutes = this->truncate(TimeSpan(details::MINUTE));
        const auto total_seconds = this->truncate(TimeSpan(details::SECOND));
        const auto total_milliseconds = this->truncate(TimeSpan(details::MILLISECOND));
        const auto total_microseconds = this->truncate(TimeSpan(details::MICROSECOND));
        const auto total_nanoseconds = this->value;

        const auto days = total_days.value / details::DAY;
        const auto hours = (total_hours.value - total_days.value) / details::HOUR;
        const auto minutes = (total_minutes.value - total_hours.value) /
                             details::MINUTE;
        const auto seconds = (total_seconds.value - total_minutes.value) /
                             details::SECOND;
        const auto milliseconds = (total_milliseconds.value - total_seconds.value) /
                                  details::MILLISECOND;
        const auto microseconds = (total_microseconds.value -
                                   total_milliseconds.value) /
                                  details::MICROSECOND;
        const auto nanoseconds = total_nanoseconds - total_microseconds.value;

        std::string out;
        if (days != 0) out += std::to_string(days) + "d ";
        if (hours != 0) out += std::to_string(hours) + "h ";
        if (minutes != 0) out += std::to_string(minutes) + "m ";
        if (seconds != 0) out += std::to_string(seconds) + "s ";
        if (milliseconds != 0) out += std::to_string(milliseconds) + "ms ";
        if (microseconds != 0) out += std::to_string(microseconds) + "us ";
        if (nanoseconds != 0) out += std::to_string(nanoseconds) + "ns";
        if (out.empty()) return "0ns";
        if (out.back() == ' ') out.pop_back();
        return out;
    }

    friend std::ostream &operator<<(std::ostream &os, const TimeSpan &ts) {
        os << ts.to_string();
        return os;
    }

    /// @brief returns the timespan as a chrono duration.
    [[nodiscard]] std::chrono::nanoseconds chrono() const {
        return std::chrono::nanoseconds(value);
    }

    /// @brief a zero nanosecond timespan.
    static TimeSpan ZERO() { return TimeSpan(0); }

    /// @brief the maximum representable timespan.
    static TimeSpan max() { return TimeSpan(std::numeric_limits<int64_t>::max()); }

    /// @brief the minimum representable timespan.
    static TimeSpan min() { return TimeSpan(std::numeric_limits<int64_t>::min()); }

    static TimeSpan parse(x::json::Parser parser) {
        return TimeSpan(parser.field<std::int64_t>());
    }

    /// @brief parses a run of amounts and units, such as "30s", "2h 30min", "1.5
    /// hours", or ".5d", with the units of the TypeScript TimeSpan.parse. It also reads
    /// clock form: "1:30" is hours and minutes, "1:30:29.5" adds seconds.
    /// @returns the span, or a validation error when the text is neither form or
    /// overflows.
    static std::pair<TimeSpan, x::errors::Error> parse(std::string_view text);

    /// @brief converts the TimeSpan to protobuf representation.
    [[nodiscard]] std::int64_t to_proto() const { return nanoseconds(); }

    /// @brief creates a TimeSpan from protobuf representation.
    static TimeSpan from_proto(std::int64_t pb) { return TimeSpan(pb); }
};

/// @brief a single nanosecond.
inline const auto NANOSECOND = TimeSpan(1);
/// @brief a single microsecond.
inline const TimeSpan MICROSECOND = NANOSECOND * 1000;
/// @brief a single millisecond.
inline const TimeSpan MILLISECOND = MICROSECOND * 1000;
/// @brief a single second.
inline const TimeSpan SECOND = MILLISECOND * 1000;
/// @brief a single minute.
inline const TimeSpan MINUTE = SECOND * 60;
/// @brief a single hour.
inline const TimeSpan HOUR = MINUTE * 60;
/// @brief a single day.
inline const TimeSpan DAY = HOUR * 24;
namespace details {
/// @returns text as a number of unit, or nullopt when text is not a number or the span
/// does not fit in an int64.
inline std::optional<TimeSpan>
number_span(const std::string &text, const TimeSpan &unit) {
    std::int64_t whole = 0;
    const auto *end = text.data() + text.size();
    if (const auto [ptr, ec] = std::from_chars(text.data(), end, whole);
        ec == std::errc{} && ptr == end) {
        constexpr auto MAX = std::numeric_limits<std::int64_t>::max();
        constexpr auto MIN = std::numeric_limits<std::int64_t>::min();
        if (whole > MAX / unit.nanoseconds() || whole < MIN / unit.nanoseconds())
            return std::nullopt;
        return TimeSpan(whole * unit.nanoseconds());
    }
    std::istringstream in(text);
    in.imbue(std::locale::classic());
    double number = 0;
    if (!(in >> number) || !(in >> std::ws).eof()) return std::nullopt;
    const double ns = number * static_cast<double>(unit.nanoseconds());
    // 2^63, the first double past the int64 range.
    constexpr double LIMIT = 9223372036854775808.0;
    if (!std::isfinite(ns) || ns >= LIMIT || ns < -LIMIT) return std::nullopt;
    return TimeSpan(static_cast<std::int64_t>(std::llround(ns)));
}
}

/// @brief reads a duration setting from a JSON, environment, or argument parser. The
/// setting holds text that TimeSpan::parse reads, such as "1h 30m", or a number of
/// number_unit.
/// @returns default_value when the setting is unset. On a bad or out of range value, it
/// binds a field error to p and returns default_value.
template<typename Parser>
TimeSpan span_field(
    Parser &p,
    const std::string &name,
    const TimeSpan &default_value,
    const TimeSpan &number_unit
) {
    std::string text;
    if constexpr (std::is_same_v<Parser, x::json::Parser>) {
        const auto value = p.template field<std::optional<x::json::json>>(name);
        if (!value) return default_value;
        if (value->is_number())
            text = value->dump();
        else if (value->is_string())
            text = value->template get<std::string>();
        else {
            p.field_err(name, R"(expected a duration such as "1h 30m" or a number)");
            return default_value;
        }
    } else {
        const auto value = p.field(name, std::optional<std::string>());
        if (!value) return default_value;
        text = *value;
    }
    if (const auto number = details::number_span(text, number_unit)) return *number;
    const auto [span, err] = TimeSpan::parse(text);
    if (!err) return span;
    p.field_err(name, err);
    return default_value;
}
}
