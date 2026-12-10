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
#include <cstring>
#include <map>
#include <optional>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/payload/number.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bus/sender.h"
#include "driver/can/frame.h"
#include "driver/can/testutil.h"
#include "driver/errors/errors.h"
#include "driver/transport/transport.h"

namespace driver::can {
namespace {
using Frames = std::vector<std::vector<std::uint8_t>>;

/// @brief Steady is a steady clock that a spec moves by hand.
struct Steady {
    std::chrono::steady_clock::time_point time;

    [[nodiscard]] transport::Clock clock() {
        return [this] { return this->time; };
    }
};

/// @brief Config holds an ICD with one binary message whose first byte v takes the
/// commands of float64 channel 2, and the target that sends it.
struct Config {
    synnax::icd::ICD ic;
    synnax::bus::WriteTarget target;
    std::map<synnax::channel::Key, synnax::channel::Channel> channels;

    explicit Config(
        const std::optional<synnax::icd::CANIdentifier> &can =
            synnax::icd::CANIdentifier{.id = 0x123},
        const std::optional<std::uint64_t> default_ = std::nullopt
    ) {
        synnax::icd::UnsignedBinaryField v;
        v.key = x::uuid::create();
        v.name = "v";
        if (default_.has_value()) v.default_ = x::payload::Unsigned{*default_};
        synnax::icd::BinaryPayload payload{.fields = {v}};
        if (can.has_value()) payload.identifier = *can;
        synnax::icd::Message m;
        m.key = x::uuid::create();
        m.name = "valve";
        m.payload = payload;
        this->ic.key = x::uuid::create();
        this->ic.name = "valves";
        this->ic.messages = {m};
        this->target.icd = this->ic.key;
        this->target.message.message = m.key;
        synnax::icd::ChannelWriteBinding b;
        b.field = v.key;
        b.channel = 2;
        this->target.message.bindings = {b};
        synnax::channel::Channel ch;
        ch.key = 2;
        ch.data_type = x::telem::FLOAT64_T;
        this->channels.insert_or_assign(2, ch);
    }

    [[nodiscard]] std::pair<bus::Sender, x::errors::Error>
    create(transport::Clock now = std::chrono::steady_clock::now) const {
        return bus::Sender::create(
            {this->target},
            {this->ic},
            this->channels,
            {},
            true,
            std::move(now),
            header
        );
    }
};

/// @returns t as an open transport, as transport::Connection::Guard::transport returns
/// it.
std::pair<transport::Transport *, x::errors::Error> open(testutil::Socket &t) {
    return {&t, x::errors::NIL};
}

/// @returns a frame of commands for channel 2.
x::telem::Frame commands(const std::vector<double> &values) {
    return {2, x::telem::Series(values)};
}
}

/// @brief it should send one frame with the identifier of the message for each
/// command.
TEST(Sender, SendsOneFrameForEachCommand) {
    auto s = ASSERT_NIL_P(Config().create());
    testutil::Socket t;
    ASSERT_TRUE(ASSERT_NIL_P(s.write(open(t), commands({1, 2}))).empty());
    ASSERT_EQ(
        t.writes(),
        (Frames{testutil::frame(0x123, {1}), testutil::frame(0x123, {2})})
    );
}

/// @brief it should send a CAN FD frame with the flags and the extended identifier of
/// the message.
TEST(Sender, SendsFDFrameWithFlagsOfMessage) {
    auto s = ASSERT_NIL_P(Config(
                              synnax::icd::CANIdentifier{
                                  .id = 0x18FF50E5,
                                  .extended = true,
                                  .fd = true,
                                  .bitrate_switched = true,
                              }
    )
                              .create());
    testutil::Socket t;
    ASSERT_NIL_P(s.write(open(t), commands({7})));
    const auto writes = t.writes();
    ASSERT_EQ(writes.size(), 1U);
    const auto &f = writes[0];
    ASSERT_EQ(f.size(), FD_SIZE);
    std::uint32_t word = 0;
    std::memcpy(&word, f.data(), sizeof(word));
    ASSERT_EQ(word, 0x18FF50E5U | EXTENDED_FLAG);
    ASSERT_EQ(f[LENGTH_OFFSET], 1);
    ASSERT_EQ(f[FLAGS_OFFSET], FD_FLAG | BITRATE_SWITCH_FLAG);
    ASSERT_EQ(f[DATA_OFFSET], 7);
}

/// @brief it should put each message in a frame of its own and ignore the framing of
/// the ICD.
TEST(Sender, IgnoresFramingOfICD) {
    Config cfg;
    cfg.ic.framing = synnax::icd::DelimitedFraming{};
    auto s = ASSERT_NIL_P(cfg.create());
    testutil::Socket t;
    ASSERT_NIL_P(s.write(open(t), commands({1})));
    ASSERT_EQ(t.writes(), (Frames{testutil::frame(0x123, {1})}));
}

/// @brief it should send the frame of a target with a period once per period, with
/// the default of a field that has no command yet.
TEST(Sender, SendsFrameEachPeriod) {
    Steady clock;
    Config cfg(synnax::icd::CANIdentifier{.id = 0x123}, 5);
    cfg.target.period = 100 * x::telem::MILLISECOND;
    auto s = ASSERT_NIL_P(cfg.create(clock.clock()));
    testutil::Socket t;
    ASSERT_EQ(ASSERT_NIL_P(s.send(t)), 100 * x::telem::MILLISECOND);
    ASSERT_NIL_P(s.write(open(t), commands({9})));
    clock.time += std::chrono::milliseconds(100);
    ASSERT_NIL_P(s.send(t));
    ASSERT_EQ(
        t.writes(),
        (Frames{testutil::frame(0x123, {5}), testutil::frame(0x123, {9})})
    );
}

/// @brief it should send one frame after a stall, not one for each missed period.
TEST(Sender, SendsOneFrameAfterStall) {
    Steady clock;
    Config cfg(synnax::icd::CANIdentifier{.id = 0x123}, 5);
    cfg.target.period = 100 * x::telem::MILLISECOND;
    auto s = ASSERT_NIL_P(cfg.create(clock.clock()));
    testutil::Socket t;
    ASSERT_NIL_P(s.send(t));
    clock.time += std::chrono::milliseconds(350);
    ASSERT_NIL_P(s.send(t));
    ASSERT_EQ(ASSERT_NIL_P(s.send(t)), 100 * x::telem::MILLISECOND);
    ASSERT_EQ(t.writes().size(), 2U);
}

/// @brief it should refuse a target whose message has no CAN identifier, with the error
/// of the header.
TEST(Sender, RefusesMessageWithNoCANIdentifier) {
    const auto err = Config(std::nullopt).create().second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(
        err.data(),
        "message valve of ICD valves has no CAN identifier, so a CAN task cannot "
        "match or send its frames"
    );
}
}
