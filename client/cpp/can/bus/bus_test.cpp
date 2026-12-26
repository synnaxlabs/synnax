// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <variant>

#include "gtest/gtest.h"

#include "client/cpp/can/bus/actions.gen.h"
#include "client/cpp/can/bus/json.gen.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::can::bus {
/// @brief it should round trip a bus through JSON.
TEST(Bus, RoundTrips) {
    Bus b;
    b.key = x::uuid::create();
    b.rack = 1;
    b.name = "Engine bus";
    b.adapter = SocketcanAdapter{.interface = "can0"};
    b.bitrate = 250000;
    b.fd = FD{.data_bitrate = 5000000};
    b.listen_only = true;
    x::json::Parser parser(b.to_json());
    const auto parsed = Bus::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(parsed.key, b.key);
    ASSERT_EQ(std::get<SocketcanAdapter>(parsed.adapter).interface, "can0");
    ASSERT_EQ(parsed.bitrate, 250000);
    ASSERT_TRUE(parsed.fd.has_value());
    ASSERT_EQ(parsed.fd.value_or(FD{}).data_bitrate, 5000000);
    ASSERT_TRUE(parsed.listen_only);
}

/// @brief it should round trip a Kvaser adapter through JSON.
TEST(Bus, RoundTripsKvaserAdapter) {
    const KvaserAdapter adapter{
        .ean = "73-30130-01424-4",
        .serial = 21728,
        .interface = 1,
    };
    const x::json::Parser parser(adapter.to_json());
    ASSERT_EQ(KvaserAdapter::parse(parser).to_json(), adapter.to_json());
    ASSERT_NIL(parser.error());
}

/// @brief it should refuse a Kvaser adapter whose EAN has another form.
TEST(Bus, RejectsMalformedEAN) {
    const x::json::Parser parser(
        KvaserAdapter{.ean = "7330130014244", .serial = 21728}.to_json()
    );
    KvaserAdapter::parse(parser);
    ASSERT_OCCURRED_AS(parser.error(), x::errors::VALIDATION);
}

/// @brief it should round trip a gs_usb adapter through JSON.
TEST(Bus, RoundTripsGsUSBAdapter) {
    const GsUSBAdapter adapter{.serial = "0042002F3033510D35323839", .interface = 1};
    const x::json::Parser parser(adapter.to_json());
    ASSERT_EQ(GsUSBAdapter::parse(parser).to_json(), adapter.to_json());
    ASSERT_NIL(parser.error());
}

/// @brief it should refuse a gs_usb adapter with no serial number.
TEST(Bus, RejectsGsUSBAdapterWithNoSerial) {
    const x::json::Parser parser(GsUSBAdapter{}.to_json());
    GsUSBAdapter::parse(parser);
    ASSERT_OCCURRED_AS(parser.error(), x::errors::VALIDATION);
}

/// @brief it should fill the defaults of a bus.
TEST(Bus, Defaults) {
    x::json::Parser parser(
        x::json::json{
            {"rack", 1},
            {"name", "Engine bus"},
            {"adapter", {{"backend", "socketcan"}, {"interface", "can0"}}},
        }
    );
    const auto parsed = Bus::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(parsed.bitrate, 500000);
    ASSERT_FALSE(parsed.fd.has_value());
    ASSERT_FALSE(parsed.listen_only);
}

/// @brief it should refuse an adapter whose backend no variant has.
TEST(Bus, RejectsUnknownBackend) {
    x::json::Parser parser(
        x::json::json{
            {"rack", 1},
            {"name", "Engine bus"},
            {"adapter", {{"backend", "pcan"}, {"interface", "can0"}}},
        }
    );
    Bus::parse(parser);
    ASSERT_OCCURRED_AS(parser.error(), x::errors::VALIDATION);
}

/// @brief it should round trip the health of a bus through JSON, and read details with
/// no health as a closed bus.
TEST(StatusDetails, RoundTripsJSON) {
    const StatusDetails details{
        .rack = 1,
        .bus = x::uuid::create(),
        .connected = true,
        .state = STATE_BUS_OFF,
        .tx_errors = 256,
        .rx_errors = 3,
        .error_frames = 5000000000,
        .dropped = 7,
        .overruns = 2,
        .bus_load = 37,
    };
    auto j = details.to_json();
    x::json::Parser parser(j);
    ASSERT_EQ(StatusDetails::parse(parser).to_json(), j);
    ASSERT_NIL(parser.error());
    j.erase("state");
    j.erase("tx_errors");
    const auto closed = StatusDetails::parse(x::json::Parser(j));
    ASSERT_EQ(closed.state, STATE_CLOSED);
    ASSERT_EQ(closed.tx_errors, std::nullopt);
}

/// @brief it should round trip a set action through JSON.
TEST(Action, RoundTripsSet) {
    const Action action = set(SetPayload{.path = {"bitrate"}, .value = 250000});
    x::json::Parser parser(to_json(action));
    const auto parsed = parse_action(parser);
    ASSERT_NIL(parser.error());
    ASSERT_TRUE(std::holds_alternative<SetPayload>(parsed));
    ASSERT_EQ(to_json(parsed), to_json(action));
}
}
