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
#include <cmath>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <functional>
#include <iostream>
#include <limits>
#include <optional>
#include <string>
#include <string_view>
#include <typeindex>
#include <unordered_map>
#include <utility>
#include <variant>
#include <vector>

#include <google/protobuf/struct.pb.h>

#include "x/cpp/date/date.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/strings/strings.h"
#include "x/cpp/telem/types.gen.h"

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

    /// @brief parses a duration in the format of Go's time.ParseDuration: an optional
    /// sign, then numbers with an optional fraction, each with a unit, such as "300ms",
    /// "-1.5h", or "2h45m". The units are ns, us (or µs), ms, s, m, and h. "0" needs no
    /// unit.
    /// @returns an error of type x::errors::VALIDATION when str is not a duration or
    /// does not fit in a TimeSpan.
    static std::pair<TimeSpan, x::errors::Error> from_string(std::string_view str);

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

inline std::pair<TimeSpan, x::errors::Error>
TimeSpan::from_string(std::string_view str) {
    const auto invalid = [str] {
        return std::pair{
            TimeSpan(0),
            x::errors::Error(
                x::errors::VALIDATION,
                "invalid duration \"" + std::string(str) + "\""
            ),
        };
    };
    std::string_view s = str;
    bool negative = false;
    if (!s.empty() && (s.front() == '-' || s.front() == '+')) {
        negative = s.front() == '-';
        s.remove_prefix(1);
    }
    if (s == "0") return {TimeSpan(0), x::errors::NIL};
    if (s.empty()) return invalid();
    constexpr std::uint64_t limit = static_cast<std::uint64_t>(1) << 63;
    std::uint64_t total = 0;
    while (!s.empty()) {
        std::uint64_t whole = 0;
        std::size_t digits = 0;
        while (!s.empty() && s.front() >= '0' && s.front() <= '9') {
            if (whole > (limit - 1) / 10) return invalid();
            whole = whole * 10 + static_cast<std::uint64_t>(s.front() - '0');
            if (whole > limit) return invalid();
            s.remove_prefix(1);
            digits++;
        }
        std::uint64_t fraction = 0;
        double scale = 1;
        bool has_fraction = false;
        if (!s.empty() && s.front() == '.') {
            s.remove_prefix(1);
            bool overflow = false;
            while (!s.empty() && s.front() >= '0' && s.front() <= '9') {
                has_fraction = true;
                // Digits past what fits change the result by less than a nanosecond.
                if (!overflow && fraction <= (limit - 1) / 10) {
                    fraction = fraction * 10 +
                               static_cast<std::uint64_t>(s.front() - '0');
                    scale *= 10;
                } else
                    overflow = true;
                s.remove_prefix(1);
            }
        }
        if (digits == 0 && !has_fraction) return invalid();
        std::size_t unit_len = 0;
        while (unit_len < s.size() && s[unit_len] != '.' &&
               (s[unit_len] < '0' || s[unit_len] > '9'))
            unit_len++;
        const std::string_view unit = s.substr(0, unit_len);
        s.remove_prefix(unit_len);
        std::uint64_t per_unit = 0;
        if (unit == "ns")
            per_unit = details::NANOSECOND;
        else if (unit == "us" || unit == "\xc2\xb5s" || unit == "\xce\xbcs")
            per_unit = details::MICROSECOND;
        else if (unit == "ms")
            per_unit = details::MILLISECOND;
        else if (unit == "s")
            per_unit = details::SECOND;
        else if (unit == "m")
            per_unit = details::MINUTE;
        else if (unit == "h")
            per_unit = details::HOUR;
        else
            return invalid();
        if (whole > limit / per_unit) return invalid();
        std::uint64_t value = whole * per_unit;
        if (has_fraction) {
            value += static_cast<std::uint64_t>(
                static_cast<double>(fraction) * (static_cast<double>(per_unit) / scale)
            );
            if (value > limit) return invalid();
        }
        total += value;
        if (total > limit) return invalid();
    }
    if (!negative && total > limit - 1) return invalid();
    if (!negative) return {TimeSpan(static_cast<std::int64_t>(total)), x::errors::NIL};
    if (total == limit) return {TimeSpan::min(), x::errors::NIL};
    return {TimeSpan(-static_cast<std::int64_t>(total)), x::errors::NIL};
}

