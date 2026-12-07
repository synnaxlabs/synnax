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
#include <stdexcept>
#include <string>
#include <type_traits>
#include <variant>

#include <google/protobuf/struct.pb.h>

#include "x/cpp/strings/strings.h"
#include "x/cpp/telem/timestamp.h"

namespace x::telem {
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
    Timestamp, // TIMESTAMP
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
                else if constexpr (std::is_same_v<std::decay_t<IT>, Timestamp>)
                    return std::to_string(arg.nanoseconds());
                else if constexpr (std::is_floating_point_v<std::decay_t<IT>>)
                    return x::strings::format_float(arg);
                else
                    return std::to_string(arg);
            },
            value
        );
    }
    if constexpr (std::is_same_v<T, Timestamp>) {
        return std::visit(
            []<typename IT>(const IT &arg) -> Timestamp {
                if constexpr (std::is_arithmetic_v<std::decay_t<IT>>) {
                    return Timestamp(static_cast<std::int64_t>(arg));
                } else if constexpr (std::is_same_v<std::decay_t<IT>, std::string>) {
                    try {
                        return Timestamp(std::stoll(arg));
                    } catch (...) {
                        throw std::runtime_error(
                            "failed to convert string to Timestamp"
                        );
                    }
                }
                throw std::runtime_error("invalid type conversion to Timestamp");
            },
            value
        );
    }
    if (std::holds_alternative<Timestamp>(value)) {
        if constexpr (std::is_arithmetic_v<T>)
            return static_cast<T>(std::get<Timestamp>(value).nanoseconds());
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
            else if constexpr (std::is_same_v<T, Timestamp>)
                v->set_number_value(static_cast<double>(val.nanoseconds()));
            else
                v->set_number_value(static_cast<double>(val));
        },
        sv
    );
}
}
