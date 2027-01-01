// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <optional>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/telem/code.h"
#include "x/cpp/telem/data_type.h"

namespace x::telem {
/// @brief it should map each data type to its type code and back.
TEST(DataTypeCodeTest, RoundTrip) {
    const std::vector<std::pair<DataType, std::uint8_t>> codes = {
        {UINT8_T, 1},
        {UINT16_T, 2},
        {UINT32_T, 3},
        {UINT64_T, 4},
        {INT8_T, 5},
        {INT16_T, 6},
        {INT32_T, 7},
        {INT64_T, 8},
        {FLOAT32_T, 9},
        {FLOAT64_T, 10},
        {TIMESTAMP_T, 11},
        {UUID_T, 12},
        {STRING_T, 13},
        {BYTES_T, 14},
        {JSON_T, 15},
        {BOOLEAN_T, 16},
        {VIDEO_T, 17},
    };
    for (const auto &[dt, code]: codes) {
        ASSERT_EQ(static_cast<std::uint8_t>(dt.code()), code);
        ASSERT_EQ(data_type_of(code), dt);
    }
}

/// @brief it should map a type with no code to Unknown, and a code with none to no
/// data type.
TEST(DataTypeCodeTest, Unknown) {
    ASSERT_EQ(DataType().code(), DataTypeCode::Unknown);
    ASSERT_EQ(DataType("int128").code(), DataTypeCode::Unknown);
    ASSERT_EQ(data_type_of(0), std::nullopt);
    ASSERT_EQ(data_type_of(18), std::nullopt);
    ASSERT_EQ(data_type_of(255), std::nullopt);
}
}
