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
#include <cstdio>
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
#include <variant>

#include <google/protobuf/struct.pb.h>

#include "x/cpp/date/date.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/strings/strings.h"

#include "x/go/telem/pb/telem.pb.h"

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
    /// hours", or ".5d", with the units of the TypeScript TimeSpan.parse. It also
    /// reads clock form: "1:30" is hours and minutes, "1:30:29.5" adds seconds.
    /// @returns the span, or a validation error when the text is neither form or
    /// overflows.
    static std::pair<TimeSpan, x::errors::Error> parse(std::string_view text);

    /// @brief converts the TimeSpan to protobuf representation.
    [[nodiscard]] std::int64_t to_proto() const { return nanoseconds(); }

    /// @brief creates a TimeSpan from protobuf representation.
    static TimeSpan from_proto(std::int64_t pb) { return TimeSpan(pb); }
};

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

class TimeRange {
public:
    TimeStamp start;
    TimeStamp end;

    TimeRange() = default;

    /// @brief constructs a TimeRange from the given start and end timestamps.
    TimeRange(const TimeStamp start, const TimeStamp end): start(start), end(end) {}

    TimeRange(const std::int64_t start, const std::int64_t end):
        start(start), end(end) {}

    /// @brief returns true if the given timestamp is within the range, start
    /// inclusive, end exclusive.
    [[nodiscard]] bool contains(const TimeStamp time) const {
        return start <= time && time < end;
    }

    /// @brief returns true if the TimeRange contains the given TimeRange. If the
    /// two time ranges are equal, returns true. In this case, the two time ranges
    /// contain each other.
    [[nodiscard]] bool contains(const TimeRange tr) const {
        return tr.start >= start && tr.end <= end;
    }

    bool operator==(const TimeRange &other) const {
        return start == other.start && end == other.end;
    }

    bool operator!=(const TimeRange &other) const {
        return start != other.start || end != other.end;
    }

    /// @brief parses a TimeRange from JSON.
    static TimeRange parse(x::json::Parser parser);

    /// @brief converts the TimeRange to JSON.
    [[nodiscard]] x::json::json to_json() const;

    /// @brief converts the TimeRange to protobuf representation.
    [[nodiscard]] std::pair<pb::TimeRange, x::errors::Error> to_proto() const;

    /// @brief constructs a TimeRange from protobuf representation.
    static std::pair<TimeRange, x::errors::Error> from_proto(const pb::TimeRange &pb);
};

inline TimeRange TimeRange::parse(x::json::Parser parser) {
    return {parser.field<TimeStamp>("start"), parser.field<TimeStamp>("end")};
}

inline x::json::json TimeRange::to_json() const {
    return {{"start", this->start.nanoseconds()}, {"end", this->end.nanoseconds()}};
}

inline std::pair<pb::TimeRange, x::errors::Error> TimeRange::to_proto() const {
    pb::TimeRange pb;
    pb.set_start(this->start.to_proto());
    pb.set_end(this->end.to_proto());
    return {pb, x::errors::NIL};
}

inline std::pair<TimeRange, x::errors::Error>
TimeRange::from_proto(const pb::TimeRange &pb) {
    TimeRange cpp{};
    cpp.start = TimeStamp::from_proto(pb.start());
    cpp.end = TimeStamp::from_proto(pb.end());
    return {cpp, x::errors::NIL};
}

/// @brief A stopwatch for measuring elapsed time using a monotonic clock.
/// This class provides a simple interface for timing code execution and returns
/// results as telem::TimeSpan for consistency with other time-related utilities.
class Stopwatch {
    std::chrono::steady_clock::time_point start;

public:
    /// @brief Constructs a Stopwatch and starts timing immediately.
    Stopwatch(): start(std::chrono::steady_clock::now()) {}

