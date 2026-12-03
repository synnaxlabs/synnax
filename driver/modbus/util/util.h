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
    auto swap_bytes_if_needed = [swap_bytes](const uint16_t value) -> uint16_t {
        if (swap_bytes) return (value & 0xFF) << 8 | (value & 0xFF00) >> 8;
        return value;
    };
    try {
        if (dt == x::telem::UINT16_T)
            return {swap_bytes_if_needed(data[0]), x::errors::NIL};
        if (dt == x::telem::INT16_T) {
            const uint16_t raw = swap_bytes_if_needed(data[0]);
            return {static_cast<int16_t>(raw), x::errors::NIL};
        }
        if (dt == x::telem::UINT32_T) {
            uint32_t result = 0;
            const uint16_t word1 = swap_bytes_if_needed(data[0]);
            const uint16_t word2 = swap_bytes_if_needed(data[1]);
            if (swap_words)
                result = static_cast<uint32_t>(word1) << 16 | word2;
            else
                result = static_cast<uint32_t>(word2) << 16 | word1;
            return {result, x::errors::NIL};
        }
        if (dt == x::telem::INT32_T) {
            uint32_t raw = 0;
            const uint16_t word1 = swap_bytes_if_needed(data[0]);
            const uint16_t word2 = swap_bytes_if_needed(data[1]);
            if (swap_words)
                raw = static_cast<uint32_t>(word1) << 16 | word2;
            else
                raw = static_cast<uint32_t>(word2) << 16 | word1;
            return {static_cast<int32_t>(raw), x::errors::NIL};
        }
        if (dt == x::telem::FLOAT32_T) {
            uint32_t raw = 0;
            const uint16_t word1 = swap_bytes_if_needed(data[0]);
            const uint16_t word2 = swap_bytes_if_needed(data[1]);
            if (swap_words)
                raw = static_cast<uint32_t>(word1) << 16 | word2;
            else
                raw = static_cast<uint32_t>(word2) << 16 | word1;
            float result = NAN;
            std::memcpy(&result, &raw, sizeof(float));
            return {result, x::errors::NIL};
        }
        if (dt == x::telem::UINT64_T) {
            uint64_t result = 0;
            uint16_t words[4];
            for (int i = 0; i < 4; i++)
                words[i] = swap_bytes_if_needed(data[i]);
            if (swap_words)
                result = static_cast<uint64_t>(words[0]) << 48 |
                         static_cast<uint64_t>(words[1]) << 32 |
                         static_cast<uint64_t>(words[2]) << 16 | words[3];
            else
                result = static_cast<uint64_t>(words[3]) << 48 |
                         static_cast<uint64_t>(words[2]) << 32 |
                         static_cast<uint64_t>(words[1]) << 16 | words[0];
            return {result, x::errors::NIL};
        }
        if (dt == x::telem::INT64_T) {
            uint64_t raw = 0;
            uint16_t words[4];
            for (int i = 0; i < 4; i++)
                words[i] = swap_bytes_if_needed(data[i]);
            if (swap_words)
                raw = static_cast<uint64_t>(words[0]) << 48 |
                      static_cast<uint64_t>(words[1]) << 32 |
                      static_cast<uint64_t>(words[2]) << 16 | words[3];
            else
                raw = static_cast<uint64_t>(words[3]) << 48 |
                      static_cast<uint64_t>(words[2]) << 32 |
                      static_cast<uint64_t>(words[1]) << 16 | words[0];
            return {static_cast<int64_t>(raw), x::errors::NIL};
        }
        if (dt == x::telem::FLOAT64_T) {
            uint64_t raw = 0;
            uint16_t words[4];
            for (int i = 0; i < 4; i++)
                words[i] = swap_bytes_if_needed(data[i]);
            if (swap_words)
                raw = static_cast<uint64_t>(words[0]) << 48 |
                      static_cast<uint64_t>(words[1]) << 32 |
                      static_cast<uint64_t>(words[2]) << 16 | words[3];
            else
                raw = static_cast<uint64_t>(words[3]) << 48 |
                      static_cast<uint64_t>(words[2]) << 32 |
                      static_cast<uint64_t>(words[1]) << 16 | words[0];
            double result = NAN;
            std::memcpy(&result, &raw, sizeof(double));
            return {result, x::errors::NIL};
        }
        if (dt == x::telem::UINT8_T) {
            const uint16_t raw = swap_bytes_if_needed(data[0]);
            return {static_cast<uint8_t>(raw & 0xFF), x::errors::NIL};
        }
        if (dt == x::telem::INT8_T) {
            const uint16_t raw = swap_bytes_if_needed(data[0]);
            return {static_cast<int8_t>(raw & 0xFF), x::errors::NIL};
        }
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
    auto swap_bytes_if_needed = [swap_bytes](const uint16_t v) -> uint16_t {
        if (swap_bytes) return (v & 0xFF) << 8 | (v & 0xFF00) >> 8;
        return v;
    };

    try {
        if (dt == x::telem::UINT16_T) {
            dest[0] = swap_bytes_if_needed(x::telem::cast<uint16_t>(value));
            return x::errors::NIL;
        }
        if (dt == x::telem::INT16_T) {
            dest[0] = swap_bytes_if_needed(x::telem::cast<int16_t>(value));
            return x::errors::NIL;
        }
        if (dt == x::telem::UINT32_T) {
            const auto raw = x::telem::cast<uint32_t>(value);
            if (swap_words) {
                dest[0] = swap_bytes_if_needed(raw >> 16);
                dest[1] = swap_bytes_if_needed(raw & 0xFFFF);
            } else {
                dest[0] = swap_bytes_if_needed(raw & 0xFFFF);
                dest[1] = swap_bytes_if_needed(raw >> 16);
            }
            return x::errors::NIL;
        }
        if (dt == x::telem::INT32_T) {
            const auto raw = x::telem::cast<int32_t>(value);
            if (swap_words) {
                dest[0] = swap_bytes_if_needed(raw >> 16);
                dest[1] = swap_bytes_if_needed(raw & 0xFFFF);
            } else {
                dest[0] = swap_bytes_if_needed(raw & 0xFFFF);
                dest[1] = swap_bytes_if_needed(raw >> 16);
            }
            return x::errors::NIL;
        }
        if (dt == x::telem::FLOAT32_T) {
            const auto val = x::telem::cast<float>(value);
            uint32_t raw = 0;
            std::memcpy(&raw, &val, sizeof(float));
            if (swap_words) {
                dest[0] = swap_bytes_if_needed(raw >> 16);
                dest[1] = swap_bytes_if_needed(raw & 0xFFFF);
            } else {
                dest[0] = swap_bytes_if_needed(raw & 0xFFFF);
                dest[1] = swap_bytes_if_needed(raw >> 16);
            }
            return x::errors::NIL;
        }
        if (dt == x::telem::UINT64_T) {
            const auto raw = x::telem::cast<uint64_t>(value);
            if (swap_words) {
                dest[0] = swap_bytes_if_needed(raw >> 48);
                dest[1] = swap_bytes_if_needed(raw >> 32 & 0xFFFF);
                dest[2] = swap_bytes_if_needed(raw >> 16 & 0xFFFF);
                dest[3] = swap_bytes_if_needed(raw & 0xFFFF);
            } else {
                dest[0] = swap_bytes_if_needed(raw & 0xFFFF);
                dest[1] = swap_bytes_if_needed(raw >> 16 & 0xFFFF);
                dest[2] = swap_bytes_if_needed(raw >> 32 & 0xFFFF);
                dest[3] = swap_bytes_if_needed(raw >> 48);
            }
            return x::errors::NIL;
        }
        if (dt == x::telem::INT64_T) {
            const uint64_t raw = x::telem::cast<int64_t>(value);
            if (swap_words) {
                dest[0] = swap_bytes_if_needed(raw >> 48);
                dest[1] = swap_bytes_if_needed(raw >> 32 & 0xFFFF);
                dest[2] = swap_bytes_if_needed(raw >> 16 & 0xFFFF);
                dest[3] = swap_bytes_if_needed(raw & 0xFFFF);
            } else {
                dest[0] = swap_bytes_if_needed(raw & 0xFFFF);
                dest[1] = swap_bytes_if_needed(raw >> 16 & 0xFFFF);
                dest[2] = swap_bytes_if_needed(raw >> 32 & 0xFFFF);
                dest[3] = swap_bytes_if_needed(raw >> 48);
            }
            return x::errors::NIL;
        }
        if (dt == x::telem::FLOAT64_T) {
            const auto val = x::telem::cast<double>(value);
            uint64_t raw = 0;
            std::memcpy(&raw, &val, sizeof(double));
            if (swap_words) {
                dest[0] = swap_bytes_if_needed(raw >> 48);
                dest[1] = swap_bytes_if_needed(raw >> 32 & 0xFFFF);
                dest[2] = swap_bytes_if_needed(raw >> 16 & 0xFFFF);
                dest[3] = swap_bytes_if_needed(raw & 0xFFFF);
            } else {
                dest[0] = swap_bytes_if_needed(raw & 0xFFFF);
                dest[1] = swap_bytes_if_needed(raw >> 16 & 0xFFFF);
                dest[2] = swap_bytes_if_needed(raw >> 32 & 0xFFFF);
                dest[3] = swap_bytes_if_needed(raw >> 48);
            }
            return x::errors::NIL;
        }
        if (dt == x::telem::UINT8_T) {
            dest[0] = swap_bytes_if_needed(x::telem::cast<uint8_t>(value));
            return x::errors::NIL;
        }
        if (dt == x::telem::INT8_T) {
            dest[0] = swap_bytes_if_needed(x::telem::cast<int8_t>(value));
            return x::errors::NIL;
        }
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
