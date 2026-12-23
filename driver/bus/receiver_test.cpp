// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <cstddef>
#include <cstdint>
#include <deque>
#include <map>
#include <memory>
#include <optional>
#include <span>
#include <string>
#include <tuple>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/enumeration/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/payload/number.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bus/receiver.h"
#include "driver/bus/tasks.h"
#include "driver/codec/framing/framing.h"
#include "driver/common/common.h"
#include "driver/errors/errors.h"
#include "driver/icd/reader.h"
#include "driver/transport/errors.h"
#include "driver/transport/transport.h"

namespace driver::bus {
namespace {
const x::telem::Timestamp ARRIVED(1000);

/// @brief Memory is a transport whose reads return the chunks that a spec queues, and
/// whose writes keep their bytes.
class Memory final : public transport::Transport {
    std::vector<std::uint8_t> held;

public:
    /// @brief Read is the result of one read. A read of no bytes is a timeout.
    struct Read {
        std::vector<std::uint8_t> bytes;
        x::errors::Error err;
        /// @brief errors is the number of line errors that the read reports.
        std::size_t errors = 0;
        /// @brief overruns is the number of overruns that the read reports.
        std::size_t overruns = 0;
        /// @brief dropped is the number of dropped messages that the read reports.
        std::size_t dropped = 0;
    };

    /// @brief chunks holds each read to come.
    std::deque<Read> chunks;
    /// @brief time is the arrival time of each chunk.
    x::telem::Timestamp time = ARRIVED;
    /// @brief timeouts holds the timeout of each read.
    std::vector<x::telem::TimeSpan> timeouts;
    /// @brief writes holds the bytes of each write.
    std::vector<std::vector<std::uint8_t>> writes;
    /// @brief kinds holds the frame kind of each write.
    std::vector<transport::FrameKind> kinds;
    /// @brief write_err is the error of each write after the first allowed writes,
    /// which then keeps no bytes.
    x::errors::Error write_err;
    /// @brief allowed is the number of writes that keep their bytes before write_err
    /// applies.
    std::size_t allowed = 0;

    std::pair<transport::Chunk, x::errors::Error>
    read(const x::telem::TimeSpan timeout) override {
        this->timeouts.push_back(timeout);
        if (this->chunks.empty()) return {{.time = this->time}, x::errors::NIL};
        auto r = std::move(this->chunks.front());
        this->chunks.pop_front();
        this->held = std::move(r.bytes);
        return {
            {.data = this->held,
             .time = this->time,
             .errors = r.errors,
             .overruns = r.overruns,
             .dropped = r.dropped},
            r.err,
        };
    }

    x::errors::Error write(
        const std::span<const std::uint8_t> data,
        const transport::FrameKind kind,
        x::telem::TimeSpan /*timeout*/
    ) override {
        if (this->write_err && this->writes.size() >= this->allowed)
            return this->write_err;
        this->writes.emplace_back(data.begin(), data.end());
        this->kinds.push_back(kind);
        return x::errors::NIL;
    }

    void push(std::vector<std::uint8_t> bytes) {
        this->chunks.push_back({.bytes = std::move(bytes)});
    }

    void push(const std::string &text) {
        this->push(std::vector<std::uint8_t>(text.begin(), text.end()));
    }
};

/// @brief returns a channel of dt with key that index indexes.
synnax::channel::Channel channel(
    const synnax::channel::Key key,
    const x::telem::DataType &dt,
    const synnax::channel::Key index
) {
    synnax::channel::Channel ch;
    ch.key = key;
    ch.data_type = dt;
    ch.index = index;
    ch.is_index = dt == x::telem::TIMESTAMP_T;
    return ch;
}

using Replies = std::vector<synnax::icd::MessageKey>;
using Writes = std::vector<std::vector<std::uint8_t>>;

/// @brief Config holds an ICD with one message to read, and the channels of its fields.
struct Config {
    synnax::icd::ICD ic;
    synnax::icd::ReadMessage read;
    std::map<synnax::channel::Key, synnax::channel::Channel> channels;

    Config(
        const synnax::icd::Payload &payload,
        std::optional<synnax::icd::Framing> framing,
        const std::string &name = "device"
    ) {
        this->ic.key = x::uuid::create();
        this->ic.name = name;
        this->ic.framing = std::move(framing);
        synnax::icd::Message m;
        m.key = x::uuid::create();
        m.name = "frame";
        m.payload = payload;
        this->ic.messages = {m};
        this->read.message = m.key;
    }

    /// @brief adds f to the message and binds it to a float64 channel with key that
    /// index indexes.
    template<typename Payload, typename Field>
    void bind(
        Field f,
        const synnax::channel::Key key,
        const synnax::channel::Key index = 1
    ) {
        f.key = x::uuid::create();
        std::get<Payload>(this->ic.messages.front().payload).fields.push_back(f);
        this->read.bindings.push_back({.field = f.key, .channel = key});
        this->channels.insert_or_assign(key, channel(key, x::telem::FLOAT64_T, index));
    }

    /// @brief adds a message of payload to the ICD, which names replies as its
    /// replies.
    /// @returns the write of the message.
    synnax::icd::WriteMessage add(synnax::icd::Payload payload, Replies replies = {}) {
        synnax::icd::Message m;
        m.key = x::uuid::create();
        m.name = "request " + std::to_string(this->ic.messages.size());
        m.payload = std::move(payload);
        m.replies = std::move(replies);
        this->ic.messages.push_back(m);
        return {.message = m.key};
    }

    /// @brief adds a request message of payload to the ICD, which names replies as its
    /// replies.
    /// @returns the request that sends the message at hz.
    synnax::bus::Request
    request(synnax::icd::Payload payload, Replies replies, const double hz = 10) {
        return {
            .key = x::uuid::create().to_string(),
            .message = this->add(std::move(payload), std::move(replies)),
            .rate = x::telem::Rate(hz),
        };
    }

    /// @brief adds a request message of payload to the ICD, which names the message
    /// that the config reads as its reply.
    /// @returns the request that sends the message at hz.
    synnax::bus::Request request(synnax::icd::Payload payload, const double hz = 10) {
        return this->request(std::move(payload), Replies{this->read.message}, hz);
    }

    /// @brief returns the entry that reads the message, and sends requests.
    [[nodiscard]] synnax::bus::ReadEntry
    entry(std::vector<synnax::bus::Request> requests = {}) const {
        return {
            .icd = this->ic.key,
            .messages = {this->read},
            .requests = std::move(requests),
        };
    }
};

/// @returns the text payload of a line that holds only prefix.
synnax::icd::TextPayload text(const std::string &prefix) {
    return {.prefix = prefix};
}

/// @returns the binary payload of bytes, one unsigned field with a default each.
synnax::icd::BinaryPayload bytes(const std::vector<std::uint8_t> &values) {
    synnax::icd::BinaryPayload p;
    for (std::size_t i = 0; i < values.size(); i++) {
        synnax::icd::UnsignedBinaryField f;
        f.key = x::uuid::create();
        f.name = "byte " + std::to_string(i);
        f.start_bit = static_cast<std::uint16_t>(i * 8);
        f.default_ = x::payload::Unsigned(values[i]);
        p.fields.emplace_back(f);
    }
    return p;
}

/// @returns Receiver::create of entries, which are every entry of their task.
std::pair<Receiver, x::errors::Error> receiver(
    const std::vector<synnax::bus::ReadEntry> &entries,
    const std::vector<synnax::icd::ICD> &icds,
    const std::map<synnax::channel::Key, synnax::channel::Channel> &channels,
    const bool datagram,
    transport::Clock now = std::chrono::steady_clock::now
) {
    return Receiver::create(entries, icds, channels, {}, datagram, std::move(now));
}

/// @brief returns the receiver of the entry of cfg on a stream, which sends requests.
Receiver create(
    const Config &cfg,
    std::vector<synnax::bus::Request> requests = {},
    transport::Clock now = std::chrono::steady_clock::now
) {
    return ASSERT_NIL_P(receiver(
        {cfg.entry(std::move(requests))},
        {cfg.ic},
        cfg.channels,
        false,
        std::move(now)
    ));
}

/// @brief returns the error of creating a receiver of entries on a stream.
x::errors::Error refused(
    const std::vector<synnax::bus::ReadEntry> &entries,
    const std::vector<synnax::icd::ICD> &icds,
    const std::map<synnax::channel::Key, synnax::channel::Channel> &channels = {}
) {
    return receiver(entries, icds, channels, false).second;
}

/// @brief returns an unsigned binary field named name in the byte at offset.
synnax::icd::UnsignedBinaryField
byte_field(const std::string &name, const std::uint16_t offset) {
    synnax::icd::UnsignedBinaryField f;
    f.name = name;
    f.start_bit = offset * 8;
    return f;
}

/// @brief returns the config of two-byte frames whose second byte v writes to channel
/// 2, and whose first byte is free.
Config pairs(
    std::optional<synnax::icd::Framing> framing = synnax::icd::FixedFraming{.length = 2}
) {
    Config cfg{synnax::icd::BinaryPayload{}, std::move(framing)};
    cfg.bind<synnax::icd::BinaryPayload>(byte_field("v", 1), 2);
    return cfg;
}

/// @brief returns the config of lines that start with prefix and hold the value of
/// channel key after a comma, on index channel index.
Config lines(
    const std::string &prefix = "",
    const synnax::channel::Key key = 2,
    const synnax::channel::Key index = 1,
    const std::string &name = "device"
) {
    Config cfg{
        synnax::icd::TextPayload{.prefix = prefix},
        synnax::icd::DelimitedFraming{},
        name
    };
    synnax::icd::DelimitedTextField v;
    v.name = "v";
    v.position = 1;
    cfg.bind<synnax::icd::TextPayload>(v, key, index);
    return cfg;
}

/// @brief returns the config of two-byte frames whose first byte is id, and whose byte
/// at offset holds the value of channel key, on index channel index.
Config tagged(
    const std::uint8_t id,
    const synnax::channel::Key key,
    const synnax::channel::Key index,
    const std::string &name,
    const std::uint16_t offset = 1
) {
    auto tag = byte_field("id", 0);
    tag.key = x::uuid::create();
    Config cfg{
        synnax::icd::BinaryPayload{
            .identifier =
                synnax::icd::FieldIdentifier{
                    .field = tag.key,
                    .value = synnax::icd::UnsignedRawValue{.value = id},
                },
            .fields = {tag},
        },
        synnax::icd::FixedFraming{.length = 2},
        name
    };
    cfg.bind<synnax::icd::BinaryPayload>(byte_field("v", offset), key, index);
    return cfg;
}

/// @brief returns the config of JSON lines that meet match, and whose /v holds the
/// value of channel key, on index channel index.
Config documents(
    std::optional<synnax::icd::JSONMatch> match,
    const synnax::channel::Key key,
    const synnax::channel::Key index,
    const std::string &name
) {
    Config cfg{
        synnax::icd::JSONPayload{.match = std::move(match)},
        synnax::icd::DelimitedFraming{},
        name
    };
    synnax::icd::FloatJSONField v;
    v.name = "v";
    v.pointer = "/v";
    cfg.bind<synnax::icd::JSONPayload>(v, key, index);
    return cfg;
}

/// @brief returns a receiver of two-byte frames.
Receiver fixed() {
    return create(pairs());
}

/// @brief Steady is a steady clock that a spec moves by hand.
struct Steady {
    std::chrono::steady_clock::time_point time;

