// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <chrono>
#include <cstdint>
#include <memory>
#include <mutex>
#include <optional>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/can/adapter.h"
#include "driver/can/canlib/api.h"
#include "driver/can/canlib/canlib.h"
#include "driver/can/canlib/testutil.h"
#include "driver/can/clock.h"
#include "driver/can/contract.h"
#include "driver/can/frame.h"
#include "driver/can/joiner.h"
#include "driver/can/port.h"
#include "driver/can/session.h"
#include "driver/can/testutil.h"
#include "driver/errors/errors.h"
#include "driver/transport/errors.h"

namespace driver::can {
namespace canlib {
namespace {
const std::string EAN = "73-30130-01424-4";
/// @brief NAME is the name of the adapter that a testutil::Channel is at first.
const std::string NAME = "Kvaser 73-30130-01424-4 SN 21728 CH 1";
const auto TIMEOUT = contract::TIMEOUT;

/// @returns a classic bus at 500 kbit/s on interface of the adapter with serial.
synnax::can::bus::Bus
props(const std::uint64_t serial = 21728, const std::uint8_t interface = 0) {
    synnax::can::bus::Bus bus;
    bus.key = x::uuid::create();
    bus.name = "engine";
    bus.adapter = synnax::can::bus::KvaserAdapter{
        .ean = EAN,
        .serial = serial,
        .interface = interface,
    };
    return bus;
}

/// @returns a CAN FD bus with the data bitrate data_bitrate.
synnax::can::bus::Bus fd_props(const std::uint32_t data_bitrate = 2'000'000) {
    auto bus = props();
    bus.fd = synnax::can::bus::FD{.data_bitrate = data_bitrate};
    return bus;
}

/// @returns why backend could not list its interfaces, the one failure of a list.
x::errors::Error list_error(Backend &backend) {
    const auto [found, failures] = backend.list();
    EXPECT_TRUE(found.empty());
    EXPECT_EQ(failures.size(), 1U);
    if (failures.empty()) return x::errors::NIL;
    EXPECT_EQ(failures.front().backend, synnax::can::bus::BACKEND_KVASER);
    return failures.front().error;
}

/// @brief CanlibTest has one Kvaser Leaf v3, whose state the spec sets, and a clock
/// that moves only when the spec advances it.
class CanlibTest : public ::testing::Test {
protected:
    testutil::Fake fake;
    std::shared_ptr<testutil::Channel> leaf = this->fake.add({});
    std::chrono::steady_clock::time_point time;
    Backend backend{
        [this] { return std::pair{this->fake.api(), x::errors::NIL}; },
        [this] { return this->time; },
    };

    std::unique_ptr<Port> open(
        const synnax::can::bus::Bus &bus = props(),
        const std::vector<Filter> &filters = {contract::filter_of(0x123)}
    ) {
        return ASSERT_NIL_P(this->backend.open(bus, filters));
    }

    /// @returns what the next read of port gives.
    static Batch read(Port &port) {
        Batch batch;
        EXPECT_NIL(port.read(batch, 10 * x::telem::MILLISECOND));
        return batch;
    }

    /// @returns the health of port after the adapter answered each request.
    Health health(Port &port) {
        read(port);
        this->time += STATISTICS_PERIOD.chrono();
        return read(port).health;
    }

    /// @brief expects that the open of bus fails as type with text.
    void expect_refused(
        const synnax::can::bus::Bus &bus,
        const x::errors::Error &type,
        const std::string &text
    ) {
        const auto [port, err] = this->backend.open(bus, {});
        EXPECT_EQ(port, nullptr);
        ASSERT_OCCURRED_AS(err, type);
        EXPECT_EQ(err.data(), text);
        EXPECT_EQ(this->fake.handles(), 0U);
    }
};

/// @brief OtherProgramTest has another program on the channel, which sets its bitrate
/// and its mode.
class OtherProgramTest : public CanlibTest {
protected:
    std::shared_ptr<API> api = this->fake.api();
    Handle other = -1;

    void SetUp() override { this->run(0); }

    /// @brief opens the channel again in the other program, with the OPEN_ flags mode
    /// and no other handle open.
    void run(const int mode) {
        this->api->close(this->other);
        this->other = this->api->open(0, OPEN_ACCEPT_VIRTUAL | mode);
        ASSERT_EQ(this->api->bus_on(this->other), 0);
    }

