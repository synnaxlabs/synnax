// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <stdexcept>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/framer/framer.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::framer {
namespace {
constexpr channel::Key F64_KEY = 1;
constexpr channel::Key I32_KEY = 2;

x::telem::Frame two_series() {
    x::telem::Frame fr(2);
    fr.emplace(F64_KEY, x::telem::Series(std::vector<double>{1.5, 2.5}));
    fr.emplace(I32_KEY, x::telem::Series(std::vector<std::int32_t>{7, 8}));
    return fr;
}
}

/// @brief it should decode the frames of a peer that encodes with the channels' types
/// after a decode-only update, whatever the order and repeats of its keys.
TEST(CodecCheck, DecodesPeerFramesAfterDecodeOnlyUpdate) {
    Codec enc({F64_KEY, I32_KEY}, {x::telem::FLOAT64_T, x::telem::INT32_T});
    Codec dec{channel::Client()};
    dec.update_decode_only({I32_KEY, F64_KEY, F64_KEY});
    std::vector<std::uint8_t> buf;
    ASSERT_NIL(enc.encode(two_series(), buf));
    const auto got = ASSERT_NIL_P(dec.decode(buf));
    ASSERT_EQ(got.size(), 2);
    EXPECT_EQ(got.at<double>(F64_KEY, 1), 2.5);
    EXPECT_EQ(got.at<std::int32_t>(I32_KEY, 0), 7);
}

/// @brief it should take no sequence number for a decode-only update with no keys, as
/// the Core takes none for a streamer opened with no keys.
TEST(CodecCheck, EmptyDecodeOnlyUpdateTakesNoSequenceNumber) {
    Codec enc({F64_KEY, I32_KEY}, {x::telem::FLOAT64_T, x::telem::INT32_T});
    Codec dec{channel::Client()};
    dec.update_decode_only({});
    dec.update_decode_only({F64_KEY, I32_KEY});
    std::vector<std::uint8_t> buf;
    ASSERT_NIL(enc.encode(two_series(), buf));
    const auto got = ASSERT_NIL_P(dec.decode(buf));
    EXPECT_EQ(got.at<double>(F64_KEY, 0), 1.5);
}

/// @brief it should throw from encode while the newest state is decode-only.
TEST(CodecCheck, EncodeThrowsOnDecodeOnlyState) {
    Codec c{channel::Client()};
    c.update_decode_only({F64_KEY, I32_KEY});
    std::vector<std::uint8_t> buf;
    EXPECT_THROW(static_cast<void>(c.encode(two_series(), buf)), std::runtime_error);
}
}