    [[nodiscard]] transport::Clock clock() {
        return [this] { return this->time; };
    }
};

/// @brief returns a receiver of two-byte frames, which sends a two-byte request at 10
/// Hz on clock.
Receiver polling(Steady &clock) {
    auto cfg = pairs();
    const auto rq = cfg.request(bytes({0xAA, 0x01}));
    return create(cfg, {rq}, clock.clock());
}

/// @brief returns the times of the time group at position group in fr, in
/// nanoseconds, or none when fr has no time for it.
std::vector<std::int64_t> times(const x::telem::Frame &fr, const std::uint32_t group) {
    std::vector<std::int64_t> out;
    if (fr.times == nullptr) return out;
    for (const auto &t: *fr.times)
        if (t.group == group) {
            const auto v = t.series.values<std::int64_t>();
            out.insert(out.end(), v.begin(), v.end());
        }
    return out;
}

std::vector<std::int64_t> stamps(const std::vector<std::int64_t> &offsets) {
    std::vector<std::int64_t> out;
    out.reserve(offsets.size());
    for (const auto o: offsets)
        out.push_back(ARRIVED.nanoseconds() + o);
    return out;
}
}

/// @brief it should read every frame of a chunk, and stamp each one 1 ns after the
/// last.
TEST(Receiver, ReadsEveryFrameOfChunk) {
    auto r = fixed();
    Memory t;
    t.push(std::vector<std::uint8_t>{0, 7, 0, 8, 0, 9});
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_TRUE(res.warning.empty());
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{2}));
    ASSERT_EQ(times(fr, 0), stamps({0, 1, 2}));
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{7.0, 8.0, 9.0}));
}

/// @brief it should stamp a frame 1 ns after the last frame when its bytes arrived
/// earlier.
TEST(Receiver, StampsFrameAfterLastFrame) {
    auto r = fixed();
    Memory t;
    t.push(std::vector<std::uint8_t>{0, 7});
    t.push(std::vector<std::uint8_t>{0, 8});
    x::telem::Frame first;
    ASSERT_NIL(r.read(t, first).error);
    t.time = ARRIVED - x::telem::SECOND;
    x::telem::Frame second;
    ASSERT_NIL(r.read(t, second).error);
    ASSERT_EQ(times(second, 0), stamps({1}));
}

/// @brief it should keep each index group aligned with its own index when the
/// multiplexors select the groups in different frames.
TEST(Receiver, KeepsGroupsAlignedWithTheirIndexes) {
    Config cfg{synnax::icd::BinaryPayload{}, synnax::icd::FixedFraming{.length = 2}};
    auto mux = byte_field("mux", 0);
    mux.key = x::uuid::create();
    std::get<synnax::icd::BinaryPayload>(cfg.ic.messages.front().payload)
        .fields.emplace_back(mux);
    auto a = byte_field("a", 1);
    a.multiplexor = mux.key;
    a.multiplex_values = {1};
    cfg.bind<synnax::icd::BinaryPayload>(a, 2, 1);
    auto b = byte_field("b", 1);
    b.multiplexor = mux.key;
    b.multiplex_values = {2};
    cfg.bind<synnax::icd::BinaryPayload>(b, 3, 4);
    auto r = create(cfg);
    Memory t;
    t.push(std::vector<std::uint8_t>{1, 7, 2, 9, 1, 8});
    x::telem::Frame fr;
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{2, 3}));
    ASSERT_EQ(times(fr, 0), stamps({0, 2}));
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{7.0, 8.0}));
    ASSERT_EQ(times(fr, 1), stamps({1}));
    ASSERT_EQ(fr.series->at(1).values<double>(), (std::vector{9.0}));
}

/// @brief it should leave the frames past BATCH for the next read, which reads them
/// without waiting for the transport.
TEST(Receiver, LeavesFramesPastBatchForNextRead) {
    auto r = fixed();
    Memory t;
    std::vector<std::uint8_t> chunk;
    for (std::size_t i = 0; i <= BATCH; i++)
        chunk.insert(chunk.end(), {0, static_cast<std::uint8_t>(i % 256)});
    t.push(chunk);
    x::telem::Frame first;
    ASSERT_NIL(r.read(t, first).error);
    ASSERT_EQ(first.series->at(0).size(), BATCH);
    x::telem::Frame second;
    ASSERT_NIL(r.read(t, second).error);
    ASSERT_EQ(t.timeouts.size(), 1U);
    ASSERT_EQ(times(second, 0), stamps({static_cast<std::int64_t>(BATCH)}));
    ASSERT_EQ(
        second.series->at(0).values<double>(),
        (std::vector{static_cast<double>(BATCH % 256)})
    );
}

/// @brief it should add nothing to the frame when no bytes arrive.
TEST(Receiver, AddsNothingWithoutBytes) {
    auto r = fixed();
    Memory t;
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_TRUE(res.warning.empty());
    ASSERT_TRUE(fr.empty());
}

/// @brief it should drop a partial frame with a warning when no bytes arrive, so that
/// the next frame starts in step.
TEST(Receiver, DropsPartialFrameWhenIdle) {
    auto r = fixed();
    Memory t;
    t.push(std::vector<std::uint8_t>{0});
    x::telem::Frame fr;
    ASSERT_NIL(r.read(t, fr).error);
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_EQ(res.warning.message, "Dropped invalid data");
    ASSERT_EQ(res.warning.description, "dropped 1 bytes of a partial frame");
    t.push(std::vector<std::uint8_t>{0, 7});
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{7.0}));
}

/// @brief it should warn about a frame that the framing drops, and read the frames
/// after it.
TEST(Receiver, ReadsFramesAfterInvalidFrame) {
    auto r = create(pairs(synnax::icd::CobsFraming{}));
    Memory t;
    t.push(std::vector<std::uint8_t>{0x05, 0x01, 0x00, 0x01, 0x02, 0x07, 0x00});
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_EQ(res.warning.message, "Dropped invalid data");
    ASSERT_EQ(res.warning.description, "dropped a frame with invalid COBS bytes");
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{7.0}));
}

/// @brief it should return the error of the transport, and drop the bytes it holds.
TEST(Receiver, DropsBytesOnTransportError) {
    auto r = fixed();
    Memory t;
    t.push(std::vector<std::uint8_t>{0});
    t.chunks.push_back(
        {.err = x::errors::Error(transport::UNREACHABLE_ERROR, "the port closed")}
    );
    t.push(std::vector<std::uint8_t>{0, 7});
    x::telem::Frame fr;
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_OCCURRED_AS(r.read(t, fr).error, transport::UNREACHABLE_ERROR);
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{7.0}));
}

/// @brief it should warn about the line errors and overruns of a read, and decode its
/// frames.
TEST(Receiver, WarnsAboutLineErrors) {
    auto r = fixed();
    Memory t;
    t.chunks.push_back({.bytes = {0, 7}, .errors = 3, .overruns = 1});
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_EQ(res.warning.message, "Received serial line errors");
    ASSERT_EQ(
        res.warning.description,
        "The port reported parity errors, framing errors, or breaks, and receive "
        "overruns. Check that the baud rate, parity, and data bits match the device."
    );
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{7.0}));
}

/// @brief it should name only the kinds of line error that a read reports.
TEST(Receiver, NamesEachKindOfLineError) {
    auto r = fixed();
    Memory t;
    t.chunks.push_back({.errors = 1});
    t.chunks.push_back({.overruns = 2});
    x::telem::Frame fr;
    ASSERT_EQ(
        r.read(t, fr).warning.description,
        "The port reported parity errors, framing errors, or breaks. Check that the "
        "baud rate, parity, and data bits match the device."
    );
    ASSERT_EQ(
        r.read(t, fr).warning.description,
        "The port reported receive overruns. Check that the baud rate, parity, and "
        "data bits match the device."
    );
    ASSERT_TRUE(r.read(t, fr).warning.empty());
}

/// @brief it should give equal warnings for reads with different counts of the same
/// kinds of line error.
TEST(Receiver, GivesSameWarningForDifferentLineErrorCounts) {
    auto r = fixed();
    Memory t;
    t.chunks.push_back({.errors = 3, .overruns = 1});
    t.chunks.push_back({.errors = 12, .overruns = 5});
    x::telem::Frame fr;
    const auto first = r.read(t, fr).warning;
    ASSERT_FALSE(first.empty());
    ASSERT_EQ(r.read(t, fr).warning, first);
}

/// @brief it should warn about the line errors of a read before a frame of the read
/// that it cannot decode.
TEST(Receiver, WarnsAboutLineErrorsBeforeDecodeErrors) {
    auto r = create(lines());
    Memory t;
    const std::string text = "oven\n";
    t.chunks.push_back(
        {.bytes = std::vector<std::uint8_t>(text.begin(), text.end()), .errors = 2}
    );
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_EQ(res.warning.message, "Received serial line errors");
}