    /// @brief expects that the open of bus fails with text.
    void expect_conflict(const synnax::can::bus::Bus &bus, const std::string &text) {
        const auto err = this->backend.open(bus, {}).second;
        ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
        EXPECT_EQ(err.data(), text);
        EXPECT_EQ(this->fake.handles(), 1U);
    }
};
}

/// @brief it should list each channel by the EAN, the serial number, and the interface
/// of its adapter, in the order of CANlib.
TEST_F(CanlibTest, ListsChannelsByIdentity) {
    this->fake.add({.serial = 7, .number = 1, .product = "Kvaser Hybrid Pro 2xCAN"});
    this->fake.add({
        .ean = {},
        .serial = 0,
        .product = "Kvaser Virtual CAN Driver",
    });
    const auto [found, failures] = this->backend.list();
    EXPECT_TRUE(failures.empty());
    ASSERT_EQ(found.size(), 3U);
    EXPECT_EQ(describe(found[0].adapter), NAME);
    EXPECT_EQ(found[0].product, "Kvaser Leaf v3");
    EXPECT_EQ(found[0].serial, "21728");
    EXPECT_EQ(describe(found[1].adapter), "Kvaser " + EAN + " SN 7 CH 2");
    EXPECT_EQ(found[1].serial, "7");
    EXPECT_EQ(describe(found[2].adapter), "Kvaser 00-00000-00000-0 CH 1");
    EXPECT_EQ(found[2].product, "Kvaser Virtual CAN Driver");
    EXPECT_EQ(found[2].serial, std::nullopt);
}

/// @brief it should list nothing on a host with the library and no adapter.
TEST_F(CanlibTest, ListsNothingWithNoAdapter) {
    this->fake.remove(this->leaf);
    const auto [found, failures] = this->backend.list();
    EXPECT_TRUE(found.empty());
    EXPECT_TRUE(failures.empty());
}

/// @brief it should give the text of CANlib when it cannot list the channels.
TEST_F(CanlibTest, GivesTextOfFailedList) {
    this->fake.fail_enumerate(testutil::STATUS_PARAM);
    const auto err = list_error(this->backend);
    ASSERT_OCCURRED_AS(err, transport::CRITICAL_ERROR);
    EXPECT_EQ(err.data(), "Kvaser CANlib failed to list its channels: CANlib text -1");
    ASSERT_OCCURRED_AS_P(this->backend.open(props(), {}), transport::CRITICAL_ERROR);
}

/// @brief it should give the download of the library on a host without it, and work
/// once a user installs it, with no restart.
TEST(CanlibLoadTest, LoadsLibraryInstalledLater) {
    testutil::Fake fake;
    fake.add({});
    bool installed = false;
    Backend backend([&]() -> std::pair<std::shared_ptr<API>, x::errors::Error> {
        if (installed) return {fake.api(), x::errors::NIL};
        return {nullptr, errors::missing_lib(LIBRARY_INFO)};
    });
    const auto err = list_error(backend);
    ASSERT_OCCURRED_AS(err, transport::CRITICAL_ERROR);
    EXPECT_EQ(err.data(), errors::missing_lib(LIBRARY_INFO).data());
    const auto open_err = backend.open(props(), {}).second;
    ASSERT_OCCURRED_AS(open_err, transport::CRITICAL_ERROR);
    EXPECT_EQ(open_err.data(), err.data());
    installed = true;
    EXPECT_EQ(backend.list().interfaces.size(), 1U);
    ASSERT_NIL_P(backend.open(props(), {}));
}

/// @brief it should name the adapter that the host does not have.
TEST_F(CanlibTest, NamesMissingAdapter) {
    this->expect_refused(
        props(7, 1),
        MISSING_ERROR,
        "The host has no CAN interface Kvaser 73-30130-01424-4 SN 7 CH 2. Check that "
        "the adapter is plugged in."
    );
}

/// @brief it should find its adapter by identity, whatever number CANlib gives the
/// channel now.
TEST_F(CanlibTest, FindsAdapterWhoseChannelNumberChanged) {
    const auto port = this->open();
    this->fake.add({.serial = 7}, 0);
    this->fake.add({.number = 1}, 1);
    const auto again = this->open();
    const auto data = can::testutil::data_frame(0x123, {1});
    ASSERT_NIL(again->write(data, TIMEOUT));
    EXPECT_EQ(this->fake.get(this->leaf).sent.size(), 1U);
}

/// @brief it should refuse to guess between two adapters with one identity.
TEST_F(CanlibTest, RefusesTwoAdaptersWithOneIdentity) {
    this->fake.add({});
    this->expect_refused(
        props(),
        transport::CONFIG_ERROR,
        "The host has 2 CAN interfaces that are " + NAME +
            ", and the Driver cannot tell them apart. Unplug the other adapters of "
            "this kind."
    );
}

/// @brief it should say that another program keeps the channel for itself, and open it
/// once that program lets go.
TEST_F(CanlibTest, RetriesChannelThatAnotherProgramKeeps) {
    this->fake.edit(this->leaf, [](auto &c) { c.exclusive = true; });
    this->expect_refused(
        props(),
        transport::UNREACHABLE_ERROR,
        "Another program keeps " + NAME + " for itself. Close the other program."
    );
    this->fake.edit(this->leaf, [](auto &c) { c.exclusive = false; });
    this->open();
}

/// @brief it should fail to open a channel that does not take its settings, and leave
/// no handle open.
TEST_F(CanlibTest, FailsWhenChannelTakesNoSettings) {
    this->fake.fail_control(CONTROL_TIMER_SCALE, testutil::STATUS_PARAM);
    this->expect_refused(
        props(),
        transport::UNREACHABLE_ERROR,
        "Interface " + NAME + ": failed to set up: CANlib text -1"
    );
}

/// @brief it should run a classic channel at each bitrate, with and without a preset of
/// CANlib.
TEST_F(CanlibTest, SetsClassicBitrate) {
    this->fake.edit(this->leaf, [](auto &c) { c.bitrate = 0; });
    for (const std::uint32_t bitrate:
         {10'000,
          33'333,
          50'000,
          83'333,
          100'000,
          125'000,
          250'000,
          500'000,
          800'000,
          1'000'000}) {
        auto bus = props();
        bus.bitrate = bitrate;
        const auto port = this->open(bus);
        EXPECT_EQ(this->fake.get(this->leaf).bitrate, bitrate);
        EXPECT_EQ(this->fake.get(this->leaf).mode, MODE_NORMAL);
    }
}

/// @brief it should run a CAN FD channel at each pair of bitrates, with the sample
/// point of a data bitrate that has no preset near 80%.
TEST_F(CanlibTest, SetsFDBitrates) {
    const std::vector<std::pair<std::uint32_t, std::uint32_t>> bitrates{
        {500'000, 2'000'000},
        {1'000'000, 8'000'000},
        {250'000, 1'000'000},
        {800'000, 4'000'000},
        {500'000, 500'000},
    };
    for (const auto &[bitrate, data_bitrate]: bitrates) {
        auto bus = fd_props(data_bitrate);
        bus.bitrate = bitrate;
        const auto port = this->open(bus);
        EXPECT_EQ(this->fake.get(this->leaf).bitrate, bitrate);
        EXPECT_EQ(this->fake.get(this->leaf).data_bitrate, data_bitrate);
    }
    using Timing = std::pair<std::uint32_t, std::uint32_t>;
    for (const auto &[data_bitrate, timing]:
         {std::pair{5'000'000U, Timing{12, 3}}, std::pair{2'500'000U, Timing{25, 6}}}) {
        const auto port = this->open(fd_props(data_bitrate));
        EXPECT_EQ(this->fake.get(this->leaf).data_bitrate, data_bitrate);
        EXPECT_EQ(this->fake.get(this->leaf).timing, timing);
    }
}

/// @brief it should refuse a bitrate that CANlib does not take.
TEST_F(CanlibTest, RefusesBitrateThatCanlibRefuses) {
    auto bus = props();
    bus.bitrate = 2'000'000;
    this->expect_refused(
        bus,
        transport::CONFIG_ERROR,
        "Interface " + NAME +
            ": failed to set the bitrate to 2000000 bit/s: CANlib text -1"
    );
}

/// @brief it should refuse a bitrate that the controller rounds to another one, because
/// its frames would break the bus.
TEST_F(CanlibTest, RefusesBitrateThatControllerRounds) {
    auto bus = props();
    bus.bitrate = 300'000;
    this->fake.edit(this->leaf, [](auto &c) { c.rounded = 301'000; });
    this->open(bus);
    this->fake.edit(this->leaf, [](auto &c) { c.rounded = 307'692; });
    this->expect_refused(
        bus,
        transport::CONFIG_ERROR,
        "Interface " + NAME +
            " runs at 307692 bit/s when the Driver asks for 300000 bit/s. Change "
            "the bitrate of the bus."
    );
}

/// @brief it should refuse a data bitrate that the clock of the adapter cannot reach.
TEST_F(CanlibTest, RefusesDataBitrateOffTheClock) {
    this->expect_refused(
        fd_props(3'000'000),
        transport::CONFIG_ERROR,
        "Interface " + NAME +
            " cannot run its CAN FD data phase at 3000000 bit/s. Change the data "
            "bitrate of the bus."
    );
}

/// @brief it should refuse CAN FD and listen-only on an adapter that has neither, and
/// still open a classic bus on it.
TEST_F(CanlibTest, RefusesModesThatAdapterLacks) {
    this->fake.edit(this->leaf, [](auto &c) { c.capabilities = 0; });
    this->expect_refused(
        fd_props(),
        transport::CONFIG_ERROR,
        "Interface " + NAME +
            " has no CAN FD, but the bus uses CAN FD. Turn off CAN FD on the bus."
    );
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

/// @brief it should verify the modes of a bus with no handle on the channel.
TEST_F(CanlibTest, VerifiesModesWithoutHandle) {
    ASSERT_NIL(this->backend.verify(fd_props()));
    this->fake.edit(this->leaf, [](auto &c) { c.capabilities = 0; });
    const auto err = this->backend.verify(fd_props());
    ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
    EXPECT_EQ(
        err.data(),
        "Interface " + NAME +
            " has no CAN FD, but the bus uses CAN FD. Turn off CAN FD on the bus."
    );
    EXPECT_EQ(this->fake.handles(), 0U);
}

/// @brief it should make the controller of a listen-only bus silent, and make it normal
/// again for another bus.
TEST_F(CanlibTest, SetsListenOnlyMode) {
    auto silent = props();
    silent.listen_only = true;
    this->open(silent);
    EXPECT_EQ(this->fake.get(this->leaf).mode, MODE_SILENT);
    this->open();
    EXPECT_EQ(this->fake.get(this->leaf).mode, MODE_NORMAL);
}

/// @brief it should share a channel that another program runs with the settings of the
/// bus.
TEST_F(OtherProgramTest, SharesChannelWithSameSettings) {
    const auto port = this->open();
    ASSERT_NIL(port->write(can::testutil::data_frame(0x123, {1}), TIMEOUT));
    EXPECT_EQ(contract::read(*port).size(), 1U);
}

/// @brief it should refuse to share a channel that another program runs at another
/// bitrate, data bitrate, or mode, because it cannot change them.
TEST_F(OtherProgramTest, RefusesOtherSettings) {
    auto bus = fd_props();
    this->run(OPEN_CAN_FD);
    this->fake.edit(this->leaf, [](auto &c) { c.bitrate = 250'000; });
    this->expect_conflict(
        bus,
        "Another program runs " + NAME +
            " at 250000 bit/s, but the bus sets 500000 bit/s. Change the bitrate of "
            "the bus, or close the other program."
    );
    this->fake.edit(this->leaf, [](auto &c) {
        c.bitrate = 500'000;
        c.data_bitrate = 4'000'000;
    });
    this->expect_conflict(
        bus,
        "Another program runs " + NAME +
            " at 4000000 bit/s, but the bus sets 2000000 bit/s. Change the data "
            "bitrate of the bus, or close the other program."
    );
    bus.fd.reset();
    this->run(0);
    this->fake.edit(this->leaf, [](auto &c) { c.mode = MODE_SILENT; });
    this->expect_conflict(
        bus,
        "Another program has " + NAME +
            " open in listen-only mode, so the Driver cannot send or acknowledge "
            "frames. Make the bus listen-only, or close the other program."
    );
    bus.listen_only = true;
    this->open(bus)->close();
    this->fake.edit(this->leaf, [](auto &c) { c.mode = MODE_NORMAL; });
    this->expect_conflict(
        bus,
        "Another program has " + NAME +
            " open and acknowledges frames, but the bus is listen-only. Turn off "
            "listen-only on the bus, or close the other program."
    );
}

/// @brief it should count error frames and the frames that the adapter and the host
/// lost, each loss that CANlib flags as 1, and give no frame for an error frame. CANlib
/// flags a loss of the host as one of the adapter too.
TEST_F(CanlibTest, CountsErrorFramesAndLosses) {
    const auto port = this->open();
    for (const std::uint32_t flags: {
             MESSAGE_ERROR_FRAME,
             MESSAGE_ERROR_FRAME | MESSAGE_HARDWARE_OVERRUN,
             MESSAGE_STANDARD | MESSAGE_HARDWARE_OVERRUN,
             MESSAGE_STANDARD | MESSAGE_SOFTWARE_OVERRUN,
             MESSAGE_STANDARD | MESSAGE_SOFTWARE_OVERRUN | MESSAGE_HARDWARE_OVERRUN,
         })
        this->fake.receive(this->leaf, {.id = 0x123, .data = {1}, .flags = flags});
    const auto batch = read(*port);
    EXPECT_EQ(batch.frames.size(), 3U);
    EXPECT_EQ(batch.error_frames, 2U);
    EXPECT_EQ(batch.overruns, 2U);
    EXPECT_EQ(batch.dropped, 2U);
    const auto next = read(*port);
    EXPECT_EQ(next.error_frames, 0U);
    EXPECT_EQ(next.overruns, 0U);
    EXPECT_EQ(next.dropped, 0U);
}

/// @brief it should hold QUEUE_SIZE frames between two reads, give them in reads of
/// BATCH_SIZE, and count a loss past them.
TEST_F(CanlibTest, HoldsQueueOfFrames) {
    const auto port = this->open();
    for (std::uint32_t i = 0; i <= QUEUE_SIZE; i++)
        this->fake.receive(this->leaf, {.id = 0x123, .time = i});
    std::size_t frames = 0;
    for (std::size_t i = 0; i < QUEUE_SIZE / BATCH_SIZE; i++) {
        const auto batch = read(*port);
        EXPECT_EQ(batch.frames.size(), BATCH_SIZE);
        EXPECT_EQ(batch.dropped, 0U);
        frames += batch.frames.size();
    }
    EXPECT_EQ(frames, QUEUE_SIZE);
    this->fake.receive(this->leaf, {.id = 0x123});
    const auto batch = read(*port);
    EXPECT_EQ(batch.dropped, 1U);
    EXPECT_EQ(batch.overruns, 0U);
}

/// @brief it should cut a payload to the longest one that its frame can hold, because a
/// classic frame can carry a length code above 8.
TEST_F(CanlibTest, CutsLongPayload) {
    const auto port = this->open();
    this->fake.receive(this->leaf, {.id = 0x123, .data = {1, 2, 3, 4, 5, 6, 7, 8, 9}});
    EXPECT_EQ(
        contract::payloads(read(*port).frames),
        (std::vector<std::vector<std::uint8_t>>{{1, 2, 3, 4, 5, 6, 7, 8}})
    );
}

/// @brief it should give the state of the controller that the adapter last reported,
/// the worst one when it reports several, and a better one once the adapter confirms
/// it.
TEST_F(CanlibTest, GivesStateOfController) {
    const auto port = this->open();
    EXPECT_EQ(read(*port).health.state, ErrorState::ACTIVE);
    this->fake.edit(this->leaf, [](auto &c) { c.chip = CHIP_ERROR_WARNING; });
    EXPECT_EQ(read(*port).health.state, ErrorState::ACTIVE);
    for (const auto &[chip, state]: {
             std::pair{CHIP_ERROR_WARNING, ErrorState::WARNING},
             std::pair{CHIP_ERROR_WARNING | CHIP_ERROR_PASSIVE, ErrorState::PASSIVE},
             std::pair{0U, ErrorState::ACTIVE},
             std::pair{CHIP_BUS_OFF | CHIP_ERROR_PASSIVE, ErrorState::BUS_OFF},
         }) {
        this->fake.edit(this->leaf, [chip](auto &c) { c.chip = chip; });
        this->time += STATE_PERIOD.chrono();
        read(*port);
        this->time += CONFIRM_WAIT.chrono();
        EXPECT_EQ(read(*port).health.state, state);
    }
}

/// @brief it should give a bus-off that starts and ends between two reads, before the
/// port asks for the state again.
TEST_F(CanlibTest, GivesBusOffThatEndsBetweenReads) {
    const auto port = this->open();
    EXPECT_EQ(read(*port).health.state, ErrorState::ACTIVE);
    this->fake.change(this->leaf, CHIP_ERROR_PASSIVE);
    this->fake.change(this->leaf, CHIP_BUS_OFF | CHIP_ERROR_PASSIVE);
    this->fake.change(this->leaf, 0);
    EXPECT_EQ(read(*port).health.state, ErrorState::BUS_OFF);
}

/// @brief it should give the worst state since the last read, then the better state
/// after it once the adapter confirms it.
TEST_F(CanlibTest, GivesWorstStateSinceLastRead) {
    const auto port = this->open();
    this->fake.change(this->leaf, CHIP_ERROR_PASSIVE);
    this->fake.change(this->leaf, CHIP_ERROR_WARNING);
    EXPECT_EQ(read(*port).health.state, ErrorState::PASSIVE);
    EXPECT_EQ(read(*port).health.state, ErrorState::PASSIVE);
    this->time += CONFIRM_WAIT.chrono();
    EXPECT_EQ(read(*port).health.state, ErrorState::WARNING);
}

/// @brief it should give a better state only after the adapter answers a request made
/// after it, as a Leaf can report one while its controller is bus-off.
TEST_F(CanlibTest, ConfirmsBetterStateWithAdapter) {
    const auto port = this->open();
    this->fake.change(this->leaf, CHIP_ERROR_PASSIVE);
    EXPECT_EQ(read(*port).health.state, ErrorState::PASSIVE);
    this->fake.edit(this->leaf, [](auto &c) {
        c.chip = CHIP_BUS_OFF | CHIP_ERROR_PASSIVE;
    });
    this->fake.report(this->leaf, 0);
    EXPECT_EQ(read(*port).health.state, ErrorState::PASSIVE);
    this->time += CONFIRM_WAIT.chrono();
    EXPECT_EQ(read(*port).health.state, ErrorState::BUS_OFF);
    EXPECT_FALSE(this->fake.on_bus(this->leaf));
}

/// @brief it should give a better state only once each answer for CONFIRM_WAIT gives
/// it, as a Leaf on a bad bus leaves each bus-off by itself in about 20 ms.
TEST_F(CanlibTest, ConfirmsBetterStateWithEachAnswer) {
    const auto port = this->open();
    this->fake.change(this->leaf, CHIP_ERROR_PASSIVE);
    EXPECT_EQ(read(*port).health.state, ErrorState::PASSIVE);
    this->fake.edit(this->leaf, [](auto &c) { c.chip = 0; });
    this->time += STATE_PERIOD.chrono();
    EXPECT_EQ(read(*port).health.state, ErrorState::PASSIVE);
    this->time += CONFIRM_PERIOD.chrono();
    EXPECT_EQ(read(*port).health.state, ErrorState::PASSIVE);
    this->fake.edit(this->leaf, [](auto &c) {
        c.chip = CHIP_BUS_OFF | CHIP_ERROR_PASSIVE;
    });
    this->time += CONFIRM_PERIOD.chrono();
    EXPECT_EQ(read(*port).health.state, ErrorState::BUS_OFF);
    EXPECT_FALSE(this->fake.on_bus(this->leaf));
}

/// @brief it should wait CONFIRM_WAIT again for a better state when an answer gives the
/// state that the port has.
TEST_F(CanlibTest, WaitsAgainAfterAnswerOfCurrentState) {
    const auto port = this->open();
    this->fake.change(this->leaf, CHIP_ERROR_PASSIVE);
    EXPECT_EQ(read(*port).health.state, ErrorState::PASSIVE);
    this->fake.edit(this->leaf, [](auto &c) { c.chip = 0; });
    this->time += STATE_PERIOD.chrono();
    EXPECT_EQ(read(*port).health.state, ErrorState::PASSIVE);
    this->fake.edit(this->leaf, [](auto &c) { c.chip = CHIP_ERROR_PASSIVE; });
    this->time += CONFIRM_PERIOD.chrono();
    EXPECT_EQ(read(*port).health.state, ErrorState::PASSIVE);
    this->fake.edit(this->leaf, [](auto &c) { c.chip = 0; });
    this->time += CONFIRM_PERIOD.chrono();
    EXPECT_EQ(read(*port).health.state, ErrorState::PASSIVE);
    this->time += (CONFIRM_WAIT - 2 * CONFIRM_PERIOD).chrono();
    EXPECT_EQ(read(*port).health.state, ErrorState::PASSIVE);
    this->time += (2 * CONFIRM_PERIOD).chrono();
    EXPECT_EQ(read(*port).health.state, ErrorState::ACTIVE);
}

/// @brief it should keep a controller that ended a bus-off by itself off the bus until
/// a restart, so that the session owns its recovery.
TEST_F(CanlibTest, KeepsControllerOffBusUntilRestart) {
    const auto port = this->open();
    this->fake.change(this->leaf, CHIP_BUS_OFF);
    this->fake.change(this->leaf, 0);
    EXPECT_EQ(read(*port).health.state, ErrorState::BUS_OFF);
    EXPECT_FALSE(this->fake.on_bus(this->leaf));
    this->time += STATE_PERIOD.chrono();
    EXPECT_EQ(read(*port).health.state, ErrorState::BUS_OFF);
    ASSERT_NIL(port->restart());
    EXPECT_TRUE(this->fake.on_bus(this->leaf));
    EXPECT_EQ(read(*port).health.state, ErrorState::ACTIVE);
}

/// @brief it should work with an adapter that does not answer for its state.
TEST_F(CanlibTest, OpensAdapterThatDoesNotReportState) {
    const auto api = this->fake.api();
    api->request_chip_status = [](Handle) { return STATUS_NOT_SUPPORTED; };
    Backend other([&api] { return std::pair{api, x::errors::NIL}; });
    const auto port = ASSERT_NIL_P(other.open(props(), {}));
    EXPECT_EQ(read(*port).health, Health{});
}

/// @brief it should give the error counters only of an adapter that has them.
TEST_F(CanlibTest, GivesErrorCountersOfAdapterThatHasThem) {
    this->fake.edit(this->leaf, [](auto &c) {
        c.tx_errors = 130;
        c.rx_errors = 12;
    });
    EXPECT_EQ(read(*this->open()).health.errors, std::nullopt);
    this->fake.edit(this->leaf, [](auto &c) {
        c.capabilities = testutil::LEAF | CAP_ERROR_COUNTERS;
    });
    EXPECT_EQ(read(*this->open()).health.errors, (ErrorCounters{.tx = 130, .rx = 12}));
}

/// @brief it should give the bus load as a whole percent once the adapter answers, and
/// ask for the next one each STATISTICS_PERIOD.
TEST_F(CanlibTest, GivesBusLoad) {
    const auto port = this->open();
    this->fake.edit(this->leaf, [](auto &c) { c.bus_load = 4'249; });
    EXPECT_EQ(read(*port).health.bus_load, std::nullopt);
    this->fake.edit(this->leaf, [](auto &c) { c.bus_load = 4'250; });
    EXPECT_EQ(read(*port).health.bus_load, std::nullopt);
    this->time += STATISTICS_PERIOD.chrono();
    EXPECT_EQ(read(*port).health.bus_load, 42);
    this->time += STATISTICS_PERIOD.chrono();
    EXPECT_EQ(read(*port).health.bus_load, 43);
}

/// @brief it should give no bus load for an adapter that does not measure it.
TEST_F(CanlibTest, GivesNoBusLoadOfAdapterWithoutStatistics) {
    this->fake.edit(this->leaf, [](auto &c) { c.capabilities = 0; });
    const auto port = this->open();
    EXPECT_EQ(this->health(*port).bus_load, std::nullopt);
}

/// @brief it should give each frame its time on the clock of the adapter to the
/// microsecond, past the end of the 32 bits of CANlib and with a small step back.
TEST_F(CanlibTest, GivesAdapterTimesPastWrap) {
    const auto port = this->open();
    for (const std::uint32_t time: {4'294'967'290U, 4U, 2U, 1'000'004U})
        this->fake.receive(this->leaf, {.id = 0x123, .time = time});
    const auto frames = read(*port).frames;
    ASSERT_EQ(frames.size(), 4U);
    std::vector<x::telem::TimeSpan> steps;
    for (std::size_t i = 1; i < frames.size(); i++)
        steps.push_back(
            frames[i].adapter_time.value() - frames[i - 1].adapter_time.value()
        );
    EXPECT_EQ(
        steps,
        (std::vector{
            10 * x::telem::MICROSECOND,
            -2 * x::telem::MICROSECOND,
            1'000'002 * x::telem::MICROSECOND,
        })
    );
}

/// @brief it should give the first frame after a silence longer than the 71.6 min that
/// 32 bits of microseconds hold a correct host time, and keep the spacing of the frames
/// after it.
TEST_F(CanlibTest, TimesFrameAfterSilenceLongerThanWrap) {
    const auto port = this->open();
    AdapterClock clock;
    std::int64_t elapsed = 0;
    const auto start = x::telem::Timestamp::now();
    // The host receives each frame 1 ms after the adapter does.
    const auto arrive = [&](const x::telem::TimeSpan after) {
        elapsed += after.nanoseconds() / 1'000;
        const auto time = static_cast<std::uint32_t>(elapsed);
        this->fake.receive(this->leaf, {.id = 0x123, .time = time});
        const auto frames = read(*port).frames;
        EXPECT_EQ(frames.size(), 1U);
        const auto host = start + elapsed * x::telem::MICROSECOND;
        return clock.align(
                   frames.at(0).adapter_time.value(),
                   host + x::telem::MILLISECOND
               ) -
               host;
    };
    for (int i = 0; i < 20; i++)
        EXPECT_EQ(arrive(100 * x::telem::MILLISECOND), x::telem::MILLISECOND);
    const auto wrap = (std::int64_t{1} << 32) * x::telem::MICROSECOND;
    for (const auto silence: {
             wrap - 50 * x::telem::MILLISECOND,
             wrap,
             wrap + 50 * x::telem::MILLISECOND,
             72 * x::telem::MINUTE,
             3 * x::telem::HOUR,
             40 * x::telem::MINUTE,
         }) {
        EXPECT_EQ(arrive(silence), x::telem::MILLISECOND);
        EXPECT_EQ(arrive(5 * x::telem::MILLISECOND), x::telem::MILLISECOND);
    }
}

/// @brief it should say that the adapter is missing once the user unplugs it.
TEST_F(CanlibTest, ReportsUnpluggedAdapter) {
    const auto port = this->open();
    this->fake.remove(this->leaf);
    Batch batch;
    ASSERT_OCCURRED_AS(port->read(batch, TIMEOUT), MISSING_ERROR);
    const auto frame = can::testutil::data_frame(0x123, {1});
    ASSERT_OCCURRED_AS(port->write(frame, TIMEOUT), MISSING_ERROR);
    ASSERT_OCCURRED_AS(port->restart(), MISSING_ERROR);
    port->close();
    EXPECT_EQ(this->fake.handles(), 0U);
}

/// @brief it should give the text of CANlib for a handle that stays dead after a quick
/// replug, so that the session opens the adapter again.
TEST_F(CanlibTest, ReportsDeadHandleAfterReplug) {
    const auto port = this->open();
    this->fake.remove(this->leaf);
    this->fake.add({});
    Batch batch;
    const auto err = port->read(batch, TIMEOUT);
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    EXPECT_EQ(
        err.data(),
        "Interface " + NAME + ": failed to read a frame: CANlib text -26"
    );
    this->open();
}

/// @brief it should end a read that waits when the adapter leaves the host.
TEST_F(CanlibTest, EndsWaitingReadOnUnplug) {
    const auto port = this->open();
    std::thread unplug([this] {
        std::this_thread::sleep_for(std::chrono::milliseconds(50));
        this->fake.remove(this->leaf);
    });
    Batch batch;
    ASSERT_OCCURRED_AS(port->read(batch, 10 * x::telem::SECOND), MISSING_ERROR);
    unplug.join();
}

/// @brief it should send each kind of frame with the flags of CANlib.
TEST_F(CanlibTest, SendsFlagsOfFrame) {
    const auto port = this->open(fd_props());
    auto fast = can::testutil::data_frame(0x1ABCDEF0, {1, 2}, {}, true);
    fast.fd = true;
    fast.bitrate_switched = true;
    Frame remote{.id = 0x123, .remote = true};
    ASSERT_NIL(port->write(can::testutil::data_frame(0x7FF, {9}), TIMEOUT));
    ASSERT_NIL(port->write(fast, TIMEOUT));
    ASSERT_NIL(port->write(remote, TIMEOUT));
    const auto sent = this->fake.get(this->leaf).sent;
    ASSERT_EQ(sent.size(), 3U);
    EXPECT_EQ(sent[0].id, 0x7FFU);
    EXPECT_EQ(sent[0].flags, MESSAGE_STANDARD);
    EXPECT_EQ(sent[0].data, (std::vector<std::uint8_t>{9}));
    EXPECT_EQ(sent[1].id, 0x1ABCDEF0U);
    EXPECT_EQ(sent[1].flags, MESSAGE_EXTENDED | MESSAGE_FD | MESSAGE_BITRATE_SWITCH);
    EXPECT_EQ(sent[1].data, (std::vector<std::uint8_t>{1, 2}));
    EXPECT_EQ(sent[2].flags, MESSAGE_STANDARD | MESSAGE_REMOTE);
    EXPECT_TRUE(sent[2].data.empty());
}

/// @brief it should retry a send while the queue is full, and give up at its timeout.
TEST_F(CanlibTest, RetriesSendWhileQueueIsFull) {
    const auto port = this->open();
    const auto frame = can::testutil::data_frame(0x123, {1});
    this->fake.edit(this->leaf, [](auto &c) { c.full = true; });
    const auto err = port->write(frame, 20 * x::telem::MILLISECOND);
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    EXPECT_EQ(err.data(), queue_full(NAME).data());
    std::thread drain([this] {
        std::this_thread::sleep_for(std::chrono::milliseconds(50));
        this->fake.edit(this->leaf, [](auto &c) { c.full = false; });
    });
    ASSERT_NIL(port->write(frame, 10 * x::telem::SECOND));
    drain.join();
    EXPECT_EQ(this->fake.get(this->leaf).sent.size(), 1U);
}

/// @brief it should restart a controller that is bus-off, drop the frames that wait to
/// be sent, and read frames again.
TEST_F(CanlibTest, RestartsController) {
    const auto port = this->open();
    this->fake.edit(this->leaf, [](auto &c) { c.chip = CHIP_BUS_OFF; });
    EXPECT_EQ(this->health(*port).state, ErrorState::BUS_OFF);
    ASSERT_NIL(port->restart());
    const auto leaf = this->fake.get(this->leaf);
    EXPECT_EQ(leaf.starts, 2U);
    EXPECT_EQ(leaf.flushes, 1U);
    EXPECT_EQ(this->health(*port).state, ErrorState::ACTIVE);
    ASSERT_NIL(port->write(can::testutil::data_frame(0x123, {1}), TIMEOUT));
    EXPECT_EQ(contract::read(*port).size(), 1U);
}

/// @brief it should forget a state that it heard before a restart, so that the restart
/// does not look failed, and hear each change after it.
TEST_F(CanlibTest, HearsStateAfterRestart) {
    const auto port = this->open();
    this->fake.change(this->leaf, CHIP_BUS_OFF);
    ASSERT_NIL(port->restart());
    EXPECT_EQ(read(*port).health.state, ErrorState::ACTIVE);
    this->fake.change(this->leaf, CHIP_BUS_OFF);
    this->fake.change(this->leaf, 0);
    EXPECT_EQ(read(*port).health.state, ErrorState::BUS_OFF);
}

/// @brief it should not use a closed port or its handles when CANlib calls back after
/// the port stopped its callback, which CANlib on Windows does not rule out.
TEST_F(CanlibTest, IgnoresCallAfterClose) {
    auto port = this->open();
    const auto calls = this->fake.late_change(this->leaf, CHIP_BUS_OFF);
    ASSERT_EQ(calls.size(), 1U);
    port.reset();
    const auto before = this->fake.calls_on_closed();
    for (const auto &call: calls)
        call();
    EXPECT_EQ(this->fake.calls_on_closed(), before);
}

/// @brief it should say that another program on the bus prevents a restart, and restart
/// the controller once that program leaves.
TEST_F(OtherProgramTest, PreventsRestart) {
    const auto port = this->open();
    this->fake.edit(this->leaf, [](auto &c) { c.chip = CHIP_BUS_OFF; });
    const auto err = port->restart();
    ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
    EXPECT_EQ(
        err.data(),
        "The Driver cannot restart it while another program has it open. Close the "
        "other program."
    );
    EXPECT_EQ(this->fake.get(this->leaf).flushes, 0U);
    EXPECT_EQ(this->health(*port).state, ErrorState::BUS_OFF);
    ASSERT_EQ(this->api->close(this->other), 0);
    ASSERT_NIL(port->restart());
    EXPECT_EQ(this->health(*port).state, ErrorState::ACTIVE);
}

/// @brief it should keep a session through an unplug and a replug that changes the
/// channel number, as a task sees it.
TEST_F(CanlibTest, SessionReopensAdapterAfterReplug) {
    Sessions sessions(
        Session::Config{
            .backend = std::make_shared<Backend>([this] {
                return std::pair{this->fake.api(), x::errors::NIL};
            }),
            .min_backoff = x::telem::MILLISECOND,
        }
    );
    const auto session = ASSERT_NIL_P(
        sessions.acquire(props(), can::testutil::NO_REPORT)
    );
    const auto frame = can::testutil::data_frame(0x123, {1});
    this->fake.remove(this->leaf);
    ASSERT_EVENTUALLY_TRUE(session->send(frame, TIMEOUT).matches(MISSING_ERROR));
    this->fake.add({.serial = 7});
    const auto back = this->fake.add({});
    ASSERT_EVENTUALLY_NIL(session->send(frame, TIMEOUT));
    EXPECT_GE(this->fake.get(back).sent.size(), 1U);
}

/// @brief it should report a bus-off that ends between two reads of the session, then
/// the bus as connected again.
TEST_F(CanlibTest, SessionReportsBusOffThatEndsBetweenReads) {
    struct Reports {
        std::mutex mu;
        std::string messages;
    };
    const auto reports = std::make_shared<Reports>();
    const auto messages = [&reports] {
        const std::lock_guard lock(reports->mu);
        return reports->messages;
    };
    Sessions sessions(
        Session::Config{
            .backend = std::make_shared<Backend>([this] {
                return std::pair{this->fake.api(), x::errors::NIL};
            }),
        }
    );
    const auto session = ASSERT_NIL_P(
        sessions.acquire(props(), [reports](const synnax::can::bus::Status &s) {
            const std::lock_guard lock(reports->mu);
            reports->messages += s.message + ". ";
        })
    );
    ASSERT_EVENTUALLY_EQ(messages(), "Connected. ");
    this->fake.change(this->leaf, CHIP_BUS_OFF);
    this->fake.change(this->leaf, 0);
    ASSERT_EVENTUALLY_EQ(messages(), "Connected. Bus off. Connected. ");
}

namespace {
/// @brief FakeRig runs the contract on a fake CANlib.
class FakeRig {
    testutil::Fake fake;
    std::shared_ptr<testutil::Channel> leaf = this->fake.add({});
    Backend canlib{[this] { return std::pair{this->fake.api(), x::errors::NIL}; }};

public:
    can::Backend &backend() { return this->canlib; }
    static std::optional<std::string> skip() { return std::nullopt; }
    static synnax::can::bus::Bus bus() { return props(); }
    static synnax::can::bus::Bus peer() { return bus(); }
    static synnax::can::bus::Bus missing() { return props(7); }
    static synnax::can::bus::Bus foreign() {
        auto bus = props();
        bus.adapter = synnax::can::bus::SocketcanAdapter{.interface = "can0"};
        return bus;
    }
    static bool fd() { return true; }
};

/// @brief VirtualRig runs the contract on the virtual adapter of the Kvaser driver,
/// through the real CANlib, when the host has one.
class VirtualRig {
    Backend canlib;

public:
    can::Backend &backend() { return this->canlib; }
    std::optional<std::string> skip() {
        const auto [found, failures] = this->canlib.list();
        if (!failures.empty()) return failures.front().error.data();
        const auto name = describe(this->bus().adapter);
        if (std::ranges::none_of(found, [&name](const Interface &i) {
                return describe(i.adapter) == name;
            }))
            return "this host has no virtual Kvaser adapter";
        return std::nullopt;
    }
    static synnax::can::bus::Bus bus() {
        auto bus = props();
        bus.adapter = synnax::can::bus::KvaserAdapter{.ean = "00-00000-00000-0"};
        return bus;
    }
    static synnax::can::bus::Bus peer() { return bus(); }
    static synnax::can::bus::Bus missing() { return props(1); }
    static synnax::can::bus::Bus foreign() { return FakeRig::foreign(); }
    static bool fd() { return true; }
};
}
}

namespace canlib {
template<typename Rig>
using ModeTest = contract::Contract<Rig>;
using Rigs = ::testing::Types<FakeRig, VirtualRig>;
TYPED_TEST_SUITE(ModeTest, Rigs);

/// @brief it should carry classic frames on a channel that another handle has open with
/// CAN FD.
TYPED_TEST(ModeTest, SharesChannelWithCANFD) {
    auto bus = this->rig.bus();
    const auto classic = bus;
    bus.fd = synnax::can::bus::FD{.data_bitrate = 2'000'000};
    const std::vector filters{contract::filter_of(0x123)};
    const auto held = this->open(bus, filters);
    const auto port = this->open(classic, filters);
    ASSERT_NIL(held->write(can::testutil::data_frame(0x123, {1}), contract::TIMEOUT));
    EXPECT_EQ(contract::read(*port).size(), 1U);
    ASSERT_NIL(port->write(can::testutil::data_frame(0x123, {2}), contract::TIMEOUT));
    EXPECT_EQ(contract::read(*held, 2).size(), 2U);
}

/// @brief it should refuse a CAN FD bus on a channel that another handle has open
/// without CAN FD, where CANlib takes CAN FD frames and loses them.
TYPED_TEST(ModeTest, RefusesCANFDOnChannelWithoutIt) {
    auto bus = this->rig.bus();
    const auto held = ASSERT_NIL_P(this->rig.backend().open(bus, {}));
    bus.fd = synnax::can::bus::FD{.data_bitrate = 2'000'000};
    const auto [port, err] = this->rig.backend().open(bus, {});
    EXPECT_EQ(port, nullptr);
    ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
    EXPECT_EQ(
        err.data(),
        "Another program has " + describe(bus.adapter) +
            " open without CAN FD, but the bus uses CAN FD. Turn off CAN FD on the "
            "bus, or close the other program."
    );
}
}

namespace contract {
using CanlibRigs = ::testing::Types<canlib::FakeRig, canlib::VirtualRig>;
INSTANTIATE_TYPED_TEST_SUITE_P(Canlib, Contract, CanlibRigs);
}
}
