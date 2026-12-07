// Copyright 2026 Synnax Labs, Inc.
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
class TimeStamp {
    /// @property value holds the internal, primitive value of the timestamp.
    std::int64_t value = 0;

public:
    TimeStamp() = default;

    /// @brief Constructs a timestamp from the given interpreting it as a
    /// nanosecond-precision UTC timestamp.
    explicit constexpr TimeStamp(const std::int64_t value): value(value) {}

    /// @brief returns the number of nanoseconds since Unix epoch.
    /// @returns the number of nanoseconds since Unix epoch.
    [[nodiscard]] std::int64_t nanoseconds() const { return this->value; }

    /// @brief returns the number of microseconds since Unix epoch.
    /// @returns microseconds since Unix epoch as a double.
    [[nodiscard]] double microseconds() const {
        return static_cast<double>(value) / 1e3;
    }

    /// @brief returns the number of milliseconds since Unix epoch.
    /// @returns milliseconds since Unix epoch as a double.
    [[nodiscard]] double milliseconds() const {
        return static_cast<double>(value) / 1e6;
    }

    /// @brief returns the number of seconds since Unix epoch.
    /// @returns seconds since Unix epoch as a double.
    [[nodiscard]] double seconds() const { return static_cast<double>(value) / 1e9; }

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

            // find last non-zero digit
            int8_t last = 8;
            while (last >= 0 && frac[last] == '0')
                --last;

            // copy only needed digits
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

    /// @brief interprets the given TimeSpan as a TimeStamp.
    explicit TimeStamp(const TimeSpan ts): value(ts.nanoseconds()) {}

    /// @brief the maximum representable timestamp.
    static constexpr TimeStamp max() {
        return TimeStamp(std::numeric_limits<int64_t>::max());
    }

    /// @brief the minimum representable timestamp.
    static constexpr TimeStamp min() {
        return TimeStamp(std::numeric_limits<int64_t>::min());
    }

    /// @brief returns a timestamp with value 0 (Unix epoch).
    static TimeStamp zero() { return TimeStamp(0); }

    TimeStamp static now() {
        // note that on some machines, hig-res clock refs system_clock and on others
        // it references steady_clock. This could create a problem so we should
        // probably use system_clock.
        return TimeStamp(
            std::chrono::duration_cast<std::chrono::nanoseconds>(
                std::chrono::system_clock::now().time_since_epoch()
            )
                .count()
        );
    }

    TimeStamp static midpoint(const TimeStamp &start, const TimeStamp &end) {
        return TimeStamp(start + (end - start) / 2);
    }

    bool operator==(const TimeStamp &other) const { return value == other.value; }

    bool operator!=(const TimeStamp &other) const { return value != other.value; }

    bool operator<(const TimeStamp &other) const { return value < other.value; }

    bool operator>(const TimeStamp &other) const { return value > other.value; }

    bool operator<=(const TimeStamp &other) const { return value <= other.value; }

    bool operator>=(const TimeStamp &other) const { return value >= other.value; }

    TimeStamp operator+(const TimeSpan &other) const {
        return TimeStamp(value + other.nanoseconds());
    }

    TimeSpan operator-(const TimeStamp &other) const {
        return TimeSpan(value - other.value);
    }

    TimeStamp operator-(const TimeSpan &other) const {
        return TimeStamp(value - other.nanoseconds());
    }

    TimeStamp operator*(const TimeStamp &other) const {
        return TimeStamp(value * other.value);
    }

    TimeStamp operator/(const TimeStamp &other) const {
        return TimeStamp(value / other.value);
    }

    TimeStamp operator%(const TimeStamp &other) const {
        return TimeStamp(value % other.value);
    }

    TimeStamp operator+=(const TimeStamp &other) {
        return TimeStamp(value += other.value);
    }

    TimeStamp operator-=(const TimeStamp &other) {
        return TimeStamp(value -= other.value);
    }

    TimeStamp operator*=(const TimeStamp &other) {
        return TimeStamp(value *= other.value);
    }

    TimeStamp operator/=(const TimeStamp &other) {
        return TimeStamp(value /= other.value);
    }

    TimeStamp operator%=(const TimeStamp &other) {
        return TimeStamp(value %= other.value);
    }

    TimeStamp operator+(const TimeStamp &other) const {
        return TimeStamp(value + other.value);
    }

    bool operator==(const int &other) const { return value == other; }

    bool operator!=(const int &other) const { return value != other; }

    bool operator==(const std::int64_t &other) const { return value == other; }

    bool operator!=(const std::int64_t &other) const { return value != other; }

    bool operator<(const std::int64_t &other) const { return value < other; }

    bool operator>(const std::int64_t &other) const { return value > other; }

    bool operator<=(const std::int64_t &other) const { return value <= other; }

    bool operator>=(const std::int64_t &other) const { return value >= other; }

    TimeStamp operator+(const std::int64_t &other) const {
        return TimeStamp(value + other);
    }

    TimeStamp operator-(const std::int64_t &other) const {
        return TimeStamp(value - other);
    }

    TimeStamp operator*(const std::int64_t &other) const {
        return TimeStamp(value * other);
    }

    TimeStamp operator/(const std::int64_t &other) const {
        return TimeStamp(value / other);
    }

    TimeStamp operator%(const std::int64_t &other) const {
        return TimeStamp(value % other);
    }

    TimeStamp operator+=(const std::int64_t &other) {
        value += other;
        return *this;
    }

    TimeStamp operator-=(const std::int64_t &other) {
        value -= other;
        return *this;
    }

    TimeStamp operator*=(const std::int64_t &other) {
        value *= other;
        return *this;
    }

    TimeStamp operator/=(const std::int64_t &other) {
        value /= other;
        return *this;
    }

    TimeStamp operator%=(const std::int64_t &other) {
        value %= other;
        return *this;
    }

    friend TimeStamp operator+(const std::int64_t &lhs, const TimeStamp &rhs) {
        return TimeStamp(lhs + rhs.value);
    }

    friend TimeSpan operator-(const std::int64_t &lhs, const TimeStamp &rhs) {
        return TimeSpan(lhs - rhs.value);
    }

    friend TimeStamp operator*(const std::int64_t &lhs, const TimeStamp &rhs) {
        return TimeStamp(lhs * rhs.value);
    }

    friend TimeStamp operator/(const std::int64_t &lhs, const TimeStamp &rhs) {
        return TimeStamp(lhs / rhs.value);
    }

    friend TimeStamp operator%(const std::int64_t &lhs, const TimeStamp &rhs) {
        return TimeStamp(lhs % rhs.value);
    }

    friend std::ostream &operator<<(std::ostream &os, const TimeStamp &ts) {
        os << ts.value;
        return os;
    }

    static TimeStamp parse(x::json::Parser parser) {
        return TimeStamp(parser.field<std::int64_t>());
    }

    /// @brief converts the TimeStamp to protobuf representation.
    [[nodiscard]] std::int64_t to_proto() const { return nanoseconds(); }

    /// @brief creates a TimeStamp from protobuf representation.
    static TimeStamp from_proto(std::int64_t pb) { return TimeStamp(pb); }
};

inline TimeSpan since(const TimeStamp stamp) {
    return TimeStamp::now() - stamp;
}

/// @brief the maximum representable timestamp, marking an open/unbounded end.
inline constexpr TimeStamp TIME_STAMP_MAX = TimeStamp::max();
/// @brief the minimum representable timestamp.
inline constexpr TimeStamp TIME_STAMP_MIN = TimeStamp::min();
}