/// @brief it should warn about the messages that a transport dropped, and decode the
/// frames of the read.
TEST(Receiver, WarnsAboutDroppedMessages) {
    auto r = fixed();
    Memory t;
    t.chunks.push_back({.bytes = {0, 7}, .dropped = 3});
    t.chunks.push_back({.bytes = {0, 8}});
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_EQ(res.warning.message, "Dropped messages");
    ASSERT_EQ(
        res.warning.description,
        "The device sent messages larger than its maximum message size, or more "
        "messages than it holds before the task reads them. Raise the maximum message "
        "size of the device."
    );
    ASSERT_TRUE(r.read(t, fr).warning.empty());
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{7.0, 8.0}));
}

/// @brief it should give equal warnings for reads with different counts of dropped
/// messages.
TEST(Receiver, GivesSameWarningForDifferentDropCounts) {
    auto r = fixed();
    Memory t;
    t.chunks.push_back({.dropped = 1});
    t.chunks.push_back({.dropped = 40});
    x::telem::Frame fr;
    const auto first = r.read(t, fr).warning;
    ASSERT_FALSE(first.empty());
    ASSERT_EQ(r.read(t, fr).warning, first);
}

/// @brief it should drop the bytes of a partial frame on reopen.
TEST(Receiver, DropsPartialFrameOnReopen) {
    auto r = fixed();
    Memory t;
    t.push(std::vector<std::uint8_t>{0});
    t.push(std::vector<std::uint8_t>{0, 7});
    x::telem::Frame fr;
    ASSERT_NIL(r.read(t, fr).error);
    r.reopen();
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{7.0}));
}

/// @brief it should drop the frames past BATCH that no read has decoded on reopen.
TEST(Receiver, DropsUndecodedFramesOnReopen) {
    auto r = fixed();
    Memory t;
    std::vector<std::uint8_t> chunk;
    for (std::size_t i = 0; i <= BATCH; i++)
        chunk.insert(chunk.end(), {0, 1});
    t.push(chunk);
    x::telem::Frame first;
    ASSERT_NIL(r.read(t, first).error);
    r.reopen();
    t.push(std::vector<std::uint8_t>{0, 200});
    x::telem::Frame second;
    ASSERT_NIL(r.read(t, second).error);
    ASSERT_EQ(second.series->at(0).values<double>(), (std::vector{200.0}));
}

/// @brief it should warn about a frame that it cannot decode, and read the frames after
/// it.
TEST(Receiver, WarnsAboutFrameItCannotDecode) {
    auto r = create(lines());
    Memory t;
    t.push("oven\noven,21.5\n");
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_EQ(res.warning.message, "Failed to decode message");
    ASSERT_EQ(res.warning.description, "field v: no value at position 1");
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{21.5}));
}

/// @brief it should read the word of a field as the value of its entry.
TEST(Receiver, ReadsWordAsValueOfEntry) {
    const synnax::enumeration::Enumeration valve{
        .key = x::uuid::create(),
        .name = "Valve",
        .entries = {{.key = "open", .value = 1, .name = "Open"}},
    };
    Config cfg{synnax::icd::JSONPayload{}, synnax::icd::DelimitedFraming{}};
    synnax::icd::FloatJSONField pos;
    pos.name = "pos";
    pos.pointer = "/pos";
    pos.states = synnax::icd::States{
        .enumeration = valve.key,
        .words = {{.text = "OPEN", .entry = "open"}},
    };
    cfg.bind<synnax::icd::JSONPayload>(pos, 2);
    auto r = ASSERT_NIL_P(
        Receiver::create(
            {cfg.entry()},
            {cfg.ic},
            cfg.channels,
            {{valve.key, valve}},
            false
        )
    );
    Memory t;
    t.push(std::string(R"({"pos": "OPEN"})") + "\n");
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_TRUE(res.warning.empty());
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{1.0}));
}

/// @brief it should write the other index groups of a frame with a field that does not
/// decode, and warn about the field.
TEST(Receiver, WarnsAboutFieldItCannotDecode) {
    Config cfg{synnax::icd::JSONPayload{}, synnax::icd::DelimitedFraming{}};
    synnax::icd::FloatJSONField v;
    v.name = "v";
    v.pointer = "/v";
    cfg.bind<synnax::icd::JSONPayload>(v, 2, 1);
    auto w = v;
    w.name = "w";
    w.pointer = "/w";
    cfg.bind<synnax::icd::JSONPayload>(w, 3, 4);
    auto r = create(cfg);
    Memory t;
    t.push(std::string(R"({"v": 1, "w": {}})") + "\n");
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_EQ(res.warning.message, "Failed to decode message");
    ASSERT_EQ(
        res.warning.description,
        "field w: expected a number or boolean, got an object"
    );
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{2}));
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{1.0}));
}

/// @brief it should skip a frame that belongs to no message without a warning.
TEST(Receiver, SkipsFrameOfNoMessage) {
    auto r = create(lines("T"));
    Memory t;
    t.push("X,1\nT,2\n");
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_TRUE(res.warning.empty());
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{2.0}));
}
/// @brief it should send the request at its first read and then once per period.
TEST(Receiver, SendsRequestAtRate) {
    Steady clock;
    auto r = polling(clock);
    Memory t;
    x::telem::Frame fr;
    const std::vector<std::vector<std::uint8_t>> one{{0xAA, 0x01}};
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(t.writes, one);
    clock.time += std::chrono::milliseconds(50);
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(t.writes, one);
    clock.time += std::chrono::milliseconds(50);
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(t.writes.size(), 2U);
}

/// @brief it should wait for bytes no later than the time of the next request.
TEST(Receiver, WaitsNoLaterThanNextRequest) {
    Steady clock;
    auto r = polling(clock);
    Memory t;
    x::telem::Frame fr;
    ASSERT_NIL(r.read(t, fr).error);
    clock.time += std::chrono::milliseconds(80);
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(t.timeouts, (std::vector{READ_TIMEOUT, 20 * x::telem::MILLISECOND}));
}

/// @brief it should send one request after a stall, not one for each missed period.
TEST(Receiver, SkipsMissedRequests) {
    Steady clock;
    auto r = polling(clock);
    Memory t;
    x::telem::Frame fr;
    ASSERT_NIL(r.read(t, fr).error);
    clock.time += std::chrono::milliseconds(350);
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(t.writes.size(), 2U);
    ASSERT_EQ(t.timeouts.back(), READ_TIMEOUT);
}

/// @brief it should send the request in the framing of the reader.
TEST(Receiver, FramesRequest) {
    Steady clock;
    auto cfg = lines();
    const auto rq = cfg.request(text("?"));
    auto r = create(cfg, {rq}, clock.clock());
    Memory t;
    x::telem::Frame fr;
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(t.writes, (std::vector<std::vector<std::uint8_t>>{{'?', '\n'}}));
}

/// @brief it should reject a request that the framing cannot hold.
TEST(Receiver, RejectsRequestThatFramingCannotHold) {
    auto cfg = pairs();
    const auto rq = cfg.request(bytes({1, 2, 3}));
    const auto err = refused({cfg.entry({rq})}, {cfg.ic}, cfg.channels);
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(
        err.data(),
        "the framing of ICD " + cfg.ic.name +
            " cannot hold the request of the entry that reads message \"frame\": "
            "the frame has 3 bytes, not the fixed length of 2"
    );
}

/// @brief it should send the value that a request gives a field with no default.
TEST(Receiver, SendsValueOfRequestField) {
    auto cfg = lines();
    synnax::icd::DelimitedTextField channel;
    channel.key = x::uuid::create();
    channel.name = "channel";
    channel.position = 1;
    auto rq = cfg.request(
        synnax::icd::TextPayload{.prefix = "READ", .fields = {channel}}
    );
    synnax::icd::ValueWriteBinding value;
    value.field = channel.key;
    value.value = synnax::icd::FloatWriteValue{.value = 3};
    rq.message.bindings = {value};
    auto r = create(cfg, {rq});
    Memory t;
    x::telem::Frame fr;
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(t.writes, (Writes{{'R', 'E', 'A', 'D', ',', '3', '\n'}}));
}

/// @returns the JSON payload of one field f, at the pointer /v.
template<typename Field>
synnax::icd::JSONPayload one_field(Field f) {
    f.key = x::uuid::create();
    f.name = "v";
    f.pointer = "/v";
    return synnax::icd::JSONPayload{.fields = {f}};
}

/// @returns the text of each write of t, with no newline delimiter.
std::vector<std::string> documents_of(const Memory &t) {
    std::vector<std::string> out;
    out.reserve(t.writes.size());
    for (const auto &w: t.writes)
        out.emplace_back(w.begin(), w.end() - 1);
    return out;
}

/// @brief it should send a new time in a field with a now default at each send.
TEST(Receiver, SendsNewTimeAtEachRequest) {
    Steady clock;
    auto cfg = documents(std::nullopt, 2, 1, "doc");
    synnax::icd::TimestampJSONField f;
    f.time_format = "unix_ns";
    f.default_ = synnax::icd::NowTimestampDefault{};
    const auto rq = cfg.request(one_field(f));
    auto r = create(cfg, {rq}, clock.clock());
    Memory t;
    x::telem::Frame fr;
    const auto before = x::telem::Timestamp::now();
    ASSERT_NIL(r.read(t, fr).error);
    const auto first = x::telem::Timestamp(
        std::stoll(documents_of(t).at(0).substr(std::string(R"({"v":)").size()))
    );
    ASSERT_GE(first, before);
    while (x::telem::Timestamp::now() <= first) {}
    clock.time += std::chrono::milliseconds(100);
    ASSERT_NIL(r.read(t, fr).error);
    const auto sent = documents_of(t);
    ASSERT_EQ(sent.size(), 2U);
    const auto second = x::telem::Timestamp(
        std::stoll(sent[1].substr(std::string(R"({"v":)").size()))
    );
    ASSERT_GT(second, first);
}

