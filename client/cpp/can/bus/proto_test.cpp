// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "client/cpp/can/bus/json.gen.h"
#include "client/cpp/can/bus/proto.gen.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::can::bus {
namespace {
Bus new_bus() {
    Bus b;
    b.key = x::uuid::create();
    b.rack = 1;
    b.name = "Engine bus";
    b.interface = "can0";
    return b;
}
}

/// @brief it should round trip a classic bus through protobuf.
TEST(Bus, RoundTripsClassicProto) {
    x::testutil::expect_proto_round_trip(new_bus());
}

/// @brief it should round trip a CAN FD bus through protobuf.
TEST(Bus, RoundTripsFDProto) {
    auto b = new_bus();
    b.bitrate = 1000000;
    b.fd = FD{.data_bitrate = 5000000};
    b.listen_only = true;
    x::testutil::expect_proto_round_trip(b);
}

/// @brief it should reject a backend that has no protobuf enum.
TEST(Bus, RejectsUnknownBackendProto) {
    auto b = new_bus();
    b.backend = "pcan";
    ASSERT_EQ(b.to_proto().second.type(), "unrecognized Backend value: pcan");
}

/// @brief it should reject a protobuf bus with an unspecified backend.
TEST(Bus, RejectsUnspecifiedBackendProto) {
    auto [pb, err] = new_bus().to_proto();
    ASSERT_NIL(err);
    pb.set_backend(::service::can_bus::pb::BACKEND_UNSPECIFIED);
    ASSERT_EQ(Bus::from_proto(pb).second.type(), "unrecognized Backend protobuf value");
}

/// @brief it should round trip a filter tree through protobuf.
TEST(Where, RoundTripsProto) {
    const auto where = (Where{.name = "Engine bus"} && Where{.rack = 1}) ||
                       !Where{.key = x::uuid::create()};
    x::testutil::expect_proto_round_trip(where);
}

/// @brief it should round trip a retrieve request with every option through protobuf.
TEST(RetrieveRequest, RoundTripsProto) {
    const auto key = x::uuid::create();
    const auto req = RetrieveRequest::from(
        Where{.key = key},
        {
            .search_term = "Engine",
            .order = Order{.field = ORDER_FIELD_NAME, .descending = true},
            .after = Cursor{.key = key, .name = "Engine bus"},
            .limit = 10,
            .include_status = true,
        }
    );
    x::testutil::expect_proto_round_trip(req);
}

/// @brief it should round trip a retrieve response with a status through protobuf.
TEST(RetrieveResponse, RoundTripsProto) {
    auto b = new_bus();
    Status status;
    status.key = "status";
    status.variant = "success";
    status.message = "Open";
    status.details = StatusDetails{.rack = 1, .bus = b.key, .connected = true};
    b.status = status;
    const RetrieveResponse res{.buses = {b}};
    x::testutil::expect_proto_round_trip(res);
}
}
