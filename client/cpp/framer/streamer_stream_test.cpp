// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <future>
#include <memory>
#include <string>
#include <utility>

#include "gtest/gtest.h"

#include "client/cpp/connection/checked.h"
#include "client/cpp/framer/framer.h"
#include "client/cpp/testutil/pipe.h"
#include "client/cpp/testutil/testutil.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/testutil/testutil.h"

#include "core/pkg/api/channel/pb/channel.pb.h"
#include "core/pkg/transport/grpc/framer/framer.pb.h"

namespace synnax::framer {
namespace {
/// @brief a streamer stream that answers the open, sends the given number of frames,
/// and then ends with the given status.
class FramesThenEndStream final : public StreamerStream {
    x::errors::Error status;
    int frames;
    bool answered = false;

public:
    FramesThenEndStream(const int frames, const x::errors::Error &status):
        status(status), frames(frames) {}

    std::pair<grpc::framer::StreamerResponse, x::errors::Error> receive() override {
        if (!this->answered) {
            this->answered = true;
            return {grpc::framer::StreamerResponse(), x::errors::NIL};
        }
        if (this->frames > 0) {
            --this->frames;
            return {grpc::framer::StreamerResponse(), x::errors::NIL};
        }
        return {grpc::framer::StreamerResponse(), this->status};
    }

    x::errors::Error send(grpc::framer::StreamerRequest &) const override {
        return x::errors::NIL;
    }

    void close_send() override {}

    void cancel() override {}

    bool read(grpc::framer::StreamerResponse &) override { return false; }
};

/// @brief a streamer transport that opens FramesThenEndStream streams.
class FramesThenEndClient final : public StreamerClient {
    int frames;
    x::errors::Error status;

public:
    FramesThenEndClient(const int frames, const x::errors::Error &status):
        frames(frames), status(status) {}

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<std::unique_ptr<StreamerStream>, x::errors::Error>
    stream(const std::string &) override {
        return {
            std::make_unique<FramesThenEndStream>(this->frames, this->status),
            x::errors::NIL
        };
    }
};

Client frames_then_end_client(const int frames, const x::errors::Error &status) {
    return {
        std::make_unique<FramesThenEndClient>(frames, status),
        nullptr,
        nullptr,
        channel::Client()
    };
}

/// @brief answers the open, then sends a missed marker and one frame. Records whether
/// the open request asked for missed markers.
class MissedThenFrameStream final : public StreamerStream {
    int received = 0;
    std::shared_ptr<bool> requested;

public:
    explicit MissedThenFrameStream(std::shared_ptr<bool> requested):
        requested(std::move(requested)) {}

    std::pair<grpc::framer::StreamerResponse, x::errors::Error> receive() override {
        grpc::framer::StreamerResponse res;
        if (this->received++ == 1) res.set_missed(true);
        return {res, x::errors::NIL};
    }

    x::errors::Error send(grpc::framer::StreamerRequest &req) const override {
        *this->requested = req.missed_requested();
        return x::errors::NIL;
    }

    void close_send() override {}

    void cancel() override {}

    bool read(grpc::framer::StreamerResponse &) override { return false; }
};

/// @returns a proto frame that holds channel 1, timed by clock 9, and the series of
/// clock 9.
x::telem::pb::Frame clocked_frame(const std::int64_t at) {
    x::telem::Frame fr(2);
    auto data = x::telem::Series(1.5f);
    data.clock = 9;
    auto time = x::telem::Series(x::telem::Timestamp(at));
    time.clock = 9;
    fr.emplace(1, std::move(data));
    fr.emplace(9, std::move(time));
    return fr.to_proto();
}

/// @brief answers the open, then sends one proto frame of clocked_frame.
class ProtoFrameStream final : public StreamerStream {
    bool answered = false;

public:
    std::pair<grpc::framer::StreamerResponse, x::errors::Error> receive() override {
        grpc::framer::StreamerResponse res;
        if (this->answered) *res.mutable_frame() = clocked_frame(5);
        this->answered = true;
        return {res, x::errors::NIL};
    }

    x::errors::Error send(grpc::framer::StreamerRequest &) const override {
        return x::errors::NIL;
    }

    void close_send() override {}

    void cancel() override {}

