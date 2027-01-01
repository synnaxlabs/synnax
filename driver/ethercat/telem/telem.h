// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <cmath>
#include <cstdint>
#include <cstring>
#include <iomanip>
#include <optional>
#include <sstream>
#include <string>

#include "absl/log/log.h"

#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"

namespace driver::ethercat::telem {
/// @brief EtherCAT/CoE data types as defined in ETG.1000.6.
enum class DataType : uint16_t {
    EC_UNKNOWN = 0x0000,
    EC_BOOLEAN = 0x0001,
    EC_INTEGER8 = 0x0002,
    EC_INTEGER16 = 0x0003,
    EC_INTEGER32 = 0x0004,
    EC_UNSIGNED8 = 0x0005,
    EC_UNSIGNED16 = 0x0006,
    EC_UNSIGNED32 = 0x0007,
    EC_REAL32 = 0x0008,
    EC_VISIBLE_STRING = 0x0009,
    EC_OCTET_STRING = 0x000A,
    EC_UNICODE_STRING = 0x000B,
    EC_TIME_OF_DAY = 0x000C,
    EC_TIME_DIFFERENCE = 0x000D,
    EC_DOMAIN = 0x000F,
    EC_INTEGER24 = 0x0010,
    EC_REAL64 = 0x0011,
    EC_INTEGER40 = 0x0012,
    EC_INTEGER48 = 0x0013,
    EC_INTEGER56 = 0x0014,
    EC_INTEGER64 = 0x0015,
    EC_UNSIGNED24 = 0x0016,
    EC_UNSIGNED40 = 0x0018,
    EC_UNSIGNED48 = 0x0019,
    EC_UNSIGNED56 = 0x001A,
    EC_UNSIGNED64 = 0x001B,
    EC_PDO_MAPPING = 0x0021,
    EC_IDENTITY = 0x0023,
    EC_PDO_PARAMETER = 0x0024,
    EC_PDO_COMMUNICATION = 0x0025,
    EC_BIT1 = 0x0030,
    EC_BIT2 = 0x0031,
    EC_BIT3 = 0x0032,
    EC_BIT4 = 0x0033,
    EC_BIT5 = 0x0034,
    EC_BIT6 = 0x0035,
    EC_BIT7 = 0x0036,
    EC_BIT8 = 0x0037,
};

/// @brief returns how many times b fits into a, or nullopt when a is not a whole
/// multiple of b. The ratio need only be whole to within one part per million, and
/// must be at most 2^53, the largest whole number a double holds exactly.
inline std::optional<size_t>
whole_ratio(const x::telem::Rate a, const x::telem::Rate b) {
    constexpr double max_whole = 9007199254740992.0;
    const double ratio = a.hz() / b.hz();
    const double whole = std::round(ratio);
    if (std::isnan(whole) || whole < 1 || whole > max_whole ||
        std::abs(ratio - whole) > whole * 1e-6)
        return std::nullopt;
    return static_cast<size_t>(whole);
}

/// @brief infers a Synnax data type from the bit length when the CoE type is unknown.
inline x::telem::DataType
infer_type_from_bit_length(const uint8_t bit_length, const bool is_signed = false) {
    if (bit_length == 0) return is_signed ? x::telem::INT8_T : x::telem::UINT8_T;
    if (bit_length == 1) return x::telem::UINT8_T;
    if (bit_length <= 8) return is_signed ? x::telem::INT8_T : x::telem::UINT8_T;
    if (bit_length <= 16) return is_signed ? x::telem::INT16_T : x::telem::UINT16_T;
    if (bit_length <= 32) return is_signed ? x::telem::INT32_T : x::telem::UINT32_T;
    if (bit_length > 64)
        LOG(WARNING) << "bit length " << static_cast<int>(bit_length)
                     << " exceeds 64 bits, truncating to 64-bit type";
    return is_signed ? x::telem::INT64_T : x::telem::UINT64_T;
}

/// @brief maps an EtherCAT CoE data type to a Synnax x::telem::DataType. A type with
/// no fixed numeric width, such as a string, takes its type from bit_length.
inline x::telem::DataType
map_ethercat_to_synnax(const DataType ec_type, const uint8_t bit_length) {
    switch (ec_type) {
        case DataType::EC_BOOLEAN:
        case DataType::EC_BIT1:
        case DataType::EC_BIT2:
        case DataType::EC_BIT3:
        case DataType::EC_BIT4:
        case DataType::EC_BIT5:
        case DataType::EC_BIT6:
        case DataType::EC_BIT7:
        case DataType::EC_BIT8:
        case DataType::EC_UNSIGNED8:
            return x::telem::UINT8_T;
        case DataType::EC_INTEGER8:
            return x::telem::INT8_T;
        case DataType::EC_UNSIGNED16:
            return x::telem::UINT16_T;
        case DataType::EC_INTEGER16:
            return x::telem::INT16_T;
        case DataType::EC_UNSIGNED24:
        case DataType::EC_UNSIGNED32:
            return x::telem::UINT32_T;
        case DataType::EC_INTEGER24:
        case DataType::EC_INTEGER32:
            return x::telem::INT32_T;
        case DataType::EC_UNSIGNED40:
        case DataType::EC_UNSIGNED48:
        case DataType::EC_UNSIGNED56:
        case DataType::EC_UNSIGNED64:
            return x::telem::UINT64_T;
        case DataType::EC_INTEGER40:
        case DataType::EC_INTEGER48:
        case DataType::EC_INTEGER56:
        case DataType::EC_INTEGER64:
            return x::telem::INT64_T;
        case DataType::EC_REAL32:
            return x::telem::FLOAT32_T;
        case DataType::EC_REAL64:
            return x::telem::FLOAT64_T;
        case DataType::EC_TIME_OF_DAY:
        case DataType::EC_TIME_DIFFERENCE:
            return x::telem::INT64_T;
        case DataType::EC_DOMAIN:
        case DataType::EC_PDO_MAPPING:
        case DataType::EC_IDENTITY:
        case DataType::EC_PDO_PARAMETER:
        case DataType::EC_PDO_COMMUNICATION:
        case DataType::EC_UNKNOWN:
        default:
            return infer_type_from_bit_length(bit_length);
    }
}

/// @brief generates a human-readable name for a PDO entry.
inline std::string generate_pdo_entry_name(
    const std::string &coe_name,
    const uint16_t index,
    const uint8_t sub_index,
    const bool is_input,
    const x::telem::DataType &data_type
) {
    if (!coe_name.empty()) return coe_name;

    std::ostringstream ss;
    ss << (is_input ? "Input" : "Output") << " (" << data_type.name() << ") 0x"
       << std::hex << std::uppercase << std::setfill('0') << std::setw(4) << index
       << ":" << std::setw(2) << static_cast<int>(sub_index);
    return ss.str();
}

/// @brief formats an index:sub_index pair as a hex string (e.g., "0x6000:01").
inline std::string
format_index_sub_index(const uint16_t index, const uint8_t sub_index) {
    std::ostringstream ss;
    ss << "0x" << std::hex << std::uppercase << std::setfill('0') << std::setw(4)
       << index << ":" << std::setw(2) << static_cast<int>(sub_index);
    return ss.str();
}

/// @brief calculates the number of bytes required to read/write a PDO value.
/// Accounts for bit offsets that may cause values to span additional bytes.
/// @param bit_offset bit offset within the first byte (0-7).
/// @param bit_length total bit length of the value.
/// @return the number of bytes required in the buffer.
inline size_t pdo_required_bytes(const uint8_t bit_offset, const uint8_t bit_length) {
    return (static_cast<size_t>(bit_offset) + bit_length + 7) / 8;
}

/// @brief reads the value of one entry from a process image. Resolves the layout of the
/// entry once, so that decode() does no type lookups.
class Decoder {
    enum class Layout : uint8_t {
        /// @brief fewer than 8 bits, read as uint8.
        BITS,
        /// @brief the full width of the data type, copied as is.
        WHOLE,
        /// @brief the full width of the data type, starting partway into a byte.
        SHIFTED,
        /// @brief narrower than the data type, such as 24 bits, read as int64 or
        /// uint64.
        NARROW,
    };
    uint8_t bit_offset;
    uint8_t bit_length;
    Layout layout;
    bool is_signed = false;
    x::telem::DataType decoded;

public:
    /// @brief resolves the layout of an entry.
    /// @param bit_offset the bit offset of the entry within its first byte (0-7).
    /// @param bit_length the bit length of the entry.
    /// @param data_type the data type of the entry.
    Decoder(
        const uint8_t bit_offset,
        const uint8_t bit_length,
        const x::telem::DataType &data_type
    ):
        bit_offset(bit_offset), bit_length(bit_length) {
        if (bit_length < 8) {
            this->layout = Layout::BITS;
            this->decoded = x::telem::UINT8_T;
        } else if (bit_length >= data_type.density() * 8) {
            this->layout = bit_offset == 0 ? Layout::WHOLE : Layout::SHIFTED;
            this->decoded = data_type;
        } else {
            this->layout = Layout::NARROW;
            this->is_signed = data_type.matches(
                {x::telem::INT8_T,
                 x::telem::INT16_T,
                 x::telem::INT32_T,
                 x::telem::INT64_T}
            );
            this->decoded = this->is_signed ? x::telem::INT64_T : x::telem::UINT64_T;
        }
    }

