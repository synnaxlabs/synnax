// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstddef>
#include <cstdint>
#include <span>
#include <string>
#include <utility>
#include <vector>

#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/telem/sample_value.h"

#include "driver/logix/address/address.h"

namespace driver::logix::value {
/// @brief the type of a tag that holds one number, by the code that a controller sends
/// before the data of the tag.
enum class Type : std::uint8_t {
    BOOL = 0xC1,
    SINT = 0xC2,
    INT = 0xC3,
    DINT = 0xC4,
    LINT = 0xC5,
    USINT = 0xC6,
    UINT = 0xC7,
    UDINT = 0xC8,
    ULINT = 0xC9,
    REAL = 0xCA,
    LREAL = 0xCB,
    /// @brief 32 elements of a BOOL array, which a controller sends as one integer.
    DWORD = 0xD3,
};

/// @brief the number of elements of a BOOL array in one DWORD.
constexpr std::uint32_t BITS_PER_DWORD = 32;

/// @brief reads the type bytes of a reply.
/// @returns errors::REFUSED for a type that is not one number, with a text that says
/// what the user can pick instead.
[[nodiscard]] std::pair<Type, x::errors::Error>
parse_type(std::span<const std::uint8_t> bytes);

/// @returns the type as Rockwell's tools name it, such as "DINT". A DWORD is a "BOOL",
/// because it holds them.
[[nodiscard]] std::string name(Type type);

/// @returns the data type of a channel that holds each value of a tag of the type, or
/// of each BOOL in a DWORD.
[[nodiscard]] x::telem::DataType data_type(Type type);

/// @returns the number of bytes in one element of the type.
[[nodiscard]] std::size_t size(Type type);

/// @brief checks that a tag of the type has the bit of the address, and that the
/// address of an element of a BOOL array has an index.
/// @returns errors::REFUSED with a text that says what the user can type instead.
[[nodiscard]] x::errors::Error check(const address::Address &address, Type type);

/// @brief reads one element from data, which holds size(type) bytes. A BOOL is 1 or 0.
[[nodiscard]] x::telem::SampleValue decode(Type type, const std::uint8_t *data);

/// @brief reads one bit, counted from 0, of the element at data.
[[nodiscard]] bool decode_bit(const std::uint8_t *data, std::uint8_t bit);

/// @brief returns the bytes of one element of the type that holds v. A fraction
/// truncates toward zero for an integer type.
/// @returns errors::REFUSED when v is out of the range of the type or is not a number.
/// A BOOL takes only 0 and 1.
[[nodiscard]] std::pair<std::vector<std::uint8_t>, x::errors::Error>
encode(Type type, const x::telem::SampleValue &v);

/// @brief reads a command to a bit or a BOOL.
/// @returns errors::REFUSED when v is not 0 or 1.
[[nodiscard]] std::pair<bool, x::errors::Error> to_bit(const x::telem::SampleValue &v);

/// @returns whether a tag can read into, or take commands from, a channel of dt.
[[nodiscard]] bool is_channel_type(const x::telem::DataType &dt);
}
