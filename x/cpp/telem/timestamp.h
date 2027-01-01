// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <chrono>
#include <cstdint>
#include <iostream>
#include <limits>
#include <string>

#include "x/cpp/date/date.h"
#include "x/cpp/json/json.h"
#include "x/cpp/strings/strings.h"
#include "x/cpp/telem/time_span.h"

namespace x::telem {
/// @brief represents a 64-bit nanosecond-precision, UNIX Epoch UTC timestamp.
class Timestamp {
    /// @property value holds the internal, primitive value of the timestamp.
    std::int64_t value = 0;

public:
    Timestamp() = default;

    /// @brief Constructs a timestamp from the given interpreting it as a
    /// nanosecond-precision UTC timestamp.
    explicit constexpr Timestamp(const std::int64_t value): value(value) {}

    /// @returns the number of nanoseconds since Unix epoch.
    [[nodiscard]] constexpr std::int64_t nanoseconds() const { return this->value; }

    /// @brief returns the number of microseconds since Unix epoch.
    /// @returns microseconds since Unix epoch as a double.
    [[nodiscard]] constexpr double microseconds() const {
        return static_cast<double>(value) / 1e3;
    }

    /// @brief returns the number of milliseconds since Unix epoch.
    /// @returns milliseconds since Unix epoch as a double.
    [[nodiscard]] constexpr double milliseconds() const {
        return static_cast<double>(value) / 1e6;
    }

    /// @brief returns the number of seconds since Unix epoch.
    /// @returns seconds since Unix epoch as a double.
    [[nodiscard]] constexpr double seconds() const {
        return static_cast<double>(value) / 1e9;
    }

    /// @brief returns the timestamp as an ISO 8601 string, offset_seconds east of UTC.
    /// @returns a string like "2001-09-09T01:46:40.000000001Z".
    [[nodiscard]] std::string iso8601(const int32_t offset_seconds = 0) const {
        const date::CivilTime c = date::civil_from_nanoseconds(value, offset_seconds);

        char buf[40];
        strings::write_number(buf + 0, c.year, 4);
        buf[4] = '-';
        strings::write_number(buf + 5, c.month, 2);
        buf[7] = '-';
        strings::write_number(buf + 8, c.day, 2);
        buf[10] = 'T';
        strings::write_number(buf + 11, c.hour, 2);
        buf[13] = ':';
        strings::write_number(buf + 14, c.minute, 2);
        buf[16] = ':';
        strings::write_number(buf + 17, c.second, 2);

        int len = 19;

        if (c.nanosecond != 0) {
            buf[len++] = '.';

            // write 9 digits then trim without looping over the whole tail
            char frac[9];
            strings::write_number(frac, c.nanosecond, 9);

            int8_t last = 8;
            while (last >= 0 && frac[last] == '0')
                --last;

            for (int i = 0; i <= last; ++i)
                buf[len++] = frac[i];
        }

        if (offset_seconds == 0) {
            buf[len++] = 'Z';
            return std::string(buf, (size_t) len);
        }
        int minutes = offset_seconds / 60;
        buf[len++] = minutes < 0 ? '-' : '+';
        if (minutes < 0) minutes = -minutes;
        strings::write_number(buf + len, minutes / 60, 2);
        len += 2;
        buf[len++] = ':';
        strings::write_number(buf + len, minutes % 60, 2);
        len += 2;
        return std::string(buf, (size_t) len);
    }

    /// @brief interprets the given TimeSpan as a Timestamp.
    constexpr explicit Timestamp(const TimeSpan ts): value(ts.nanoseconds()) {}

    /// @brief the maximum representable timestamp.
    static constexpr Timestamp max() {
        return Timestamp(std::numeric_limits<int64_t>::max());
    }

    /// @brief returns true if the timestamp is Timestamp::max().
    [[nodiscard]] constexpr bool is_max() const {
        return this->value == std::numeric_limits<int64_t>::max();
    }

    /// @brief the minimum representable timestamp.
    static constexpr Timestamp min() {
        return Timestamp(std::numeric_limits<int64_t>::min());
    }

    /// @brief returns a timestamp with value 0 (Unix epoch).
    static constexpr Timestamp zero() { return Timestamp(0); }

    /// @brief returns the current time of the system clock.
    Timestamp static now() {
        return Timestamp(
            std::chrono::duration_cast<std::chrono::nanoseconds>(
                std::chrono::system_clock::now().time_since_epoch()
            )
                .count()
        );
    }

    static constexpr Timestamp midpoint(const Timestamp &start, const Timestamp &end) {
        return Timestamp(start + (end - start) / 2);
    }

    constexpr bool operator==(const Timestamp &other) const {
        return value == other.value;
    }

    constexpr bool operator!=(const Timestamp &other) const {
        return value != other.value;
    }

    constexpr bool operator<(const Timestamp &other) const {
        return value < other.value;
    }

    constexpr bool operator>(const Timestamp &other) const {
        return value > other.value;
    }

    constexpr bool operator<=(const Timestamp &other) const {
        return value <= other.value;
    }

