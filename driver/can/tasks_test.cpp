// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <cstring>
#include <map>
#include <memory>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "client/cpp/task/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/can/link.h"
#include "driver/can/tasks.h"
#include "driver/can/testutil.h"
#include "driver/common/read_task.h"
#include "driver/icd/reader.h"
#include "driver/pipeline/testutil/pipeline.h"
#include "driver/task/task.h"
#include "driver/transport/errors.h"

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

/// @brief Fixture holds an ICD with a message of CAN identifier 0x123 whose first
/// byte v writes to float64 channel 2, which channel 1 indexes.
struct Fixture {
    synnax::icd::ICD ic;
    std::vector<synnax::icd::ReadMessage> reads;
    std::map<synnax::channel::Key, synnax::channel::Channel> channels{
        {1, channel(1, x::telem::TIMESTAMP_T)},
        {2, channel(2, x::telem::FLOAT64_T)},
    };

    Fixture() {
        synnax::icd::UnsignedBinaryField v;
        v.key = x::uuid::create();
        v.name = "v";
        synnax::icd::Message m;
        m.key = x::uuid::create();
        m.name = "pressure";
        m.payload = synnax::icd::BinaryPayload{
            .identifier = synnax::icd::CANIdentifier{.id = 0x123},
            .fields = {v},
        };
        this->ic.key = x::uuid::create();
        this->ic.name = "pump";
        this->ic.messages = {m};
        this->reads = {
            {.message = m.key, .bindings = {{.field = v.key, .channel = 2}}}
        };
    }

    /// @returns a source that reads the message from the sockets that open gives.
    [[nodiscard]] std::unique_ptr<Source> source(const Open &open) const {
        auto reader = ASSERT_NIL_P(
            icd::Reader::create(
                {{.ic = this->ic, .reads = this->reads}},
                this->channels,
                {}
            )
        );
        return std::make_unique<Source>(
            [open] { return open(props(), {}); },
            std::move(reader),
            std::vector{this->channels.at(2)},
            false
        );
    }
};

/// @brief SourceTest reads from a source on a fake bus.
class SourceTest : public ::testing::Test {
protected:
    x::breaker::Breaker cancel;
    testutil::Bus bus;
    std::unique_ptr<Source> src = Fixture().source(this->bus.open());

    void SetUp() override { ASSERT_NIL(this->src->start("", this->cancel)); }

    /// @brief pushes a data frame with id and data that the kernel received at time.
    void push(
        const std::uint32_t id,
        const std::vector<std::uint8_t> &data,
        const x::telem::Timestamp time = RECEIVED
    ) const {
        this->bus.socket->push({.data = testutil::frame(id, data), .time = time});
    }

    /// @returns the result of one read into fr.
    common::ReadResult read(x::telem::Frame &fr) {
        return this->src->read(this->cancel, fr);
    }
};
}

/// @brief it should read a frame into the channels of its message, stamped with the
/// time at which the kernel received it.
TEST_F(SourceTest, StampsFrameWithKernelTime) {
    this->push(0x123, {7});
    x::telem::Frame fr(2);
    const auto res = this->read(fr);
    ASSERT_NIL(res.error);
    ASSERT_TRUE(res.warning.empty());
    ASSERT_EQ(fr.at<double>(2, 0), 7.0);
    ASSERT_EQ(fr.at<std::int64_t>(1, 0), RECEIVED.nanoseconds());
}

/// @brief it should read each frame that the socket holds in one read.
TEST_F(SourceTest, ReadsEachFrameThatSocketHolds) {
    this->push(0x123, {7}, RECEIVED);
    this->push(0x123, {8}, RECEIVED + x::telem::MILLISECOND);
    x::telem::Frame fr(2);
    ASSERT_NIL(this->read(fr).error);
    ASSERT_EQ(fr.at<double>(2, 1), 8.0);
    ASSERT_EQ(
        fr.at<std::int64_t>(1, 1),
        (RECEIVED + x::telem::MILLISECOND).nanoseconds()
    );
}

/// @brief it should stamp a frame 1 ns after the last one when the kernel time goes
/// back, so the index stays increasing.
TEST_F(SourceTest, StampsFrameAfterLastWhenTimeGoesBack) {
    this->push(0x123, {7}, RECEIVED);
    this->push(0x123, {8}, RECEIVED - x::telem::MILLISECOND);
    x::telem::Frame fr(2);
    ASSERT_NIL(this->read(fr).error);
    ASSERT_EQ(fr.at<std::int64_t>(1, 1), RECEIVED.nanoseconds() + 1);
}

/// @brief it should add nothing for a frame whose identifier matches no message.
TEST_F(SourceTest, SkipsFrameOfOtherIdentifier) {
    this->push(0x124, {7});
    x::telem::Frame fr(2);
    const auto res = this->read(fr);
    ASSERT_NIL(res.error);
    ASSERT_TRUE(res.warning.empty());
    ASSERT_TRUE(fr.empty());
}

/// @brief it should add nothing for a remote frame.
TEST_F(SourceTest, SkipsRemoteFrame) {
    auto bytes = testutil::frame(0x123, {});
    const std::uint32_t word = 0x123 | REMOTE_FLAG;
    std::memcpy(bytes.data(), &word, sizeof(word));
    this->bus.socket->push({.data = bytes, .time = RECEIVED});
    x::telem::Frame fr(2);
    const auto res = this->read(fr);
    ASSERT_TRUE(res.warning.empty());
    ASSERT_TRUE(fr.empty());
}