    bool read(grpc::framer::StreamerResponse &) override { return false; }
};

class ProtoFrameClient final : public StreamerClient {
public:
    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<std::unique_ptr<StreamerStream>, x::errors::Error>
    stream(const std::string &) override {
        return {std::make_unique<ProtoFrameStream>(), x::errors::NIL};
    }
};

class MissedThenFrameClient final : public StreamerClient {
    std::shared_ptr<bool> requested;

public:
    explicit MissedThenFrameClient(std::shared_ptr<bool> requested):
        requested(std::move(requested)) {}

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<std::unique_ptr<StreamerStream>, x::errors::Error>
    stream(const std::string &) override {
        return {
            std::make_unique<MissedThenFrameStream>(this->requested),
            x::errors::NIL
        };
    }
};
}

namespace {
/// @brief a channel transport that returns one float32 channel with key 1.
class OneChannelRetrieve final : public channel::RetrieveClient {
public:
    /// @brief the number of retrieve requests the transport received.
    int calls = 0;

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<::api::channel::pb::RetrieveResponse, x::errors::Error> send_with(
        const std::string &,
        grpc::channel::RetrieveRequest &,
        const freighter::SendOptions &
    ) override {
        ++this->calls;
        ::api::channel::pb::RetrieveResponse res;
        auto *ch = res.add_channels();
        ch->set_key(1);
        ch->set_name("one");
        ch->set_data_type("float32");
        ch->set_virtual_(true);
        ch->set_concurrency(::x::control::pb::CONCURRENCY_SHARED);
        return {res, x::errors::NIL};
    }
};

std::string hex_bytes(const std::string &h) {
    std::string out;
    for (std::size_t i = 0; i + 1 < h.size(); i += 2)
        out.push_back(static_cast<char>(std::stoi(h.substr(i, 2), nullptr, 16)));
    return out;
}

/// @brief replays the responses a Core sends over gRPC: the open ack, a missed marker
/// after a key change, and then the first frame of state 2, which declares its types
/// and holds one float32 sample.
class KeyChangeThenMissedStream final : public StreamerStream {
    int received = 0;

public:
    std::pair<grpc::framer::StreamerResponse, x::errors::Error> receive() override {
        grpc::framer::StreamerResponse res;
        switch (this->received++) {
            case 0:
                break;
            case 1:
                res.set_missed(true);
                break;
            default:
                res.set_buffer(hex_bytes("BF020000000109010000000000803F"));
        }
        return {res, x::errors::NIL};
    }

    bool read(grpc::framer::StreamerResponse &) override { return false; }

    x::errors::Error send(grpc::framer::StreamerRequest &) const override {
        return x::errors::NIL;
    }

    void close_send() override {}

    void cancel() override {}
};

class KeyChangeThenMissedClient final : public StreamerClient {
public:
    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<std::unique_ptr<StreamerStream>, x::errors::Error>
    stream(const std::string &) override {
        return {std::make_unique<KeyChangeThenMissedStream>(), x::errors::NIL};
    }
};

/// @brief a channel transport that returns a channel whose concurrency is a value this
/// client does not know, as a Core at another version can send.
class UnknownConcurrencyRetrieve final : public channel::RetrieveClient {
public:
    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<::api::channel::pb::RetrieveResponse, x::errors::Error> send_with(
        const std::string &,
        grpc::channel::RetrieveRequest &,
        const freighter::SendOptions &
    ) override {
        ::api::channel::pb::RetrieveResponse res;
        auto *ch = res.add_channels();
        ch->set_key(1);
        ch->set_name("one");
        ch->set_data_type("float32");
        ch->set_virtual_(true);
        ch->set_concurrency(static_cast<::x::control::pb::Concurrency>(99));
        return {res, x::errors::NIL};
    }
};

/// @brief answers the open, and then sends a frame that does not decode.
class BadFrameStream final : public StreamerStream {
    bool answered = false;

public:
    std::pair<grpc::framer::StreamerResponse, x::errors::Error> receive() override {
        grpc::framer::StreamerResponse res;
        if (this->answered) res.set_buffer(hex_bytes("FF"));
        this->answered = true;
        return {res, x::errors::NIL};
    }

    x::errors::Error send(grpc::framer::StreamerRequest &) const override {
        return x::errors::NIL;
    }

    void close_send() override {}

