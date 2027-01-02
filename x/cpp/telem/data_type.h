// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <functional>
#include <optional>
#include <string>
#include <typeindex>
#include <unordered_map>
#include <vector>

#include "x/cpp/json/json.h"
#include "x/cpp/telem/sample_value.h"
#include "x/cpp/telem/timestamp.h"
#include "x/cpp/telem/types.gen.h"

namespace x::telem {
namespace details {
inline const std::string FLOAT64_T = DATA_TYPE_NAME_FLOAT_64;
inline const std::string FLOAT32_T = DATA_TYPE_NAME_FLOAT_32;
inline const std::string INT8_T = DATA_TYPE_NAME_INT_8;
inline const std::string INT16_T = DATA_TYPE_NAME_INT_16;
inline const std::string INT32_T = DATA_TYPE_NAME_INT_32;
inline const std::string INT64_T = DATA_TYPE_NAME_INT_64;
inline const std::string TIMESTAMP_T = DATA_TYPE_NAME_TIMESTAMP;
inline const std::string UINT8_T = DATA_TYPE_NAME_UINT_8;
inline const std::string UINT16_T = DATA_TYPE_NAME_UINT_16;
inline const std::string UINT32_T = DATA_TYPE_NAME_UINT_32;
inline const std::string UINT64_T = DATA_TYPE_NAME_UINT_64;
inline const std::string UUID_T = DATA_TYPE_NAME_UUID;
inline const std::string STRING_T = DATA_TYPE_NAME_STRING;
inline const std::string JSON_T = DATA_TYPE_NAME_JSON;
inline const std::string BYTES_T = DATA_TYPE_NAME_BYTES;
inline const std::string BOOLEAN_T = DATA_TYPE_NAME_BOOLEAN;
inline const std::string VIDEO_T = DATA_TYPE_NAME_VIDEO;
}

/// @brief Holds the name and properties of a datatype.
class DataType {
    /// @brief Holds the id of the data type
    std::string value;
    size_t bytes_per_sample = 0;
    bool variable = false;
    DataTypeCode type_code = DataTypeCode::Unknown;

public:
    DataType() = default;

