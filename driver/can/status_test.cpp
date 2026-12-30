// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <optional>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/status/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/can/port.h"
#include "driver/can/status.h"
#include "driver/transport/errors.h"

namespace driver::can {
namespace {
/// @returns a CAN bus named engine on can0.
synnax::can::bus::Bus bus() {
    synnax::can::bus::Bus b;
    b.key = x::uuid::create();
    b.rack = 7;
    b.name = "engine";
    b.adapter = synnax::can::bus::SocketcanAdapter{.interface = "can0"};
    return b;
}

/// @returns a SocketCAN interface named name, with product when it has one.
Interface socketcan(
    const std::string &name,
    const std::optional<std::string> &product = std::nullopt
) {
    return Interface{
        .adapter = synnax::can::bus::SocketcanAdapter{.interface = name},
        .product = product,
    };
}

/// @brief Expected is the text of a status, and its state.
struct Expected {
    std::string state;
    std::string variant;
    std::string message;
    std::string description;
};

void expect_status(const synnax::can::bus::Status &got, const Expected &want) {
    EXPECT_EQ(got.details.state, want.state);
    EXPECT_EQ(got.variant, want.variant);
    EXPECT_EQ(got.message, want.message);
    EXPECT_EQ(got.description, want.description);
}
}

/// @brief it should name the bus, its rack, and its owner in each status.
TEST(BusStatus, NamesBus) {
    const auto b = bus();
    for (const auto &s: {
             open_status(b, ErrorState::ACTIVE, std::nullopt, x::errors::NIL),
             failed_status(b, MISSING_ERROR, {}),
             closed_status(b),
         }) {
        EXPECT_EQ(s.name, "engine");
        EXPECT_EQ(s.details.bus, b.key);
        EXPECT_EQ(s.details.rack, 7U);
        EXPECT_EQ(s.owner, synnax::can::bus::resource_id(b.key));
    }
}

/// @brief it should say that a bus with few errors is connected, and name its interface
/// and the clock of its frames once a frame arrived.
TEST(BusStatus, DescribesErrorActive) {
    const auto description = [](const std::optional<TimeSource> source) {
        return open_status(bus(), ErrorState::ACTIVE, source, x::errors::NIL)
            .description;
    };
    expect_status(
        open_status(bus(), ErrorState::ACTIVE, std::nullopt, x::errors::NIL),
        {
            .state = synnax::can::bus::STATE_ERROR_ACTIVE,
            .variant = synnax::status::VARIANT_SUCCESS,
            .message = "Connected",
            .description = "The Driver reaches the bus through interface can0.",
        }
    );
    EXPECT_EQ(
        description(TimeSource::HOST),
        "The Driver reaches the bus through interface can0. Frame times come from the "
        "clock of the host."
    );
    EXPECT_EQ(
        description(TimeSource::ADAPTER),
        "The Driver reaches the bus through interface can0. Frame times come from the "
        "clock of the adapter."
    );
}

/// @brief it should warn of a bus with errors, and say what to check.
TEST(BusStatus, DescribesErrorWarning) {
    expect_status(
        open_status(bus(), ErrorState::WARNING, std::nullopt, x::errors::NIL),
        {
            .state = synnax::can::bus::STATE_ERROR_WARNING,
            .variant = synnax::status::VARIANT_WARNING,
            .message = "Bus errors",
            .description = "The controller counts many errors on the bus. Check the "
                           "wiring, the termination, and the bitrate.",
        }
    );
}

/// @brief it should warn of a controller that is error passive, and say what to check.
TEST(BusStatus, DescribesErrorPassive) {
    expect_status(
        open_status(bus(), ErrorState::PASSIVE, std::nullopt, x::errors::NIL),
        {
            .state = synnax::can::bus::STATE_ERROR_PASSIVE,
            .variant = synnax::status::VARIANT_WARNING,
            .message = "Error passive",
            .description = "The controller counted too many errors to signal new ones "
                           "to the other nodes. Check that another node acknowledges "
                           "frames, and check the wiring, the termination, and the "
                           "bitrate.",
        }
    );
}

/// @brief it should fail a controller that is bus-off, with the text of the error of
/// its tasks, and not as connected, because the controller left the bus.
TEST(BusStatus, DescribesBusOff) {
    const auto b = bus();
    const auto s = open_status(b, ErrorState::BUS_OFF, std::nullopt, x::errors::NIL);
    expect_status(
        s,
        {
            .state = synnax::can::bus::STATE_BUS_OFF,
            .variant = synnax::status::VARIANT_ERROR,
            .message = "Bus off",
            .description =
                "Interface can0 is bus-off after too many errors on the bus. Check "
                "the wiring, the termination, and the bitrate, and that "
                "another node acknowledges frames. The Driver restarts it "
                "until it stays on the bus.",
        }
    );
    EXPECT_FALSE(s.details.connected);
    const auto err = bus_off(b, x::errors::NIL);
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    EXPECT_EQ(err.data(), s.description);
}

/// @brief it should say why the Driver cannot restart a controller that is bus-off.
TEST(BusStatus, DescribesRefusedRestart) {
    const x::errors::Error refused(transport::CONFIG_ERROR, "Restart it by hand.");
    EXPECT_EQ(
        open_status(bus(), ErrorState::BUS_OFF, std::nullopt, refused).description,
        "Interface can0 is bus-off after too many errors on the bus. Check the wiring, the "
        "termination, and the bitrate, and that another node acknowledges frames. "
        "Restart it by hand."
    );
}

/// @brief it should warn of an adapter that the host does not have, with the error of
/// the open and the interfaces that the backend finds.
TEST(BusStatus, DescribesMissingAdapter) {
    const x::errors::Error err(MISSING_ERROR, "There is no can0.");
    const auto s = failed_status(
        bus(),
        err,
        {.interfaces = {socketcan("can1", "PCAN-USB FD"), socketcan("vcan0")}}
    );
    expect_status(
        s,
        {
            .state = synnax::can::bus::STATE_ADAPTER_MISSING,
            .variant = synnax::status::VARIANT_WARNING,
            .message = "Adapter not found",
            .description = "There is no can0. The Driver found these CAN interfaces: "
                           "can1 (PCAN-USB FD), vcan0.",
        }
    );
    EXPECT_FALSE(s.details.connected);
}

/// @brief it should say that the Driver found no interfaces on a host with none.
TEST(BusStatus, DescribesMissingAdapterOnHostWithNoInterfaces) {
    const x::errors::Error err(MISSING_ERROR, "There is no can0.");
    EXPECT_EQ(
        failed_status(bus(), err, {}).description,
        "There is no can0. The Driver found no CAN interfaces."
    );
}

/// @brief it should say why the Driver cannot list the interfaces of its host.
TEST(BusStatus, DescribesMissingAdapterWhenListFails) {
    const x::errors::Error err(MISSING_ERROR, "There is no can0.");
    Listing found{
        .failures = {{
            .backend = synnax::can::bus::BACKEND_SOCKETCAN,
            .error = x::errors::Error(
                transport::CRITICAL_ERROR,
                "failed to read `/sys/class/net`: Permission denied"
            ),
        }},
    };
    const std::string text = "There is no can0. The Driver cannot list all the CAN "
                             "interfaces of its host: failed to read `/sys/class/net`: "
                             "Permission denied.";
    EXPECT_EQ(failed_status(bus(), err, found).description, text);
    found.interfaces = {socketcan("vcan0")};
    EXPECT_EQ(
        failed_status(bus(), err, found).description,
        text + " The Driver found these CAN interfaces: vcan0."
    );
}

/// @brief it should leave out why another backend could not list its interfaces, since
/// it cannot have the adapter of the bus.
TEST(BusStatus, LeavesOutListFailureOfAnotherBackend) {
    const x::errors::Error err(MISSING_ERROR, "There is no can0.");
    const Listing found{
        .failures = {{
            .backend = synnax::can::bus::BACKEND_KVASER,
            .error = x::errors::Error(transport::CRITICAL_ERROR, "There is no CANlib."),
        }},
    };
    EXPECT_EQ(
        failed_status(bus(), err, found).description,
        "There is no can0. The Driver found no CAN interfaces."
    );
}

/// @brief it should warn of an adapter that the host has and the Driver cannot open,
/// and not say that it is missing.
TEST(BusStatus, DescribesAdapterThatDoesNotOpen) {
    for (const auto &type: {transport::UNREACHABLE_ERROR, transport::CONFIG_ERROR})
        expect_status(
            failed_status(
                bus(),
                x::errors::Error(type, "can0 is down."),
                {.interfaces = {socketcan("can0")}}
            ),
            {
                .state = synnax::can::bus::STATE_CLOSED,
                .variant = synnax::status::VARIANT_WARNING,
                .message = "Adapter not ready",
                .description = "can0 is down.",
            }
        );
}

/// @brief it should disable the status of a bus that no task holds.
TEST(BusStatus, DescribesClosedBus) {
    const auto s = closed_status(bus());
    expect_status(
        s,
        {
            .state = synnax::can::bus::STATE_CLOSED,
            .variant = synnax::status::VARIANT_DISABLED,
            .message = "Bus not connected",
            .description = "The Driver opens the bus while a task on it runs.",
        }
    );
    EXPECT_FALSE(s.details.connected);
}

namespace {
/// @brief ReporterTest reports statuses at times that the spec sets.
class ReporterTest : public ::testing::Test {
protected:
    std::chrono::steady_clock::time_point time;
    std::vector<synnax::can::bus::Status> reports;
    synnax::can::bus::Bus b = bus();
    Reporter reporter{
        [this](const synnax::can::bus::Status &s) { this->reports.push_back(s); },
        [this] { return this->time; },
    };