    constexpr bool operator>=(const Timestamp &other) const {
        return value >= other.value;
    }

    constexpr Timestamp operator+(const TimeSpan &other) const {
        return Timestamp(value + other.nanoseconds());
    }

    constexpr TimeSpan operator-(const Timestamp &other) const {
        return TimeSpan(value - other.value);
    }

    constexpr Timestamp operator-(const TimeSpan &other) const {
        return Timestamp(value - other.nanoseconds());
    }

    constexpr Timestamp operator*(const Timestamp &other) const {
        return Timestamp(value * other.value);
    }

    constexpr Timestamp operator/(const Timestamp &other) const {
        return Timestamp(value / other.value);
    }

    constexpr Timestamp operator%(const Timestamp &other) const {
        return Timestamp(value % other.value);
    }

    constexpr Timestamp operator+=(const Timestamp &other) {
        return Timestamp(value += other.value);
    }

    constexpr Timestamp operator-=(const Timestamp &other) {
        return Timestamp(value -= other.value);
    }

    constexpr Timestamp operator*=(const Timestamp &other) {
        return Timestamp(value *= other.value);
    }

    constexpr Timestamp operator/=(const Timestamp &other) {
        return Timestamp(value /= other.value);
    }

    constexpr Timestamp operator%=(const Timestamp &other) {
        return Timestamp(value %= other.value);
    }

    constexpr Timestamp operator+(const Timestamp &other) const {
        return Timestamp(value + other.value);
    }

    constexpr bool operator==(const int &other) const { return value == other; }

    constexpr bool operator!=(const int &other) const { return value != other; }

    constexpr bool operator==(const std::int64_t &other) const {
        return value == other;
    }

    constexpr bool operator!=(const std::int64_t &other) const {
        return value != other;
    }

    constexpr bool operator<(const std::int64_t &other) const { return value < other; }

    constexpr bool operator>(const std::int64_t &other) const { return value > other; }

    constexpr bool operator<=(const std::int64_t &other) const {
        return value <= other;
    }

    constexpr bool operator>=(const std::int64_t &other) const {
        return value >= other;
    }

    constexpr Timestamp operator+(const std::int64_t &other) const {
        return Timestamp(value + other);
    }

    constexpr Timestamp operator-(const std::int64_t &other) const {
        return Timestamp(value - other);
    }

    constexpr Timestamp operator*(const std::int64_t &other) const {
        return Timestamp(value * other);
    }

    constexpr Timestamp operator/(const std::int64_t &other) const {
        return Timestamp(value / other);
    }

    constexpr Timestamp operator%(const std::int64_t &other) const {
        return Timestamp(value % other);
    }

    constexpr Timestamp operator+=(const std::int64_t &other) {
        value += other;
        return *this;
    }

    constexpr Timestamp operator-=(const std::int64_t &other) {
        value -= other;
        return *this;
    }

    constexpr Timestamp operator*=(const std::int64_t &other) {
        value *= other;
        return *this;
    }

    constexpr Timestamp operator/=(const std::int64_t &other) {
        value /= other;
        return *this;
    }

    constexpr Timestamp operator%=(const std::int64_t &other) {
        value %= other;
        return *this;
    }

    friend constexpr Timestamp
    operator+(const std::int64_t &lhs, const Timestamp &rhs) {
        return Timestamp(lhs + rhs.value);
    }

    friend constexpr TimeSpan operator-(const std::int64_t &lhs, const Timestamp &rhs) {
        return TimeSpan(lhs - rhs.value);
    }

    friend constexpr Timestamp
    operator*(const std::int64_t &lhs, const Timestamp &rhs) {
        return Timestamp(lhs * rhs.value);
    }

    friend constexpr Timestamp
    operator/(const std::int64_t &lhs, const Timestamp &rhs) {
        return Timestamp(lhs / rhs.value);
    }

    friend constexpr Timestamp
    operator%(const std::int64_t &lhs, const Timestamp &rhs) {
        return Timestamp(lhs % rhs.value);
    }

    friend std::ostream &operator<<(std::ostream &os, const Timestamp &ts) {
        os << ts.value;
        return os;
    }

    friend void to_json(x::json::json &j, const Timestamp &ts) { j = ts.value; }

    static Timestamp parse(x::json::Parser parser) {
        return Timestamp(parser.field<std::int64_t>());
    }

    /// @brief converts the Timestamp to protobuf representation.
    [[nodiscard]] std::int64_t to_proto() const { return nanoseconds(); }

    /// @brief creates a Timestamp from protobuf representation.
    static Timestamp from_proto(std::int64_t pb) { return Timestamp(pb); }
};

inline TimeSpan since(const Timestamp stamp) {
    return Timestamp::now() - stamp;
}

/// @brief the maximum representable timestamp, marking an open/unbounded end.
inline constexpr Timestamp TIMESTAMP_MAX = Timestamp::max();
/// @brief the minimum representable timestamp.
inline constexpr Timestamp TIMESTAMP_MIN = Timestamp::min();
}
