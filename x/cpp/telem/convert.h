// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cmath>
#include <cstdint>
#include <limits>
#include <string>
#include <type_traits>
#include <utility>
#include <variant>

#include "x/cpp/errors/errors.h"
#include "x/cpp/strings/strings.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/telem/sample_value.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/timestamp.h"

namespace x::telem {
/// @brief the error of a sample that does not convert to a data type.
inline const errors::Error CONVERSION_ERROR = errors::SY.sub("telem.conversion");
/// @brief the error of a sample out of the range of the data type it converts to.
inline const errors::Error OUT_OF_RANGE = CONVERSION_ERROR.sub("out_of_range");

namespace details {
/// @brief returns the name of dt after its indefinite article.
inline std::string with_article(const DataType &dt) {
    const auto &name = dt.name();
    return (name.starts_with("int") ? "an " : "a ") + name;
}

/// @brief returns the error of a series of from that does not convert to to.
inline errors::Error not_convertible(const DataType &from, const DataType &to) {
    return {
        CONVERSION_ERROR,
        "cannot convert " + with_article(from) + " series to " + to.name()
    };
}

/// @brief returns the data type whose samples T holds. A bool is a boolean.
template<typename T>
const DataType &data_type_of() {
    if constexpr (std::is_same_v<T, bool>)
        return telem::BOOLEAN_T;
    else if constexpr (std::is_same_v<T, double>)
        return telem::FLOAT64_T;
    else if constexpr (std::is_same_v<T, float>)
        return telem::FLOAT32_T;
    else if constexpr (std::is_same_v<T, std::int64_t>)
        return telem::INT64_T;
    else if constexpr (std::is_same_v<T, std::int32_t>)
        return telem::INT32_T;
    else if constexpr (std::is_same_v<T, std::int16_t>)
        return telem::INT16_T;
    else if constexpr (std::is_same_v<T, std::int8_t>)
        return telem::INT8_T;
    else if constexpr (std::is_same_v<T, std::uint64_t>)
        return telem::UINT64_T;
    else if constexpr (std::is_same_v<T, std::uint32_t>)
        return telem::UINT32_T;
    else if constexpr (std::is_same_v<T, std::uint16_t>)
        return telem::UINT16_T;
    else {
        static_assert(std::is_same_v<T, std::uint8_t>, "T must be a number or bool");
        return telem::UINT8_T;
    }
}

/// @brief returns the text of the number v.
template<typename S>
std::string number_text(const S v) {
    if constexpr (std::is_floating_point_v<S>)
        return strings::format_float(v);
    else
        return std::to_string(v);
}

/// @brief reports whether T holds v. A float truncates toward zero for an integer T,
/// and a NaN fits no integer T. Every number fits a bool or a float64, and a float32
/// holds a float64 within its range, a NaN, and an infinity.
template<typename T, typename S>
bool holds(const S v) {
    if constexpr (std::is_same_v<T, bool>)
        return true;
    else if constexpr (std::is_floating_point_v<T>) {
        if constexpr (std::is_floating_point_v<S> && sizeof(T) < sizeof(S))
            return std::isnan(v) || std::isinf(v) ||
                   std::abs(v) <= std::numeric_limits<T>::max();
        else
            return true;
    } else if constexpr (std::is_floating_point_v<S>) {
        if (std::isnan(v)) return false;
        const double t = std::trunc(static_cast<double>(v));
        const double hi = std::ldexp(1.0, std::numeric_limits<T>::digits);
        return t >= (std::is_signed_v<T> ? -hi : 0.0) && t < hi;
    } else
        return std::in_range<T>(v);
}

/// @brief returns v, a sample of a series of from, as T.
/// @returns OUT_OF_RANGE when T does not hold v.
template<typename T, typename S>
std::pair<T, errors::Error> sample_as(const S v, const DataType &from) {
    if (!holds<T>(v))
        return {
            T{},
            errors::Error(
                OUT_OF_RANGE,
                "value " + number_text(v) + " of " + with_article(from) +
                    " series is out of range of " + data_type_of<T>().name()
            )
        };
    if constexpr (std::is_same_v<T, bool>)
        return {v != 0, errors::NIL};
    else
        return {static_cast<T>(v), errors::NIL};
}

/// @brief calls f with S, the C++ type of each sample of dt, as its template
/// argument. A boolean sample is a uint8_t, and a timestamp is an int64_t.
/// @returns false, without a call, when dt is not a number type.
template<typename F>
bool with_number(const DataType &dt, const F &f) {
    if (dt == FLOAT64_T)
        f.template operator()<double>();
    else if (dt == FLOAT32_T)
        f.template operator()<float>();
    else if (dt == INT64_T || dt == TIMESTAMP_T)
        f.template operator()<std::int64_t>();
    else if (dt == INT32_T)
        f.template operator()<std::int32_t>();
    else if (dt == INT16_T)
        f.template operator()<std::int16_t>();
    else if (dt == INT8_T)
        f.template operator()<std::int8_t>();
    else if (dt == UINT64_T)
        f.template operator()<std::uint64_t>();
    else if (dt == UINT32_T)
        f.template operator()<std::uint32_t>();
    else if (dt == UINT16_T)
        f.template operator()<std::uint16_t>();
    else if (dt == UINT8_T || dt == BOOLEAN_T)
        f.template operator()<std::uint8_t>();
    else
        return false;
    return true;
}
}

/// @brief returns s with its samples converted to dt and its alignment, time range,
/// and clock kept. Numbers and timestamps convert as a static_cast does, with a float
/// truncated toward zero for an integer type. A boolean is 1 or 0 as a number, and a
/// number is true as a boolean unless it is 0. A uuid converts to a string as the
/// canonical text of each value, and a string converts to a uuid by parsing that text.
/// A string and JSON convert to each other as they are. It returns a shallow copy of s
/// when dt is its data type.
/// @returns OUT_OF_RANGE when a sample is out of the range of dt or is a NaN for an
/// integer type, and CONVERSION_ERROR for a string that is not the canonical text of a
/// uuid or for a pair of types that do not convert.
[[nodiscard]] std::pair<Series, errors::Error>
convert(const Series &s, const DataType &dt);

/// @brief returns sample i of s as a series of one sample in the data type of s. A
/// negative i counts from the end.
/// @throws std::runtime_error when i is out of the bounds of s.
[[nodiscard]] Series sample_at(const Series &s, int i);

/// @brief returns sample i of s as T, converted as convert converts it, with no
/// allocation. A negative i counts from the end. T is a number type or bool.
/// @returns the errors that convert returns.
/// @throws std::runtime_error when i is out of the bounds of s.
template<typename T>
[[nodiscard]] std::pair<T, errors::Error> value_as(const Series &s, const int i) {
    const auto &dt = s.data_type();
    if constexpr (!std::is_same_v<T, bool>)
        if (dt == details::data_type_of<T>()) return {s.at<T>(i), errors::NIL};
    std::pair<T, errors::Error> out{
        T{},
        details::not_convertible(dt, details::data_type_of<T>())
    };
    details::with_number(dt, [&]<typename S>() {
        out = details::sample_as<T>(s.at<S>(i), dt);
    });
    return out;
}

/// @brief returns v as T, converted as convert converts a sample. A uint8_t converts
/// as a uint8, and a timestamp as an int64.
/// @returns the errors that convert returns. A string never converts.
template<typename T>
[[nodiscard]] std::pair<T, errors::Error> value_as(const SampleValue &v) {
    return std::visit(
        []<typename S>(const S &arg) -> std::pair<T, errors::Error> {
            if constexpr (std::is_same_v<S, std::string>)
                return {
                    T{},
                    details::not_convertible(STRING_T, details::data_type_of<T>())
                };
            else if constexpr (std::is_same_v<S, TimeStamp>)
                return details::sample_as<T>(arg.nanoseconds(), TIMESTAMP_T);
            else
                return details::sample_as<T>(arg, details::data_type_of<S>());
        },
        v
    );
}
}