    /// @returns the status of the bus in state with dropped lost frames.
    [[nodiscard]] synnax::can::bus::Status
    status(const ErrorState state, const std::uint64_t dropped = 0) const {
        auto s = open_status(this->b, state, std::nullopt, x::errors::NIL);
        s.details.dropped = dropped;
        return s;
    }

    /// @returns the status of the bus with the bus load load, in percent.
    [[nodiscard]] synnax::can::bus::Status
    loaded(const std::optional<std::uint8_t> load) const {
        auto s = this->status(ErrorState::ACTIVE);
        s.details.bus_load = load;
        return s;
    }

    /// @brief updates the reporter with s once the limit on counts has passed.
    void update_later(const synnax::can::bus::Status &s) {
        this->time += COUNTS_PERIOD.chrono();
        this->reporter.update(s);
    }
};
}

/// @brief it should report the first status, stamped now, and not report it again.
TEST_F(ReporterTest, ReportsStatusOnce) {
    const auto before = x::telem::Timestamp::now();
    this->reporter.update(this->status(ErrorState::ACTIVE));
    this->time += std::chrono::hours(1);
    this->reporter.update(this->status(ErrorState::ACTIVE));
    ASSERT_EQ(this->reports.size(), 1U);
    ASSERT_GE(this->reports[0].time, before);
}

/// @brief it should report a new state and a new text at once.
TEST_F(ReporterTest, ReportsNewStateAndTextAtOnce) {
    this->reporter.update(this->status(ErrorState::ACTIVE));
    this->reporter.update(this->status(ErrorState::BUS_OFF));
    auto refused = this->status(ErrorState::BUS_OFF);
    refused.description = "Restart it by hand.";
    this->reporter.update(refused);
    ASSERT_EQ(this->reports.size(), 3U);
    ASSERT_EQ(this->reports[1].message, "Bus off");
    ASSERT_EQ(this->reports[2].description, "Restart it by hand.");
}

/// @brief it should report a status whose counts alone change once a second, with the
/// latest counts.
TEST_F(ReporterTest, ReportsCountsOncePerSecond) {
    for (std::uint64_t i = 0; i < 30; i++) {
        this->reporter.update(this->status(ErrorState::ACTIVE, i));
        this->time += std::chrono::milliseconds(100);
    }
    ASSERT_EQ(this->reports.size(), 3U);
    ASSERT_EQ(this->reports[1].details.dropped, 10U);
    ASSERT_EQ(this->reports[2].details.dropped, 20U);
}

/// @brief it should report counts with a new state, and time the next counts from
/// then.
TEST_F(ReporterTest, TimesCountsFromLastReport) {
    this->reporter.update(this->status(ErrorState::ACTIVE));
    this->time += std::chrono::milliseconds(900);
    this->reporter.update(this->status(ErrorState::PASSIVE, 1));
    ASSERT_EQ(this->reports.size(), 2U);
    this->time += std::chrono::milliseconds(900);
    this->reporter.update(this->status(ErrorState::PASSIVE, 2));
    ASSERT_EQ(this->reports.size(), 2U);
    this->time += std::chrono::milliseconds(100);
    this->reporter.update(this->status(ErrorState::PASSIVE, 2));
    ASSERT_EQ(this->reports.size(), 3U);
    ASSERT_EQ(this->reports[2].details.dropped, 2U);
}

/// @brief it should report a bus load that alone changes only once it is LOAD_STEP away
/// from the last one it reported, up or down.
TEST_F(ReporterTest, ReportsBusLoadByStep) {
    this->reporter.update(this->loaded(40));
    for (const std::uint8_t load: {41, 44, 36, 44})
        this->update_later(this->loaded(load));
    ASSERT_EQ(this->reports.size(), 1U);
    this->update_later(this->loaded(45));
    ASSERT_EQ(this->reports.size(), 2U);
    EXPECT_EQ(this->reports[1].details.bus_load, 45);
    this->update_later(this->loaded(41));
    ASSERT_EQ(this->reports.size(), 2U);
    this->update_later(this->loaded(40));
    ASSERT_EQ(this->reports.size(), 3U);
    EXPECT_EQ(this->reports[2].details.bus_load, 40);
}

/// @brief it should report the first bus load that the adapter gives, and that it gives
/// none any more.
TEST_F(ReporterTest, ReportsBusLoadThatStartsAndStops) {
    this->reporter.update(this->loaded(std::nullopt));
    this->update_later(this->loaded(0));
    ASSERT_EQ(this->reports.size(), 2U);
    EXPECT_EQ(this->reports[1].details.bus_load, 0);
    this->update_later(this->loaded(std::nullopt));
    ASSERT_EQ(this->reports.size(), 3U);
    EXPECT_EQ(this->reports[2].details.bus_load, std::nullopt);
}

/// @brief it should report a large change of the bus load no more than once a second.
TEST_F(ReporterTest, ReportsBusLoadOncePerSecond) {
    this->reporter.update(this->loaded(10));
    this->time += std::chrono::milliseconds(900);
    this->reporter.update(this->loaded(90));
    ASSERT_EQ(this->reports.size(), 1U);
    this->time += std::chrono::milliseconds(100);
    this->reporter.update(this->loaded(90));
    ASSERT_EQ(this->reports.size(), 2U);
}

/// @brief it should give the latest bus load in a report of another change, and measure
/// the next step from it.
TEST_F(ReporterTest, ReportsSmallBusLoadChangeWithOtherChanges) {
    this->reporter.update(this->loaded(40));
    auto dropped = this->loaded(43);
    dropped.details.dropped = 1;
    this->update_later(dropped);
    ASSERT_EQ(this->reports.size(), 2U);
    EXPECT_EQ(this->reports[1].details.bus_load, 43);
    auto next = dropped;
    next.details.bus_load = 46;
    this->update_later(next);
    ASSERT_EQ(this->reports.size(), 2U);
    next.details.bus_load = 48;
    this->update_later(next);
    ASSERT_EQ(this->reports.size(), 3U);
}
}
