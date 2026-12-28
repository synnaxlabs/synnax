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

#include "client/cpp/scale/json.gen.h"
#include "client/cpp/scale/proto.gen.h"
#include "x/cpp/json/json.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

namespace synnax::scale {
namespace {
const std::string KEY = "7f1b3a52-8c1d-4f0e-9d5a-1a2b3c4d5e00";
const std::string OTHER_KEY = "7f1b3a52-8c1d-4f0e-9d5a-1a2b3c4d5e01";

template<typename T>
T parse(const x::json::json &j) {
    x::json::Parser parser(j);
    auto v = T::parse(parser);
    EXPECT_NIL(parser.error());
    return v;
}

const x::json::json PT_104 = {
    {"key", KEY},
    {"name", "PT-104"},
    {"input_unit", "V"},
    {"output_unit", "psi"},
    {"curve",
     {{"type", "map"},
      {"pre_scaled", {{"lower", 0.5}, {"upper", 4.5}}},
      {"scaled", {{"lower", 0}, {"upper", 500}}}}},
    {"serial_number", "88213"},
    {"calibrated", 1767225600000000000},
    {"due", 1798761600000000000},
    {"uses", {{{"type", "task"}, {"key", "stand"}}}},
};
}

/// @brief it should round trip a scale with its curve and calibration through protobuf.
TEST(Scale, RoundTripsProto) {
    const auto s = parse<Scale>(PT_104);
    ASSERT_TRUE(std::holds_alternative<x::curve::MapCurve>(s.curve));
    ASSERT_EQ(s.due.value().nanoseconds(), 1798761600000000000);
    ASSERT_EQ(s.uses.value().size(), 1);
    x::testutil::expect_proto_round_trip(s);
}

/// @brief it should leave the dates of a scale that has none absent.
TEST(Scale, RoundTripsProtoWithoutCalibration) {
    const auto s = parse<Scale>(
        {{"key", KEY}, {"name", "Shunt"}, {"curve", {{"type", "linear"}}}}
    );
    ASSERT_FALSE(s.calibrated.has_value());
    ASSERT_FALSE(s.due.has_value());
    x::testutil::expect_proto_round_trip(s);
}

/// @brief it should round trip a retrieve request that selects keys through protobuf.
TEST(RetrieveRequest, RoundTripsProto) {
    const auto req = parse<RetrieveRequest>({{"where", {{"key", {{"in", {KEY}}}}}}});
    ASSERT_EQ(req.where.value().key.value().in.value().size(), 1);
    x::testutil::expect_proto_round_trip(req);
}

/// @brief it should round trip a retrieve request that filters, searches, orders, and
/// pages through protobuf.
TEST(RetrieveRequest, RoundTripsEveryFieldProto) {
    const auto req = parse<RetrieveRequest>({
        {"where",
         {{"or", {{{"key", {{"eq", KEY}}}}, {{"key", {{"in", {OTHER_KEY}}}}}}},
          {"and", {{{"name", {{"contains", "PT"}}}}}},
          {"not", {{"name", {{"eq", "PT-105"}}}}}}},
        {"search_term", "88213"},
        {"order", {{"field", "name"}, {"descending", true}}},
        {"after", {{"key", KEY}, {"name", "PT-104"}}},
        {"limit", 10},
        {"include_uses", true},
    });
    const auto &where = req.where.value();
    ASSERT_EQ(where.or_.value().size(), 2);
    ASSERT_EQ(where.and_.value().size(), 1);
    ASSERT_EQ(req.order.value().field, ORDER_FIELD_NAME);
    ASSERT_EQ(req.after.value().name.value(), "PT-104");
    ASSERT_EQ(req.limit.value(), 10);
    ASSERT_TRUE(req.include_uses);
    x::testutil::expect_proto_round_trip(req);
}

/// @brief it should reject a cursor key that is not a UUID.
TEST(Cursor, RejectsInvalidKeyFromProto) {
    ::api::scale::pb::Cursor pb;
    pb.set_key("pt");
    const auto [_, err] = Cursor::from_proto(pb);
    ASSERT_OCCURRED_AS(err, x::uuid::INVALID);
    ASSERT_EQ(err.data(), "invalid UUID \"pt\": hex digit expected at position 0");
}

/// @brief it should reject an order field that it does not know, in either direction.
TEST(Order, RejectsUnknownFieldProto) {
    ASSERT_OCCURRED_AS_P(
        Order{.field = "due"}.to_proto(),
        x::errors::Error("unrecognized OrderField value: due")
    );
    ::api::scale::pb::Order pb;
    pb.set_field(static_cast<::api::scale::pb::OrderField>(7));
    ASSERT_OCCURRED_AS_P(Order::from_proto(pb), x::errors::DECODE);
}

/// @brief it should round trip a retrieve response through protobuf.
TEST(RetrieveResponse, RoundTripsProto) {
    const auto res = parse<RetrieveResponse>({{"scales", {PT_104}}});
    ASSERT_EQ(res.scales.size(), 1);
    x::testutil::expect_proto_round_trip(res);
}
}