/// @brief it should send a new UUID in a field with a random default at each send.
TEST(Receiver, SendsNewUUIDAtEachRequest) {
    Steady clock;
    auto cfg = documents(std::nullopt, 2, 1, "doc");
    synnax::icd::UUIDJSONField f;
    f.default_ = synnax::icd::RandomUUIDDefault{};
    const auto rq = cfg.request(one_field(f));
    auto r = create(cfg, {rq}, clock.clock());
    Memory t;
    x::telem::Frame fr;
    ASSERT_NIL(r.read(t, fr).error);
    clock.time += std::chrono::milliseconds(100);
    ASSERT_NIL(r.read(t, fr).error);
    const auto sent = documents_of(t);
    ASSERT_EQ(sent.size(), 2U);
    const std::string open = R"({"v":")";
    for (const auto &doc: sent) {
        ASSERT_EQ(doc.substr(0, open.size()), open);
        ASSERT_NIL_P(x::uuid::UUID::parse(doc.substr(open.size(), 36)));
    }
    ASSERT_NE(sent[0], sent[1]);
}

/// @brief it should reject a request whose message the ICD does not have.
TEST(Receiver, RejectsRequestOfMissingMessage) {
    const auto cfg = pairs();
    const synnax::bus::Request rq{
        .message = {.message = x::uuid::create()},
        .rate = x::telem::Rate(10),
    };
    const auto err = refused({cfg.entry({rq})}, {cfg.ic}, cfg.channels);
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(err.data(), "the ICD device does not have the message");
}

/// @brief it should keep a partial frame until reads have waited READ_TIMEOUT in all,
/// even when the next request cuts each wait short.
TEST(Receiver, KeepsPartialFrameUntilReadTimeout) {
    Steady clock;
    auto r = polling(clock);
    Memory t;
    t.push(std::vector<std::uint8_t>{0});
    x::telem::Frame fr;
    ASSERT_NIL(r.read(t, fr).error);
    clock.time += std::chrono::milliseconds(60);
    ASSERT_TRUE(r.read(t, fr).warning.empty());
    clock.time += std::chrono::milliseconds(30);
    ASSERT_EQ(r.read(t, fr).warning.message, "Dropped invalid data");
    ASSERT_EQ(
        t.timeouts,
        (std::vector{
            READ_TIMEOUT,
            40 * x::telem::MILLISECOND,
            10 * x::telem::MILLISECOND
        })
    );
}

/// @brief it should return the error of a request that fails to send, and drop the
/// bytes in the framer.
TEST(Receiver, DropsBytesWhenRequestFails) {
    Steady clock;
    auto r = polling(clock);
    Memory t;
    t.push(std::vector<std::uint8_t>{0});
    x::telem::Frame fr;
    ASSERT_NIL(r.read(t, fr).error);
    t.write_err = x::errors::Error(transport::UNREACHABLE_ERROR, "the port closed");
    clock.time += std::chrono::milliseconds(100);
    ASSERT_OCCURRED_AS(r.read(t, fr).error, transport::UNREACHABLE_ERROR);
    t.write_err = x::errors::NIL;
    t.push(std::vector<std::uint8_t>{0, 7});
    clock.time += std::chrono::milliseconds(100);
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{7.0}));
}

/// @brief returns channels a merged with channels b.
std::map<synnax::channel::Key, synnax::channel::Channel> merged(
    std::map<synnax::channel::Key, synnax::channel::Channel> a,
    const std::map<synnax::channel::Key, synnax::channel::Channel> &b
) {
    a.insert(b.begin(), b.end());
    return a;
}

/// @returns the entry of cfg, which sends a message of start when the transport opens,
/// and sends requests.
synnax::bus::ReadEntry starting(
    Config &cfg,
    synnax::icd::Payload start,
    std::vector<synnax::bus::Request> requests = {}
) {
    auto entry = cfg.entry(std::move(requests));
    entry.start_request = cfg.add(std::move(start));
    return entry;
}

/// @brief it should send the start request once, at the first read.
TEST(Receiver, SendsStartRequestAtFirstRead) {
    auto cfg = lines();
    const auto entry = starting(cfg, text("go"));
    auto r = ASSERT_NIL_P(receiver({entry}, {cfg.ic}, cfg.channels, false));
    Memory t;
    x::telem::Frame fr;
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(t.writes, (Writes{{'g', 'o', '\n'}}));
}

/// @brief it should send the start request again at the first read after a reopen.
TEST(Receiver, SendsStartRequestAgainAfterReopen) {
    auto cfg = lines();
    const auto entry = starting(cfg, text("go"));
    auto r = ASSERT_NIL_P(receiver({entry}, {cfg.ic}, cfg.channels, false));
    Memory t;
    x::telem::Frame fr;
    ASSERT_NIL(r.read(t, fr).error);
    r.reopen();
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(t.writes, (Writes{{'g', 'o', '\n'}, {'g', 'o', '\n'}}));
}

/// @brief it should send a new UUID in the start request at each connection.
TEST(Receiver, SendsNewUUIDInStartRequestAfterReopen) {
    auto cfg = documents(std::nullopt, 2, 1, "doc");
    synnax::icd::UUIDJSONField f;
    f.default_ = synnax::icd::RandomUUIDDefault{};
    const auto entry = starting(cfg, one_field(f));
    auto r = ASSERT_NIL_P(receiver({entry}, {cfg.ic}, cfg.channels, false));
    Memory t;
    x::telem::Frame fr;
    ASSERT_NIL(r.read(t, fr).error);
    r.reopen();
    ASSERT_NIL(r.read(t, fr).error);
    const auto sent = documents_of(t);
    ASSERT_EQ(sent.size(), 2U);
    ASSERT_NE(sent[0], sent[1]);
}

/// @brief it should send the start request of each entry in task order, before the
/// first request.
TEST(Receiver, SendsStartRequestsInTaskOrderBeforeFirstRequest) {
    auto a = lines("A", 2, 1, "first");
    const auto b = lines("B", 3, 4, "second");
    auto c = lines("C", 5, 6, "third");
    Steady clock;
    const auto rq = a.request(text("?"));
    const auto first = starting(a, text("a"), {rq});
    const auto third = starting(c, text("c"));
    auto r = ASSERT_NIL_P(receiver(
        {first, b.entry(), third},
        {a.ic, b.ic, c.ic},
        merged(merged(a.channels, b.channels), c.channels),
        false,
        clock.clock()
    ));
    Memory t;
    x::telem::Frame fr;
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(t.writes, (Writes{{'a', '\n'}, {'c', '\n'}, {'?', '\n'}}));
}

/// @brief it should send the start request of a datagram ICD with no framing whole.
TEST(Receiver, SendsStartRequestWholeOnDatagram) {
    auto cfg = pairs(std::nullopt);
    const auto entry = starting(cfg, text(R"({"op":"sub"})"));
    auto r = ASSERT_NIL_P(receiver({entry}, {cfg.ic}, cfg.channels, true));
    Memory t;
    x::telem::Frame fr;
    ASSERT_NIL(r.read(t, fr).error);
    const std::string want = R"({"op":"sub"})";
    ASSERT_EQ(t.writes, (Writes{{want.begin(), want.end()}}));
}

/// @brief it should send each start request and request in the frame kind of its own
/// message: binary for a binary message, and text for a text or JSON message.
TEST(Receiver, SendsRequestsInFrameKindOfTheirMessages) {
    using transport::FrameKind;
    const std::vector<std::tuple<std::string, synnax::icd::Payload, FrameKind>> cases{
        {"binary", bytes({1}), FrameKind::BINARY},
        {"text", text("sub"), FrameKind::TEXT},
        {"JSON", synnax::icd::JSONPayload{}, FrameKind::TEXT},
    };
    for (const auto &[name, payload, kind]: cases) {
        SCOPED_TRACE(name);
        auto cfg = pairs(std::nullopt);
        const auto rq = cfg.request(payload);
        const auto entry = starting(cfg, payload, {rq});
        auto r = ASSERT_NIL_P(receiver({entry}, {cfg.ic}, cfg.channels, true));
        Memory t;
        x::telem::Frame fr;
        ASSERT_NIL(r.read(t, fr).error);
        EXPECT_EQ(t.kinds, (std::vector{kind, kind}));
    }
}

/// @brief it should send the requests of an entry of JSON messages as text with no
/// framing, a newline delimiter, or a fixed length, and as binary in a COBS framing,
/// whose bytes are not UTF-8.
TEST(Receiver, SendsRequestsAsTextOnlyInFramingThatKeepsText) {
    using transport::FrameKind;
    const std::vector<
        std::tuple<std::string, std::optional<synnax::icd::Framing>, FrameKind>>
        cases{
            {"no framing", std::nullopt, FrameKind::TEXT},
            {"newline",
             synnax::icd::DelimitedFraming{.delimiter = "\n"},
             FrameKind::TEXT},
            {"fixed", synnax::icd::FixedFraming{.length = 2}, FrameKind::TEXT},
            {"COBS", synnax::icd::CobsFraming{}, FrameKind::BINARY},
    };
    for (const auto &[name, framing, kind]: cases) {
        SCOPED_TRACE(name);
        auto cfg = documents(std::nullopt, 2, 1, "doc");
        cfg.ic.framing = framing;
        const auto rq = cfg.request(synnax::icd::JSONPayload{});
        const auto entry = starting(cfg, synnax::icd::JSONPayload{}, {rq});
        auto r = ASSERT_NIL_P(receiver({entry}, {cfg.ic}, cfg.channels, true));
        Memory t;
        x::telem::Frame fr;
        ASSERT_NIL(r.read(t, fr).error);
        EXPECT_EQ(t.kinds, (std::vector{kind, kind}));
    }
}

/// @brief it should send a text start request as text from an entry that reads binary
/// messages, and as binary in a COBS framing.
TEST(Receiver, SendsTextStartRequestAsTextUnlessFramingDropsText) {
    using transport::FrameKind;
    const std::vector<
        std::tuple<std::string, std::optional<synnax::icd::Framing>, FrameKind>>
        cases{
            {"no framing", std::nullopt, FrameKind::TEXT},
            {"COBS", synnax::icd::CobsFraming{}, FrameKind::BINARY},
    };
    for (const auto &[name, framing, kind]: cases) {
        SCOPED_TRACE(name);
        auto binary = pairs(framing);
        synnax::bus::ReadEntry empty{.icd = binary.ic.key};
        empty.start_request = binary.add(text("go"));
        auto r = ASSERT_NIL_P(
            receiver({binary.entry(), empty}, {binary.ic}, binary.channels, true)
        );
        Memory t;
        x::telem::Frame fr;
        ASSERT_NIL(r.read(t, fr).error);
        EXPECT_EQ(t.kinds, (std::vector{kind}));
    }
}

