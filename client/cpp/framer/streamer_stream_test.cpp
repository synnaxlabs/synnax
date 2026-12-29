// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <deque>
#include <future>
#include <memory>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/connection/checked.h"
#include "client/cpp/framer/framer.h"
#include "client/cpp/testutil/pipe.h"
#include "client/cpp/testutil/testutil.h"
#include "freighter/cpp/freighter.h"
#include "freighter/cpp/testutil/testutil.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/uptime.h"
#include "x/cpp/testutil/testutil.h"

#include "core/pkg/api/channel/pb/channel.pb.h"
#include "core/pkg/transport/grpc/channel/channel.pb.h"
#include "core/pkg/transport/grpc/framer/framer.pb.h"

namespace synnax::framer {
namespace {
using Response = grpc::framer::StreamerResponse;
using Script = freighter::testutil::Script<grpc::framer::StreamerRequest, Response>;

/// @returns a script that answers the open, and then sends responses.
std::shared_ptr<Script> script_of(std::deque<Response> responses) {
    responses.emplace_front();
    return std::make_shared<Script>(Script{.responses = std::move(responses)});
}

/// @returns a client whose one streamer plays script.
Client scripted_client(
    const std::shared_ptr<Script> &script,
    channel::Client channels = channel::Client(),
    std::shared_ptr<const connection::Versions> versions = nullptr
) {
    return {
        freighter::testutil::scripted_client(script),
        nullptr,
        nullptr,
        std::move(channels),
        std::move(versions)
    };
}

/// @returns the response that marks frames that the streamer missed.
Response missed_marker() {
    Response res;
    res.set_missed(true);
    return res;
}

/// @returns a response that holds the encoded frame of the given bytes.
Response encoded(const std::vector<std::uint8_t> &bytes) {
    Response res;
    res.set_buffer(bytes.data(), bytes.size());
    return res;
}

/// @returns the responses that hold the frames of a stream of channel 1, whose times
/// are on clock 9.
std::deque<Response> clocked(const std::vector<x::telem::Frame> &frames) {
    Codec codec({1}, {x::telem::FLOAT32_T});
    std::deque<Response> responses;
    for (const auto &fr: frames) {
        std::vector<std::uint8_t> bytes;
        EXPECT_NIL(codec.encode(fr, bytes, {9}));
        responses.push_back(encoded(bytes));
    }
    return responses;
}

/// @returns the responses that hold one sample of channel 1 each, sent at the given
/// uptimes of the Core.
std::deque<Response> sent_at(const std::vector<x::telem::TimeSpan> &times) {
    Codec codec({1}, {x::telem::FLOAT32_T});
    const x::telem::Frame fr(1, x::telem::Series(std::vector<float>{1}));
    std::deque<Response> responses;
    for (const auto time: times) {
        std::vector<std::uint8_t> bytes;
        EXPECT_NIL(codec.encode(fr, bytes));
        responses.push_back(encoded(bytes));
        responses.back().set_sent(time.nanoseconds());
    }
    return responses;
}

/// @brief the first frame of the second state of a codec, as the Core sends it after a
/// key change: it declares its types and holds one float32 sample.
const std::vector<std::uint8_t> FIRST_FRAME_OF_STATE_2 =
    {0xBF, 0x02, 0, 0, 0, 0x01, 0x09, 0x01, 0, 0, 0, 0, 0, 0x80, 0x3F};

const channel::Channel CHANNEL{.key = 1, .data_type = x::telem::FLOAT32_T};

/// @returns a series of n stamps on clock 9 that starts at sample in domain.
x::telem::Series
stamps(const std::uint32_t domain, const std::uint32_t sample, const int n = 2) {
    x::telem::Series s(x::telem::TIMESTAMP_T, n);
    for (int i = 0; i < n; i++)
        s.write(x::telem::Timestamp(100 * domain + sample + i));
    s.clock = 9;
    s.alignment = x::telem::Alignment(domain, sample);
    return s;
}

/// @returns a series of n samples on clock 9 that starts at sample in domain.
x::telem::Series
samples(const std::uint32_t domain, const std::uint32_t sample, const int n = 2) {
    x::telem::Series s(std::vector<float>(n, 1.0f));
    s.clock = 9;
    s.alignment = x::telem::Alignment(domain, sample);
    return s;
}

/// @returns the versions of a client at 0.63.0 that a Core at 0.61.2 answers.
std::shared_ptr<connection::Versions> skewed_versions() {
    auto versions = std::make_shared<connection::Versions>("0.63.0");
    versions->set_core("0.61.2");
    return versions;
}

constexpr auto SKEW = "the Core is at 0.61.2 and this client is at 0.63.0";
}

/// @brief it should decode the first frame of a state that comes after a missed marker.
TEST(StreamerStream, DecodesFirstFrameAfterMissedMarker) {
    const auto client = scripted_client(
        script_of({missed_marker(), encoded(FIRST_FRAME_OF_STATE_2)}),
        channel::Client(channel_retrieve({CHANNEL}), nullptr)
    );
    int missed = 0;
    auto streamer = ASSERT_NIL_P(client.open_streamer(
        StreamerConfig{.channels = {1}, .on_missed = [&missed] { ++missed; }}
    ));
    ASSERT_NIL(streamer.set_channels({1}));
    ASSERT_NIL_P(streamer.read());
    ASSERT_EQ(missed, 1);
    const auto frame = ASSERT_NIL_P(streamer.read());
    ASSERT_EQ(frame.size(), 1);
}

/// @brief it should retrieve no channels at the open, since it only decodes, and
/// retrieve and request the channels of each set_channels call.
TEST(StreamerStream, RetrievesChannelsOnlyOnSetChannels) {
    const auto retrieve = channel_retrieve({CHANNEL});
    const auto script = script_of({});
    const auto client = scripted_client(script, channel::Client(retrieve, nullptr));
    auto streamer = ASSERT_NIL_P(client.open_streamer(StreamerConfig{.channels = {2}}));
    ASSERT_EQ(retrieve->requests.size(), 0);
    ASSERT_NIL(streamer.set_channels({1}));
    ASSERT_EQ(retrieve->requests.size(), 1);
    ASSERT_EQ(script->requests.size(), 2);
    const auto &keys = script->requests.at(1).keys();
    EXPECT_EQ(std::vector(keys.begin(), keys.end()), (std::vector<std::uint32_t>{1}));
}

/// @brief it should return the error that the stream ends with after the frames in
/// flight at close, and no error when it ends with EOF.
TEST(StreamerStream, CloseReturnsErrorAfterInFlightFrames) {
    const auto close_with = [](const x::errors::Error &status) {
        const auto script = script_of({Response(), Response()});
        script->status = status;
        const auto client = scripted_client(script);
        const auto streamer = ASSERT_NIL_P(client.open_streamer(StreamerConfig{}));
        return streamer.close();
    };
    ASSERT_OCCURRED_AS(close_with(x::errors::VALIDATION), x::errors::VALIDATION);
    ASSERT_NIL(close_with(freighter::ERR_EOF));
}

/// @brief it should call on_missed only for a missed marker, return an empty frame for
/// it, and then return the error that ended the stream.
TEST(StreamerStream, ReadCallsOnMissed) {
    const auto script = script_of({missed_marker(), Response()});
    const auto client = scripted_client(script);
    int missed = 0;
    auto streamer = ASSERT_NIL_P(
        client.open_streamer(StreamerConfig{.on_missed = [&missed] { ++missed; }})
    );
    const auto frame = ASSERT_NIL_P(streamer.read());
    ASSERT_TRUE(script->requests.at(0).missed_requested());
    ASSERT_TRUE(frame.empty());
    ASSERT_EQ(missed, 1);
    ASSERT_NIL_P(streamer.read());
    ASSERT_OCCURRED_AS_P(streamer.read(), freighter::ERR_EOF);
    ASSERT_EQ(missed, 1);
}

/// @brief it should open the streamer stream with the canceler, so a cancelled
/// canceler fails the open.
TEST(StreamerStream, OpensStreamWithCanceler) {
    const auto client = scripted_client(script_of({}));
    const auto canceler = std::make_shared<freighter::Canceler>();
    canceler->cancel();
    ASSERT_OCCURRED_AS_P(
        client.open_streamer(StreamerConfig{}, canceler),
        x::errors::CANCELLED
    );
}

/// @brief it should end a streamer open that waits on a Core that does not answer once
/// its canceler cancels.
TEST(StreamerStream, CancelsOpenToSilentCore) {
    CorePipe pipe(test_client_config().port);
    pipe.hold();
    const auto client = unauthenticated_framer_client(pipe.port);
    const auto canceler = std::make_shared<freighter::Canceler>();
    auto opened = std::async(std::launch::async, [&] {
        return client.open_streamer(StreamerConfig{}, canceler);
    });
    ASSERT_EVENTUALLY_TRUE(pipe.held() > 0);
    canceler->cancel();
    ASSERT_OCCURRED_AS_P(opened.get(), x::errors::CANCELLED);
}

/// @brief it should open a streamer on a channel from another version, since the open
/// retrieves no channels, and fail set_channels with a DECODE error that names both
/// versions when the Core sends a channel this client does not know.
TEST(StreamerStream, SetChannelsFailsOnAChannelFromAnotherVersion) {
    ::api::channel::pb::RetrieveResponse unknown;
    auto *ch = unknown.add_channels();
    ch->set_key(1);
    ch->set_data_type("float32");
    ch->set_concurrency(static_cast<::x::control::pb::Concurrency>(99));
    const auto versions = skewed_versions();
    const auto client = scripted_client(
        script_of({}),
        channel::Client(
            std::make_shared<connection::Checked<
                grpc::channel::RetrieveRequest,
                ::api::channel::pb::RetrieveResponse>>(
                std::make_unique<ChannelRetrieve>(unknown, x::errors::NIL),
                versions
            ),
            nullptr
        ),
        versions
    );
    auto streamer = ASSERT_NIL_P(client.open_streamer(StreamerConfig{.channels = {1}}));
    const auto err = streamer.set_channels({1});
    ASSERT_TRUE(err.matches(x::errors::DECODE)) << err.message();
    ASSERT_TRUE(err.data().ends_with(std::string(SKEW) + ")")) << err.data();
}

/// @brief it should return a DECODE error that names both versions for a frame that
/// does not decode.
TEST(StreamerStream, ReadAddsVersionsToAFrameThatDoesNotDecode) {
    const auto client = scripted_client(
        script_of({encoded({0xFF})}),
        channel::Client(),
        skewed_versions()
    );
    auto streamer = ASSERT_NIL_P(client.open_streamer(StreamerConfig{.channels = {1}}));
    const auto [_, err] = streamer.read();
    ASSERT_TRUE(err.matches(x::errors::DECODE)) << err.message();
    ASSERT_TRUE(err.data().ends_with(std::string(SKEW) + ")")) << err.data();
}

/// @brief it should keep the time of a clock that the streamer does not name.
TEST(StreamerStream, KeepsTheTimeOfAClockThatItDoesNotName) {
    std::vector<x::telem::Frame> frames(1);
    frames[0].emplace(1, samples(0, 5, 1));
    frames[0].emplace_time(0, stamps(0, 5, 1));
    const auto client = scripted_client(script_of(clocked(frames)));
    auto streamer = ASSERT_NIL_P(client.open_streamer(StreamerConfig{.channels = {1}}));
    const auto frame = ASSERT_NIL_P(streamer.read());
    EXPECT_EQ(*frame.channels, (std::vector<std::uint32_t>{1}));
    ASSERT_NE(frame.times, nullptr);
    ASSERT_EQ(frame.times->size(), 1);
    EXPECT_EQ(frame.times->at(0).series.clock, 9);
    EXPECT_EQ(frame.times->at(0).series.at<std::int64_t>(0), 5);
}

/// @brief it should give no sample for stamps that match no sample, and give the
/// samples of a later frame their own stamps.
TEST(StreamerStream, GivesNoSampleForStampsWithNoSample) {
    std::vector<x::telem::Frame> frames(3);
    frames[0].emplace(1, samples(1, 4));
    frames[0].emplace_time(0, stamps(1, 4));
    // The Core can owe stamps for samples that the streamer never got.
    frames[1].emplace_time(0, stamps(1, 0));
    frames[2].emplace(1, samples(1, 6));
    frames[2].emplace_time(0, stamps(1, 6));
    const auto client = scripted_client(script_of(clocked(frames)));
    auto streamer = ASSERT_NIL_P(client.open_streamer(StreamerConfig{.channels = {1}}));
    ASSERT_NIL_P(streamer.read());
    const auto lone = ASSERT_NIL_P(streamer.read());
    EXPECT_EQ(lone.size(), 0);
    const auto later = ASSERT_NIL_P(streamer.read());
    EXPECT_EQ(*later.channels, (std::vector<std::uint32_t>{1}));
    ASSERT_NE(later.times, nullptr);
    ASSERT_EQ(later.times->size(), 1);
    const auto &time = later.times->at(0).series;
    EXPECT_EQ(time.alignment, x::telem::Alignment(1, 6));
    EXPECT_EQ(time.at<std::int64_t>(0), 106);
    EXPECT_EQ(time.at<std::int64_t>(1), 107);
}

/// @brief it should count the event time of each series back from the read by the age
/// that the Core sent, and leave it unknown when the Core sent none.
TEST(StreamerStream, GivesEachSeriesTheTimeOfItsEvent) {
    x::telem::Frame fr(3);
    for (const channel::Key key: {1, 2, 3})
        fr.emplace(key, x::telem::Series(std::vector<float>{1}));
    Codec codec({1, 2, 3}, std::vector(3, x::telem::FLOAT32_T));
    std::vector<std::uint8_t> bytes;
    ASSERT_NIL(codec.encode(fr, bytes));
    auto aged = encoded(bytes);
    ASSERT_NIL(codec.encode(fr, bytes));
    const auto ageless = encoded(bytes);
    aged.set_sent(1);
    (*aged.mutable_ages())[2] = (7 * x::telem::SECOND).nanoseconds();
    (*aged.mutable_ages())[3] = -1;
    const auto client = scripted_client(script_of({aged, ageless}));
    auto streamer = ASSERT_NIL_P(
        client.open_streamer(StreamerConfig{.channels = {1, 2, 3}})
    );

    const auto before = x::telem::uptime();
    const auto first = ASSERT_NIL_P(streamer.read());
    const auto after = x::telem::uptime();
    // A later uptime can be slightly lower.
    const auto slack = x::telem::SECOND;
    const auto fresh = first.series->at(0).event_time;
    EXPECT_GE(fresh, before - slack);
    EXPECT_LE(fresh, after + slack);
    EXPECT_EQ(first.series->at(1).event_time, fresh - 7 * x::telem::SECOND);
    EXPECT_EQ(first.series->at(2).event_time, x::telem::TimeSpan(0));

    const auto second = ASSERT_NIL_P(streamer.read());
    for (const auto &series: *second.series)
        EXPECT_EQ(series.event_time, x::telem::TimeSpan(0));
    ASSERT_NIL(streamer.close());
}

/// @brief it should ask the Core for an echo when a frame looks late, and count the
/// delay that the echo proves.
TEST(StreamerStream, CountsTheDelayOfTheLink) {
    Response opened, echo;
    opened.set_answers_echoes(true);
    opened.set_sent((100 * x::telem::SECOND).nanoseconds());
    echo.set_echo(true);
    echo.set_sent((100 * x::telem::SECOND).nanoseconds());
    const auto script = std::make_shared<Script>(
        Script{.responses = {opened, sent_at({90 * x::telem::SECOND}).front(), echo}}
    );
    const auto client = scripted_client(script);
    auto streamer = ASSERT_NIL_P(client.open_streamer(StreamerConfig{.channels = {1}}));
    const auto before = x::telem::uptime();
    const auto fr = ASSERT_NIL_P(streamer.read());
    EXPECT_NEAR(
        (before - fr.series->at(0).event_time).seconds(),
        (10 * x::telem::SECOND).seconds(),
        5
    );
    ASSERT_EQ(script->requests.size(), 2);
    EXPECT_TRUE(script->requests[1].echo_requested());
    ASSERT_NIL(streamer.close());
}

/// @brief it should send no echo request to a Core that does not answer them, since an
/// older Core reads one as a request for no channels.
TEST(StreamerStream, AsksNoEchoOfAnOlderCore) {
    const auto script = script_of(
        sent_at({100 * x::telem::SECOND, 90 * x::telem::SECOND})
    );
    const auto client = scripted_client(script);
    auto streamer = ASSERT_NIL_P(client.open_streamer(StreamerConfig{.channels = {1}}));
    for (int i = 0; i < 2; i++) {
        const auto before = x::telem::uptime();
        const auto fr = ASSERT_NIL_P(streamer.read());
        // A later uptime can be slightly lower.
        EXPECT_GE(fr.series->at(0).event_time, before - x::telem::SECOND);
    }
    EXPECT_EQ(script->requests.size(), 1);
    ASSERT_NIL(streamer.close());
}

/// @brief it should send nothing after close_send, since a stream takes no send after
/// that.
TEST(StreamerStream, SendsNothingAfterCloseSend) {
    Response opened, late, echo;
    opened.set_answers_echoes(true);
    opened.set_sent((100 * x::telem::SECOND).nanoseconds());
    late.set_sent((90 * x::telem::SECOND).nanoseconds());
    echo.set_echo(true);
    echo.set_sent((100 * x::telem::SECOND).nanoseconds());
    const auto script = std::make_shared<Script>(
        Script{.responses = {opened, late, echo}}
    );
    const auto client = scripted_client(script);
    auto streamer = ASSERT_NIL_P(client.open_streamer(StreamerConfig{}));
    streamer.close_send();
    ASSERT_NIL_P(streamer.read());
    ASSERT_OCCURRED_AS(streamer.set_channels({}), freighter::STREAM_CLOSED);
    EXPECT_EQ(script->requests.size(), 1);
    ASSERT_NIL(streamer.close());
}
}