    /// @brief the data type of the values that decode() writes.
    [[nodiscard]] const x::telem::DataType &type() const { return this->decoded; }

    /// @brief writes the entry at src to dst as a value of type().
    void decode(const uint8_t *src, uint8_t *dst) const {
        if (this->layout == Layout::WHOLE) {
            // A copy of a constant size compiles to one load and store, where a copy
            // of a size read at run time calls memcpy.
            switch (this->decoded.density()) {
                case 1:
                    *dst = *src;
                    return;
                case 2:
                    std::memcpy(dst, src, 2);
                    return;
                case 4:
                    std::memcpy(dst, src, 4);
                    return;
                case 8:
                    std::memcpy(dst, src, 8);
                    return;
                default:
                    std::memcpy(dst, src, this->decoded.density());
                    return;
            }
        }
        if (this->layout == Layout::SHIFTED) {
            for (size_t i = 0; i < this->decoded.density(); ++i)
                dst[i] = static_cast<uint8_t>(
                    (src[i] >> this->bit_offset) |
                    (src[i + 1] << (8 - this->bit_offset))
                );
            return;
        }
        if (this->layout == Layout::BITS) {
            uint16_t two_bytes = src[0];
            if (this->bit_offset + this->bit_length > 8)
                two_bytes |= static_cast<uint16_t>(src[1]) << 8;
            const auto mask = static_cast<uint8_t>((1u << this->bit_length) - 1);
            *dst = static_cast<uint8_t>((two_bytes >> this->bit_offset) & mask);
            return;
        }
        // The bytes past a narrow entry, such as a 24 or 40 bit integer, belong to the
        // next entry.
        const size_t n_bytes = pdo_required_bytes(this->bit_offset, this->bit_length);
        uint64_t raw = 0;
        for (size_t i = 0; i < std::min<size_t>(n_bytes, 8); ++i)
            raw |= static_cast<uint64_t>(src[i]) << (8 * i);
        raw >>= this->bit_offset;
        if (n_bytes > 8)
            raw |= static_cast<uint64_t>(src[8]) << (64 - this->bit_offset);
        raw &= (uint64_t{1} << this->bit_length) - 1;
        if (this->is_signed && ((raw >> (this->bit_length - 1)) & 1) != 0)
            raw |= ~uint64_t{0} << this->bit_length;
        std::memcpy(dst, &raw, sizeof(raw));
    }
};

/// @brief copies the bits of one entry from src to dest. Bits outside the entry keep
/// their values.
/// @param dest pointer to the first byte of the entry in the image to change.
/// @param src pointer to the first byte of the entry in the image to copy.
/// @param bit_offset bit offset within the first byte (0-7).
/// @param bit_length total bit length of the entry.
inline void copy_pdo(
    uint8_t *dest,
    const uint8_t *src,
    const uint8_t bit_offset,
    const uint8_t bit_length
) {
    const int end = bit_offset + bit_length;
    for (int i = 0; 8 * i < end; ++i) {
        const int lo = i == 0 ? bit_offset : 0;
        const int hi = std::min(8, end - 8 * i);
        const auto in_entry = static_cast<uint8_t>(
            ((1u << hi) - 1) & ~((1u << lo) - 1)
        );
        dest[i] = static_cast<uint8_t>((dest[i] & ~in_entry) | (src[i] & in_entry));
    }
}

/// @brief writes a sample value to a byte buffer as a PDO value. Bits outside the
/// entry keep their values.
/// @param dest pointer to the start of the PDO data in the buffer.
/// @param bit_offset bit offset within the first byte (0-7).
/// @param bit_length total bit length of the value.
/// @param data_type the data type for interpreting the value.
/// @param value the sample value to write.
inline void write_pdo_from_value(
    uint8_t *dest,
    const uint8_t bit_offset,
    const uint8_t bit_length,
    const x::telem::DataType &data_type,
    const x::telem::SampleValue &value
) {
    const auto casted = data_type.cast(value);

    if (bit_length < 8) {
        const auto src_val = x::telem::cast<uint8_t>(casted);
        const auto mask = static_cast<uint16_t>((1u << bit_length) - 1);

        if (bit_offset + bit_length > 8) {
            uint16_t two_bytes = static_cast<uint16_t>(dest[0]) |
                                 (static_cast<uint16_t>(dest[1]) << 8);
            const auto shifted_mask = static_cast<uint16_t>(mask << bit_offset);
            const auto shifted_val = static_cast<uint16_t>(
                (src_val & mask) << bit_offset
            );
            two_bytes = static_cast<uint16_t>(
                (two_bytes & ~shifted_mask) | shifted_val
            );
            dest[0] = static_cast<uint8_t>(two_bytes & 0xFF);
            dest[1] = static_cast<uint8_t>((two_bytes >> 8) & 0xFF);
        } else {
            const auto shifted_mask = static_cast<uint8_t>(mask << bit_offset);
            const auto shifted_val = static_cast<uint8_t>(
                (src_val & mask) << bit_offset
            );
            dest[0] = static_cast<uint8_t>((dest[0] & ~shifted_mask) | shifted_val);
        }
        return;
    }

    if (bit_length == 24) {
        uint32_t src_val = 0;
        if (data_type.matches({x::telem::FLOAT32_T, x::telem::FLOAT64_T})) {
            // A float type on a 24-bit entry holds an unsigned integer. Saturate it,
            // since a float outside the range of uint32_t has no defined conversion.
            constexpr double MAX = 0x00FFFFFF;
            const auto v = x::telem::cast<double>(casted);
            src_val = static_cast<uint32_t>(v > 0 ? std::min(v, MAX) : 0);
        } else
            src_val = x::telem::cast<uint32_t>(casted);
        const uint32_t masked_val = src_val & 0x00FFFFFF;

        if (bit_offset > 0) {
            uint32_t four_bytes = static_cast<uint32_t>(dest[0]) |
                                  (static_cast<uint32_t>(dest[1]) << 8) |
                                  (static_cast<uint32_t>(dest[2]) << 16) |
                                  (static_cast<uint32_t>(dest[3]) << 24);
            const uint32_t write_mask = 0x00FFFFFFu << bit_offset;
            const uint32_t shifted_val = masked_val << bit_offset;
            four_bytes = (four_bytes & ~write_mask) | shifted_val;
            dest[0] = static_cast<uint8_t>(four_bytes & 0xFF);
            dest[1] = static_cast<uint8_t>((four_bytes >> 8) & 0xFF);
            dest[2] = static_cast<uint8_t>((four_bytes >> 16) & 0xFF);
            dest[3] = static_cast<uint8_t>((four_bytes >> 24) & 0xFF);
        } else {
            dest[0] = static_cast<uint8_t>(masked_val & 0xFF);
            dest[1] = static_cast<uint8_t>((masked_val >> 8) & 0xFF);
            dest[2] = static_cast<uint8_t>((masked_val >> 16) & 0xFF);
        }
        return;
    }

    const void *data = x::telem::cast_to_void_ptr(casted);
    if (bit_offset == 0 && bit_length % 8 == 0 && bit_length <= 64) {
        std::memcpy(dest, data, bit_length / 8);
        return;
    }
    // The bits around a narrow or unaligned entry belong to other entries. The bits
    // of an entry past the 64 bits of a value are zero.
    uint64_t raw = 0;
    std::memcpy(
        &raw,
        data,
        std::min({size_t{(bit_length + 7u) / 8u}, sizeof(raw), data_type.density()})
    );
    if (bit_length < 64) raw &= (uint64_t{1} << bit_length) - 1;
    const int end = bit_offset + bit_length;
    for (size_t i = 0; i < pdo_required_bytes(bit_offset, bit_length); ++i) {
        const int shift = static_cast<int>(8 * i) - bit_offset;
        uint64_t bits = 0;
        if (shift < 0)
            bits = raw << -shift;
        else if (shift < 64)
            bits = raw >> shift;
        const int lo = std::max(0, -shift);
        const int hi = std::min(8, end - static_cast<int>(8 * i));
        const auto in_entry = static_cast<uint8_t>(
            ((1u << hi) - 1) & ~((1u << lo) - 1)
        );
        dest[i] = static_cast<uint8_t>(
            (dest[i] & ~in_entry) | (static_cast<uint8_t>(bits) & in_entry)
        );
    }
}

}