/// @brief it should reject a start request that the framing cannot hold.
TEST(Receiver, RejectsStartRequestThatFramingCannotHold) {
    auto cfg = pairs();
    const auto entry = starting(cfg, text("abc"));
    const auto err = refused({entry}, {cfg.ic}, cfg.channels);
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(
        err.data(),
        "the framing of ICD " + cfg.ic.name +
            " cannot hold the start request of the entry that reads message "
            "\"frame\": the frame has 3 bytes, not the fixed length of 2"
    );
}

/// @brief it should return the error of a start request that fails to send, and send
/// that request and those after it at the next read, but not those that went out.
TEST(Receiver, SendsStartRequestsThatFailedAtNextRead) {
    auto a = lines("A", 2, 1, "first");
    auto b = lines("B", 3, 4, "second");
    const auto first = starting(a, text("a"));
    const auto second = starting(b, text("b"));
    auto r = ASSERT_NIL_P(
        receiver({first, second}, {a.ic, b.ic}, merged(a.channels, b.channels), false)
    );
    Memory t;
    t.write_err = x::errors::Error(transport::UNREACHABLE_ERROR, "the port is busy");
    t.allowed = 1;
    x::telem::Frame fr;
    ASSERT_OCCURRED_AS(r.read(t, fr).error, transport::UNREACHABLE_ERROR);
    t.write_err = x::errors::NIL;
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(t.writes, (Writes{{'a', '\n'}, {'b', '\n'}}));
}

/// @brief it should give each frame to the entry with a message that matches it.
TEST(Receiver, GivesFrameToEntryWithMatchingMessage) {
    const auto a = lines("A", 2, 1, "first");
    const auto b = lines("B", 3, 4, "second");
    auto r = ASSERT_NIL_P(receiver(
        {a.entry(), b.entry()},
        {a.ic, b.ic},
        merged(a.channels, b.channels),
        false
    ));
    Memory t;
    t.push("B,2\nA,1\n");
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_TRUE(res.warning.empty());
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{3, 2}));
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{2.0}));
    ASSERT_EQ(fr.series->at(1).values<double>(), (std::vector{1.0}));
}

/// @brief it should list the channels, the time groups, and the index channels of each
/// entry.
TEST(Receiver, ListsChannelsOfEachEntry) {
    const auto a = lines("A", 2, 1, "first");
    const auto b = lines("B", 3, 4, "second");
    const auto r = ASSERT_NIL_P(receiver(
        {a.entry(), b.entry()},
        {a.ic, b.ic},
        merged(a.channels, b.channels),
        false
    ));
    ASSERT_EQ(r.channels(), (std::vector<synnax::channel::Key>{2, 3}));
    ASSERT_EQ(
        r.time_groups(),
        (std::vector<std::vector<synnax::channel::Key>>{{2}, {3}})
    );
    ASSERT_EQ(r.indexes(), (std::vector<synnax::channel::Key>{1, 4}));
}

/// @brief it should open the writer of the source on the bound channels and the index
/// channels of the entries, timed by one group for each index.
TEST(Source, WritesBoundChannelsAndIndexes) {
    for (const bool disabled: {false, true}) {
        const auto a = lines("A", 2, 1, "first");
        const auto b = lines("B", 3, 4, "second");
        auto r = ASSERT_NIL_P(receiver(
            {a.entry(), b.entry()},
            {a.ic, b.ic},
            merged(a.channels, b.channels),
            false
        ));
        const Source src(nullptr, nullptr, std::move(r), {}, disabled);
        const auto cfg = src.writer_config();
        ASSERT_EQ(cfg.channels, (std::vector<synnax::channel::Key>{2, 3, 1, 4}));
        ASSERT_EQ(
            cfg.time_groups,
            (std::vector<std::vector<synnax::channel::Key>>{{2}, {3}})
        );
        ASSERT_EQ(cfg.mode, common::data_saving_writer_mode(disabled));
    }
}

/// @brief it should give each line to the entry whose message has the longest prefix
/// that starts it, whatever the task order.
TEST(Receiver, GivesLineToLongestPrefixAcrossEntries) {
    const auto a = lines("$GP", 2, 1, "first");
    const auto b = lines("$GPGGA", 3, 4, "second");
    for (const auto &entries:
         {std::vector{a.entry(), b.entry()}, {b.entry(), a.entry()}}) {
        auto r = ASSERT_NIL_P(
            receiver(entries, {a.ic, b.ic}, merged(a.channels, b.channels), false)
        );
        Memory t;
        t.push("$GPGGA,5\n$GPRMC,7\n");
        x::telem::Frame fr;
        const auto res = r.read(t, fr);
        ASSERT_NIL(res.error);
        ASSERT_TRUE(res.warning.empty());
        ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{3, 2}));
        ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{5.0}));
        ASSERT_EQ(fr.series->at(1).values<double>(), (std::vector{7.0}));
    }
}

/// @brief it should refuse two entries whose messages have the same prefix.
TEST(Receiver, RejectsEntriesWithOnePrefix) {
    const auto a = lines("T", 2, 1, "first");
    const auto b = lines("T", 3, 4, "second");
    const auto err = refused(
        {a.entry(), b.entry()},
        {a.ic, b.ic},
        merged(a.channels, b.channels)
    );
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(
        err.data(),
        R"(messages frame of ICD first and frame of ICD second have the same prefix "T")"
    );
}

/// @brief it should refuse a JSON entry and a text entry on one transport, as it
/// refuses messages of different formats in one entry.
TEST(Receiver, RejectsJSONAndTextEntries) {
    const auto a = documents(std::nullopt, 2, 1, "first");
    const auto b = lines("T", 3, 4, "second");
    const auto err = refused(
        {a.entry(), b.entry()},
        {a.ic, b.ic},
        merged(a.channels, b.channels)
    );
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(
        err.data(),
        "messages frame of ICD first and frame of ICD second have different formats"
    );
}

/// @brief it should warn about a frame that no entry can parse.
TEST(Receiver, WarnsAboutFrameThatNoEntryMatches) {
    synnax::icd::StringJSONMatch first;
    first.pointer = "/type";
    first.value = "a";
    auto second = first;
    second.value = "b";
    const auto a = documents(first, 2, 1, "first");
    const auto b = documents(second, 3, 4, "second");
    auto r = ASSERT_NIL_P(receiver(
        {a.entry(), b.entry()},
        {a.ic, b.ic},
        merged(a.channels, b.channels),
        false
    ));
    Memory t;
    t.push("not json\n");
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_EQ(res.warning.message, "Failed to decode message");
    ASSERT_EQ(res.warning.description, "invalid character 'o' after offset 1");
    ASSERT_TRUE(fr.empty());
}

/// @brief it should drop a JSON line whose index field repeats the last timestamp, and
/// warn once the index has not increased for the stall delay.
TEST(Receiver, WarnsWhenIndexFieldStalls) {
    auto cfg = documents(std::nullopt, 2, 1, "doc");
    synnax::icd::TimestampJSONField ts;
    ts.name = "t";
    ts.pointer = "/t";
    ts.time_format = "unix_ns";
    cfg.bind<synnax::icd::JSONPayload>(ts, 1);
    cfg.channels.insert_or_assign(1, channel(1, x::telem::TIMESTAMP_T, 1));
    cfg.read.time = cfg.read.bindings.back().field;
    auto r = create(cfg);
    Memory t;
    t.push(
        R"({"v": 1, "t": 5})"
        "\n"
    );
    x::telem::Frame first;
    const auto first_res = r.read(t, first);
    ASSERT_NIL(first_res.error);
    ASSERT_TRUE(first_res.warning.empty());
    ASSERT_EQ(times(first, 0), (std::vector<std::int64_t>{5}));
    t.push(
        R"({"v": 2, "t": 5})"
        "\n"
    );
    t.time = ARRIVED + x::telem::SECOND;
    x::telem::Frame early;
    const auto early_res = r.read(t, early);
    ASSERT_NIL(early_res.error);
    ASSERT_TRUE(early_res.warning.empty());
    ASSERT_TRUE(early.empty());
    t.push(
        R"({"v": 3, "t": 5})"
        "\n"
    );
    t.time = ARRIVED + icd::STALL_WARNING_DELAY;
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_TRUE(fr.empty());
    ASSERT_EQ(res.warning.message, "Index timestamps not increasing");
    ASSERT_EQ(
        res.warning.description,
        "The timestamps of " + cfg.channels.at(1).name +
            " have not increased for 5s or more, so the Driver drops their samples. "
            "Check that the device updates its clock"
    );
}

/// @brief it should give a binary frame to the entry with a message whose identifier it
/// meets.
TEST(Receiver, GivesBinaryFrameToEntryWithMatchingIdentifier) {
    const auto a = tagged(1, 2, 1, "first");
    const auto b = tagged(2, 3, 4, "second");
    auto r = ASSERT_NIL_P(receiver(
        {a.entry(), b.entry()},
        {a.ic, b.ic},
        merged(a.channels, b.channels),
        false
    ));
    Memory t;
    t.push(std::vector<std::uint8_t>{2, 7, 1, 5});
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_TRUE(res.warning.empty());
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{3, 2}));
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{7.0}));
    ASSERT_EQ(fr.series->at(1).values<double>(), (std::vector{5.0}));
}

/// @brief it should give a JSON frame to the entry with a message whose rule it meets.
TEST(Receiver, GivesJSONFrameToEntryWhoseRuleItMeets) {
    synnax::icd::StringJSONMatch first;
    first.pointer = "/type";
    first.value = "a";
    auto second = first;
    second.value = "b";
    const auto a = documents(first, 2, 1, "first");
    const auto b = documents(second, 3, 4, "second");
    auto r = ASSERT_NIL_P(receiver(
        {a.entry(), b.entry()},
        {a.ic, b.ic},
        merged(a.channels, b.channels),
        false
    ));
    Memory t;
    t.push(std::string(R"({"type": "b", "v": 7})") + "\n");
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_TRUE(res.warning.empty());
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{3}));
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{7.0}));
}