    /// @brief Returns the elapsed time since construction or last reset.
    [[nodiscard]] TimeSpan elapsed() const {
        const auto now = std::chrono::steady_clock::now();
        const auto ns = std::chrono::duration_cast<std::chrono::nanoseconds>(
                            now - this->start
        )
                            .count();
        return TimeSpan(ns);
    }

    /// @brief Resets the stopwatch to start timing from now.
    void reset() { this->start = std::chrono::steady_clock::now(); }
};

class Rate {
    double value;

public:
    [[nodiscard]] double hz() const { return this->value; }

    Rate() = default;

    explicit Rate(const int i): value(i) {}

    explicit Rate(const double i): value(i) {}

    explicit Rate(const TimeSpan period): value(1 / period.seconds()) {}

    bool operator==(const Rate &other) const { return value == other.value; }

    bool operator!=(const Rate &other) const { return value != other.value; }

    bool operator<(const Rate &other) const { return value < other.value; }

    bool operator>(const Rate &other) const { return value > other.value; }

    bool operator<=(const Rate &other) const { return value <= other.value; }

    bool operator>=(const Rate &other) const { return value >= other.value; }

    Rate operator+(const Rate &other) const { return Rate(value + other.value); }

    Rate operator-(const Rate &other) const { return Rate(value - other.value); }

    Rate operator*(const Rate &other) const { return Rate(value * other.value); }

    size_t operator/(const Rate &other) const {
        return static_cast<size_t>(value / other.value);
    }

    friend Rate operator+(const double &lhs, const Rate &rhs) {
        return Rate(lhs + rhs.value);
    }
    Rate operator+(const double &other) const { return Rate(value + other); }

    friend Rate operator-(const double &lhs, const Rate &rhs) {
        return Rate(lhs - rhs.value);
    }

    Rate operator-(const double &other) const { return Rate(value - other); }

    friend Rate operator*(const double &lhs, const Rate &rhs) {
        return Rate(lhs * rhs.value);
    }

    Rate operator*(const double &other) const { return Rate(value * other); }

    Rate operator/(const double &other) const { return Rate(value / other); }

    Rate operator/(const int &other) const {
        return Rate(value / static_cast<double>(other));
    }

    Rate operator/(const size_t &other) const {
        return Rate(value / static_cast<double>(other));
    }

    [[nodiscard]] TimeSpan period() const {
        return TimeSpan(std::llround(static_cast<double>(details::SECOND) / value));
    }

    friend std::ostream &operator<<(std::ostream &os, const Rate &r) {
        os << r.value << " Hz";
        return os;
    }

    friend void to_json(x::json::json &j, const Rate &r) { j = r.value; }

    friend void from_json(const x::json::json &j, Rate &r) {
        r = Rate(j.get<double>());
    }

    /// @brief converts the Rate to protobuf representation.
    [[nodiscard]] double to_proto() const { return this->value; }

    /// @brief creates a Rate from protobuf representation.
    static Rate from_proto(const double pb) { return Rate(pb); }
};

/// @brief a single hertz
inline const auto HERTZ = Rate(1);
/// @brief a single kilohertz
inline const Rate KILOHERTZ = 1000 * HERTZ;
/// @brief a single megahertz
inline const Rate MEGAHERTZ = 1000 * KILOHERTZ;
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

/// @brief the maximum representable timestamp, marking an open/unbounded end.
inline constexpr TimeStamp TIME_STAMP_MAX = TimeStamp::max();
/// @brief the minimum representable timestamp.
inline constexpr TimeStamp TIME_STAMP_MIN = TimeStamp::min();

#define ASSERT_TYPE_SIZE(type, size)                                                   \
    static_assert(                                                                     \
        sizeof(type) == (size),                                                        \
        "synnax only supports compilation environments with " #size " bit " #type "s"  \
    )