    void cancel() override {}
    bool read(grpc::framer::StreamerResponse &) override { return false; }
};

class BadFrameClient final : public StreamerClient {
public:
    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<std::unique_ptr<StreamerStream>, x::errors::Error>
    stream(const std::string &) override {
        return {std::make_unique<BadFrameStream>(), x::errors::NIL};
    }
};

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
    const Client client{
        std::make_unique<KeyChangeThenMissedClient>(),
        nullptr,
        nullptr,
        channel::Client(std::make_shared<OneChannelRetrieve>(), nullptr)
    };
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
/// retrieve the channels of each set_channels call.
TEST(StreamerStream, RetrievesChannelsOnlyOnSetChannels) {
    const auto retrieve = std::make_shared<OneChannelRetrieve>();
    const Client client{
        std::make_unique<FramesThenEndClient>(0, freighter::ERR_EOF),
        nullptr,
        nullptr,
        channel::Client(retrieve, nullptr)
    };
    auto streamer = ASSERT_NIL_P(client.open_streamer(StreamerConfig{.channels = {1}}));
    ASSERT_EQ(retrieve->calls, 0);
    ASSERT_NIL(streamer.set_channels({1}));
    ASSERT_EQ(retrieve->calls, 1);
}

/// @brief it should return the error the stream ends with when frames are still in
/// flight at close.
TEST(StreamerStream, CloseReturnsErrorAfterInFlightFrames) {
    const auto client = frames_then_end_client(2, x::errors::VALIDATION);
    const auto streamer = ASSERT_NIL_P(client.open_streamer(StreamerConfig{}));
    ASSERT_OCCURRED_AS(streamer.close(), x::errors::VALIDATION);
}

/// @brief it should return no error when the stream ends with EOF after in-flight
/// frames.
TEST(StreamerStream, CloseIgnoresEOFAfterInFlightFrames) {
    const auto client = frames_then_end_client(2, freighter::ERR_EOF);
    const auto streamer = ASSERT_NIL_P(client.open_streamer(StreamerConfig{}));
    ASSERT_NIL(streamer.close());
}

/// @brief it should call on_missed for a missed marker and return an empty frame.
TEST(StreamerStream, ReadCallsOnMissed) {
    const auto requested = std::make_shared<bool>(false);
    const Client client{
        std::make_unique<MissedThenFrameClient>(requested),
        nullptr,
        nullptr,
        channel::Client()
    };
    int missed = 0;
    auto streamer = ASSERT_NIL_P(
        client.open_streamer(StreamerConfig{.on_missed = [&missed] { ++missed; }})
    );
    const auto frame = ASSERT_NIL_P(streamer.read());
    ASSERT_TRUE(*requested);
    ASSERT_TRUE(frame.empty());
    ASSERT_EQ(missed, 1);
}

/// @brief it should open the streamer stream with the canceler, so a cancelled
/// canceler fails the open.
TEST(StreamerStream, OpensStreamWithCanceler) {
    const auto client = frames_then_end_client(0, freighter::ERR_EOF);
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
    const auto versions = skewed_versions();
    const Client client{
        std::make_unique<KeyChangeThenMissedClient>(),
        nullptr,
        nullptr,
        channel::Client(
            std::make_shared<connection::Checked<
                grpc::channel::RetrieveRequest,
                ::api::channel::pb::RetrieveResponse>>(
                std::make_unique<UnknownConcurrencyRetrieve>(),
                versions
            ),
            nullptr
        ),
        versions
    };
    auto streamer = ASSERT_NIL_P(client.open_streamer(StreamerConfig{.channels = {1}}));
    const auto err = streamer.set_channels({1});
    ASSERT_TRUE(err.matches(x::errors::DECODE)) << err.message();
    ASSERT_TRUE(err.data().ends_with(std::string(SKEW) + ")")) << err.data();
}

/// @brief it should return a DECODE error that names both versions for a frame that
/// does not decode.
TEST(StreamerStream, ReadAddsVersionsToAFrameThatDoesNotDecode) {
    const Client client{
        std::make_unique<BadFrameClient>(),
        nullptr,
        nullptr,
        channel::Client(std::make_shared<OneChannelRetrieve>(), nullptr),
        skewed_versions()
    };
    auto streamer = ASSERT_NIL_P(client.open_streamer(StreamerConfig{.channels = {1}}));
    const auto [_, err] = streamer.read();
    ASSERT_TRUE(err.matches(x::errors::DECODE)) << err.message();
    ASSERT_TRUE(err.data().ends_with(std::string(SKEW) + ")")) << err.data();
}

/// @brief it should keep only the channels that the streamer names from a proto frame,
/// and keep the time of a clock that it does not name.
TEST(StreamerStream, KeepsTheTimeOfAClockThatItDoesNotName) {
    const Client client{
        std::make_unique<ProtoFrameClient>(),
        nullptr,
        nullptr,
        channel::Client()
    };
    auto streamer = ASSERT_NIL_P(client.open_streamer(StreamerConfig{.channels = {1}}));
    const auto frame = ASSERT_NIL_P(streamer.read());
    EXPECT_EQ(*frame.channels, (std::vector<std::uint32_t>{1}));
    ASSERT_NE(frame.times, nullptr);
    ASSERT_EQ(frame.times->size(), 1);
    EXPECT_EQ(frame.times->at(0).series.clock, 9);
    EXPECT_EQ(frame.times->at(0).series.at<std::int64_t>(0), 5);
}
}
