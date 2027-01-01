// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
#include <chrono>
#include <cstddef>
#include <cstdint>
#include <functional>
#include <future>
#include <memory>
#include <optional>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/can/adapter.h"
#include "driver/can/contract.h"
#include "driver/can/error_frame.h"
#include "driver/can/frame.h"
#include "driver/can/gs_usb/gs_usb.h"
#include "driver/can/gs_usb/testutil.h"
#include "driver/can/port.h"
#include "driver/can/session.h"
#include "driver/can/testutil.h"
#include "driver/common/testutil.h"
#include "driver/transport/errors.h"

namespace driver::can {
namespace gs_usb {
namespace {
using contract::filter_of;
using contract::TIMEOUT;
using testutil::Adapter;
using testutil::Bytes;
using testutil::Control;
using testutil::received;
using testutil::words;

const std::string SERIAL = "0042002F3033510D35323839";
const std::string NAME = "gs_usb SN " + SERIAL + " CH 1";
/// @brief SOON is long enough for the fake to answer, and short for a wait that must
/// time out.
const x::telem::TimeSpan SOON = 30 * x::telem::MILLISECOND;

/// @returns a classic bus at 500 kbit/s on channel interface of the adapter with
/// serial.
synnax::can::bus::Bus
props(const std::uint8_t interface = 0, const std::string &serial = SERIAL) {
    synnax::can::bus::Bus bus;
    bus.adapter = synnax::can::bus::GsUSBAdapter{
        .serial = serial,
        .interface = interface,
    };
    bus.bitrate = 500'000;
    return bus;
}

/// @returns a CAN FD bus with data_bitrate.
synnax::can::bus::Bus fd_props(const std::uint32_t data_bitrate = 2'000'000) {
    auto bus = props();
    bus.fd = synnax::can::bus::FD{.data_bitrate = data_bitrate};
    return bus;
}

/// @brief GsUSBTest has a CANable with one channel, and a backend that opens it.
class GsUSBTest : public ::testing::Test {
protected:
    std::shared_ptr<testutil::FakeHost> host = std::make_shared<testutil::FakeHost>();
    std::shared_ptr<Adapter> canable = this->host->add({});
    std::atomic<std::chrono::steady_clock::duration> now;
    Backend backend{
        this->host,
        [this] { return std::chrono::steady_clock::time_point(this->now.load()); },
    };

    std::unique_ptr<Port> open(const synnax::can::bus::Bus &bus = props()) {
        return ASSERT_NIL_P(this->backend.open(bus, {filter_of(0x123)}));
    }

    void edit(const std::function<void(Adapter &)> &change) const {
        this->host->edit(this->canable, change);
    }

    /// @brief gives the CANable features and the state of its controller.
    void give_fd() const {
        this->edit([](Adapter &a) { a.features = testutil::CAN_FD; });
    }

    /// @brief checks that bus does not open, with err and text.
    void expect_refused(
        const synnax::can::bus::Bus &bus,
        const x::errors::Error &err,
        const std::string &text
    ) {
        const auto [port, open_err] = this->backend.open(bus, {});
        EXPECT_EQ(port, nullptr);
        ASSERT_OCCURRED_AS(open_err, err);
        EXPECT_EQ(open_err.data(), text);
    }

    /// @returns what port gives within SOON after the fake has nothing left to give.
    Batch drained(Port &port) const {
        EXPECT_EVENTUALLY_TRUE(this->host->get(this->canable).queue.empty());
        Batch all;
        Batch batch;
        do {
            EXPECT_NIL(port.read(batch, SOON));
            all.frames
                .insert(all.frames.end(), batch.frames.begin(), batch.frames.end());
            all.dropped += batch.dropped;
            all.overruns += batch.overruns;
            all.error_frames += batch.error_frames;
            all.health = batch.health;
        } while (!batch.frames.empty());
        return all;
    }