// Do a check to ensure that our compilation environment uses sizes that match
// those expected by Synnax.
ASSERT_TYPE_SIZE(float, 4);
ASSERT_TYPE_SIZE(double, 8);
ASSERT_TYPE_SIZE(int64_t, 8);
ASSERT_TYPE_SIZE(int32_t, 4);
ASSERT_TYPE_SIZE(int16_t, 2);
ASSERT_TYPE_SIZE(int8_t, 1);
ASSERT_TYPE_SIZE(uint64_t, 8);
ASSERT_TYPE_SIZE(uint32_t, 4);
ASSERT_TYPE_SIZE(uint16_t, 2);
ASSERT_TYPE_SIZE(uint8_t, 1);

/// @brief all the possible types for a sample within the series.
/// THE ORDER OF THESE TYPES IS VERY IMPORTANT. DO NOT CHANGE IT.
using SampleValue = std::variant<
    double, // FLOAT64
    float, // FLOAT32
    int64_t, // INT64
    int32_t, // INT32
    int16_t, // INT16
    int8_t, // INT8
    uint64_t, // UINT64
    uint32_t, // UINT32
    uint16_t, // UINT16
    uint8_t, // UINT8
    TimeStamp, // TIMESTAMP
    std::string // STRING
    >;

template<typename T>
[[nodiscard]] T cast(const SampleValue &value) {
    if (std::holds_alternative<T>(value)) return std::get<T>(value);
    if constexpr (std::is_same_v<T, std::string>) {
        return std::visit(
            []<typename IT>(const IT &arg) -> std::string {
                if constexpr (std::is_same_v<std::decay_t<IT>, std::string>)
                    return arg;
                else if constexpr (std::is_same_v<std::decay_t<IT>, TimeStamp>)
                    return std::to_string(arg.nanoseconds());
                else if constexpr (std::is_floating_point_v<std::decay_t<IT>>)
                    return x::strings::format_float(arg);
                else
                    return std::to_string(arg);
            },
            value
        );
    }
    if constexpr (std::is_same_v<T, TimeStamp>) {
        return std::visit(
            []<typename IT>(const IT &arg) -> TimeStamp {
                if constexpr (std::is_arithmetic_v<std::decay_t<IT>>) {
                    return TimeStamp(static_cast<std::int64_t>(arg));
                } else if constexpr (std::is_same_v<std::decay_t<IT>, std::string>) {
                    try {
                        return TimeStamp(std::stoll(arg));
                    } catch (...) {
                        throw std::runtime_error(
                            "failed to convert string to TimeStamp"
                        );
                    }
                }
                throw std::runtime_error("invalid type conversion to TimeStamp");
            },
            value
        );
    }
    if (std::holds_alternative<TimeStamp>(value)) {
        if constexpr (std::is_arithmetic_v<T>)
            return static_cast<T>(std::get<TimeStamp>(value).nanoseconds());
    }
    if (std::holds_alternative<std::string>(value)) {
        const auto &str = std::get<std::string>(value);
        if constexpr (std::is_arithmetic_v<T>) {
            try {
                if constexpr (std::is_floating_point_v<T>)
                    return static_cast<T>(std::stod(str));
                else if constexpr (std::is_signed_v<T>)
                    return static_cast<T>(std::stoll(str));
                else
                    return static_cast<T>(std::stoull(str));
            } catch (...) {
                throw std::runtime_error("failed to convert string to numeric type");
            }
        }
    }
    return std::visit(
        []<typename IT>(const IT &arg) -> T {
            if constexpr (
                std::is_arithmetic_v<T> && std::is_arithmetic_v<std::decay_t<IT>>
            )
                return static_cast<T>(arg);
            throw std::runtime_error("invalid type conversion");
        },
        value
    );
}

[[nodiscard]] inline void *cast_to_void_ptr(const SampleValue &value) {
    return std::visit(
        []<typename T>(const T &arg) -> void * {
            if constexpr (std::is_same_v<T, std::string>)
                return const_cast<void *>(static_cast<const void *>(arg.data()));
            else
                return const_cast<void *>(static_cast<const void *>(&arg));
        },
        value
    );
}