/// @brief it should read two entries that read different messages of one ICD.
TEST(Receiver, ReadsEntriesOfOneICDWithDifferentMessages) {
    auto a = lines("A", 2, 1);
    const auto b = lines("B", 3, 4);
    a.ic.messages.push_back(b.ic.messages.front());
    const synnax::bus::ReadEntry second{.icd = a.ic.key, .messages = {b.read}};
    auto r = ASSERT_NIL_P(
        receiver({a.entry(), second}, {a.ic}, merged(a.channels, b.channels), false)
    );
    Memory t;
    t.push("B,2\n");
    x::telem::Frame fr;
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{3}));
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{2.0}));
}

/// @brief it should name the messages of the entry whose request the framing cannot
/// hold, when two entries read one ICD.
TEST(Receiver, NamesMessagesOfEntryWhoseRequestFramingCannotHold) {
    auto a = lines("A", 2, 1);
    auto b = lines("B", 3, 4);
    b.ic.messages.front().name = "reply";
    a.ic.messages.push_back(b.ic.messages.front());
    const auto first = a.entry({a.request(text("a"), 1)});
    const synnax::bus::ReadEntry second{
        .icd = a.ic.key,
        .messages = {b.read},
        .requests = {a.request(text("b\n"), Replies{b.read.message}, 1)},
    };
    const auto err = refused({first, second}, {a.ic}, merged(a.channels, b.channels));
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(
        err.data(),
        "the framing of ICD device cannot hold the request of the entry that reads "
        "message \"reply\": the frame holds the delimiter"
    );
}

/// @brief it should say that the entry reads no messages when the framing cannot hold
/// the request of an entry with no messages.
TEST(Receiver, SaysEntryReadsNoMessagesWhenFramingCannotHoldItsRequest) {
    auto a = lines("A", 2, 1);
    const synnax::bus::ReadEntry empty{
        .icd = a.ic.key,
        .requests = {a.request(text("b\n"), 1)},
    };
    const auto err = refused({a.entry(), empty}, {a.ic}, a.channels);
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(
        err.data(),
        "the framing of ICD device cannot hold the request of the entry that reads "
        "no messages: the frame holds the delimiter"
    );
}

/// @brief returns a receiver of lines that start with A or B, whose two entries send
/// the requests a and b at rates a_hz and b_hz on clock. The request a names A as its
/// reply, and b names B.
Receiver polling_two(Steady &clock, const double a_hz, const double b_hz) {
    auto a = lines("A", 2, 1, "first");
    auto b = lines("B", 3, 4, "second");
    const auto ra = a.request(text("a"), a_hz);
    const auto rb = b.request(text("b"), b_hz);
    return ASSERT_NIL_P(receiver(
        {a.entry({ra}), b.entry({rb})},
        {a.ic, b.ic},
        merged(a.channels, b.channels),
        false,
        clock.clock()
    ));
}

/// @brief it should send the request of each entry on its own period when each reply
/// comes at once, and wait for bytes no later than the next request of any entry.
TEST(Receiver, SendsRequestOfEachEntryOnItsOwnPeriod) {
    Steady clock;
    auto r = polling_two(clock, 10, 4);
    Memory t;
    x::telem::Frame fr;
    const auto replied = [&](const std::string &line) {
        t.push(line + "\n");
        return r.read(t, fr).error;
    };
    ASSERT_NIL(replied("A,1"));
    ASSERT_NIL(replied("B,1"));
    clock.time += std::chrono::milliseconds(100);
    ASSERT_NIL(replied("A,2"));
    clock.time += std::chrono::milliseconds(100);
    ASSERT_NIL(replied("A,3"));
    clock.time += std::chrono::milliseconds(40);
    ASSERT_NIL(r.read(t, fr).error);
    clock.time += std::chrono::milliseconds(10);
    ASSERT_NIL(replied("B,2"));
    const std::vector<std::vector<std::uint8_t>> sent{
        {'a', '\n'},
        {'b', '\n'},
        {'a', '\n'},
        {'a', '\n'},
        {'b', '\n'},
    };
    ASSERT_EQ(t.writes, sent);
    ASSERT_EQ(
        t.timeouts,
        (std::vector{
            READ_TIMEOUT,
            READ_TIMEOUT,
            READ_TIMEOUT,
            READ_TIMEOUT,
            10 * x::telem::MILLISECOND,
            READ_TIMEOUT,
        })
    );
}

/// @brief it should send no request while the reply to the last one is due, and send
/// the next after REPLY_TIME when no reply comes and the message states no reply time.
TEST(Receiver, SendsNextRequestAfterReplyTime) {
    Steady clock;
    auto r = polling_two(clock, 10, 10);
    Memory t;
    x::telem::Frame fr;
    const std::vector<std::vector<std::uint8_t>> first{{'a', '\n'}};
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(t.writes, first);
    clock.time += std::chrono::milliseconds(60);
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(t.writes, first);
    clock.time += std::chrono::milliseconds(40);
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(
        t.writes,
        (std::vector<std::vector<std::uint8_t>>{{'a', '\n'}, {'b', '\n'}})
    );
    ASSERT_EQ(
        t.timeouts,
        (std::vector{READ_TIMEOUT, 40 * x::telem::MILLISECOND, READ_TIMEOUT})
    );
}

/// @brief it should send the next request as soon as a reply that the message of the
/// last one names arrives, and keep waiting through a frame of another message.
TEST(Receiver, SendsNextRequestOnReply) {
    Steady clock;
    auto r = polling_two(clock, 10, 10);
    Memory t;
    t.push("B,9\n");
    t.push("A,1\n");
    x::telem::Frame fr;
    const std::vector<std::vector<std::uint8_t>> first{{'a', '\n'}};
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(t.writes, first);
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(t.writes, first);
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(
        t.writes,
        (std::vector<std::vector<std::uint8_t>>{{'a', '\n'}, {'b', '\n'}})
    );
}

/// @brief it should hold the next request for the reply time that the message of the
/// last request states.
TEST(Receiver, HoldsNextRequestForReplyTimeOfMessage) {
    Steady clock;
    auto a = lines("A", 2, 1, "first");
    auto b = lines("B", 3, 4, "second");
    const auto ra = a.request(text("a"));
    a.ic.messages.back().reply_time = 30 * x::telem::MILLISECOND;
    const auto rb = b.request(text("b"));
    auto r = ASSERT_NIL_P(receiver(
        {a.entry({ra}), b.entry({rb})},
        {a.ic, b.ic},
        merged(a.channels, b.channels),
        false,
        clock.clock()
    ));
    Memory t;
    x::telem::Frame fr;
    ASSERT_NIL(r.read(t, fr).error);
    clock.time += std::chrono::milliseconds(29);
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(t.writes, (Writes{{'a', '\n'}}));
    clock.time += std::chrono::milliseconds(1);
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(t.writes, (Writes{{'a', '\n'}, {'b', '\n'}}));
    ASSERT_EQ(
        t.timeouts,
        (std::vector{30 * x::telem::MILLISECOND, x::telem::MILLISECOND, READ_TIMEOUT})
    );
}

/// @brief it should hold the next request for the whole reply time of a request whose
/// message names no replies, through the frames that arrive.
TEST(Receiver, HoldsNextRequestForReplyTimeOfRequestWithNoReplies) {
    Steady clock;
    auto a = lines("A", 2, 1, "first");
    auto b = lines("B", 3, 4, "second");
    const auto ra = a.request(text("a"), Replies{});
    const auto rb = b.request(text("b"));
    auto r = ASSERT_NIL_P(receiver(
        {a.entry({ra}), b.entry({rb})},
        {a.ic, b.ic},
        merged(a.channels, b.channels),
        false,
        clock.clock()
    ));
    Memory t;
    t.push("A,1\n");
    x::telem::Frame fr;
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(t.writes, (Writes{{'a', '\n'}}));
    clock.time += std::chrono::milliseconds(100);
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(t.writes, (Writes{{'a', '\n'}, {'b', '\n'}}));
}

/// @brief Unruled holds the config of two messages X and Y of one ICD, read by two
/// entries, whose lines have no prefix and hold the value of channel 2 or 3.
struct Unruled {
    Config x = lines("", 2, 1);
    Config y = lines("", 3, 4);
    synnax::bus::ReadEntry second;

    Unruled() {
        this->x.ic.messages.front().name = "X";
        this->y.ic.messages.front().name = "Y";
        this->x.ic.messages.push_back(this->y.ic.messages.front());
        this->second = {.icd = this->x.ic.key, .messages = {this->y.read}};
    }

    /// @returns the error of a receiver whose entries send requests.
    x::errors::Error refused(
        std::vector<synnax::bus::Request> x_requests,
        std::vector<synnax::bus::Request> y_requests = {}
    ) {
        auto second = this->second;
        second.requests = std::move(y_requests);
        return receiver(
                   {this->x.entry(std::move(x_requests)), second},
                   {this->x.ic},
                   merged(this->x.channels, this->y.channels),
                   false
        )
            .second;
    }
};

/// @brief it should read a line that no prefix claims as the reply of the request that
/// waits, when each request names one reply with no prefix.
TEST(Receiver, ReadsLineWithNoPrefixAsReplyOfRequestThatWaits) {
    Unruled u;
    const auto qx = u.x.request(text("?X"));
    const auto qy = u.x.request(text("?Y"), Replies{u.y.read.message});
    auto second = u.second;
    second.requests = {qy};
    auto r = ASSERT_NIL_P(receiver(
        {u.x.entry({qx}), second},
        {u.x.ic},
        merged(u.x.channels, u.y.channels),
        false
    ));
    Memory t;
    t.push(",5\n");
    t.push(",6\n");
    x::telem::Frame fr;
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(t.writes, (Writes{{'?', 'X', '\n'}, {'?', 'Y', '\n'}}));
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{2, 3}));
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{5.0}));
    ASSERT_EQ(fr.series->at(1).values<double>(), (std::vector{6.0}));
}