    /// @brief makes the CANable report an error frame.
    void push_error(const std::uint32_t classes, const std::uint8_t event = 0) const {
        this->host->push(
            this->canable,
            received(ERROR_FLAG | classes, {0, event, 0, 0, 0, 0, 0, 0})
        );
    }
};
}

/// @brief it should list each channel of each adapter, and leave the adapters closed.
TEST_F(GsUSBTest, ListsEachChannel) {
    const auto dual = this->host->add({
        .path = "usb2",
        .product = std::nullopt,
        .serial = "77",
        .channels = std::vector<testutil::Controller>(2),
    });
    const auto [found, failures] = this->backend.list();
    EXPECT_TRUE(failures.empty());
    ASSERT_EQ(found.size(), 3U);
    EXPECT_EQ(describe(found[0].adapter), NAME);
    EXPECT_EQ(found[0].product, "candleLight USB to CAN adapter");
    EXPECT_EQ(found[0].serial, SERIAL);
    EXPECT_EQ(describe(found[1].adapter), "gs_usb SN 77 CH 1");
    EXPECT_EQ(describe(found[2].adapter), "gs_usb SN 77 CH 2");
    EXPECT_EQ(found[2].product, std::nullopt);
    EXPECT_FALSE(this->host->get(dual).held);
}

/// @brief it should count the channels of an adapter that it has open with no second
/// open, and list one channel of an adapter that another program has open.
TEST_F(GsUSBTest, ListsOpenAdapters) {
    this->edit([](Adapter &a) { a.channels.resize(2); });
    const auto port = this->open();
    this->host->add({
        .path = "usb2",
        .serial = "77",
        .channels = std::vector<testutil::Controller>(2),
        .held = true,
    });
    const auto [found, failures] = this->backend.list();
    EXPECT_TRUE(failures.empty());
    ASSERT_EQ(found.size(), 3U);
    EXPECT_EQ(describe(found[1].adapter), "gs_usb SN " + SERIAL + " CH 2");
    EXPECT_EQ(describe(found[2].adapter), "gs_usb SN 77 CH 1");
    EXPECT_EQ(this->host->get(this->canable).opens, 1U);
}

/// @brief it should say why it leaves out an adapter that no bus can use, and list the
/// others.
TEST_F(GsUSBTest, ListsFailuresBesideInterfaces) {
    this->host->add({.path = "usb2", .serial = std::nullopt});
    this->host->add({
        .path = "usb3",
        .product = std::nullopt,
        .serial = std::nullopt,
    });
    this->host->add({.path = "", .serial = "77"});
    const auto [found, failures] = this->backend.list();
    ASSERT_EQ(found.size(), 1U);
    EXPECT_EQ(describe(found[0].adapter), NAME);
    ASSERT_EQ(failures.size(), 3U);
    for (const auto &f: failures)
        EXPECT_EQ(f.backend, synnax::can::bus::BACKEND_GS_USB);
    EXPECT_EQ(
        failures[0].error.data(),
        "candleLight USB to CAN adapter has no USB serial number, so a bus cannot use "
        "it."
    );
    EXPECT_EQ(
        failures[1].error.data(),
        "A gs_usb adapter has no USB serial number, so a bus cannot use it."
    );
    EXPECT_EQ(
        failures[2].error.data(),
        "The host has no WinUSB driver for gs_usb SN 77 CH 1. Install the WinUSB "
        "driver for the adapter."
    );
}

/// @brief it should give the failure of a host that cannot list its devices.
TEST_F(GsUSBTest, GivesFailureOfHost) {
    const x::errors::Error err(transport::CRITICAL_ERROR, "Access is denied.");
    this->host->fail_list(err);
    const auto [found, failures] = this->backend.list();
    EXPECT_TRUE(found.empty());
    ASSERT_EQ(failures.size(), 1U);
    EXPECT_EQ(failures[0].backend, synnax::can::bus::BACKEND_GS_USB);
    EXPECT_EQ(failures[0].error.data(), "Access is denied.");
    this->expect_refused(props(), transport::CRITICAL_ERROR, "Access is denied.");
}

/// @brief it should say what to check when the adapter of a bus is not there, does not
/// have the channel, or has no driver.
TEST_F(GsUSBTest, RefusesAdapterThatIsNotUsable) {
    this->expect_refused(
        props(0, "77"),
        MISSING_ERROR,
        "The host has no CAN interface gs_usb SN 77 CH 1. Check that the adapter is "
        "plugged in."
    );
    this->expect_refused(
        props(1),
        MISSING_ERROR,
        "The host has no CAN interface gs_usb SN " + SERIAL +
            " CH 2. Check that the adapter is plugged in."
    );
    this->host->add({.path = "", .serial = "77"});
    this->expect_refused(
        props(0, "77"),
        transport::UNREACHABLE_ERROR,
        "The host has no WinUSB driver for gs_usb SN 77 CH 1. Install the WinUSB "
        "driver for the adapter."
    );
    EXPECT_FALSE(this->host->get(this->canable).held);
}

/// @brief it should refuse to guess between two adapters with one serial number.
TEST_F(GsUSBTest, RefusesAdaptersWithOneSerialNumber) {
    this->host->add({.path = "usb2"});
    this->expect_refused(
        props(),
        transport::CONFIG_ERROR,
        "The host has 2 CAN interfaces that are " + NAME +
            ", and the Driver cannot tell them apart. Unplug the other adapters of "
            "this kind."
    );
}

/// @brief it should say that another program has the adapter, and open it once the
/// program closes it.
TEST_F(GsUSBTest, RefusesAdapterOfAnotherProgram) {
    this->edit([](Adapter &a) { a.held = true; });
    this->expect_refused(
        props(),
        transport::UNREACHABLE_ERROR,
        "Another program keeps " + NAME + " for itself. Close the other program."
    );
    this->edit([](Adapter &a) { a.held = false; });
    this->open();
}

/// @brief it should give the error of open for an adapter that it cannot open, start no
/// channel, and give the adapter back.
TEST_F(GsUSBTest, VerifiesAdapterWithoutStart) {
    ASSERT_NIL(this->backend.verify(props()));
    const auto adapter = this->host->get(this->canable);
    EXPECT_FALSE(adapter.held);
    EXPECT_FALSE(adapter.channels[0].started);
    for (const auto &bus: {props(0, "77"), props(1)}) {
        const auto err = this->backend.verify(bus);
        ASSERT_OCCURRED_AS(err, MISSING_ERROR);
        EXPECT_EQ(err.data(), this->backend.open(bus, {}).second.data());
    }
    this->edit([](Adapter &a) { a.held = true; });
    ASSERT_OCCURRED_AS(this->backend.verify(props()), transport::UNREACHABLE_ERROR);
}

/// @brief it should refuse to verify a mode or a bitrate that the adapter does not
/// have, also while a port has the channel open.
TEST_F(GsUSBTest, VerifyRefusesSettingsThatAdapterLacks) {
    const auto port = this->open();
    auto odd = props();
    odd.bitrate = 900'000;
    const std::vector<std::pair<synnax::can::bus::Bus, std::string>> cases{
        {fd_props(),
         " has no CAN FD, but the bus uses CAN FD. Turn off CAN FD on the bus."},
        {odd, " cannot run at 900000 bit/s. Change the bitrate of the bus."},
    };
    for (const auto &[bus, reason]: cases) {
        const auto err = this->backend.verify(bus);
        ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
        EXPECT_EQ(err.data(), "Interface " + NAME + reason);
    }
    EXPECT_TRUE(this->host->get(this->canable).channels[0].started);
}

/// @brief it should refuse a second port on one channel.
TEST_F(GsUSBTest, RefusesSecondPortOnChannel) {
    const auto port = this->open();
    this->expect_refused(
        props(),
        transport::CRITICAL_ERROR,
        "The Driver already has " + NAME + " open."
    );
    EXPECT_TRUE(this->host->get(this->canable).channels[0].started);
}

/// @brief it should stop every channel that a program left on, then start the one of
/// the bus with its bitrate.
TEST_F(GsUSBTest, SetsUpChannel) {
    this->edit([](Adapter &a) { a.channels.resize(2); });
    const auto port = this->open(props(1));
    const Bytes reset(8, 0);
    EXPECT_EQ(
        this->host->get(this->canable).controls,
        (std::vector<Control>{
            {0, 1, {0xEF, 0xBE, 0, 0}},
            {2, 0, reset},
            {2, 1, reset},
            {2, 1, reset},
            {1, 1, words({6, 7, 2, 2, 6})},
            {2, 1, words({1, 0x10})},
        })
    );
}

/// @brief it should set the bitrate of the data phase of a CAN FD bus, and turn on CAN
/// FD and the error frames of the bus.
TEST_F(GsUSBTest, SetsUpFDChannel) {
    this->give_fd();
    const auto port = this->open(fd_props());
    const auto controller = this->host->get(this->canable).channels[0];
    EXPECT_EQ(controller.timing, words({63, 64, 32, 32, 1}));
    EXPECT_EQ(controller.data_timing, words({15, 16, 8, 8, 1}));
    EXPECT_EQ(controller.flags, 0x1110U);
}

/// @brief it should keep the controller of a listen-only bus silent.
TEST_F(GsUSBTest, SetsListenOnlyMode) {
    auto bus = props();
    bus.listen_only = true;
    const auto port = this->open(bus);
    EXPECT_EQ(this->host->get(this->canable).channels[0].flags, 0x11U);
}

/// @brief it should refuse a mode that the adapter does not have.
TEST_F(GsUSBTest, RefusesModesThatAdapterLacks) {
    this->expect_refused(
        fd_props(),
        transport::CONFIG_ERROR,
        "Interface " + NAME +
            " has no CAN FD, but the bus uses CAN FD. Turn off CAN FD on the bus."
    );
    this->edit([](Adapter &a) { a.features = 0; });
    auto silent = props();
    silent.listen_only = true;
    this->expect_refused(
        silent,
        transport::CONFIG_ERROR,
        "Interface " + NAME +
            " has no listen-only mode, but the bus is listen-only. Turn off "
            "listen-only on the bus."
    );
    this->open();
}

/// @brief it should refuse a bitrate that the clock of the adapter cannot reach, and
/// give the reason of an adapter that refuses a bitrate.
TEST_F(GsUSBTest, RefusesBitrates) {
    auto bus = props();
    bus.bitrate = 900'000;
    this->expect_refused(
        bus,
        transport::CONFIG_ERROR,
        "Interface " + NAME +
            " cannot run at 900000 bit/s. Change the bitrate of the bus."
    );
    this->give_fd();
    this->expect_refused(
        fd_props(3'000'000),
        transport::CONFIG_ERROR,
        "Interface " + NAME +
            " cannot run its CAN FD data phase at 3000000 bit/s. Change the data "
            "bitrate of the bus."
    );
    this->edit([](Adapter &a) {
        a.refused[1] = x::errors::Error(
            transport::UNREACHABLE_ERROR,
            "A device attached to the system is not functioning."
        );
    });
    this->expect_refused(
        props(),
        transport::CONFIG_ERROR,
        "Interface " + NAME +
            ": failed to set its bitrate: A device attached to the system is not "
            "functioning."
    );
    EXPECT_FALSE(this->host->get(this->canable).held);
}

/// @brief it should leave out the frames that the adapter held from before it opened.
TEST_F(GsUSBTest, LeavesOutFramesFromBeforeOpen) {
    this->edit([](Adapter &a) {
        for (int i = 0; i < 1'000; i++)
            a.queue.push_back(received(0x123, {1}));
    });
    const auto port = this->open();
    this->host->push(this->canable, received(0x123, {2}));
    EXPECT_EQ(
        contract::payloads(this->drained(*port).frames),
        (std::vector<std::vector<std::uint8_t>>{{2}})
    );
}

/// @brief it should read the frames of its filters that come as its channel starts, as
/// from a node that sent them while no node acknowledged them.
TEST_F(GsUSBTest, ReadsFramesThatComeAsChannelStarts) {
    this->edit([](Adapter &a) {
        a.backlog = {received(0x123, {1}), received(0x124, {2}), received(0x123, {3})};
    });
    const auto port = this->open();
    EXPECT_EQ(
        contract::payloads(this->drained(*port).frames),
        (std::vector<std::vector<std::uint8_t>>{{1}, {3}})
    );
}

/// @brief it should ignore a transfer that is too short, and one of a channel that the
/// adapter does not have or that no port has open.
TEST_F(GsUSBTest, IgnoresMalformedTransfers) {
    this->edit([](Adapter &a) { a.channels.resize(2); });
    const auto port = this->open();
    auto cut = received(0x123, {1, 2, 3, 4});
    cut.resize(14);
    this->host->push(this->canable, {1});
    this->host->push(this->canable, cut);
    this->host->push(this->canable, received(0x123, {1}, 1));
    this->host->push(this->canable, received(0x123, {1}, 2));
    this->host->push(this->canable, received(0x123, {1}, 0xFF));
    this->host->push(this->canable, received(0x123, {5}));
    EXPECT_EQ(
        contract::payloads(this->drained(*port).frames),
        (std::vector<std::vector<std::uint8_t>>{{5}})
    );
}

/// @brief it should give the time of each frame on the clock of the adapter, sent ones
/// included, through the wrap of its 32 bits and for a frame out of order.
TEST_F(GsUSBTest, GivesAdapterTimeThroughWrap) {
    this->edit([](Adapter &a) { a.time = 0xFFFFFFFF - 149; });
    const auto port = this->open();
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(port->write(can::testutil::data_frame(0x123, {1}), TIMEOUT));
    auto late = received(0x123, {1});
    late.insert(late.end(), {0x00, 0x00, 0x00, 0x00});
    this->host->push(this->canable, late);
    std::vector<std::int64_t> times;
    for (const auto &f: this->drained(*port).frames)
        times.push_back(f.adapter_time.value().nanoseconds() / 1'000);
    const std::int64_t wrap = std::int64_t{1} << 32;
    EXPECT_EQ(
        times,
        (std::vector<std::int64_t>{wrap - 50, wrap + 50, wrap + 150, wrap})
    );
}

/// @brief it should give no adapter time when the adapter has no timestamps.
TEST_F(GsUSBTest, GivesNoAdapterTimeWithoutTimestamps) {
    this->edit([](Adapter &a) { a.features = 0; });
    const auto port = this->open();
    auto padded = received(0x123, {1});
    padded.resize(64);
    this->host->push(this->canable, padded);
    const auto frames = this->drained(*port).frames;
    ASSERT_EQ(frames.size(), 1U);
    EXPECT_EQ(frames[0].adapter_time, std::nullopt);
}

/// @brief it should follow the state of the controller through its error frames, and
/// count the errors on the bus.
TEST_F(GsUSBTest, FollowsStateOfController) {
    const auto port = this->open();
    EXPECT_EQ(this->drained(*port).health, Health{});
    this->push_error(CONTROLLER_CLASS, 0x04);
    EXPECT_EQ(this->drained(*port).health.state, ErrorState::WARNING);
    this->push_error(CONTROLLER_CLASS | PROTOCOL_CLASS, 0x10);
    const auto passive = this->drained(*port);
    EXPECT_EQ(passive.health.state, ErrorState::PASSIVE);
    EXPECT_EQ(passive.error_frames, 1U);
    this->push_error(CONTROLLER_CLASS);
    EXPECT_EQ(this->drained(*port).health.state, ErrorState::ACTIVE);
    this->push_error(BUS_OFF_CLASS);
    EXPECT_EQ(this->drained(*port).health.state, ErrorState::BUS_OFF);
}

/// @brief it should start a controller that is bus-off again with the settings of the
/// bus, and free the frames that it will never send.
TEST_F(GsUSBTest, RestartsController) {
    const auto port = this->open();
    this->edit([](Adapter &a) { a.echoes = false; });
    for (int i = 0; i < 10; i++)
        ASSERT_NIL(port->write(can::testutil::data_frame(0x123, {1}), SOON));
    this->push_error(BUS_OFF_CLASS);
    ASSERT_EQ(this->drained(*port).health.state, ErrorState::BUS_OFF);
    this->edit([](Adapter &a) {
        a.controls.clear();
        a.echoes = true;
    });
    ASSERT_NIL(port->restart());
    EXPECT_EQ(
        this->host->get(this->canable).controls,
        (std::vector<Control>{
            {2, 0, Bytes(8, 0)},
            {1, 0, words({6, 7, 2, 2, 6})},
            {2, 0, words({1, 0x10})},
        })
    );
    ASSERT_NIL(port->write(can::testutil::data_frame(0x123, {2}), SOON));
    const auto batch = this->drained(*port);
    EXPECT_EQ(batch.health.state, ErrorState::ACTIVE);
    EXPECT_EQ(
        contract::payloads(batch.frames),
        (std::vector<std::vector<std::uint8_t>>{{2}})
    );
}

/// @brief it should match no frame with the late echo of a frame from before a restart.
TEST_F(GsUSBTest, IgnoresLateEcho) {
    const auto port = this->open();
    this->edit([](Adapter &a) { a.echoes = false; });
    ASSERT_NIL(port->write(can::testutil::data_frame(0x123, {1}), SOON));
    const auto late = this->host->get(this->canable).written.front();
    ASSERT_NIL(port->restart());
    ASSERT_NIL(port->write(can::testutil::data_frame(0x123, {2}), SOON));
    this->host->push(this->canable, late);
    EXPECT_TRUE(this->drained(*port).frames.empty());
    this->host->push(this->canable, this->host->get(this->canable).written.back());
    EXPECT_EQ(this->drained(*port).frames.size(), 1U);
}

/// @brief it should say why it cannot restart the controller.
TEST_F(GsUSBTest, GivesReasonOfFailedRestart) {
    const auto port = this->open();
    this->edit([](Adapter &a) {
        a.refused[2] = x::errors::Error(transport::UNREACHABLE_ERROR, "It timed out.");
    });
    const auto err = port->restart();
    ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
    EXPECT_EQ(
        err.data(),
        "Interface " + NAME + ": failed to stop its controller: It timed out."
    );
    this->host->remove(this->canable);
    ASSERT_OCCURRED_AS(port->restart(), MISSING_ERROR);
}

/// @brief it should ask for the state of the controller each second, which gives its
/// counters and a change whose error frame was lost.
TEST_F(GsUSBTest, PollsStateOfController) {
    this->give_fd();
    const auto port = this->open();
    this->edit([](Adapter &a) { a.channels[0].state = {2, 9, 128}; });
    EXPECT_EQ(this->drained(*port).health, Health{});
    this->now = std::chrono::seconds(1);
    EXPECT_EQ(
        this->drained(*port).health,
        (Health{
            .state = ErrorState::PASSIVE,
            .errors = ErrorCounters{.tx = 128, .rx = 9},
        })
    );
}

/// @brief it should keep the state of an error frame that came during a poll.
TEST_F(GsUSBTest, KeepsStateNewerThanPoll) {
    this->give_fd();
    const auto port = this->open();
    this->host->set_on_state([this] {
        this->push_error(BUS_OFF_CLASS);
        ASSERT_EVENTUALLY_TRUE(this->host->get(this->canable).queue.empty());
        // The reader takes the transfer after it leaves the queue.
        this->push_error(0);
        ASSERT_EVENTUALLY_TRUE(this->host->get(this->canable).queue.empty());
    });
    this->now = std::chrono::seconds(1);
    Batch batch;
    ASSERT_NIL(port->read(batch, SOON));
    EXPECT_EQ(batch.health.state, ErrorState::BUS_OFF);
    EXPECT_EQ(batch.health.errors, ErrorCounters{});
}

/// @brief it should fail when the controller stopped by itself, and go on without the
/// counters of an adapter that does not give its state.
TEST_F(GsUSBTest, HandlesAnswerToPoll) {
    this->give_fd();
    auto port = this->open();
    this->edit([](Adapter &a) { a.channels[0].state = {4, 0, 0}; });
    this->now = std::chrono::seconds(1);
    Batch batch;
    const auto err = port->read(batch, SOON);
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    EXPECT_EQ(err.data(), "The controller of " + NAME + " stopped.");
    port->close();
    port = this->open();
    this->edit([](Adapter &a) {
        a.refused[14] = x::errors::Error(transport::UNREACHABLE_ERROR, "It stalled.");
    });
    this->now = std::chrono::seconds(2);
    ASSERT_NIL(port->write(can::testutil::data_frame(0x123, {1}), TIMEOUT));
    const auto after = this->drained(*port);
    EXPECT_EQ(after.frames.size(), 1U);
    EXPECT_EQ(after.health, Health{});
}

/// @brief it should ask for the state again some time after the adapter failed to give
/// it.
TEST_F(GsUSBTest, PollsAgainAfterFailedPoll) {
    this->give_fd();
    const auto port = this->open();
    this->edit([](Adapter &a) {
        a.channels[0].state = {2, 9, 128};
        a.refused[14] = x::errors::Error(transport::UNREACHABLE_ERROR, "It timed out.");
    });
    this->now = std::chrono::seconds(1);
    EXPECT_EQ(this->drained(*port).health, Health{});
    this->edit([](Adapter &a) { a.refused.clear(); });
    this->now = std::chrono::seconds(10);
    EXPECT_EQ(this->drained(*port).health, Health{});
    this->now = std::chrono::seconds(11);
    EXPECT_EQ(
        this->drained(*port).health,
        (Health{
            .state = ErrorState::PASSIVE,
            .errors = ErrorCounters{.tx = 128, .rx = 9},
        })
    );
}

/// @brief it should count the frames that the adapter lost, and the frames that the
/// port did not read in time.
TEST_F(GsUSBTest, CountsLostFrames) {
    const auto port = this->open();
    this->host->push(this->canable, received(0x123, {1}, 0, 1));
    this->push_error(CONTROLLER_CLASS, 0x01);
    EXPECT_EQ(this->drained(*port).overruns, 2U);
    this->edit([](Adapter &a) {
        for (std::size_t i = 0; i < 8192 + 3; i++)
            a.queue.push_back(received(0x123, {1}));
    });
    const auto batch = this->drained(*port);
    EXPECT_EQ(batch.frames.size(), 8192U);
    EXPECT_EQ(batch.dropped, 3U);
    EXPECT_EQ(batch.overruns, 0U);
}

/// @brief it should warn that frames may be lost when the host had no read left, at
/// most once in 10 s, give the final count when the port closes, and count no lost
/// frame.
TEST_F(GsUSBTest, WarnsWhenReadsComeTooLate) {
    common::WarningSink warnings;
    const std::string text = "[can] the Driver did not read gs_usb adapter usb1 in "
                             "time, so frames may be lost (count since it opened: ";
    auto port = this->open();
    this->edit([](Adapter &a) { a.starved = true; });
    for (int i = 0; i < 3; i++)
        this->host->push(this->canable, received(0x123, {1}));
    const auto batch = this->drained(*port);
    EXPECT_EQ(batch.frames.size(), 3U);
    EXPECT_EQ(batch.dropped, 0U);
    EXPECT_EQ(batch.overruns, 0U);
    EXPECT_EQ(warnings.count(text), 1U);
    EXPECT_EQ(warnings.count(text + "1)"), 1U);
    const auto read_at = [&](const std::chrono::steady_clock::duration at) {
        this->now = at;
        this->host->push(this->canable, received(0x123, {1}));
        EXPECT_EQ(this->drained(*port).frames.size(), 1U);
    };
    read_at(std::chrono::milliseconds(9'999));
    EXPECT_EQ(warnings.count(text), 1U);
    read_at(std::chrono::seconds(10));
    EXPECT_EQ(warnings.count(text), 2U);
    EXPECT_EQ(warnings.count(text + "5)"), 1U);
    read_at(std::chrono::seconds(11));
    port.reset();
    EXPECT_EQ(warnings.count(text), 3U);
    EXPECT_EQ(warnings.count(text + "6)"), 1U);
}

/// @brief it should not warn while the host has reads left.
TEST_F(GsUSBTest, GivesNoWarningWhileReadsAreLeft) {
    common::WarningSink warnings;
    auto port = this->open();
    this->host->push(this->canable, received(0x123, {1}));
    EXPECT_EQ(this->drained(*port).frames.size(), 1U);
    port.reset();
    EXPECT_EQ(warnings.count("frames may be lost"), 0U);
}

/// @brief it should wait for the adapter to take a frame when it has 10 to send, and
/// say what to check when it takes none.
TEST_F(GsUSBTest, WaitsForRoomToSend) {
    const auto port = this->open();
    const auto frame = can::testutil::data_frame(0x123, {1});
    this->edit([](Adapter &a) { a.echoes = false; });
    for (int i = 0; i < 10; i++)
        ASSERT_NIL(port->write(frame, SOON));
    const auto err = port->write(frame, SOON);
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    EXPECT_EQ(err.data(), queue_full(NAME).data());
    EXPECT_EQ(this->host->get(this->canable).written.size(), 10U);
    auto blocked = std::async(std::launch::async, [&port, &frame] {
        return port->write(frame, TIMEOUT);
    });
    this->host->push(this->canable, this->host->get(this->canable).written.front());
    ASSERT_NIL(blocked.get());
    EXPECT_EQ(this->drained(*port).frames.size(), 1U);
}

/// @brief it should send more frames than a tag counts, each read once.
TEST_F(GsUSBTest, SendsFramesPastEndOfTags) {
    const auto port = this->open();
    for (int i = 0; i < 600; i++)
        ASSERT_NIL(port->write(
            can::testutil::data_frame(0x123, {static_cast<std::uint8_t>(i)}),
            TIMEOUT
        ));
    const auto frames = this->drained(*port).frames;
    ASSERT_EQ(frames.size(), 600U);
    for (std::size_t i = 0; i < frames.size(); i++)
        ASSERT_EQ(frames[i].data[0], static_cast<std::uint8_t>(i));
}

/// @brief it should give back the frame it sent, and not an earlier one with the same
/// tag that the adapter lost.
TEST_F(GsUSBTest, GivesSentFrameAfterLostEcho) {
    const auto port = this->open();
    this->edit([](Adapter &a) { a.echoes = false; });
    ASSERT_NIL(port->write(can::testutil::data_frame(0x123, {1}), SOON));
    this->edit([](Adapter &a) { a.echoes = true; });
    for (int i = 0; i < 255; i++)
        ASSERT_NIL(port->write(can::testutil::data_frame(0x123, {2}), TIMEOUT));
    ASSERT_EQ(this->drained(*port).frames.size(), 255U);
    ASSERT_NIL(port->write(can::testutil::data_frame(0x123, {3}), TIMEOUT));
    EXPECT_EQ(
        contract::payloads(this->drained(*port).frames),
        (std::vector<std::vector<std::uint8_t>>{{3}})
    );
}

/// @brief it should run two buses on the channels of one adapter, and keep one through
/// the close and the open of the other.
TEST_F(GsUSBTest, SharesAdapterBetweenChannels) {
    this->edit([](Adapter &a) { a.channels.resize(2); });
    const auto first = this->open(props(0));
    auto second = this->open(props(1));
    this->host->push(this->canable, received(0x123, {1}, 0));
    this->host->push(this->canable, received(0x123, {2}, 1));
    EXPECT_EQ(contract::payloads(contract::read(*first)), (std::vector<Bytes>{{1}}));
    EXPECT_EQ(contract::payloads(contract::read(*second)), (std::vector<Bytes>{{2}}));
    second->close();
    const auto adapter = this->host->get(this->canable);
    EXPECT_TRUE(adapter.channels[0].started);
    EXPECT_FALSE(adapter.channels[1].started);
    EXPECT_EQ(adapter.opens, 1U);
    second = this->open(props(1));
    ASSERT_NIL(second->write(can::testutil::data_frame(0x123, {3}), TIMEOUT));
    EXPECT_EQ(contract::payloads(contract::read(*first)), (std::vector<Bytes>{{3}}));
}

/// @brief it should give the adapter back to the host when its last port closes.
TEST_F(GsUSBTest, GivesAdapterBack) {
    auto port = this->open();
    EXPECT_TRUE(this->host->get(this->canable).held);
    port->close();
    const auto adapter = this->host->get(this->canable);
    EXPECT_FALSE(adapter.held);
    EXPECT_FALSE(adapter.channels[0].started);
}

/// @brief it should give the frames that came before an unplug, and then say that the
/// adapter is missing, in a read that waits and in a write.
TEST_F(GsUSBTest, ReportsUnplug) {
    auto port = this->open();
    this->host->push(this->canable, received(0x123, {1}));
    ASSERT_EVENTUALLY_TRUE(this->host->get(this->canable).queue.empty());
    auto read = std::async(std::launch::async, [&port] {
        Batch batch;
        std::vector<Frame> frames;
        x::errors::Error err;
        while (!err) {
            err = port->read(batch, TIMEOUT);
            frames.insert(frames.end(), batch.frames.begin(), batch.frames.end());
        }
        return std::pair{frames.size(), err};
    });
    this->host->remove(this->canable);
    const auto [frames, err] = read.get();
    const auto text = "The host has no CAN interface " + NAME +
                      ". Check that the adapter is plugged in.";
    EXPECT_EQ(frames, 1U);
    ASSERT_OCCURRED_AS(err, MISSING_ERROR);
    EXPECT_EQ(err.data(), text);
    const auto write_err = port->write(can::testutil::data_frame(0x123, {1}), TIMEOUT);
    ASSERT_OCCURRED_AS(write_err, MISSING_ERROR);
    EXPECT_EQ(write_err.data(), text);
    this->expect_refused(props(), MISSING_ERROR, text);
    port.reset();
    this->canable = this->host->add({.path = "usb9"});
    this->open();
}

/// @brief it should end a write that waits for room when the adapter is unplugged.
TEST_F(GsUSBTest, EndsBlockedWriteOnUnplug) {
    const auto port = this->open();
    const auto frame = can::testutil::data_frame(0x123, {1});
    this->edit([](Adapter &a) { a.echoes = false; });
    for (int i = 0; i < 10; i++)
        ASSERT_NIL(port->write(frame, SOON));
    auto blocked = std::async(std::launch::async, [&port, &frame] {
        return port->write(frame, 10 * x::telem::SECOND);
    });
    this->host->remove(this->canable);
    ASSERT_EQ(blocked.wait_for(TIMEOUT.chrono()), std::future_status::ready);
    ASSERT_OCCURRED_AS(blocked.get(), MISSING_ERROR);
}

/// @brief it should stop each channel and read what the adapter holds before the host
/// removes the adapter, and then fail each read, write, and restart with no transfer.
TEST_F(GsUSBTest, StopsAdapterBeforeHostRemovesIt) {
    this->edit([](Adapter &a) {
        a.channels.resize(2);
        a.trailing = 3;
    });
    const auto first = this->open(props(0));
    const auto second = this->open(props(1));
    const auto released = this->host->eject(this->canable);
    EXPECT_FALSE(released.channels[0].started);
    EXPECT_FALSE(released.channels[1].started);
    EXPECT_TRUE(released.queue.empty());
    const Bytes reset(8, 0);
    ASSERT_GE(released.controls.size(), 2U);
    EXPECT_EQ(
        std::vector(released.controls.end() - 2, released.controls.end()),
        (std::vector<Control>{{2, 0, reset}, {2, 1, reset}})
    );
    Batch batch;
    ASSERT_OCCURRED_AS(first->read(batch, TIMEOUT), MISSING_ERROR);
    ASSERT_OCCURRED_AS(
        second->write(can::testutil::data_frame(0x123, {1}), TIMEOUT),
        MISSING_ERROR
    );
    ASSERT_OCCURRED_AS(first->restart(), MISSING_ERROR);
    const auto after = this->host->get(this->canable);
    EXPECT_TRUE(after.written.empty());
    EXPECT_EQ(after.controls.size(), released.controls.size());
}

/// @brief it should give the error of an adapter that fails while it is plugged in, and
/// give it to a port that opens another channel before the first one closes.
TEST_F(GsUSBTest, GivesErrorOfFailedAdapter) {
    this->edit([](Adapter &a) { a.channels.resize(2); });
    auto port = this->open();
    this->edit([](Adapter &a) {
        a.error = x::errors::Error(
            transport::UNREACHABLE_ERROR,
            "A device attached to the system is not functioning."
        );
    });
    Batch batch;
    const auto err = port->read(batch, TIMEOUT);
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    EXPECT_FALSE(err.matches(MISSING_ERROR));
    EXPECT_EQ(
        err.data(),
        "Interface " + NAME +
            ": failed to read a frame: A device attached to the system is not "
            "functioning."
    );
    const auto write_err = port->write(can::testutil::data_frame(0x123, {1}), TIMEOUT);
    EXPECT_EQ(
        write_err.data(),
        "Interface " + NAME +
            ": failed to send a frame: A device attached to the system is not "
            "functioning."
    );
    this->edit([](Adapter &a) { a.error = x::errors::NIL; });
    this->expect_refused(
        props(1),
        transport::UNREACHABLE_ERROR,
        "Interface gs_usb SN " + SERIAL +
            " CH 2: failed to open: A device attached to the system is not functioning."
    );
    port->close();
    this->open(props(1));
}

/// @brief it should find the adapter of a session by its serial number after it moves
/// to another USB port, beside another adapter.
TEST_F(GsUSBTest, SessionReopensAdapterAfterReplug) {
    Sessions sessions(
        Session::Config{
            .backend = std::make_shared<Backend>(this->host),
            .min_backoff = x::telem::MILLISECOND,
        }
    );
    const auto session = ASSERT_NIL_P(
        sessions.acquire(props(), can::testutil::NO_REPORT)
    );
    const auto frame = can::testutil::data_frame(0x123, {1});
    this->host->remove(this->canable);
    ASSERT_EVENTUALLY_TRUE(session->send(frame, TIMEOUT).matches(MISSING_ERROR));
    this->host->add({.serial = "77"});
    const auto back = this->host->add({.path = "usb2"});
    ASSERT_EVENTUALLY_NIL(session->send(frame, TIMEOUT));
    EXPECT_GE(this->host->get(back).written.size(), 1U);
}

namespace {
/// @brief Rig runs the contract on two channels of the fake host, of one adapter when
/// SHARED is true.
template<bool SHARED>
class Rig {
    std::shared_ptr<testutil::FakeHost> host = std::make_shared<testutil::FakeHost>();
    Backend gs_usb{this->host};

public:
    Rig() {
        this->host->add({
            .features = testutil::CAN_FD,
            .channels = std::vector<testutil::Controller>(2),
        });
        this->host->add({
            .path = "usb2",
            .serial = "77",
            .features = testutil::CAN_FD,
        });
    }

    can::Backend &backend() { return this->gs_usb; }
    static std::optional<std::string> skip() { return std::nullopt; }
    static synnax::can::bus::Bus bus() { return props(); }
    static synnax::can::bus::Bus peer() { return SHARED ? props(1) : props(0, "77"); }
    static synnax::can::bus::Bus missing() { return props(0, "78"); }
    static synnax::can::bus::Bus foreign() {
        auto bus = props();
        bus.adapter = synnax::can::bus::SocketcanAdapter{.interface = "can0"};
        return bus;
    }
    static bool fd() { return true; }
};
}
}

namespace contract {
using GsUSBRigs = ::testing::Types<gs_usb::Rig<false>, gs_usb::Rig<true>>;
INSTANTIATE_TYPED_TEST_SUITE_P(GsUSB, Contract, GsUSBRigs);
}
}
