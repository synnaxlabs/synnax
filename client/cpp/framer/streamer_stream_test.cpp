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
#include <map>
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

/// @returns the unit key that request names for each channel.
std::map<std::uint32_t, std::uint32_t>
unit_keys_of(const grpc::framer::StreamerRequest &request) {
    const auto &keys = request.units().keys();
    return {keys.begin(), keys.end()};
}

/// @brief it should ask the Core for the unit of each channel that the config names, by
/// its key, key 0 included, or by its text when it has no key.
TEST(StreamerStream, RequestsTheUnitsOfTheConfig) {
    const auto script = script_of({});
    const auto client = scripted_client(script);
    auto streamer = ASSERT_NIL_P(client.open_streamer(
        StreamerConfig{
            .channels = {1, 2, 3},
            .units = {
                {1, {.key = 4, .text = "psi"}},
                {2, {.key = 0, .text = "V"}},
                {3, {.key = x::unit::NAMED_KEY, .text = "bar"}},
            },
        }
    ));
    EXPECT_EQ(
        unit_keys_of(script->requests.at(0)),
        (std::map<std::uint32_t, std::uint32_t>{{1, 4}, {2, 0}})
    );
    const auto &texts = script->requests.at(0).units().texts();
    EXPECT_EQ(
        (std::map<std::uint32_t, std::string>{texts.begin(), texts.end()}),
        (std::map<std::uint32_t, std::string>{{3, "bar"}})
    );
}

/// @brief it should ask for no unit when the config names none, so the Core gives each
/// channel in the unit it has now.
TEST(StreamerStream, RequestsNoUnitsWhenTheConfigNamesNone) {
    const auto script = script_of({});
    const auto client = scripted_client(script);
    auto streamer = ASSERT_NIL_P(client.open_streamer(StreamerConfig{.channels = {1}}));
    EXPECT_FALSE(script->requests.at(0).has_units());
}

/// @brief it should keep the unit of a channel that stays, take the unit that
/// set_channels names, and drop the unit of a channel that goes.
TEST(StreamerStream, SetChannelsKeepsTheUnitOfAChannelThatStays) {
    const auto keys_after = [](const Units &units) {
        const auto script = script_of({});
        const auto client = scripted_client(
            script,
            channel::Client(channel_retrieve({CHANNEL}), nullptr)
        );
        auto streamer = ASSERT_NIL_P(client.open_streamer(
            StreamerConfig{
                .channels = {1, 2},
                .units = {{1, {.key = 4, .text = "psi"}}, {2, {.key = 5, .text = "V"}}},
            }
        ));
        EXPECT_NIL(streamer.set_channels({1}, units));
        return unit_keys_of(script->requests.at(1));
    };
    using Keys = std::map<std::uint32_t, std::uint32_t>;
    EXPECT_EQ(keys_after({}), (Keys{{1, 4}}));
    EXPECT_EQ(keys_after({{1, {.key = 6, .text = "bar"}}}), (Keys{{1, 6}}));
}

/// @brief it should ignore the unit of a channel that is not in the set.
TEST(StreamerConfigTest, SetChannelsIgnoresTheUnitOfAnotherChannel) {
    StreamerConfig config{.channels = {1}};
    config.set_channels({2}, {{3, {.key = 1, .text = "psi"}}});
    EXPECT_EQ(config.channels, (std::vector<channel::Key>{2}));
    EXPECT_TRUE(config.units.empty());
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
}
