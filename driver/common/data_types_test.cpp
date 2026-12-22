// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <unordered_map>
#include <vector>

#include "gtest/gtest.h"

#include "driver/common/data_types.h"

namespace driver::common {
namespace {
using Types = std::unordered_map<synnax::channel::Key, x::telem::DataType>;

synnax::channel::Channel typed_channel(
    const synnax::channel::Key key,
    const x::telem::DataType &data_type,
    const bool is_index = false
) {
    synnax::channel::Channel ch;
    ch.key = key;
    ch.data_type = data_type;
    ch.is_index = is_index;
    return ch;
}
}

/// @brief it should name the type of each channel of the writer.
TEST(NameDataTypes, NamesTheTypeOfEachChannel) {
    synnax::framer::WriterConfig cfg{.channels = {1, 2}};
    name_data_types(
        cfg,
        {typed_channel(1, x::telem::FLOAT32_T), typed_channel(2, x::telem::UINT8_T)}
    );
    EXPECT_EQ(
        cfg.data_types,
        (Types{{1, x::telem::FLOAT32_T}, {2, x::telem::UINT8_T}})
    );
}

/// @brief it should keep a type that the config already names.
TEST(NameDataTypes, KeepsANamedType) {
    synnax::framer::WriterConfig cfg{
        .channels = {1},
        .data_types = {{1, x::telem::INT16_T}},
    };
    name_data_types(cfg, {typed_channel(1, x::telem::FLOAT32_T)});
    EXPECT_EQ(cfg.data_types, (Types{{1, x::telem::INT16_T}}));
}

/// @brief it should not name the type of an index channel.
TEST(NameDataTypes, SkipsAnIndex) {
    synnax::framer::WriterConfig cfg{.channels = {1, 2}};
    name_data_types(
        cfg,
        {typed_channel(1, x::telem::TIMESTAMP_T, true),
         typed_channel(2, x::telem::FLOAT64_T)}
    );
    EXPECT_EQ(cfg.data_types, (Types{{2, x::telem::FLOAT64_T}}));
}

/// @brief it should not name a channel that the writer does not open.
TEST(NameDataTypes, SkipsAChannelNotInTheConfig) {
    synnax::framer::WriterConfig cfg{.channels = {1}};
    name_data_types(
        cfg,
        {typed_channel(1, x::telem::FLOAT32_T), typed_channel(3, x::telem::FLOAT64_T)}
    );
    EXPECT_EQ(cfg.data_types, (Types{{1, x::telem::FLOAT32_T}}));
}
}
