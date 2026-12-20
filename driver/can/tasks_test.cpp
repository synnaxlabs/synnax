// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <cstdint>
#include <map>
#include <memory>
#include <string>
#include <tuple>
#include <utility>
#include <variant>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/can/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "client/cpp/task/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/payload/number.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bus/poller.h"
#include "driver/can/frame.h"
#include "driver/can/link.h"
#include "driver/can/port.h"
#include "driver/can/requester.h"
#include "driver/can/session.h"
#include "driver/can/tasks.h"
#include "driver/can/testutil.h"
#include "driver/common/read_task.h"
#include "driver/icd/reader.h"
#include "driver/pipeline/testutil/pipeline.h"
#include "driver/task/task.h"
#include "driver/transport/connection.h"
#include "driver/transport/errors.h"
#include "driver/transport/transport.h"

namespace driver::can {
namespace {
const x::telem::Timestamp RECEIVED(5000);

/// @returns a channel of dt with key that index 1 indexes.
synnax::channel::Channel
channel(const synnax::channel::Key key, const x::telem::DataType &dt) {
    synnax::channel::Channel ch;
    ch.key = key;
    ch.data_type = dt;
    ch.index = 1;
    ch.is_index = dt == x::telem::TIMESTAMP_T;
    return ch;
}

/// @returns a classic CAN device on can0.
synnax::can::bus::Bus props() {
    synnax::can::bus::Bus p;
    p.adapter = synnax::can::bus::SocketcanAdapter{.interface = "can0"};
    return p;
}

/// @brief Fixture holds an ICD with a message of identifier whose byte at offset, v,
/// writes to float64 channel 2, which channel 1 indexes.
struct Fixture {
    synnax::icd::ICD ic;
    std::vector<synnax::icd::ReadMessage> reads;
    std::map<synnax::channel::Key, synnax::channel::Channel> channels{
        {1, channel(1, x::telem::TIMESTAMP_T)},
        {2, channel(2, x::telem::FLOAT64_T)},
    };

    explicit Fixture(
        const synnax::icd::CANIdentifier &identifier = {.id = 0x123},
        const std::uint16_t offset = 0
    ) {
        synnax::icd::UnsignedBinaryField v;
        v.key = x::uuid::create();
        v.name = "v";
        v.start_bit = static_cast<std::uint16_t>(offset * 8);
        synnax::icd::Message m;
        m.key = x::uuid::create();
        m.name = "pressure";
        m.payload = synnax::icd::BinaryPayload{
            .identifier = identifier,
            .fields = {v},
        };
        this->ic.key = x::uuid::create();
        this->ic.name = "pump";
        this->ic.messages = {m};
        this->reads = {
            {.message = m.key, .bindings = {{.field = v.key, .channel = 2}}}
        };
    }

