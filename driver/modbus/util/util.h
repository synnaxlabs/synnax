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
#include <cstring>
#include <string>

#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/telem/telem.h"

namespace driver::modbus::util {
namespace detail {
/// @returns v with its two bytes swapped when swap is true, else v.
inline uint16_t swap_bytes_if(const bool swap, const uint16_t v) {
    if (swap) return (v & 0xFF) << 8 | (v & 0xFF00) >> 8;
    return v;
}

/// @returns the unsigned integer that the sizeof(T) / 2 registers at data hold. Without
/// swap_words, the first register holds the least significant word.
template<typename T>
T read_words(const uint16_t *data, const bool swap_bytes, const bool swap_words) {
    constexpr std::size_t n = sizeof(T) / 2;
    T raw = 0;
    for (std::size_t i = 0; i < n; i++) {
        const std::size_t word = swap_words ? n - 1 - i : i;
        raw |= static_cast<T>(swap_bytes_if(swap_bytes, data[i])) << (16 * word);
    }
    return raw;
}

/// @brief writes raw to the sizeof(T) / 2 registers at dest, in the order that
/// read_words reads them.
template<typename T>
void write_words(
    const T raw,
    uint16_t *dest,
    const bool swap_bytes,
    const bool swap_words
) {
    constexpr std::size_t n = sizeof(T) / 2;
    for (std::size_t i = 0; i < n; i++) {
        const std::size_t word = swap_words ? n - 1 - i : i;
        dest[i] = swap_bytes_if(swap_bytes, static_cast<uint16_t>(raw >> (16 * word)));
    }
}
}

/// @brief parses data from a Modbus register into a compatible x::telem::SampleValue.
/// @param data buffer of register values to parse from. Must be at least as large as
/// the density of the data type (dt.density()).
/// @param dt the data type to parse from the buffer.
/// @param swap_bytes whether to swap the byte order of the data.
/// @param swap_words whether to swap the word order of the data.
inline std::pair<x::telem::SampleValue, x::errors::Error> parse_register_value(
    const uint16_t *data,
    const x::telem::DataType &dt,
    const bool swap_bytes,
    const bool swap_words
) {
    if (data == nullptr) throw std::invalid_argument("modbus register data is null");
    const uint16_t word = detail::swap_bytes_if(swap_bytes, data[0]);
    try {
        if (dt == x::telem::UINT16_T) return {word, x::errors::NIL};
        if (dt == x::telem::INT16_T)
            return {static_cast<int16_t>(word), x::errors::NIL};
        if (dt == x::telem::UINT32_T)
            return {
                detail::read_words<uint32_t>(data, swap_bytes, swap_words),
                x::errors::NIL
            };
        if (dt == x::telem::INT32_T)
            return {
                static_cast<int32_t>(
                    detail::read_words<uint32_t>(data, swap_bytes, swap_words)
                ),
                x::errors::NIL
            };
        if (dt == x::telem::FLOAT32_T) {
            const auto raw = detail::read_words<uint32_t>(data, swap_bytes, swap_words);
            float result = NAN;
            std::memcpy(&result, &raw, sizeof(float));
            return {result, x::errors::NIL};
        }
        if (dt == x::telem::UINT64_T)
            return {
                detail::read_words<uint64_t>(data, swap_bytes, swap_words),
                x::errors::NIL
            };
        if (dt == x::telem::INT64_T)
            return {
                static_cast<int64_t>(
                    detail::read_words<uint64_t>(data, swap_bytes, swap_words)
                ),
                x::errors::NIL
            };
        if (dt == x::telem::FLOAT64_T) {
            const auto raw = detail::read_words<uint64_t>(data, swap_bytes, swap_words);
            double result = NAN;
            std::memcpy(&result, &raw, sizeof(double));
            return {result, x::errors::NIL};
        }
        if (dt == x::telem::UINT8_T)
            return {static_cast<uint8_t>(word & 0xFF), x::errors::NIL};
        if (dt == x::telem::INT8_T)
            return {static_cast<int8_t>(word & 0xFF), x::errors::NIL};
        return {
            x::telem::SampleValue(),
            x::errors::Error(
                x::errors::VALIDATION,
                "unsupported data type: " + dt.name()
            )
        };
    } catch (const std::exception &e) {
        return {
            x::telem::SampleValue(),
            x::errors::Error(
                x::errors::VALIDATION,
                "failed to parse register: " + std::string(e.what())
            )
        };
    }
}

/// @brief parses a string packed two characters to a register, high byte first. A NUL
/// character ends the string.
/// @param data the registers to parse, at least (length + 1) / 2 long.
/// @param length the most characters to read.
/// @param swap_bytes whether each register holds its low byte first.
inline std::string
parse_string(const uint16_t *data, const std::size_t length, const bool swap_bytes) {
    std::string result;
    result.reserve(length);
    for (std::size_t i = 0; i < length; i++) {
        const uint16_t reg = data[i / 2];
        const bool high = (i % 2 == 0) != swap_bytes;
        const auto c = static_cast<char>(high ? reg >> 8 : reg & 0xFF);
        if (c == '\0') break;
        result.push_back(c);
    }
    return result;
}

/// @brief formats a x::telem::SampleValue into a destination buffer of uint16_t values
/// representing Modbus registers.
/// @param dt the data type fo the sample value.
/// @param dest the destination buffer to write to.
/// @param swap_bytes whether to swap the byte order of the data.
/// @param swap_words whether to swap the word order of the data.
inline x::errors::Error format_register(
    const x::telem::SampleValue &value,
    uint16_t *dest,
    const x::telem::DataType &dt,
    const bool swap_bytes,
    const bool swap_words
) {
    if (dest == nullptr) return x::errors::Error("modbus destination buffer is null");
    const auto write_word = [&](const uint16_t v) {
        dest[0] = detail::swap_bytes_if(swap_bytes, v);
        return x::errors::NIL;
    };
    const auto write_words = [&](const auto raw) {
        detail::write_words(raw, dest, swap_bytes, swap_words);
        return x::errors::NIL;
    };
    try {
        if (dt == x::telem::UINT16_T)
            return write_word(x::telem::cast<uint16_t>(value));
        if (dt == x::telem::INT16_T) return write_word(x::telem::cast<int16_t>(value));
        if (dt == x::telem::UINT32_T)
            return write_words(x::telem::cast<uint32_t>(value));
        if (dt == x::telem::INT32_T)
            return write_words(static_cast<uint32_t>(x::telem::cast<int32_t>(value)));
        if (dt == x::telem::FLOAT32_T) {
            const auto val = x::telem::cast<float>(value);
            uint32_t raw = 0;
            std::memcpy(&raw, &val, sizeof(float));
            return write_words(raw);
        }
        if (dt == x::telem::UINT64_T)
            return write_words(x::telem::cast<uint64_t>(value));
        if (dt == x::telem::INT64_T)
            return write_words(static_cast<uint64_t>(x::telem::cast<int64_t>(value)));
        if (dt == x::telem::FLOAT64_T) {
            const auto val = x::telem::cast<double>(value);
            uint64_t raw = 0;
            std::memcpy(&raw, &val, sizeof(double));
            return write_words(raw);
        }
        if (dt == x::telem::UINT8_T) return write_word(x::telem::cast<uint8_t>(value));
        if (dt == x::telem::INT8_T) return write_word(x::telem::cast<int8_t>(value));
        return x::errors::Error(
            x::errors::VALIDATION,
            "unsupported data type: " + dt.name()
        );
    } catch (const std::exception &e) {
        return x::errors::Error(
            x::errors::VALIDATION,
            "failed to format register: " + std::string(e.what())
        );
    }
}
}
