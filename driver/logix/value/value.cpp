// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstddef>
#include <cstdint>
#include <cstring>
#include <span>
#include <string>
#include <utility>
#include <variant>
#include <vector>

#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/convert.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/telem/sample_value.h"

#include "driver/logix/address/address.h"
#include "driver/logix/errors/errors.h"
#include "driver/logix/value/value.h"

namespace driver::logix::value {
namespace {
/// @brief the first type byte of a structure. A handle that names its layout follows.
constexpr std::uint8_t STRUCTURE = 0xA0;
/// @brief the handle of the STRING structure that every controller has.
constexpr std::uint16_t STRING_HANDLE = 0x0FCE;
/// @brief what a controller sends for a BOOL that is true.
constexpr std::uint8_t BOOL_TRUE = 0xFF;

struct Info {
    const char *name;
    std::size_t size;
    /// @brief the data type that holds every value of the tag.
    const x::telem::DataType &data_type;
    bool integer;
};

Info info(const Type type) {
    switch (type) {
        case Type::BOOL:
            return {"BOOL", 1, x::telem::BOOLEAN_T, false};
        case Type::SINT:
            return {"SINT", 1, x::telem::INT8_T, true};
        case Type::INT:
            return {"INT", 2, x::telem::INT16_T, true};
        case Type::DINT:
            return {"DINT", 4, x::telem::INT32_T, true};
        case Type::LINT:
            return {"LINT", 8, x::telem::INT64_T, true};
        case Type::USINT:
            return {"USINT", 1, x::telem::UINT8_T, true};
        case Type::UINT:
            return {"UINT", 2, x::telem::UINT16_T, true};
        case Type::UDINT:
            return {"UDINT", 4, x::telem::UINT32_T, true};
        case Type::ULINT:
            return {"ULINT", 8, x::telem::UINT64_T, true};
        case Type::REAL:
            return {"REAL", 4, x::telem::FLOAT32_T, false};
        case Type::LREAL:
            return {"LREAL", 8, x::telem::FLOAT64_T, false};
        case Type::DWORD:
            break;
    }
    return {"BOOL", 4, x::telem::UINT32_T, false};
}

x::errors::Error refuse(const std::string &problem) {
    return {errors::REFUSED, problem};
}

x::errors::Error out_of_range(const x::telem::SampleValue &v, const std::string &tag) {
    return refuse(x::telem::to_string(v) + " is out of range for a " + tag + " tag");
}

template<typename T>
T load(const std::uint8_t *data) {
    T value;
    std::memcpy(&value, data, sizeof(T));
    return value;
}
}

std::pair<Type, x::errors::Error>
parse_type(const std::span<const std::uint8_t> bytes) {
    if (bytes.size() >= 4 && bytes[0] == STRUCTURE) {
        const auto handle = load<std::uint16_t>(bytes.data() + 2);
        return {
            Type::DINT,
            refuse(
                handle == STRING_HANDLE
                    ? "it is a STRING, and Synnax reads only numbers and BOOLs"
                    : "it is a structure: name one of its members, such as Motor.Speed"
            )
        };
    }
    if (!bytes.empty()) switch (const auto type = static_cast<Type>(bytes[0])) {
            case Type::BOOL:
            case Type::SINT:
            case Type::INT:
            case Type::DINT:
            case Type::LINT:
            case Type::USINT:
            case Type::UINT:
            case Type::UDINT:
            case Type::ULINT:
            case Type::REAL:
            case Type::LREAL:
            case Type::DWORD:
                return {type, x::errors::NIL};
        }
    return {
        Type::DINT,
        refuse("Synnax does not support its type: pick a number or a BOOL")
    };
}

std::string name(const Type type) {
    return info(type).name;
}

x::telem::DataType data_type(const Type type) {
    if (type == Type::BOOL || type == Type::DWORD) return x::telem::UINT8_T;
    return info(type).data_type;
}

std::size_t size(const Type type) {
    return info(type).size;
}

x::errors::Error check(const address::Address &address, const Type type) {
    const auto [name, size, _, integer] = info(type);
    if (type == Type::DWORD && !address.element.has_value())
        return refuse("it is an array of BOOLs: add an index, such as Flags[0]");
    if (!address.bit.has_value()) return x::errors::NIL;
    if (!integer)
        return refuse(
            "it is a " + std::string(name) + ", which has no bits: remove the ." +
            std::to_string(*address.bit)
        );
    if (*address.bit < size * 8) return x::errors::NIL;
    return refuse(
        "it has no bit " + std::to_string(*address.bit) + ": the last bit of " +
        (type == Type::INT ? "an " : "a ") + name + " is " +
        std::to_string(size * 8 - 1)
    );
}

x::telem::SampleValue decode(const Type type, const std::uint8_t *data) {
    switch (type) {
        case Type::BOOL:
            return static_cast<std::uint8_t>(*data != 0);
        case Type::SINT:
            return load<std::int8_t>(data);
        case Type::INT:
            return load<std::int16_t>(data);
        case Type::DINT:
            return load<std::int32_t>(data);
        case Type::LINT:
            return load<std::int64_t>(data);
        case Type::USINT:
            return load<std::uint8_t>(data);
        case Type::UINT:
            return load<std::uint16_t>(data);
        case Type::UDINT:
        case Type::DWORD:
            return load<std::uint32_t>(data);
        case Type::ULINT:
            return load<std::uint64_t>(data);
        case Type::REAL:
            return load<float>(data);
        case Type::LREAL:
            return load<double>(data);
    }
    return std::uint8_t{0};
}

bool decode_bit(const std::uint8_t *data, const std::uint8_t bit) {
    return (data[bit / 8] >> (bit % 8) & 1) != 0;
}

std::pair<bool, x::errors::Error> to_bit(const x::telem::SampleValue &v) {
    const auto [number, err] = x::telem::convert(v, x::telem::FLOAT64_T);
    if (err) return {false, refuse(err.data())};
    const auto n = std::get<double>(number);
    if (n != 0 && n != 1) return {false, out_of_range(v, "BOOL")};
    return {n == 1, x::errors::NIL};
}

std::pair<std::vector<std::uint8_t>, x::errors::Error>
encode(const Type type, const x::telem::SampleValue &v) {
    if (type == Type::BOOL) {
        const auto [on, err] = to_bit(v);
        return {std::vector<std::uint8_t>{on ? BOOL_TRUE : std::uint8_t{0}}, err};
    }
    const auto &[name, size, data_type, _] = info(type);
    std::vector<std::uint8_t> bytes(size);
    const auto [converted, err] = x::telem::convert(v, data_type);
    if (err.matches(x::telem::OUT_OF_RANGE)) return {bytes, out_of_range(v, name)};
    if (err) return {bytes, refuse(err.data())};
    std::memcpy(bytes.data(), x::telem::cast_to_void_ptr(converted), size);
    return {bytes, x::errors::NIL};
}

bool is_channel_type(const x::telem::DataType &dt) {
    return dt.matches(
        {x::telem::BOOLEAN_T,
         x::telem::INT8_T,
         x::telem::INT16_T,
         x::telem::INT32_T,
         x::telem::INT64_T,
         x::telem::UINT8_T,
         x::telem::UINT16_T,
         x::telem::UINT32_T,
         x::telem::UINT64_T,
         x::telem::FLOAT32_T,
         x::telem::FLOAT64_T}
    );
}
}