    /// @returns a source that reads the message from the session of its bus in
    /// sessions, and sends requests for it on the clock now.
    [[nodiscard]] std::unique_ptr<Source> source(
        const std::shared_ptr<Sessions> &sessions,
        const std::vector<synnax::can::FrameRequest> &requests = {},
        transport::Clock now = std::chrono::steady_clock::now
    ) const {
        synnax::can::ReadEntry entry;
        entry.messages = this->reads;
        entry.requests.assign(requests.begin(), requests.end());
        auto requester = ASSERT_NIL_P(Requester::create({}, {entry}, std::move(now)));
        auto reader = ASSERT_NIL_P(
            icd::Reader::create(
                {{.ic = this->ic, .reads = this->reads}},
                this->channels,
                {}
            )
        );
        const auto s = ASSERT_NIL_P(selector(this->ic, this->ic.messages[0]));
        return std::make_unique<Source>(
            [sessions] { return sessions->acquire(props(), testutil::NO_REPORT); },
            std::vector{s},
            std::move(reader),
            std::move(requester),
            std::vector{this->channels.at(2)},
            false
        );
    }
};

/// @returns the sessions of backend, which never reopen a port that failed.
std::shared_ptr<Sessions> sessions(const std::shared_ptr<testutil::Backend> &backend) {
    return std::make_shared<Sessions>(Session::Config{
        .backend = backend,
        .now = [] { return std::chrono::steady_clock::time_point(); },
    });
}

/// @returns the first read of src into fr that gives samples, a warning, or an error,
/// within 5 s.
common::ReadResult read(Source &src, x::telem::Frame &fr) {
    x::breaker::Breaker cancel;
    const auto deadline = std::chrono::steady_clock::now() + std::chrono::seconds(5);
    while (true) {
        auto res = src.read(cancel, fr);
        if (res.error || !res.warning.empty() || !fr.empty() ||
            std::chrono::steady_clock::now() > deadline)
            return res;
    }
}

/// @brief LOST is the warning about a message of several frames that did not arrive
/// whole.
const std::string LOST = "A message of several frames did not arrive whole, because a "
                         "frame was lost or its transfer stopped early.";

/// @brief FAULTS is the identifier of a J1939 group from every source.
const synnax::icd::CANIdentifier FAULTS{
    .id = 0x18FECA00,
    .extended = true,
    .mask = 0x03FFFF00,
    .transport = synnax::icd::J1939Transport{},
};

/// @brief POSITION is the identifier of an NMEA 2000 fast packet group from every
/// source.
const synnax::icd::CANIdentifier POSITION{
    .id = 0x0DF80500,
    .extended = true,
    .mask = 0x03FFFF00,
    .transport = synnax::icd::FastPacketTransport{},
};

/// @brief SourceTest reads from a source on a fake bus.
class SourceTest : public ::testing::Test {
protected:
    x::breaker::Breaker cancel;
    std::shared_ptr<testutil::Backend> backend = std::make_shared<testutil::Backend>();
    std::unique_ptr<Source> src = Fixture().source(sessions(this->backend));

    void SetUp() override { ASSERT_NIL(this->src->start("", this->cancel)); }