/// @brief it should warn of bytes that are not a frame, and read the frames after
/// them.
TEST_F(SourceTest, WarnsOfBytesThatAreNotFrame) {
    this->bus.socket->push({.data = {1, 2, 3}, .time = RECEIVED});
    this->push(0x123, {7});
    x::telem::Frame fr(2);
    const auto res = this->read(fr);
    ASSERT_NIL(res.error);
    ASSERT_EQ(res.warning.message, "Failed to decode message");
    ASSERT_EQ(res.warning.description, "a CAN frame has 16 or 72 bytes, not 3");
    ASSERT_EQ(fr.at<double>(2, 0), 7.0);
}

/// @brief it should warn when the kernel dropped frames.
TEST_F(SourceTest, WarnsOfDroppedFrames) {
    this->bus.socket->push(
        {.data = testutil::frame(0x123, {7}), .time = RECEIVED, .overruns = 3}
    );
    x::telem::Frame fr(2);
    const auto res = this->read(fr);
    ASSERT_EQ(res.warning.message, "Dropped frames");
    ASSERT_EQ(fr.at<double>(2, 0), 7.0);
}

/// @brief it should return the error of the socket, and return it again while the
/// socket waits to reopen.
TEST_F(SourceTest, ReturnsErrorOfSocket) {
    this->bus.socket->push({.err = bus_off(props())});
    x::telem::Frame fr(2);
    ASSERT_OCCURRED_AS(this->read(fr).error, transport::UNREACHABLE_ERROR);
    const auto err = this->read(fr).error;
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    ASSERT_EQ(err.data(), bus_off(props()).data());
}

/// @brief it should keep the frames that a read gives before the error of the socket,
/// and return the error on the next read.
TEST_F(SourceTest, KeepsFramesBeforeErrorOfSocket) {
    this->push(0x123, {7});
    this->bus.socket->push({.err = bus_off(props())});
    x::telem::Frame fr(2);
    ASSERT_NIL(this->read(fr).error);
    ASSERT_EQ(fr.at<double>(2, 0), 7.0);
    x::telem::Frame next(2);
    ASSERT_OCCURRED_AS(this->read(next).error, transport::UNREACHABLE_ERROR);
}

/// @brief it should start while the interface is unreachable, and return its error on
/// each read.
TEST(Source, StartsWhileInterfaceIsUnreachable) {
    testutil::Bus bus;
    bus.fail(check(std::nullopt, props()));
    const auto src = Fixture().source(bus.open());
    x::breaker::Breaker cancel;
    ASSERT_NIL(src->start("", cancel));
    x::telem::Frame fr(2);
    ASSERT_OCCURRED_AS(src->read(cancel, fr).error, transport::UNREACHABLE_ERROR);
}

/// @brief it should fail to start when the settings of the device do not match the
/// interface.
TEST(Source, FailsStartWithConfigError) {
    testutil::Bus bus;
    bus.fail(x::errors::Error(transport::CONFIG_ERROR, "can0 runs at 250000 bit/s"));
    const auto src = Fixture().source(bus.open());
    x::breaker::Breaker cancel;
    ASSERT_OCCURRED_AS(src->start("", cancel), transport::CONFIG_ERROR);
}

/// @brief it should write the bound channels and their indexes.
TEST(Source, WritesBoundChannelsAndIndexes) {
    testutil::Bus bus;
    const auto src = Fixture().source(bus.open());
    ASSERT_EQ(src->writer_config().channels, (std::vector<synnax::channel::Key>{2, 1}));
    ASSERT_EQ(src->channels().size(), 1U);
    ASSERT_EQ(src->channels()[0].key, 2U);
}

/// @brief it should show an interface that is down as a task status that names the
/// interface and the command that brings it up, and keep retrying.
TEST(ReadTask, ShowsDownInterfaceInStatus) {
    testutil::Bus bus;
    Link down{.index = 3, .can = true, .kind = "can", .mtu = 16, .bitrate = 500000};
    bus.fail(check(down, props()));
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    synnax::task::Task t;
    t.key = x::uuid::create();
    t.name = "can read";
    common::ReadTask tsk(
        t,
        ctx,
        common::unlimited_retry_config(t.name),
        Fixture().source(bus.open()),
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
        "can0 is down. Bring it up with: ip link set can0 up type can bitrate "
        "500000 Next retry 1/∞ in"
    ));
    tsk.stop("stop", true);
}

/// @brief it should show an interface that goes bus-off as a task status that names
/// the interface and the command that restarts it.
TEST(ReadTask, ShowsBusOffInterfaceInStatus) {
    testutil::Bus bus;
    bus.socket->push({.err = bus_off(props())});
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    synnax::task::Task t;
    t.key = x::uuid::create();
    t.name = "can read";
    common::ReadTask tsk(
        t,
        ctx,
        common::unlimited_retry_config(t.name),
        Fixture().source(bus.open()),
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
            "termination, and the bitrate, then restart it with: ip link set can0 type "
            "can restart"
        )
    );
    tsk.stop("stop", true);
}
}