/// @brief it should drop a line that no prefix claims when no request waits for a reply
/// and two messages have no prefix.
TEST(Receiver, DropsLineWithNoPrefixWhenNoRequestWaits) {
    Unruled u;
    const auto qx = u.x.request(text("?X"));
    const auto qy = u.x.request(text("?Y"), Replies{u.y.read.message});
    auto second = u.second;
    second.requests = {qy};
    auto r = ASSERT_NIL_P(receiver(
        {u.x.entry({qx}), second},
        {u.x.ic},
        merged(u.x.channels, u.y.channels),
        false
    ));
    Memory t;
    t.push(",5\n,7\n");
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_TRUE(res.warning.empty());
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{2}));
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{5.0}));
}

/// @brief it should drop, with a warning, a line with no prefix that began to arrive
/// before the next request went out, and read the reply to that request as its own.
TEST(Receiver, DropsLateReplyThatBeganBeforeNextRequest) {
    Steady clock;
    Unruled u;
    const auto qx = u.x.request(text("?X"));
    const auto qy = u.x.request(text("?Y"), Replies{u.y.read.message});
    auto second = u.second;
    second.requests = {qy};
    auto r = ASSERT_NIL_P(receiver(
        {u.x.entry({qx}), second},
        {u.x.ic},
        merged(u.x.channels, u.y.channels),
        false,
        clock.clock()
    ));
    Memory t;
    t.push(",5");
    t.push("\n");
    t.push(",6\n");
    x::telem::Frame first;
    ASSERT_NIL(r.read(t, first).error);
    ASSERT_TRUE(first.empty());
    clock.time += std::chrono::milliseconds(100);
    x::telem::Frame late;
    const auto res = r.read(t, late);
    ASSERT_NIL(res.error);
    ASSERT_EQ(t.writes, (Writes{{'?', 'X', '\n'}, {'?', 'Y', '\n'}}));
    ASSERT_TRUE(late.empty());
    ASSERT_EQ(res.warning.message, "Dropped late reply");
    ASSERT_EQ(
        res.warning.description,
        "A reply to message request 2 arrived after its reply time. It has no "
        "identifier, prefix, or match rule, so it could be the reply to the next "
        "request. Raise the reply time of message request 2."
    );
    x::telem::Frame reply;
    ASSERT_NIL(r.read(t, reply).error);
    ASSERT_EQ(*reply.channels, (std::vector<std::uint32_t>{3}));
    ASSERT_EQ(reply.series->at(0).values<double>(), (std::vector{6.0}));
}

/// @brief it should refuse a request that names two replies with no prefix, because
/// the task cannot tell them apart.
TEST(Receiver, RejectsRequestThatNamesTwoRepliesWithNoPrefix) {
    Unruled u;
    const auto err = u.refused(
        {u.x.request(text("?"), Replies{u.x.read.message, u.y.read.message})}
    );
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(err.data(), "messages X and Y both have no prefix");
}

/// @brief it should not read a payload with no prefix as either reply of a request
/// that names two replies with no prefix, even when other requests name each of them.
TEST(Receiver, ReadsNoReplyOfRequestThatNamesTwoRepliesWithNoPrefix) {
    Unruled u;
    const auto both = u.x.request(
        text("?"),
        Replies{u.x.read.message, u.y.read.message}
    );
    const auto qx = u.x.request(text("?X"));
    auto second = u.second;
    second.requests = {u.x.request(text("?Y"), Replies{u.y.read.message})};
    auto r = ASSERT_NIL_P(receiver(
        {u.x.entry({both, qx}), second},
        {u.x.ic},
        merged(u.x.channels, u.y.channels),
        false
    ));
    Memory t;
    t.push(",5\n");
    x::telem::Frame fr;
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(t.writes, (Writes{{'?', '\n'}}));
    ASSERT_TRUE(fr.empty());
}

/// @brief it should refuse two messages with no prefix when no request names one of
/// them as its reply.
TEST(Receiver, RejectsMessageWithNoPrefixThatNoRequestNames) {
    Unruled u;
    const auto err = u.refused({u.x.request(text("?X"))});
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(err.data(), "messages X and Y both have no prefix");
}

/// @brief it should not count a start request as one that names its replies.
TEST(Receiver, DoesNotCountStartRequestAsNamingReplies) {
    Unruled u;
    auto start = u.x.add(text("go"), Replies{u.x.read.message, u.y.read.message});
    auto second = u.second;
    second.start_request = start;
    const auto err = receiver(
                         {u.x.entry(), second},
                         {u.x.ic},
                         merged(u.x.channels, u.y.channels),
                         false
    )
                         .second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(err.data(), "messages X and Y both have no prefix");
}

/// @brief it should refuse two entries that read one message of one ICD, because a
/// frame of it could belong to either.
TEST(Receiver, RejectsEntriesThatReadOneMessage) {
    const auto cfg = pairs();
    const auto err = refused({cfg.entry(), cfg.entry()}, {cfg.ic}, cfg.channels);
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(err.data(), "message frame is read twice");
}

/// @brief it should give an entry that reads a binary message with no identifier each
/// frame that no later entry matches.
TEST(Receiver, GivesFrameOfNoOtherEntryToEarlierBinaryCatchAll) {
    const auto a = pairs();
    const auto b = tagged(1, 3, 4, "second");
    auto r = ASSERT_NIL_P(receiver(
        {a.entry(), b.entry()},
        {a.ic, b.ic},
        merged(a.channels, b.channels),
        false
    ));
    Memory t;
    t.push(std::vector<std::uint8_t>{1, 5, 2, 7});
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_TRUE(res.warning.empty());
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{3, 2}));
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{5.0}));
    ASSERT_EQ(fr.series->at(1).values<double>(), (std::vector{7.0}));
}

/// @brief it should give an entry that reads a text message with no prefix each frame
/// that no later entry matches.
TEST(Receiver, GivesFrameOfNoOtherEntryToEarlierTextCatchAll) {
    const auto a = lines("", 2, 1, "first");
    const auto b = lines("T", 3, 4, "second");
    auto r = ASSERT_NIL_P(receiver(
        {a.entry(), b.entry()},
        {a.ic, b.ic},
        merged(a.channels, b.channels),
        false
    ));
    Memory t;
    t.push("T,5\nX,7\n");
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_TRUE(res.warning.empty());
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{3, 2}));
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{5.0}));
    ASSERT_EQ(fr.series->at(1).values<double>(), (std::vector{7.0}));
}

/// @brief it should give an entry that reads a JSON message with no match rule each
/// document that no later entry matches.
TEST(Receiver, GivesDocumentOfNoOtherEntryToEarlierJSONCatchAll) {
    const auto a = documents(std::nullopt, 2, 1, "first");
    synnax::icd::StringJSONMatch rule;
    rule.pointer = "/type";
    rule.value = "b";
    const auto b = documents(rule, 3, 4, "second");
    auto r = ASSERT_NIL_P(receiver(
        {a.entry(), b.entry()},
        {a.ic, b.ic},
        merged(a.channels, b.channels),
        false
    ));
    Memory t;
    t.push(
        std::string(R"({"type": "b", "v": 5})") + "\n" + R"({"type": "a", "v": 7})" +
        "\n"
    );
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_TRUE(res.warning.empty());
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{3, 2}));
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{5.0}));
    ASSERT_EQ(fr.series->at(1).values<double>(), (std::vector{7.0}));
}

/// @brief it should give the last entry, which reads a message with no prefix, each
/// frame that no earlier entry matches.
TEST(Receiver, GivesFrameOfNoOtherEntryToLastCatchAll) {
    const auto a = lines("T", 2, 1, "first");
    const auto b = lines("", 3, 4, "second");
    auto r = ASSERT_NIL_P(receiver(
        {a.entry(), b.entry()},
        {a.ic, b.ic},
        merged(a.channels, b.channels),
        false
    ));
    Memory t;
    t.push("T,5\nX,7\n");
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_TRUE(res.warning.empty());
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{2, 3}));
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{5.0}));
    ASSERT_EQ(fr.series->at(1).values<double>(), (std::vector{7.0}));
}

/// @brief it should refuse a JSON entry and a binary entry on one transport, as it
/// refuses messages of different formats in one entry.
TEST(Receiver, RejectsJSONAndBinaryEntries) {
    const auto a = documents(std::nullopt, 2, 1, "first");
    Config b{synnax::icd::BinaryPayload{}, synnax::icd::DelimitedFraming{}, "second"};
    b.bind<synnax::icd::BinaryPayload>(byte_field("v", 1), 3, 4);
    const auto err = refused(
        {a.entry(), b.entry()},
        {a.ic, b.ic},
        merged(a.channels, b.channels)
    );
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(
        err.data(),
        "messages frame of ICD first and frame of ICD second have different formats"
    );
}

/// @brief it should refuse two entries that write one channel.
TEST(Receiver, RejectsEntriesThatWriteOneChannel) {
    const auto a = lines("A", 2, 1, "first");
    const auto b = lines("B", 2, 1, "second");
    const auto err = refused({a.entry(), b.entry()}, {a.ic, b.ic}, a.channels);
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(
        err.data(),
        "messages frame of ICD first and frame of ICD second write to the same channel 2"
    );
}

/// @brief it should refuse a stream entry whose ICD has no framing.
TEST(Receiver, RejectsStreamICDWithoutFraming) {
    const auto cfg = pairs(std::nullopt);
    const auto err = refused({cfg.entry()}, {cfg.ic}, cfg.channels);
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(err.data(), "ICD device has no framing to split the stream with");
}

/// @brief it should refuse entries whose ICDs frame the stream differently.
TEST(Receiver, RejectsICDsWithDifferentFramings) {
    const auto a = lines("A", 2, 1, "first");
    auto b = lines("B", 3, 4, "second");
    b.ic.framing = synnax::icd::DelimitedFraming{.delimiter = "\r\n"};
    const auto err = refused(
        {a.entry(), b.entry()},
        {a.ic, b.ic},
        merged(a.channels, b.channels)
    );
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(err.data(), "ICDs first and second frame the stream differently");
}