[[nodiscard]] inline std::string to_string(const SampleValue &value) {
    return cast<std::string>(value);
}

/// @brief Converts a google::protobuf::Value to telem::SampleValue.
/// @param v The protobuf Value to convert.
/// @returns The SampleValue representation.
/// @note Struct and list values are not supported and will return a default double(0).
[[nodiscard]] inline SampleValue from_proto(const google::protobuf::Value &v) {
    switch (v.kind_case()) {
        case google::protobuf::Value::kNumberValue:
            return v.number_value();
        case google::protobuf::Value::kStringValue:
            return v.string_value();
        case google::protobuf::Value::kBoolValue:
            return v.bool_value() ? static_cast<uint8_t>(1) : static_cast<uint8_t>(0);
        case google::protobuf::Value::kNullValue:
        case google::protobuf::Value::kStructValue:
        case google::protobuf::Value::kListValue:
        case google::protobuf::Value::KIND_NOT_SET:
        default:
            return 0.0;
    }
}

/// @brief Converts a telem::SampleValue to google::protobuf::Value.
/// @param sv The SampleValue to convert.
/// @param v Pointer to the protobuf Value to populate.
inline void to_proto(const SampleValue &sv, google::protobuf::Value *v) {
    std::visit(
        [v]<typename T>(const T &val) {
            if constexpr (std::is_same_v<T, std::string>)
                v->set_string_value(val);
            else if constexpr (std::is_same_v<T, TimeStamp>)
                v->set_number_value(static_cast<double>(val.nanoseconds()));
            else
                v->set_number_value(static_cast<double>(val));
        },
        sv
    );
}

// Alignment is two array index values that can be used to represent
// the location of a sample within an array of arrays. For example, if you have two
// arrays that have 50 elements each, and you want the 15th element of the second array,
// you would use NewAlignment(1, 15). The first index is called the 'domain index' and
// the second index is called the 'sample index'. The domain index is the index of the
// array, and the sample index is the index of the sample within that array.
//
// You may think a better design is to just use a single number that overflows the
// arrays before it, i.e., the value of our previous example would be 50 + 14 = 64.
// However, this requires us to know the size of all arrays, which is not always
// possible.
//
// While not as meaningful as a single number, Alignment is a uint64 that guarantees
// that a larger value is, in fact, 'positionally' after a smaller value. This is useful
// for ordering samples correctly.
class Alignment {
    std::uint64_t value;

public:
    explicit Alignment(const std::uint64_t value = 0): value(value) {}

    Alignment(const std::uint32_t domain_index, const std::uint32_t sample_index):
        value(static_cast<std::uint64_t>(domain_index) << 32 | sample_index) {}

    /// @returns the value of the Alignment as a uint64_t.
    [[nodiscard]] std::uint64_t uint64() const { return this->value; }

    /// @returns the domain index of the Alignment. This is the index in
    /// the array of arrays.
    [[nodiscard]] std::uint32_t domain_index() const {
        return static_cast<uint32_t>(this->value >> 32);
    }

    /// @returns the sample index of the Alignment. This is the index
    /// inside a particular array.
    [[nodiscard]] std::uint32_t sample_index() const {
        return static_cast<uint32_t>(this->value);
    }

    bool operator==(const Alignment &other) const { return value == other.value; }

    bool operator!=(const Alignment &other) const { return value != other.value; }

    bool operator==(const std::uint64_t &other) const { return value == other; }

    bool operator!=(const std::uint64_t &other) const { return value != other; }

    Alignment operator+(const Alignment &other) const {
        return Alignment(value + other.value);
    }

    Alignment &operator+=(const Alignment &other) {
        value += other.value;
        return *this;
    }

    Alignment operator-(const Alignment &other) const {
        return Alignment(value - other.value);
    }

    Alignment &operator-=(const Alignment &other) {
        value -= other.value;
        return *this;
    }
};

}
