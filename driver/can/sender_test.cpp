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
#include <optional>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/can/bus/types.gen.h"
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
#include "driver/can/session.h"
#include "driver/can/tasks.h"
#include "driver/can/testutil.h"
#include "driver/errors/errors.h"
#include "driver/transport/transport.h"

namespace driver::can {
namespace {
using Frames = std::vector<Frame>;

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

/// @brief Bus holds the transport of a write task on a fake CAN bus.
struct Bus {
    std::shared_ptr<testutil::Backend> backend = std::make_shared<testutil::Backend>();
    std::unique_ptr<transport::Transport> t;

    Bus() {
        synnax::can::bus::Bus props;
        props.key = x::uuid::create();
        props.adapter = synnax::can::bus::SocketcanAdapter{.interface = "can0"};
        Sessions sessions(Session::Config{.backend = this->backend});
        const auto open = write_opener(
            ASSERT_NIL_P(sessions.acquire(props, testutil::NO_REPORT))
        );
        this->t = ASSERT_NIL_P(open());
    }

    /// @returns the transport, as transport::Connection::Guard::transport returns it.
    [[nodiscard]] std::pair<transport::Transport *, x::errors::Error> open() const {
        return {this->t.get(), x::errors::NIL};
    }

    /// @returns the frames that the bus sent, in order.
    [[nodiscard]] std::vector<Frame> sent() const { return this->backend->sent(); }
};

/// @returns a frame of commands for channel 2.
x::telem::Frame commands(const std::vector<double> &values) {
    return {2, x::telem::Series(values)};
}
}

/// @brief it should send one frame with the identifier of the message for each
/// command.
TEST(Sender, SendsOneFrameForEachCommand) {
    auto s = ASSERT_NIL_P(Config().create());
    Bus bus;
    ASSERT_TRUE(ASSERT_NIL_P(s.write(bus.open(), commands({1, 2}))).empty());
    ASSERT_EQ(
        bus.sent(),
        (Frames{testutil::data_frame(0x123, {1}), testutil::data_frame(0x123, {2})})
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
    Bus bus;
    ASSERT_NIL_P(s.write(bus.open(), commands({7})));
    const auto sent = bus.sent();
    ASSERT_EQ(sent.size(), 1U);
    const auto &f = sent[0];
    ASSERT_EQ(f.id, 0x18FF50E5U);
    ASSERT_TRUE(f.extended);
    ASSERT_TRUE(f.fd);
    ASSERT_TRUE(f.bitrate_switched);
    ASSERT_FALSE(f.remote);
    ASSERT_EQ(f.length, 1);
    ASSERT_EQ(f.data[0], 7);
}

/// @brief it should put each message in a frame of its own and ignore the framing of
/// the ICD.
TEST(Sender, IgnoresFramingOfICD) {
    Config cfg;
    cfg.ic.framing = synnax::icd::DelimitedFraming{};
    auto s = ASSERT_NIL_P(cfg.create());
    Bus bus;
    ASSERT_NIL_P(s.write(bus.open(), commands({1})));
    ASSERT_EQ(bus.sent(), (Frames{testutil::data_frame(0x123, {1})}));
}

/// @brief it should send the frame of a target with a period once per period, with
/// the default of a field that has no command yet.
TEST(Sender, SendsFrameEachPeriod) {
    Steady clock;
    Config cfg(synnax::icd::CANIdentifier{.id = 0x123}, 5);
    cfg.target.period = 100 * x::telem::MILLISECOND;
    auto s = ASSERT_NIL_P(cfg.create(clock.clock()));
    Bus bus;
    ASSERT_EQ(ASSERT_NIL_P(s.send(*bus.t)), 100 * x::telem::MILLISECOND);
    ASSERT_NIL_P(s.write(bus.open(), commands({9})));
    clock.time += std::chrono::milliseconds(100);
    ASSERT_NIL_P(s.send(*bus.t));
    ASSERT_EQ(
        bus.sent(),
        (Frames{testutil::data_frame(0x123, {5}), testutil::data_frame(0x123, {9})})
    );
}

/// @brief it should send one frame after a stall, not one for each missed period.
TEST(Sender, SendsOneFrameAfterStall) {
    Steady clock;
    Config cfg(synnax::icd::CANIdentifier{.id = 0x123}, 5);
    cfg.target.period = 100 * x::telem::MILLISECOND;
    auto s = ASSERT_NIL_P(cfg.create(clock.clock()));
    Bus bus;
    ASSERT_NIL_P(s.send(*bus.t));
    clock.time += std::chrono::milliseconds(350);
    ASSERT_NIL_P(s.send(*bus.t));
    ASSERT_EQ(ASSERT_NIL_P(s.send(*bus.t)), 100 * x::telem::MILLISECOND);
    ASSERT_EQ(bus.sent().size(), 2U);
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