/// @brief it should refuse an entry whose ICD does not exist.
TEST(Receiver, RejectsMissingICD) {
    const auto cfg = pairs();
    const auto err = refused({cfg.entry()}, {}, cfg.channels);
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(err.data(), "ICD " + cfg.ic.key.to_string() + " does not exist");
}

/// @brief it should name the ICD of a message whose reader fails to create, when the
/// entries read more than one ICD.
TEST(Receiver, NamesICDOfMessageThatFails) {
    const auto a = lines("A", 2, 1, "first");
    const auto b = lines("B", 3, 4, "second");
    const auto err = refused({a.entry(), b.entry()}, {a.ic, b.ic}, a.channels);
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(err.data(), "message frame of ICD second: channel 3 does not exist");
}

/// @brief it should name the ICD of a message that the task reads no fields of, when
/// the entries read more than one ICD.
TEST(Receiver, NamesICDOfMessageWithNoFieldsRead) {
    const auto a = lines("A", 2, 1, "first");
    auto b = lines("B", 3, 4, "second");
    b.read.bindings.clear();
    const auto err = refused({a.entry(), b.entry()}, {a.ic, b.ic}, a.channels);
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(
        err.data(),
        "the task reads no fields of message \"frame\" of ICD second"
    );
}

/// @brief it should read each datagram with no framing as one message, and send the
/// query unframed.
TEST(Receiver, ReadsEachDatagramAsOneMessage) {
    auto cfg = pairs(std::nullopt);
    Steady clock;
    const auto rq = cfg.request(bytes({0xAA}));
    auto r = ASSERT_NIL_P(
        receiver({cfg.entry({rq})}, {cfg.ic}, cfg.channels, true, clock.clock())
    );
    Memory t;
    t.push(std::vector<std::uint8_t>{0, 7});
    t.push(std::vector<std::uint8_t>{0, 8});
    x::telem::Frame fr;
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(t.writes, (std::vector<std::vector<std::uint8_t>>{{0xAA}}));
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{7.0, 8.0}));
}

/// @brief it should frame the bytes inside each datagram, and drop a partial frame at
/// the end of a datagram with a warning.
TEST(Receiver, FramesInsideEachDatagram) {
    const auto cfg = pairs();
    auto r = ASSERT_NIL_P(receiver({cfg.entry()}, {cfg.ic}, cfg.channels, true));
    Memory t;
    t.push(std::vector<std::uint8_t>{0, 7, 0});
    t.push(std::vector<std::uint8_t>{0, 9});
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_EQ(res.warning.message, "Dropped invalid data");
    ASSERT_NIL(r.read(t, fr).error);
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{7.0, 9.0}));
}

/// @brief it should drop the partial frame that ends a datagram with a delimiter
/// framing, warn about it, and read the next datagram in step.
TEST(Receiver, WarnsAboutPartialFrameThatEndsDatagram) {
    const auto cfg = lines();
    auto r = ASSERT_NIL_P(receiver({cfg.entry()}, {cfg.ic}, cfg.channels, true));
    Memory t;
    t.push("a,1\nb,2");
    t.push("c,3\n");
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_EQ(res.warning.message, "Dropped invalid data");
    ASSERT_EQ(
        res.warning.description,
        "dropped 3 bytes of a partial frame at the end of a datagram"
    );
    const auto next = r.read(t, fr);
    ASSERT_NIL(next.error);
    ASSERT_TRUE(next.warning.empty());
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{1.0, 3.0}));
}

/// @brief it should read the frames of a datagram after each partial sync frame that it
/// drops.
TEST(Receiver, ReadsDatagramFramesAfterPartialSyncFrames) {
    Config cfg{
        synnax::icd::BinaryPayload{},
        synnax::icd::SyncFraming{.sync = {0xAA, 0x55}, .length_offset = 2}
    };
    cfg.bind<synnax::icd::BinaryPayload>(byte_field("v", 3), 2);
    auto r = ASSERT_NIL_P(receiver({cfg.entry()}, {cfg.ic}, cfg.channels, true));
    Memory t;
    t.push(
        std::vector<std::uint8_t>{
            0xAA,
            0x55,
            200,
            1,
            2,
            0xAA,
            0x55,
            1,
            9,
            0xAA,
            0x55,
            100,
            3,
            0xAA,
            0x55,
            1,
            8
        }
    );
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_EQ(res.warning.message, "Dropped invalid data");
    ASSERT_EQ(res.warning.description, "dropped 5 bytes of a partial frame");
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{9.0, 8.0}));
}

/// @brief it should read every frame of a datagram that holds more than BATCH frames
/// before it drops the partial frame at its end.
TEST(Receiver, ReadsDatagramPastBatch) {
    const auto cfg = pairs();
    auto r = ASSERT_NIL_P(receiver({cfg.entry()}, {cfg.ic}, cfg.channels, true));
    Memory t;
    std::vector<std::uint8_t> datagram;
    for (std::size_t i = 0; i <= BATCH; i++)
        datagram.insert(datagram.end(), {0, 7});
    datagram.push_back(0);
    t.push(datagram);
    x::telem::Frame first;
    const auto res = r.read(t, first);
    ASSERT_NIL(res.error);
    ASSERT_TRUE(res.warning.empty());
    ASSERT_EQ(first.series->at(0).size(), BATCH);
    x::telem::Frame second;
    ASSERT_EQ(r.read(t, second).warning.message, "Dropped invalid data");
    ASSERT_EQ(second.series->at(0).values<double>(), (std::vector{7.0}));
}

/// @brief it should read nothing, warn about nothing, and send nothing with no
/// entries.
TEST(Receiver, ReadsNothingWithoutEntries) {
    auto r = ASSERT_NIL_P(receiver({}, {}, {}, false));
    Memory t;
    t.push("1,2\n");
    x::telem::Frame fr;
    for (int i = 0; i < 2; i++) {
        const auto res = r.read(t, fr);
        ASSERT_NIL(res.error);
        ASSERT_TRUE(res.warning.empty());
    }
    ASSERT_TRUE(fr.empty());
    ASSERT_TRUE(t.writes.empty());
}

/// @brief it should give a line to the entry whose message has the longest prefix that
/// starts it when that entry fails to decode it, warn about the error, and give the
/// line to no other entry.
TEST(Receiver, KeepsFrameThatMatchingEntryFailsToDecode) {
    Config a{
        synnax::icd::TextPayload{.prefix = "TT"},
        synnax::icd::DelimitedFraming{},
        "first"
    };
    synnax::icd::DelimitedTextField v;
    v.name = "v";
    v.position = 2;
    a.bind<synnax::icd::TextPayload>(v, 2, 1);
    const auto b = lines("T", 3, 4, "second");
    auto r = ASSERT_NIL_P(receiver(
        {a.entry(), b.entry()},
        {a.ic, b.ic},
        merged(a.channels, b.channels),
        false
    ));
    Memory t;
    t.push("TT,5\n");
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_EQ(res.warning.message, "Failed to decode message");
    ASSERT_EQ(
        res.warning.description,
        "message frame of ICD first: field v: no value at position 2"
    );
    ASSERT_TRUE(fr.empty());
}

/// @brief it should write the other index groups of a frame whose field the matching
/// entry fails to decode, warn about the field, and give the frame to no catch-all of
/// another entry.
TEST(Receiver, KeepsFrameWhoseFieldMatchingEntryFailsToDecode) {
    synnax::icd::PresentJSONMatch rule;
    rule.pointer = "/v";
    auto a = documents(rule, 2, 1, "first");
    synnax::icd::FloatJSONField w;
    w.name = "w";
    w.pointer = "/w";
    a.bind<synnax::icd::JSONPayload>(w, 3, 4);
    const auto b = documents(std::nullopt, 5, 6, "second");
    auto r = ASSERT_NIL_P(receiver(
        {a.entry(), b.entry()},
        {a.ic, b.ic},
        merged(a.channels, b.channels),
        false
    ));
    Memory t;
    t.push(std::string(R"({"v": 1, "w": {}})") + "\n");
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_EQ(res.warning.message, "Failed to decode message");
    ASSERT_EQ(
        res.warning.description,
        "message frame of ICD first: field w: expected a number or boolean, got an "
        "object"
    );
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{2}));
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{1.0}));
}

/// @brief it should give a binary frame to the entry whose identifier it meets when
/// that entry fails to decode it, warn about the error, and give the frame to no
/// catch-all of another entry.
TEST(Receiver, KeepsBinaryFrameThatMatchingEntryFailsToDecode) {
    const auto a = tagged(1, 3, 4, "first", 2);
    const auto b = pairs();
    auto r = ASSERT_NIL_P(receiver(
        {a.entry(), b.entry()},
        {a.ic, b.ic},
        merged(a.channels, b.channels),
        false
    ));
    Memory t;
    t.push(std::vector<std::uint8_t>{1, 5});
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_EQ(res.warning.message, "Failed to decode message");
    ASSERT_EQ(
        res.warning.description,
        "message frame of ICD first: field v: the payload has 2 bytes and the field "
        "needs 3"
    );
    ASSERT_TRUE(fr.empty());
}

/// @brief it should warn about a JSON frame that meets the rules of messages of two
/// entries, and give it to neither.
TEST(Receiver, WarnsAboutJSONFrameThatMeetsRulesOfTwoEntries) {
    synnax::icd::PresentJSONMatch v;
    v.pointer = "/v";
    const auto a = documents(v, 2, 1, "first");
    auto w = v;
    w.pointer = "/w";
    const auto b = documents(w, 3, 4, "second");
    auto r = ASSERT_NIL_P(receiver(
        {a.entry(), b.entry()},
        {a.ic, b.ic},
        merged(a.channels, b.channels),
        false
    ));
    Memory t;
    t.push(std::string(R"({"v": 1, "w": 2})") + "\n");
    x::telem::Frame fr;
    const auto res = r.read(t, fr);
    ASSERT_NIL(res.error);
    ASSERT_EQ(res.warning.message, "Failed to decode message");
    ASSERT_EQ(
        res.warning.description,
        "document matches messages frame of ICD first and frame of ICD second"
    );
    ASSERT_TRUE(fr.empty());
}
}
