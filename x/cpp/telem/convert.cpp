// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <array>
#include <cmath>
#include <cstddef>
#include <cstdint>
#include <cstring>
#include <limits>
#include <stdexcept>
#include <string>
#include <type_traits>
#include <utility>
#include <variant>
#include <vector>

#include "x/cpp/telem/convert.h"
#include "x/cpp/uuid/uuid.h"

namespace x::telem {
namespace {
constexpr std::size_t UUID_TEXT_SIZE = 36;

bool is_text(const DataType &dt) {
    return dt == STRING_T || dt == JSON_T;
}

/// @brief returns out with the alignment, time range, clock, and event time of s.
Series keep_fields(Series out, const Series &s) {
    out.alignment = s.alignment;
    out.time_range = s.time_range;
    out.clock = s.clock;
    out.event_time = s.event_time;
    return out;
}

/// @brief reports whether text is the canonical text of a uuid: 36 characters with a
/// hyphen at 8, 13, 18, and 23.
bool canonical_uuid(const std::string &text) {
    if (text.size() != UUID_TEXT_SIZE) return false;
    for (const auto i: {8, 13, 18, 23})
        if (text[i] != '-') return false;
    return true;
}

std::pair<Series, errors::Error> uuids_of_text(const Series &s) {
    const auto texts = s.strings();
    Series out(UUID_T, texts.size());
    for (const auto &text: texts) {
        auto [id, err] = uuid::UUID::parse(text);
        if (err || !canonical_uuid(text))
            return {
                Series(UUID_T, 0),
                errors::Error(
                    CONVERSION_ERROR,
                    "value \"" + text + "\" of a string series is not a uuid"
                )
            };
        out.write(id.data(), 1);
    }
    return {keep_fields(std::move(out), s), errors::NIL};
}

Series uuid_text(const Series &s) {
    std::vector<std::string> texts;
    texts.reserve(s.size());
    for (std::size_t i = 0; i < s.size(); i++)
        texts.push_back(s.at<uuid::UUID>(static_cast<int>(i)).to_string());
    return keep_fields(Series(texts, STRING_T), s);
}

/// @brief returns v as T, or the closest value that T holds. A NaN is 0 as an integer.
template<typename T>
T closest(const double v) {
    if (details::holds<T>(v)) return static_cast<T>(v);
    if (std::isnan(v)) return 0;
    return v < 0 ? std::numeric_limits<T>::lowest() : std::numeric_limits<T>::max();
}

/// @brief calls f with T, the type that convert converts each sample to for dt, and
/// Stored, the C++ type of each sample of dt.
/// @returns false, without a call, when dt is not a number type.
template<typename F>
bool with_target(const DataType &dt, const F &f) {
    if (dt == BOOLEAN_T) {
        f.template operator()<bool, std::uint8_t>();
        return true;
    }
    return details::with_number(dt, [&]<typename T>() {
        f.template operator()<T, T>();
    });
}
}

std::pair<Series, errors::Error> convert(const Series &s, const DataType &dt) {
    const auto &from = s.data_type();
    if (from == dt) return {s.shallow_copy(), errors::NIL};
    if (from == UUID_T && dt == STRING_T) return {uuid_text(s), errors::NIL};
    if (is_text(from) && is_text(dt))
        return {keep_fields(Series(s.strings(), dt), s), errors::NIL};
    if (from == STRING_T && dt == UUID_T) return uuids_of_text(s);
    std::pair<Series, errors::Error> out{
        Series(dt, 0),
        details::not_convertible(from, dt),
    };
    details::with_number(from, [&]<typename S>() {
        with_target(dt, [&]<typename T, typename Stored>() {
            const auto n = s.size();
            std::vector<Stored> data(n);
            for (std::size_t i = 0; i < n; i++) {
                const auto [v, err] = details::sample_as<T>(
                    s.at<S>(static_cast<int>(i)),
                    from
                );
                if (err) {
                    out.second = err;
                    return;
                }
                data[i] = static_cast<Stored>(v);
            }
            out = {keep_fields(Series(data.data(), n, dt), s), errors::NIL};
        });
    });
    return out;
}

std::pair<SampleValue, errors::Error>
convert(const SampleValue &v, const DataType &dt) {
    std::pair<SampleValue, errors::Error> out;
    bool converted = false;
    const auto to = [&]<typename S>(const S n) {
        if (dt == TIMESTAMP_T) return;
        converted = with_target(dt, [&]<typename T, typename Stored>() {
            if (!details::holds<T>(n))
                out.second = errors::Error(
                    OUT_OF_RANGE,
                    "value " + details::number_text(n) + " is out of range of " +
                        dt.name()
                );
            else if constexpr (std::is_same_v<T, bool>)
                out.first = static_cast<Stored>(n != 0);
            else
                out.first = static_cast<Stored>(n);
        });
    };
    std::visit(
        [&]<typename S>(const S &n) {
            if constexpr (std::is_arithmetic_v<S>) to(n);
        },
        v
    );
    if (!converted)
        out.second = errors::Error(
            CONVERSION_ERROR,
            "cannot convert the sample to " + dt.name()
        );
    return out;
}

std::pair<Series, bool> saturate(const Series &s, const DataType &dt) {
    if (!dt.is_number())
        throw std::runtime_error("cannot saturate a series to " + dt.name());
    const auto samples = s.samples_inplace<double>();
    std::pair<Series, bool> out{Series(dt, 0), false};
    details::with_number(dt, [&]<typename T>() {
        std::vector<T> data(samples.size());
        for (std::size_t i = 0; i < data.size(); i++) {
            data[i] = closest<T>(samples[i]);
            out.second |= !details::holds<T>(samples[i]);
        }
        out.first = keep_fields(Series(data.data(), data.size(), dt), s);
    });
    return out;
}

bool truncates(const DataType &from, const DataType &to) {
    if (from != FLOAT32_T && from != FLOAT64_T) return false;
    if (to == BOOLEAN_T) return false;
    bool integer = false;
    details::with_number(to, [&]<typename T>() { integer = std::is_integral_v<T>; });
    return integer;
}
}