    /// @brief constructs a data type from the provided string.
    explicit DataType(std::string data_type): value(std::move(data_type)) {
        const auto it = TRAITS.find(this->value);
        if (it == TRAITS.end()) return;
        this->bytes_per_sample = it->second.density;
        this->variable = it->second.variable;
        this->type_code = it->second.code;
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
                else if constexpr (std::is_same_v<T, Timestamp>)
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
    [[nodiscard]] const std::string &name() const { return value; }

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

    /// @returns true if samples of the data type have no fixed size.
    [[nodiscard]] bool is_variable() const { return this->variable; }

    /// @returns the wire code of the data type, or Unknown if it has none.
    [[nodiscard]] DataTypeCode code() const { return this->type_code; }

    /// @returns true if the data type is an integer or a floating point number.
    [[nodiscard]] bool is_number() const {
        // The wire codes of the number types are 1 through 10.
        return this->type_code >= DataTypeCode::Uint8 &&
               this->type_code <= DataTypeCode::Float64;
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
    /// @throws std::runtime_error if this data type is not numeric, boolean, timestamp,
    /// or variable, such as UUID or an unknown type.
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
        if (*this == details::TIMESTAMP_T) return telem::cast<Timestamp>(value);
        if (*this == details::BOOLEAN_T) {
            return std::visit(
                []<typename IT>(const IT &arg) -> SampleValue {
                    using T = std::decay_t<IT>;
                    if constexpr (std::is_arithmetic_v<T>)
                        return static_cast<uint8_t>(arg != 0 ? 1 : 0);
                    else if constexpr (std::is_same_v<T, Timestamp>)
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
    /// @throws std::runtime_error if value_type is not numeric, boolean, timestamp,
    /// string, or JSON, or if this data type cannot take the value (see the other
    /// overload).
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
            return this->cast(*static_cast<const Timestamp *>(value));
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

    friend struct std::hash<telem::DataType>;

private:
    struct Traits {
        size_t density;
        bool variable;
        DataTypeCode code;
    };

    inline static const std::unordered_map<std::string, Traits> TRAITS = {
        {details::UINT8_T, {1, false, DataTypeCode::Uint8}},
        {details::UINT16_T, {2, false, DataTypeCode::Uint16}},
        {details::UINT32_T, {4, false, DataTypeCode::Uint32}},
        {details::UINT64_T, {8, false, DataTypeCode::Uint64}},
        {details::INT8_T, {1, false, DataTypeCode::Int8}},
        {details::INT16_T, {2, false, DataTypeCode::Int16}},
        {details::INT32_T, {4, false, DataTypeCode::Int32}},
        {details::INT64_T, {8, false, DataTypeCode::Int64}},
        {details::FLOAT32_T, {4, false, DataTypeCode::Float32}},
        {details::FLOAT64_T, {8, false, DataTypeCode::Float64}},
        {details::TIMESTAMP_T, {8, false, DataTypeCode::Timestamp}},
        {details::UUID_T, {16, false, DataTypeCode::Uuid}},
        {details::STRING_T, {0, true, DataTypeCode::String}},
        {details::BYTES_T, {0, true, DataTypeCode::Bytes}},
        {details::JSON_T, {0, true, DataTypeCode::Json}},
        {details::BOOLEAN_T, {1, false, DataTypeCode::Boolean}},
        {details::VIDEO_T, {0, true, DataTypeCode::Video}},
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
        {std::type_index(typeid(Timestamp)), details::TIMESTAMP_T},
        {std::type_index(typeid(bool)), details::BOOLEAN_T},
    };
};

// Each constant below reads DataType::TRAITS when it starts up, and TRAITS reads the
// names in details. Keep all of them inline and defined above: an inline constant must
// not read a const that each source file builds for itself.

/// @brief identifier for a fixed-size float64 data type in a Synnax cluster.
inline const DataType FLOAT64_T(details::FLOAT64_T);
/// @brief identifier for a fixed-size float32 data type in a Synnax cluster.
inline const DataType FLOAT32_T(details::FLOAT32_T);
/// @brief identifier for a fixed-size int8 data type in a Synnax cluster.
inline const DataType INT8_T(details::INT8_T);
/// @brief identifier for a fixed-size int16 data type in a Synnax cluster.
inline const DataType INT16_T(details::INT16_T);
/// @brief identifier for a fixed-size int32 data type in a Synnax cluster.
inline const DataType INT32_T(details::INT32_T);
/// @brief identifier for a fixed-size int64 data type in a Synnax cluster.
inline const DataType INT64_T(details::INT64_T);
/// @brief identifier for a fixed-size timestamp data type in a Synnax cluster.
inline const DataType TIMESTAMP_T(details::TIMESTAMP_T);
/// @brief identifier for a fixed-size uint8 data type in a Synnax cluster.
inline const DataType UINT8_T(details::UINT8_T);
/// @brief identifier for a fixed-size uint16 data type in a Synnax cluster.
inline const DataType UINT16_T(details::UINT16_T);
/// @brief identifier for a fixed-size uint32 data type in a Synnax cluster.
inline const DataType UINT32_T(details::UINT32_T);
/// @brief identifier for a fixed-size uint64 data type in a Synnax cluster.
inline const DataType UINT64_T(details::UINT64_T);
/// @brief identifier for a fixed-size UUID data type in a Synnax cluster (16
/// bytes).
inline const DataType UUID_T(details::UUID_T);
/// @brief identifier for a uint32-length-prefixed, variable-length string data type
/// in a Synnax cluster. Variable-length data types have reduced performance and
/// restricted use within a Synnax cluster.
inline const DataType STRING_T(details::STRING_T);
/// @brief identifier for a uint32-length-prefixed, stringified JSON data type in a
/// Synnax cluster. Variable-length data types have reduced performance and restricted
/// use within a Synnax cluster.
inline const DataType JSON_T(details::JSON_T);
/// @brief identifier for a uint32-length-prefixed, variable-length bytes data type
/// in a Synnax cluster. Variable-length data types have reduced performance and
/// restricted use within a Synnax cluster.
inline const DataType BYTES_T(details::BYTES_T);
/// @brief identifier for a boolean data type in a Synnax cluster. Samples are a
/// single byte with canonical values 0x00 (false) and 0x01 (true).
inline const DataType BOOLEAN_T(details::BOOLEAN_T);
/// @brief identifier for a uint32-length-prefixed, variable-length encoded video data
/// type in a Synnax cluster. Each sample is one video frame.
inline const DataType VIDEO_T(details::VIDEO_T);
}

template<>
struct std::hash<x::telem::DataType> {
    size_t operator()(const x::telem::DataType &dt) const noexcept {
        return hash<string>()(dt.value);
    }
};