    /// @returns the first read into fr that gives samples, a warning, or an error,
    /// within 5 s.
    common::ReadResult read(x::telem::Frame &fr) { return can::read(*this->src, fr); }
};
}

/// @brief it should read a frame into the channels of its message, stamped with the
/// time at which the host received it.
TEST_F(SourceTest, StampsFrameWithHostTime) {
    this->backend->push({testutil::data_frame(0x123, {7}, RECEIVED)});
    x::telem::Frame fr(2);
    const auto res = this->read(fr);
    ASSERT_NIL(res.error);
    ASSERT_TRUE(res.warning.empty());
    ASSERT_EQ(fr.at<double>(2, 0), 7.0);
    ASSERT_EQ(fr.at<std::int64_t>(1, 0), RECEIVED.nanoseconds());
}

/// @brief it should read each frame that the subscription holds in one read.
TEST_F(SourceTest, ReadsEachFrameThatSubscriptionHolds) {
    this->backend->push(
        {testutil::data_frame(0x123, {7}, RECEIVED),
         testutil::data_frame(0x123, {8}, RECEIVED + x::telem::MILLISECOND)}
    );
    x::telem::Frame fr(2);
    ASSERT_NIL(this->read(fr).error);
    ASSERT_EQ(fr.at<double>(2, 1), 8.0);
    ASSERT_EQ(
        fr.at<std::int64_t>(1, 1),
        (RECEIVED + x::telem::MILLISECOND).nanoseconds()
    );
}

/// @brief it should stamp a frame 1 ns after the last one when the host time goes
/// back, so the index stays increasing.
TEST_F(SourceTest, StampsFrameAfterLastWhenTimeGoesBack) {
    this->backend->push(
        {testutil::data_frame(0x123, {7}, RECEIVED),
         testutil::data_frame(0x123, {8}, RECEIVED - x::telem::MILLISECOND)}
    );
    x::telem::Frame fr(2);
    ASSERT_NIL(this->read(fr).error);
    ASSERT_EQ(fr.at<std::int64_t>(1, 1), RECEIVED.nanoseconds() + 1);
}

/// @brief it should read only the frames of its message: no frame of another
/// identifier, and no remote frame.
TEST_F(SourceTest, ReadsOnlyFramesOfMessage) {
    auto remote = testutil::data_frame(0x123, {}, RECEIVED);
    remote.remote = true;
    this->backend->push(
        {testutil::data_frame(0x124, {6}, RECEIVED),
         remote,
         testutil::data_frame(0x123, {7}, RECEIVED)}
    );
    x::telem::Frame fr(2);
    const auto res = this->read(fr);
    ASSERT_NIL(res.error);
    ASSERT_TRUE(res.warning.empty());
    ASSERT_EQ(fr.length(), 1U);
    ASSERT_EQ(fr.at<double>(2, 0), 7.0);
}

/// @brief it should warn that the host dropped frames.
TEST_F(SourceTest, WarnsOfFramesThatHostDropped) {
    this->backend->push(
        {.frames = {testutil::data_frame(0x123, {7}, RECEIVED)}, .dropped = 3}
    );
    x::telem::Frame fr(2);
    const auto res = this->read(fr);
    ASSERT_EQ(res.warning.message, "Dropped frames");
    ASSERT_EQ(
        res.warning.description,
        "The host dropped frames that arrived faster than the Driver read the bus."
    );
    ASSERT_EQ(fr.at<double>(2, 0), 7.0);
}

/// @brief it should warn that its full queue dropped frames.
TEST_F(SourceTest, WarnsOfFramesThatFullQueueDropped) {
    std::vector<Frame> frames(QUEUE_SIZE + 1, testutil::data_frame(0x123, {7}));
    this->backend->push(frames);
    x::telem::Frame fr(2);
    const auto res = this->read(fr);
    ASSERT_NIL(res.error);
    ASSERT_EQ(res.warning.message, "Dropped frames");
    ASSERT_EQ(
        res.warning.description,
        "The task dropped frames that arrived faster than it read them."
    );
}

/// @brief it should return the error of the port, and return it again while the port
/// waits to reopen.
TEST_F(SourceTest, ReturnsErrorOfPort) {
    this->backend->push(
        {.err = x::errors::Error(transport::UNREACHABLE_ERROR, "can0 went down.")}
    );
    x::telem::Frame fr(2);
    ASSERT_OCCURRED_AS(this->read(fr).error, transport::UNREACHABLE_ERROR);
    const auto err = this->read(fr).error;
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    ASSERT_EQ(err.data(), "can0 went down.");
}

/// @brief it should keep the frames that arrive before the error of the port, and
/// return the error on the next read.
TEST_F(SourceTest, KeepsFramesBeforeErrorOfPort) {
    this->backend->push(
        {.frames = {testutil::data_frame(0x123, {7}, RECEIVED)},
         .err = x::errors::Error(transport::UNREACHABLE_ERROR, "can0 went down.")}
    );
    x::telem::Frame fr(2);
    ASSERT_NIL(this->read(fr).error);
    ASSERT_EQ(fr.at<double>(2, 0), 7.0);
    x::telem::Frame next(2);
    ASSERT_OCCURRED_AS(this->read(next).error, transport::UNREACHABLE_ERROR);
}

/// @brief it should read the last byte of the largest J1939 broadcast and of the
/// largest fast packet, stamped with the time of the last frame.
TEST(Source, ReadsLargestMessagesOfSeveralFrames) {
    const auto long_data = testutil::bytes(1785);
    const auto packet_data = testutil::bytes(223);
    const std::vector<
        std::tuple<Fixture, std::vector<Frame>, std::vector<std::uint8_t>>>
        cases{
            {Fixture(FAULTS, 1784),
             testutil::transfer(0x21, testutil::ALL, 0xFECA, long_data),
             long_data},
            {Fixture(POSITION, 222),
             testutil::fast_packet(0x0DF80521, 2, packet_data),
             packet_data},
    };
    for (auto [fixture, frames, data]: cases) {
        const auto backend = std::make_shared<testutil::Backend>();
        const auto src = fixture.source(sessions(backend));
        x::breaker::Breaker cancel;
        ASSERT_NIL(src->start("", cancel));
        for (std::size_t i = 0; i < frames.size(); i++)
            frames[i].time = RECEIVED +
                             static_cast<std::int64_t>(i) * x::telem::MILLISECOND;
        backend->push(frames);
        x::telem::Frame fr(2);
        const auto res = read(*src, fr);
        ASSERT_NIL(res.error);
        ASSERT_TRUE(res.warning.empty()) << res.warning.description;
        ASSERT_EQ(fr.length(), 1U);
        ASSERT_EQ(fr.at<double>(2, 0), static_cast<double>(data.back()));
        ASSERT_EQ(fr.at<std::int64_t>(1, 0), frames.back().time.nanoseconds());
    }
}

/// @brief it should skip a J1939 message that ends before a field with no default, and
/// say how to fix it. With a default, it should read the fields that did arrive.
TEST(Source, ReadsShortMessageOnlyWithDefault) {
    // A device sends one active fault in one frame, and two in a transfer.
    const auto one = testutil::data_frame(
        0x18FECA21,
        {0x04, 0xFF, 1, 0, 0, 1, 0xFF, 0xFF},
        RECEIVED,
        true
    );
    const auto two = testutil::transfer(
        0x21,
        testutil::ALL,
        0xFECA,
        {0x05, 0xFF, 1, 0, 0, 1, 2, 0, 0, 1}
    );
    for (const bool has_default: {false, true}) {
        SCOPED_TRACE(has_default);
        Fixture f(FAULTS);
        synnax::icd::UnsignedBinaryField second;
        second.key = x::uuid::create();
        second.name = "second";
        second.start_bit = 72;
        if (has_default) second.default_ = x::payload::Unsigned{0};
        std::get<synnax::icd::BinaryPayload>(f.ic.messages[0].payload)
            .fields.emplace_back(second);
        f.reads[0].bindings.push_back({.field = second.key, .channel = 3});
        f.channels.emplace(3, channel(3, x::telem::FLOAT64_T));
        const auto backend = std::make_shared<testutil::Backend>();
        const auto src = f.source(sessions(backend));
        x::breaker::Breaker cancel;
        ASSERT_NIL(src->start("", cancel));
        backend->push({one});
        x::telem::Frame fr(3);
        auto res = read(*src, fr);
        ASSERT_NIL(res.error);
        if (has_default) {
            ASSERT_TRUE(res.warning.empty()) << res.warning.description;
            ASSERT_EQ(fr.at<double>(2, 0), 4.0);
            ASSERT_EQ(fr.at<double>(3, 0), 0.0);
        } else {
            ASSERT_TRUE(fr.empty());
            ASSERT_EQ(res.warning.message, "Failed to decode message");
            ASSERT_EQ(
                res.warning.description,
                "field second: the payload has 8 bytes and the field needs 10. The "
                "task skips each channel that shares an index with the field. If the "
                "device can send a message this short, set a default in the ICD for "
                "each field past its end."
            );
        }
        backend->push(two);
        x::telem::Frame next(3);
        res = read(*src, next);
        ASSERT_TRUE(res.warning.empty()) << res.warning.description;
        ASSERT_EQ(next.at<double>(2, 0), 5.0);
        ASSERT_EQ(next.at<double>(3, 0), 1.0);
    }
}

/// @brief it should warn with the same text of one lost message and of several, and
/// warn no task that does not read them.
TEST(Source, WarnsOfLostMessages) {
    const auto backend = std::make_shared<testutil::Backend>();
    const auto shared = sessions(backend);
    const auto faults = Fixture(FAULTS).source(shared);
    const auto position = Fixture(POSITION).source(shared);
    x::breaker::Breaker cancel;
    ASSERT_NIL(faults->start("", cancel));
    ASSERT_NIL(position->start("", cancel));
    const auto lost = [](const std::uint8_t source) {
        auto frames = testutil::transfer(
            source,
            testutil::ALL,
            0xFECA,
            testutil::bytes(20)
        );
        frames.erase(frames.begin() + 1);
        return frames;
    };
    for (const std::uint8_t count: {1, 3}) {
        std::vector<Frame> frames;
        for (std::uint8_t i = 0; i < count; i++) {
            const auto more = lost(i);
            frames.insert(frames.end(), more.begin(), more.end());
        }
        const auto packet = testutil::fast_packet(0x0DF80521, 1, testutil::bytes(20));
        frames.insert(frames.end(), packet.begin(), packet.end());
        backend->push(frames);
        x::telem::Frame fr(2);
        const auto res = read(*faults, fr);
        ASSERT_NIL(res.error);
        ASSERT_EQ(res.warning.message, "Lost messages");
        ASSERT_EQ(res.warning.description, LOST);
        ASSERT_TRUE(fr.empty());
        const auto other = read(*position, fr);
        ASSERT_NIL(other.error);
        ASSERT_TRUE(other.warning.empty()) << other.warning.description;
        ASSERT_EQ(fr.at<double>(2, 0), 1.0);
    }
}

/// @brief it should name both losses when the host dropped the frame of a message.
TEST(Source, WarnsOfDroppedFrameAndLostMessage) {
    const auto backend = std::make_shared<testutil::Backend>();
    const auto src = Fixture(FAULTS).source(sessions(backend));
    x::breaker::Breaker cancel;
    ASSERT_NIL(src->start("", cancel));
    auto frames = testutil::transfer(0x21, testutil::ALL, 0xFECA, testutil::bytes(20));
    frames.erase(frames.begin() + 1);
    backend->push({.frames = frames, .dropped = 1});
    x::telem::Frame fr(2);
    const auto res = read(*src, fr);
    ASSERT_EQ(res.warning.message, "Dropped frames");
    ASSERT_EQ(
        res.warning.description,
        "The host dropped frames that arrived faster than the Driver read the bus. " +
            LOST
    );
}

/// @brief it should start while the interface is unreachable, and return its error on
/// each read.
TEST(Source, StartsWhileInterfaceIsUnreachable) {
    const auto backend = std::make_shared<testutil::Backend>();
    backend->fail(check(std::nullopt, props()));
    const auto src = Fixture().source(sessions(backend));
    x::breaker::Breaker cancel;
    ASSERT_NIL(src->start("", cancel));
    x::telem::Frame fr(2);
    ASSERT_OCCURRED_AS(src->read(cancel, fr).error, transport::UNREACHABLE_ERROR);
}

/// @brief it should poll two values of one message in turn, and read each reply.
TEST(Source, PollsTwoValuesInTurn) {
    const auto backend = std::make_shared<testutil::Backend>();
    const auto src = Fixture({.id = 0x7E8})
                         .source(
                             sessions(backend),
                             {testutil::request(0x7DF, {1}, x::telem::Rate(1)),
                              testutil::request(0x7DF, {2}, x::telem::Rate(1))},
                             [] {
                                 return std::chrono::steady_clock::time_point(
                                     std::chrono::hours(1)
                                 );
                             }
                         );
    x::breaker::Breaker cancel;
    ASSERT_NIL(src->start("", cancel));
    for (const std::uint8_t value: {1, 2}) {
        x::telem::Frame fr(2);
        ASSERT_NIL(src->read(cancel, fr).error);
        ASSERT_TRUE(fr.empty());
        ASSERT_EQ(backend->sent().size(), value);
        ASSERT_EQ(backend->sent().back(), testutil::data_frame(0x7DF, {value}));
        backend->push({testutil::data_frame(0x7E8, {value}, RECEIVED)});
        const auto res = read(*src, fr);
        ASSERT_NIL(res.error);
        ASSERT_TRUE(res.warning.empty()) << res.warning.description;
        ASSERT_EQ(fr.at<double>(2, 0), value);
    }
}

/// @brief it should count a reply that arrived while the task stalled past the reply
/// timeout for the request before it, and still wait for the reply to the next one.
TEST(Source, WaitsForReplyToNextRequestAfterStall) {
    const auto backend = std::make_shared<testutil::Backend>();
    const auto shared = sessions(backend);
    std::chrono::steady_clock::time_point now(std::chrono::hours(1));
    const Fixture fixture({.id = 0x7E8});
    const auto src = fixture.source(
        shared,
        {testutil::request(0x7DF, {1}, x::telem::Rate(1)),
         testutil::request(0x7DF, {2}, x::telem::Rate(1)),
         testutil::request(0x7DF, {3}, x::telem::Rate(1))},
        [&now] { return now; }
    );
    const auto session = ASSERT_NIL_P(shared->acquire(props(), testutil::NO_REPORT));
    const auto other = session->subscribe(
        {ASSERT_NIL_P(selector(fixture.ic, fixture.ic.messages[0]))}
    );
    x::breaker::Breaker cancel;
    ASSERT_NIL(src->start("", cancel));
    x::telem::Frame fr(2);
    ASSERT_NIL(src->read(cancel, fr).error);
    ASSERT_EQ(backend->sent().size(), 1U);
    backend->push({testutil::data_frame(0x7E8, {1}, RECEIVED)});
    // The session gives a frame to each subscription at once, so the source holds it
    // too.
    std::vector<Message> messages;
    ASSERT_NIL_P(other->read(messages, 5 * x::telem::SECOND, 1));
    ASSERT_EQ(messages.size(), 1U);
    now += 2 * bus::REPLY_TIMEOUT.chrono();
    ASSERT_NIL(src->read(cancel, fr).error);
    ASSERT_EQ(fr.at<double>(2, 0), 1.0);
    ASSERT_NIL(src->read(cancel, fr).error);
    ASSERT_EQ(backend->sent().size(), 2U);
}

/// @brief it should record the echo of a request whose identifier a message matches,
/// and still wait for the reply.
TEST(Source, RecordsEchoOfRequestAndWaitsForReply) {
    const auto backend = std::make_shared<testutil::Backend>();
    const auto src = Fixture({.id = 0x700, .mask = 0x700})
                         .source(
                             sessions(backend),
                             {testutil::request(0x7DF, {1}, x::telem::Rate(1)),
                              testutil::request(0x7DF, {2}, x::telem::Rate(1))},
                             [] {
                                 return std::chrono::steady_clock::time_point(
                                     std::chrono::hours(1)
                                 );
                             }
                         );
    x::breaker::Breaker cancel;
    ASSERT_NIL(src->start("", cancel));
    x::telem::Frame echo(2);
    ASSERT_NIL(read(*src, echo).error);
    ASSERT_EQ(echo.at<double>(2, 0), 1.0);
    x::telem::Frame none(2);
    ASSERT_NIL(src->read(cancel, none).error);
    ASSERT_TRUE(none.empty());
    ASSERT_EQ(backend->sent().size(), 1U);
    backend->push({testutil::data_frame(0x7E8, {7}, RECEIVED)});
    x::telem::Frame reply(2);
    ASSERT_NIL(read(*src, reply).error);
    ASSERT_EQ(reply.at<double>(2, 0), 7.0);
    ASSERT_NIL(src->read(cancel, none).error);
    ASSERT_EQ(backend->sent().size(), 2U);
}

/// @brief it should keep reading, and warn until a request goes out, while the send
/// queue is full.
TEST(Source, WarnsOfRequestThatDidNotGoOut) {
    const auto backend = std::make_shared<testutil::Backend>();
    std::chrono::steady_clock::time_point now(std::chrono::hours(1));
    const auto src = Fixture().source(
        sessions(backend),
        {testutil::request(0x7DF, {1}, x::telem::Rate(1))},
        [&now] { return now; }
    );
    backend->fail_writes(
        x::errors::Error(transport::UNREACHABLE_ERROR, "The send queue stayed full.")
    );
    x::breaker::Breaker cancel;
    ASSERT_NIL(src->start("", cancel));
    backend->push({testutil::data_frame(0x123, {7}, RECEIVED)});
    x::telem::Frame fr(2);
    const auto filled = [&] {
        const auto res = src->read(cancel, fr);
        EXPECT_NIL(res.error);
        EXPECT_EQ(res.warning.message, "Failed to send request");
        EXPECT_EQ(res.warning.description, "The send queue stayed full.");
        return !fr.empty();
    };
    ASSERT_EVENTUALLY_TRUE(filled());
    ASSERT_EQ(fr.at<double>(2, 0), 7.0);
    backend->fail_writes(x::errors::NIL);
    now += std::chrono::seconds(1);
    ASSERT_TRUE(src->read(cancel, fr).warning.empty());
    ASSERT_EQ(backend->sent().size(), 1U);
}

/// @brief it should send a request as soon as the bus is back, not at its next period,
/// and at once when the task starts again.
TEST(Source, SendsRequestWhenBusIsBack) {
    const auto backend = std::make_shared<testutil::Backend>();
    backend->fail(check(std::nullopt, props()));
    const auto src = Fixture().source(
        std::make_shared<Sessions>(Session::Config{
            .backend = backend,
            .min_backoff = x::telem::MILLISECOND,
        }),
        {testutil::request(0x7DF, {1}, x::telem::Rate(0.001))}
    );
    x::breaker::Breaker cancel;
    ASSERT_NIL(src->start("", cancel));
    x::telem::Frame fr(2);
    ASSERT_OCCURRED_AS(src->read(cancel, fr).error, transport::UNREACHABLE_ERROR);
    ASSERT_TRUE(backend->sent().empty());
    backend->fail(x::errors::NIL);
    const auto sent = [&] {
        src->read(cancel, fr);
        return backend->sent().size();
    };
    ASSERT_EVENTUALLY_EQ(sent(), 1U);
    ASSERT_NIL(src->stop());
    ASSERT_NIL(src->start("", cancel));
    ASSERT_EVENTUALLY_EQ(sent(), 2U);
}

/// @brief it should fail to start when the settings of the device do not match the
/// interface.
TEST(Source, FailsStartWithConfigError) {
    const auto backend = std::make_shared<testutil::Backend>();
    backend->fail(
        x::errors::Error(transport::CONFIG_ERROR, "can0 runs at 250000 bit/s")
    );
    const auto src = Fixture().source(sessions(backend));
    x::breaker::Breaker cancel;
    ASSERT_OCCURRED_AS(src->start("", cancel), transport::CONFIG_ERROR);
}

/// @brief it should write the bound channels and their indexes.
TEST(Source, WritesBoundChannelsAndIndexes) {
    const auto src = Fixture().source(sessions(std::make_shared<testutil::Backend>()));
    ASSERT_EQ(src->writer_config().channels, (std::vector<synnax::channel::Key>{2, 1}));
    ASSERT_EQ(src->channels().size(), 1U);
    ASSERT_EQ(src->channels()[0].key, 2U);
}

/// @brief it should show an interface that is down as a task status that names the
/// interface and the command that brings it up, and keep retrying.
TEST(ReadTask, ShowsDownInterfaceInStatus) {
    const auto backend = std::make_shared<testutil::Backend>();
    Link down{.index = 3, .can = true, .kind = "can", .mtu = 16, .bitrate = 500000};
    backend->fail(check(down, props()));
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    synnax::task::Task t;
    t.key = x::uuid::create();
    t.name = "can read";
    common::ReadTask tsk(
        t,
        ctx,
        common::unlimited_retry_config(t.name),
        Fixture().source(sessions(backend)),
        std::make_shared<pipeline::testutil::WriterFactory>()
    );
    x::breaker::Breaker cancel;
    ASSERT_TRUE(tsk.start("start", cancel));
    const auto down_status = [&] {
        for (const auto &st: ctx->snapshot())
            if (st.message == "Failed to read data") return st;
        return synnax::task::Status{};
    };
    ASSERT_EVENTUALLY_EQ(down_status().message, "Failed to read data");
    const auto st = down_status();
    ASSERT_EQ(st.variant, synnax::status::VARIANT_WARNING);
    ASSERT_TRUE(st.description.starts_with(
        "can0 is down. To bring it up, run `ip link set can0 up type can bitrate "
        "500000` as root. Next retry 1/∞ in"
    ));
    tsk.stop("stop", true);
}

/// @brief it should show an interface that goes bus-off as a task status that names
/// the interface and what to check.
TEST(ReadTask, ShowsBusOffInterfaceInStatus) {
    const auto backend = std::make_shared<testutil::Backend>();
    backend->push({.health = Health{.state = ErrorState::BUS_OFF}});
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    synnax::task::Task t;
    t.key = x::uuid::create();
    t.name = "can read";
    common::ReadTask tsk(
        t,
        ctx,
        common::unlimited_retry_config(t.name),
        Fixture().source(sessions(backend)),
        std::make_shared<pipeline::testutil::WriterFactory>()
    );
    x::breaker::Breaker cancel;
    ASSERT_TRUE(tsk.start("start", cancel));
    const auto description = [&] {
        for (const auto &st: ctx->snapshot())
            if (st.message == "Failed to read data") return st.description;
        return std::string{};
    };
    ASSERT_EVENTUALLY_TRUE(
        description().starts_with(
            "can0 is bus-off after too many errors on the bus. Check the wiring, the "
            "termination, and the bitrate, and that another node acknowledges frames. "
            "The Driver restarts it until it stays on the bus."
        )
    );
    tsk.stop("stop", true);
}

/// @brief it should hold the session of a write task while its transport closes and
/// opens again, so the port and the interface of the bus stay open.
TEST(WriteOpener, HoldsSessionWhileTransportReopens) {
    const auto backend = std::make_shared<testutil::Backend>();
    const auto all = sessions(backend);
    const auto open = write_opener(
        ASSERT_NIL_P(all->acquire(props(), testutil::NO_REPORT))
    );
    auto t = ASSERT_NIL_P(open());
    t.reset();
    ASSERT_EQ(backend->closes(), 0U);
    auto other = props();
    other.key = x::uuid::create();
    other.name = "brakes";
    ASSERT_OCCURRED_AS_P(
        all->acquire(other, testutil::NO_REPORT),
        transport::CONFIG_ERROR
    );
    t = ASSERT_NIL_P(open());
    ASSERT_NIL(t->write(
        testutil::frame(0x123, {1}),
        transport::FrameKind::BINARY,
        x::telem::SECOND
    ));
    ASSERT_EQ(backend->opens(), 1U);
    ASSERT_EQ(backend->sent(), std::vector{testutil::data_frame(0x123, {1})});
}

/// @brief it should refuse bytes that are not one frame, and send nothing.
TEST(WriteOpener, RefusesBytesThatAreNotFrame) {
    const auto backend = std::make_shared<testutil::Backend>();
    const auto open = write_opener(
        ASSERT_NIL_P(sessions(backend)->acquire(props(), testutil::NO_REPORT))
    );
    const auto t = ASSERT_NIL_P(open());
    const std::vector<std::uint8_t> bytes{1, 2, 3};
    ASSERT_OCCURRED_AS(
        t->write(bytes, transport::FrameKind::BINARY, x::telem::SECOND),
        x::errors::VALIDATION
    );
    ASSERT_TRUE(backend->sent().empty());
}
}
