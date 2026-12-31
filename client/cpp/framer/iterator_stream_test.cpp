// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/connection/versions.h"
#include "client/cpp/framer/framer.h"
#include "freighter/cpp/freighter.h"
#include "freighter/cpp/testutil/testutil.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/testutil/testutil.h"

#include "core/pkg/transport/grpc/framer/framer.pb.h"

namespace synnax::framer {
namespace {
using Script = freighter::testutil::
    Script<grpc::framer::IteratorRequest, grpc::framer::IteratorResponse>;

grpc::framer::IteratorResponse ack(const bool ok) {
    grpc::framer::IteratorResponse res;
    res.set_variant(static_cast<std::int32_t>(IteratorResponseVariant::Ack));
    res.set_ack(ok);
    return res;
}

grpc::framer::IteratorResponse data(const std::string &buffer) {
    grpc::framer::IteratorResponse res;
    res.set_variant(static_cast<std::int32_t>(IteratorResponseVariant::Data));
    res.set_buffer(buffer);
    return res;
}

/// @returns a data response of codec that holds a sample of channel 1 and its time on
/// clock 9.
grpc::framer::IteratorResponse clocked(Codec &codec, const std::int64_t at) {
    x::telem::Frame fr(1, x::telem::Series(1.5f));
    fr.series->at(0).clock = 9;
    fr.emplace_time(0, x::telem::Series(x::telem::Timestamp(at)));
    std::vector<std::uint8_t> bytes;
    EXPECT_NIL(codec.encode(fr, bytes, {9}));
    return data(std::string(bytes.begin(), bytes.end()));
}

Client scripted_client(
    const std::shared_ptr<Script> &script,
    std::shared_ptr<const connection::Versions> versions = nullptr
) {
    return {
        nullptr,
        nullptr,
        freighter::testutil::scripted_client(script),
        channel::Client(),
        std::move(versions),
    };
}

const IteratorConfig CONFIG{.channels = {1}};
}

/// @brief it should fail an open with a cancelled canceler.
TEST(IteratorStream, OpenWithCancelledCanceler) {
    const auto script = std::make_shared<Script>();
    const auto client = scripted_client(script);
    const auto canceler = std::make_shared<freighter::Canceler>();
    canceler->cancel();
    ASSERT_OCCURRED_AS_P(client.open_iterator(CONFIG, canceler), x::errors::CANCELLED);
}

/// @brief it should ask for contiguous alignments on the open, the only request that
/// takes them.
TEST(IteratorStream, OpenAsksForContiguousAlignments) {
    const auto script = std::make_shared<Script>();
    script->responses.push_back(ack(true));
    script->responses.push_back(ack(true));
    const auto client = scripted_client(script);
    auto iter = ASSERT_NIL_P(client.open_iterator(CONFIG));
    ASSERT_NIL_P(iter.next());
    ASSERT_EQ(script->requests.size(), 2);
    EXPECT_TRUE(script->requests[0].contiguous());
    EXPECT_FALSE(script->requests[1].contiguous());
}

/// @brief it should return the error that ended the stream from the call and from
/// close.
TEST(IteratorStream, CloseReturnsStreamError) {
    const auto script = std::make_shared<Script>();
    script->responses.push_back(ack(true));
    script->status = x::errors::VALIDATION;
    const auto client = scripted_client(script);
    auto iter = ASSERT_NIL_P(client.open_iterator(CONFIG));
    ASSERT_OCCURRED_AS_P(iter.next(), x::errors::VALIDATION);
    ASSERT_OCCURRED_AS(iter.close(), x::errors::VALIDATION);
}

/// @brief it should stop after a frame that does not decode, so that a later call
/// cannot read the responses to the failed request.
TEST(IteratorStream, StopsAfterFrameThatDoesNotDecode) {
    const auto script = std::make_shared<Script>();
    script->responses.push_back(ack(true));
    script->responses.push_back(data(std::string("\x01\x02", 2)));
    script->responses.push_back(ack(true));
    const auto client = scripted_client(script);
    auto iter = ASSERT_NIL_P(client.open_iterator(CONFIG));
    ASSERT_OCCURRED_AS_P(iter.next(), x::errors::DECODE);
    const auto sent = script->requests.size();
    ASSERT_OCCURRED_AS_P(iter.next(), x::errors::DECODE);
    EXPECT_EQ(script->requests.size(), sent);
    EXPECT_TRUE(iter.value.empty());
    ASSERT_OCCURRED_AS(iter.close(), x::errors::DECODE);
}

/// @brief it should name both versions in the error for a frame that does not decode.
TEST(IteratorStream, AddsVersionsToAFrameThatDoesNotDecode) {
    const auto script = std::make_shared<Script>();
    script->responses.push_back(ack(true));
    script->responses.push_back(data("\xFF"));
    script->responses.push_back(ack(true));
    const auto versions = std::make_shared<connection::Versions>("0.63.0");
    versions->set_core("0.61.2");
    const auto client = scripted_client(script, versions);
    auto iter = ASSERT_NIL_P(client.open_iterator(CONFIG));
    const auto [_, err] = iter.next();
    ASSERT_TRUE(err.matches(x::errors::DECODE)) << err.message();
    ASSERT_TRUE(
        err.data().ends_with("(the Core is at 0.61.2 and this client is at 0.63.0)")
    ) << err.data();
}

/// @brief it should keep the time of the clock that the read does not name from each
/// response.
TEST(IteratorStream, KeepsTheTimesOfAClockThatItDoesNotName) {
    const auto script = std::make_shared<Script>();
    script->responses.push_back(ack(true));
    Codec codec({1}, {x::telem::FLOAT32_T});
    script->responses.push_back(clocked(codec, 5));
    script->responses.push_back(clocked(codec, 6));
    script->responses.push_back(ack(true));
    const auto client = scripted_client(script);
    auto iter = ASSERT_NIL_P(client.open_iterator(CONFIG));
    ASSERT_TRUE(ASSERT_NIL_P(iter.next()));
    EXPECT_EQ(*iter.value.channels, (std::vector<std::uint32_t>{1, 1}));
    ASSERT_NE(iter.value.times, nullptr);
    ASSERT_EQ(iter.value.times->size(), 2);
    EXPECT_EQ(iter.value.times->at(0).series.at<std::int64_t>(0), 5);
    EXPECT_EQ(iter.value.times->at(1).series.at<std::int64_t>(0), 6);
}
}
