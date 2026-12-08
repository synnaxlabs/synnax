// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/serial/port/json.gen.h"
#include "client/cpp/serial/port/proto.gen.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::serial::port {
namespace {
Port new_port() {
    Port p;
    p.key = x::uuid::create();
    p.rack = 1;
    p.name = "GPS receiver";
    p.path = "/dev/ttyUSB0";
    return p;
}

void expect_line_round_trips(const Line &line) {
    const auto pb = ASSERT_NIL_P(line.to_proto());
    const auto parsed = ASSERT_NIL_P(Line::from_proto(pb));
    ASSERT_EQ(parsed.to_json(), line.to_json());
}
}

/// @brief it should round trip a port with its line through protobuf.
TEST(Port, RoundTripsProto) {
    auto p = new_port();
    p.line = Line{
        .baud_rate = 115200,
        .data_bits = 7,
        .parity = PARITY_ODD_,
        .stop_bits = STOP_BITS_TWO,
        .flow_control = FLOW_CONTROL_SOFTWARE,
    };
    const auto pb = ASSERT_NIL_P(p.to_proto());
    const auto parsed = ASSERT_NIL_P(Port::from_proto(pb));
    ASSERT_EQ(parsed.to_json(), p.to_json());
}

/// @brief it should round trip each parity through protobuf.
TEST(Line, RoundTripsEachParityProto) {
    for (const auto *parity:
         {PARITY_NONE_, PARITY_EVEN_, PARITY_ODD_, PARITY_MARK_, PARITY_SPACE_})
        expect_line_round_trips(Line{.parity = parity});
}

/// @brief it should round trip each stop bits value through protobuf.
TEST(Line, RoundTripsEachStopBitsProto) {
    for (const auto *stop_bits: {STOP_BITS_ONE, STOP_BITS_ONE_AND_HALF, STOP_BITS_TWO})
        expect_line_round_trips(Line{.stop_bits = stop_bits});
}

/// @brief it should round trip each flow control through protobuf.
TEST(Line, RoundTripsEachFlowControlProto) {
    for (const auto *flow_control:
         {FLOW_CONTROL_NONE, FLOW_CONTROL_HARDWARE, FLOW_CONTROL_SOFTWARE})
        expect_line_round_trips(Line{.flow_control = flow_control});
}

/// @brief it should reject a line value that has no protobuf enum.
TEST(Line, RejectsUnknownValuesProto) {
    ASSERT_EQ(
        Line{.parity = "bogus"}.to_proto().second.type(),
        "unrecognized Parity value: bogus"
    );
    ASSERT_EQ(
        Line{.stop_bits = "3"}.to_proto().second.type(),
        "unrecognized StopBits value: 3"
    );
    ASSERT_EQ(
        Line{.flow_control = "bogus"}.to_proto().second.type(),
        "unrecognized FlowControl value: bogus"
    );
}

/// @brief it should reject a protobuf line with an unspecified enum.
TEST(Line, RejectsUnspecifiedProto) {
    namespace pb = ::service::serial_port::pb;
    pb::Line line;
    ASSERT_EQ(
        Line::from_proto(line).second.type(),
        "unrecognized Parity protobuf value"
    );
    line.set_parity(pb::PARITY_NONE_VALUE);
    ASSERT_EQ(
        Line::from_proto(line).second.type(),
        "unrecognized StopBits protobuf value"
    );
    line.set_stop_bits(pb::STOP_BITS_ONE);
    ASSERT_EQ(
        Line::from_proto(line).second.type(),
        "unrecognized FlowControl protobuf value"
    );
}

/// @brief it should round trip a filter tree through protobuf.
TEST(Where, RoundTripsProto) {
    const auto where = (Where{.name = "GPS"} && Where{.rack = 1}) ||
                       !Where{.key = x::uuid::create()};
    const auto pb = ASSERT_NIL_P(where.to_proto());
    const auto parsed = ASSERT_NIL_P(Where::from_proto(pb));
    ASSERT_EQ(parsed.to_json(), where.to_json());
}

/// @brief it should round trip a retrieve request with every option through protobuf.
TEST(RetrieveRequest, RoundTripsProto) {
    const auto key = x::uuid::create();
    const auto req = RetrieveRequest::from(
        Where{.key = key},
        {
            .search_term = "GPS",
            .order = Order{.field = ORDER_FIELD_NAME, .descending = true},
            .after = Cursor{.key = key, .name = "GPS"},
            .limit = 10,
            .include_status = true,
        }
    );
    const auto pb = ASSERT_NIL_P(req.to_proto());
    const auto parsed = ASSERT_NIL_P(RetrieveRequest::from_proto(pb));
    ASSERT_EQ(parsed.to_json(), req.to_json());
}

/// @brief it should round trip a retrieve response with a status through protobuf.
TEST(RetrieveResponse, RoundTripsProto) {
    auto p = new_port();
    Status status;
    status.key = "status";
    status.variant = "success";
    status.message = "Open";
    status.details = StatusDetails{.rack = 1, .port = p.key};
    p.status = status;
    const RetrieveResponse res{.ports = {p}};
    const auto pb = ASSERT_NIL_P(res.to_proto());
    const auto parsed = ASSERT_NIL_P(RetrieveResponse::from_proto(pb));
    ASSERT_EQ(parsed.to_json(), res.to_json());
}
}