/// @brief reads the duration setting name from a JSON, argument, or environment
/// parser. A duration string such as "30s" or "1h30m" is parsed by
/// TimeSpan::from_string. A number, in JSON or as text, counts in number_unit.
/// @returns default_value when name is missing. Binds a field error to p and returns
/// default_value when the value is not a duration or a number.
template<typename Parser>
TimeSpan duration_field(
    Parser &p,
    const std::string &name,
    const TimeSpan &default_value,
    const TimeSpan &number_unit = SECOND
) {
    const auto from_number = [&](const double n) {
        const double ns = n * static_cast<double>(number_unit.nanoseconds());
        if (!std::isfinite(ns) || std::abs(ns) >= 0x1p63) {
            p.field_err(name, "duration is out of range");
            return default_value;
        }
        return TimeSpan(static_cast<std::int64_t>(ns));
    };
    std::optional<std::string> text;
    if constexpr (std::is_same_v<Parser, x::json::Parser>) {
        const auto value = p.field(name, std::optional<x::json::json>());
        if (!value.has_value()) return default_value;
        if (value->is_number()) return from_number(value->template get<double>());
        if (!value->is_string()) {
            p.field_err(name, "expected a duration such as \"30s\" or a number");
            return default_value;
        }
        text = value->template get<std::string>();
    } else
        text = p.field(name, std::optional<std::string>());
    if (!text.has_value()) return default_value;
    char *end = nullptr;
    const double n = std::strtod(text->c_str(), &end);
    if (!text->empty() && end == text->c_str() + text->size() && std::isfinite(n))
        return from_number(n);
    const auto [span, err] = TimeSpan::from_string(*text);
    if (err) {
        p.field_err(name, err);
        return default_value;
    }
    return span;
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

namespace details {
const std::string FLOAT64_T = DATA_TYPE_NAME_FLOAT_64;
const std::string FLOAT32_T = DATA_TYPE_NAME_FLOAT_32;
const std::string INT8_T = DATA_TYPE_NAME_INT_8;
const std::string INT16_T = DATA_TYPE_NAME_INT_16;
const std::string INT32_T = DATA_TYPE_NAME_INT_32;
const std::string INT64_T = DATA_TYPE_NAME_INT_64;
const std::string TIMESTAMP_T = DATA_TYPE_NAME_TIMESTAMP;
const std::string UINT8_T = DATA_TYPE_NAME_UINT_8;
const std::string UINT16_T = DATA_TYPE_NAME_UINT_16;
const std::string UINT32_T = DATA_TYPE_NAME_UINT_32;
const std::string UINT64_T = DATA_TYPE_NAME_UINT_64;
const std::string UUID_T = DATA_TYPE_NAME_UUID;
const std::string STRING_T = DATA_TYPE_NAME_STRING;
const std::string JSON_T = DATA_TYPE_NAME_JSON;
const std::string BYTES_T = DATA_TYPE_NAME_BYTES;
const std::string BOOLEAN_T = DATA_TYPE_NAME_BOOLEAN;
const std::vector VARIABLE_TYPES = {JSON_T, STRING_T, BYTES_T};
}

/// @brief Holds the name and properties of a datatype.
class DataType {
    /// @brief Holds the id of the data type
    std::string value;
    size_t bytes_per_sample = 0;

public:
    DataType() = default;

    /// @brief constructs a data type from the provided string.
    explicit DataType(std::string data_type): value(std::move(data_type)) {
        const auto cached_density_iter = DENSITIES.find(value);
        if (cached_density_iter != DENSITIES.end())
            this->bytes_per_sample = cached_density_iter->second;
    }

    /// @brief Infers the data type from a given C++ type along with an optional
    /// override.
    /// @returns the inferred data type if the override is not provided, otherwise
    /// returns the override.
    template<typename T>
    DataType static infer(const std::optional<DataType> &override = std::nullopt) {
        if (override.has_value()) return *override;
        const auto type_index = std::type_index(typeid(T));
        const auto it = TYPE_INDEXES.find(type_index);
        if (it != TYPE_INDEXES.end()) return DataType(it->second);
        throw std::runtime_error("cannot infer data type from unknown C++ type");
    }

    /// @brief Infers the data type from a given sample value.
    DataType static infer(const SampleValue &value) {
        return std::visit(
            []<typename IT>(IT &&) -> DataType {
                using T = std::decay_t<IT>;
                if constexpr (std::is_same_v<T, double>)
                    return DataType(details::FLOAT64_T);
                else if constexpr (std::is_same_v<T, float>)
                    return DataType(details::FLOAT32_T);
                else if constexpr (std::is_same_v<T, int64_t>)
                    return DataType(details::INT64_T);
                else if constexpr (std::is_same_v<T, int32_t>)
                    return DataType(details::INT32_T);
                else if constexpr (std::is_same_v<T, int16_t>)
                    return DataType(details::INT16_T);
                else if constexpr (std::is_same_v<T, int8_t>)
                    return DataType(details::INT8_T);
                else if constexpr (std::is_same_v<T, uint64_t>)
                    return DataType(details::UINT64_T);
                else if constexpr (std::is_same_v<T, uint32_t>)
                    return DataType(details::UINT32_T);
                else if constexpr (std::is_same_v<T, uint16_t>)
                    return DataType(details::UINT16_T);
                else if constexpr (std::is_same_v<T, uint8_t>)
                    return DataType(details::UINT8_T);
                else if constexpr (std::is_same_v<T, TimeStamp>)
                    return DataType(details::TIMESTAMP_T);
                else {
                    static_assert(std::is_same_v<T, std::string>);
                    return DataType(details::STRING_T);
                }
            },
            value
        );
    }

    /// @property Gets type name.
    [[nodiscard]] std::string name() const { return value; }

    /// @brief Converts the data type to its protobuf representation.
    /// @returns The string name of the data type.
    [[nodiscard]] std::string to_proto() const { return value; }

    /// @brief Constructs a DataType from its protobuf representation.
    /// @param pb The string name of the data type from protobuf.
    /// @returns The constructed DataType.
    static DataType from_proto(const std::string &pb) { return DataType(pb); }

    /// @brief Converts the data type to JSON (for nlohmann::json ADL).
    friend void to_json(x::json::json &j, const DataType &dt) { j = dt.value; }

    /// @brief Constructs a DataType from JSON (for nlohmann::json ADL).
    friend void from_json(const x::json::json &j, DataType &dt) {
        dt = DataType(j.get<std::string>());
    }

    /// @property how many bytes in memory the data type holds.
    [[nodiscard]] size_t density() const { return this->bytes_per_sample; }

    [[nodiscard]] bool is_variable() const {
        return this->matches(details::VARIABLE_TYPES);
    }

    /// @brief Checks if this data type matches any of the provided data types.
    /// @param others Vector of data types to compare against
    /// @returns true if this data type matches any in the vector, false otherwise
    [[nodiscard]] bool matches(const std::vector<DataType> &others) const {
        for (const auto &other: others)
            if (other == *this) return true;
        return false;
    }

    [[nodiscard]] bool matches(const std::vector<std::string> &others) const {
        for (const auto &other: others)
            if (other == this->value) return true;
        return false;
    }

    /// @brief Casts a numeric sample value to the type corresponding to this data
    /// type
    /// @param value The numeric sample value to cast
    /// @returns A new numeric sample value of the appropriate type
    /// @throws std::runtime_error if the data type is not numeric
    [[nodiscard]] SampleValue cast(const SampleValue &value) const {
        if (*this == details::FLOAT64_T) return telem::cast<double>(value);
        if (*this == details::FLOAT32_T) return telem::cast<float>(value);
        if (*this == details::INT64_T) return telem::cast<int64_t>(value);
        if (*this == details::INT32_T) return telem::cast<int32_t>(value);
        if (*this == details::INT16_T) return telem::cast<int16_t>(value);
        if (*this == details::INT8_T) return telem::cast<int8_t>(value);
        if (*this == details::UINT64_T) return telem::cast<uint64_t>(value);
        if (*this == details::UINT32_T) return telem::cast<uint32_t>(value);
        if (*this == details::UINT16_T) return telem::cast<uint16_t>(value);
        if (*this == details::UINT8_T) return telem::cast<uint8_t>(value);
        if (*this == details::TIMESTAMP_T) return telem::cast<TimeStamp>(value);
        if (*this == details::BOOLEAN_T) {
            return std::visit(
                []<typename IT>(const IT &arg) -> SampleValue {
                    using T = std::decay_t<IT>;
                    if constexpr (std::is_arithmetic_v<T>)
                        return static_cast<uint8_t>(arg != 0 ? 1 : 0);
                    else if constexpr (std::is_same_v<T, TimeStamp>)
                        return static_cast<uint8_t>(arg.nanoseconds() != 0 ? 1 : 0);
                    else if constexpr (std::is_same_v<T, std::string>)
                        return static_cast<uint8_t>(!arg.empty() ? 1 : 0);
                    return static_cast<uint8_t>(0);
                },
                value
            );
        }
        if (this->is_variable()) return telem::cast<std::string>(value);
        throw std::runtime_error(
            "cannot cast sample value to unknown data type " + this->value
        );
    }

    /// @brief Casts a void pointer to a sample value of the appropriate type.
    /// @param value The void pointer to cast
    /// @param value_type - The data type of the value
    /// @returns A new sample value of the appropriate type
    /// @throws std::runtime_error if the data type is not numeric
    SampleValue cast(const void *value, const DataType &value_type) const {
        if (value_type == details::FLOAT64_T)
            return this->cast(*static_cast<const double *>(value));
        if (value_type == details::FLOAT32_T)
            return this->cast(*static_cast<const float *>(value));
        if (value_type == details::INT64_T)
            return this->cast(*static_cast<const int64_t *>(value));
        if (value_type == details::INT32_T)
            return this->cast(*static_cast<const int32_t *>(value));
        if (value_type == details::INT16_T)
            return this->cast(*static_cast<const int16_t *>(value));
        if (value_type == details::INT8_T)
            return this->cast(*static_cast<const int8_t *>(value));
        if (value_type == details::UINT8_T)
            return this->cast(*static_cast<const uint8_t *>(value));
        if (value_type == details::UINT16_T)
            return this->cast(*static_cast<const uint16_t *>(value));
        if (value_type == details::UINT32_T)
            return this->cast(*static_cast<const uint32_t *>(value));
        if (value_type == details::UINT64_T)
            return this->cast(*static_cast<const uint64_t *>(value));
        if (value_type == details::BOOLEAN_T)
            return this->cast(*static_cast<const uint8_t *>(value));
        if (value_type == details::TIMESTAMP_T)
            return this->cast(*static_cast<const TimeStamp *>(value));
        if (value_type == details::STRING_T)
            return this->cast(*static_cast<const std::string *>(value));
        if (value_type == details::JSON_T)
            return this->cast(*static_cast<const std::string *>(value));
        throw std::runtime_error(
            "cannot cast sample value to unknown data type " + this->value
        );
    }

    bool operator==(const DataType &other) const { return value == other.value; }

    bool operator==(const std::string &other) const { return value == other; }

    bool operator!=(const DataType &other) const { return value != other.value; }

    bool operator!=(const std::string &other) const { return value != other; }

    bool operator<(const DataType &other) const { return value < other.value; }

    bool operator<(const std::string &other) const { return value < other; }

    bool operator>(const DataType &other) const { return value > other.value; }

    bool operator>(const std::string &other) const { return value > other; }

    bool operator<=(const DataType &other) const { return value <= other.value; }

    bool operator<=(const std::string &other) const { return value <= other; }

    bool operator>=(const DataType &other) const { return value >= other.value; }

    bool operator>=(const std::string &other) const { return value >= other; }

    /// @brief Concatenates this DataType with another DataType
    /// @param other The DataType to concatenate with
    /// @returns A string with the concatenated values
    std::string operator+(const DataType &other) const { return value + other.value; }

    /// @brief Concatenates this DataType with a string
    /// @param other The string to concatenate with
    /// @returns A string with the concatenated values
    std::string operator+(const std::string &other) const { return value + other; }

    /// @brief Friend operator to allow string + DataType concatenation
    /// @param lhs The string on the left side of the + operator
    /// @param rhs The DataType on the right side of the + operator
    /// @returns A string with the concatenated values
    friend std::string operator+(const std::string &lhs, const DataType &rhs) {
        return lhs + rhs.value;
    }

    friend std::ostream &operator<<(std::ostream &os, const DataType &dt) {
        os << dt.value;
        return os;
    }

    // Add hash support for DataType
    friend struct std::hash<telem::DataType>;

private:
    inline static std::unordered_map<std::string, size_t> DENSITIES = {
        {details::FLOAT64_T, 8},
        {details::FLOAT32_T, 4},
        {details::INT8_T, 1},
        {details::INT16_T, 2},
        {details::INT32_T, 4},
        {details::INT64_T, 8},
        {details::UINT8_T, 1},
        {details::UINT16_T, 2},
        {details::UINT32_T, 4},
        {details::UINT64_T, 8},
        {details::TIMESTAMP_T, 8},
        {details::UUID_T, 16},
        {details::STRING_T, 0},
        {details::JSON_T, 0},
        {details::BOOLEAN_T, 1},
    };

    /// @brief stores a map of C++ type indexes to their corresponding synnax data
    /// type identifiers.
    inline static std::unordered_map<std::type_index, std::string> TYPE_INDEXES = {
        {std::type_index(typeid(float)), details::FLOAT32_T},
        {std::type_index(typeid(double)), details::FLOAT64_T},
        {std::type_index(typeid(char)), details::INT8_T},
        {std::type_index(typeid(std::int8_t)), details::INT8_T},
        {std::type_index(typeid(short)), details::INT16_T},
        {std::type_index(typeid(std::int16_t)), details::INT16_T},
        {std::type_index(typeid(int)), details::INT32_T},
        {std::type_index(typeid(std::int32_t)), details::INT32_T},
        {std::type_index(typeid(long)),
         sizeof(long) == 8 ? details::INT64_T : details::INT32_T},
        {std::type_index(typeid(long long)), details::INT64_T},
        {std::type_index(typeid(std::int64_t)), details::INT64_T},
        {std::type_index(typeid(unsigned char)), details::UINT8_T},
        {std::type_index(typeid(std::uint8_t)), details::UINT8_T},
        {std::type_index(typeid(unsigned short)), details::UINT16_T},
        {std::type_index(typeid(std::uint16_t)), details::UINT16_T},
        {std::type_index(typeid(unsigned int)), details::UINT32_T},
        {std::type_index(typeid(std::uint32_t)), details::UINT32_T},
        {std::type_index(typeid(unsigned long)),
         sizeof(unsigned long) == 8 ? details::UINT64_T : details::UINT32_T},
        {std::type_index(typeid(unsigned long long)), details::UINT64_T},
        {std::type_index(typeid(std::uint64_t)), details::UINT64_T},
        {std::type_index(typeid(std::string)), details::STRING_T},
        {std::type_index(typeid(TimeStamp)), details::TIMESTAMP_T},
        {std::type_index(typeid(bool)), details::BOOLEAN_T},
    };
};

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

/// Note for future editors of these types, using `inline const` is dangerous as it
/// causes problems with density lookups.

/// @brief identifier for a fixed-size float64 data type in a Synnax cluster.
const DataType FLOAT64_T(details::FLOAT64_T);
/// @brief identifier for a fixed-size float32 data type in a Synnax cluster.
const DataType FLOAT32_T(details::FLOAT32_T);
/// @brief identifier for a fixed-size int8 data type in a Synnax cluster.
const DataType INT8_T(details::INT8_T);
/// @brief identifier for a fixed-size int16 data type in a Synnax cluster.
const DataType INT16_T(details::INT16_T);
/// @brief identifier for a fixed-size int32 data type in a Synnax cluster.
const DataType INT32_T(details::INT32_T);
/// @brief identifier for a fixed-size int64 data type in a Synnax cluster.
const DataType INT64_T(details::INT64_T);
/// @brief identifier for a fixed-size timestamp data type in a Synnax cluster.
const DataType TIMESTAMP_T(details::TIMESTAMP_T);
/// @brief identifier for a fixed-size uint8 data type in a Synnax cluster.
const DataType UINT8_T(details::UINT8_T);
/// @brief identifier for a fixed-size uint16 data type in a Synnax cluster.
const DataType UINT16_T(details::UINT16_T);
/// @brief identifier for a fixed-size uint32 data type in a Synnax cluster.
const DataType UINT32_T(details::UINT32_T);
/// @brief identifier for a fixed-size uint64 data type in a Synnax cluster.
const DataType UINT64_T(details::UINT64_T);
/// @brief identifier for a fixed-size UUID data type in a Synnax cluster (16
/// bytes).
const DataType UUID_T(details::UUID_T);
/// @brief identifier for a uint32-length-prefixed, variable-length string data type
/// in a Synnax cluster. Note that variable-length data types have reduced performance
/// and restricted use within a Synnax cluster.
const DataType STRING_T(details::STRING_T);
/// @brief identifier for a uint32-length-prefixed, stringified JSON data type in a
/// Synnax cluster. Note that variable-length data types have reduced performance
/// and restricted use within a Synnax cluster.
const DataType JSON_T(details::JSON_T);
/// @brief identifier for a uint32-length-prefixed, variable-length bytes data type
/// in a Synnax cluster. Note that variable-length data types have reduced performance
/// and restricted use within a Synnax cluster.
const DataType BYTES_T(details::BYTES_T);
/// @brief identifier for a boolean data type in a Synnax cluster. Samples are a
/// single byte with canonical values 0x00 (false) and 0x01 (true).
const DataType BOOLEAN_T(details::BOOLEAN_T);
}

template<>
struct std::hash<x::telem::DataType> {
    size_t operator()(const x::telem::DataType &dt) const noexcept {
        return hash<string>()(dt.value);
    }
};
