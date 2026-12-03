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

#include "client/cpp/enumeration/json.gen.h"
#include "client/cpp/enumeration/proto.gen.h"
#include "x/cpp/json/json.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

namespace synnax::enumeration {
namespace {
const std::string KEY = "7f1b3a52-8c1d-4f0e-9d5a-1a2b3c4d5e00";
const std::string COLOR_KEY = "7f1b3a52-8c1d-4f0e-9d5a-1a2b3c4d5e01";

template<typename T>
T parse(const x::json::json &j) {
    x::json::Parser parser(j);
    auto v = T::parse(parser);
    EXPECT_NIL(parser.error());
    return v;
}

/// @brief expects v to come back from protobuf unchanged.
template<typename T>
void expect_round_trips(const T &v) {
    const auto pb = ASSERT_NIL_P(v.to_proto());
    const auto parsed = ASSERT_NIL_P(T::from_proto(pb));
    EXPECT_EQ(parsed.to_json(), v.to_json());
}

const x::json::json BREAKER = {
    {"key", KEY},
    {"name", "Breaker"},
    {"entries",
     {{{"key", "closed"}, {"value", 0}, {"name", "Closed"}},
      {{"key", "tripped"},
       {"value", 1.5},
       {"name", "Tripped"},
       {"abnormal", true},
       {"color", {{"type", "named"}, {"key", COLOR_KEY}}}},
      {{"key", "open"},
       {"value", -2},
       {"name", "Open"},
       {"color", {{"type", "fixed"}, {"value", "#ff0000"}}}}}},
    {"uses", {{{"type", "schematic"}, {"key", "valve"}}}},
};
}

/// @brief it should round trip an enumeration with entries of each color through
/// protobuf.
TEST(Enumeration, RoundTripsProto) {
    const auto e = parse<Enumeration>(BREAKER);
    ASSERT_EQ(e.entries.size(), 3);
    ASSERT_TRUE(std::holds_alternative<color::NamedRef>(e.entries[1].color.value()));
    ASSERT_TRUE(std::holds_alternative<color::FixedRef>(e.entries[2].color.value()));
    ASSERT_EQ(e.uses.value().size(), 1);
    expect_round_trips(e);
}

/// @brief it should round trip a retrieve request that selects keys through protobuf.
TEST(RetrieveRequest, RoundTripsProto) {
    const auto req = parse<RetrieveRequest>({{"where", {{"key", {{"in", {KEY}}}}}}});
    ASSERT_EQ(req.where.value().key.value().in.value().size(), 1);
    expect_round_trips(req);
}

/// @brief it should round trip a retrieve request that filters, searches, orders, and
/// pages through protobuf.
TEST(RetrieveRequest, RoundTripsEveryFieldProto) {
    const auto req = parse<RetrieveRequest>({
        {"where",
         {{"or", {{{"key", {{"eq", KEY}}}}, {{"key", {{"in", {COLOR_KEY}}}}}}},
          {"and", {{{"name", {{"contains", "Break"}}}}}},
          {"not", {{"name", {{"eq", "Valve"}}}}}}},
        {"search_term", "breaker"},
        {"order", {{"field", "name"}, {"descending", true}}},
        {"after", {{"key", KEY}, {"name", "Breaker"}}},
        {"limit", 10},
        {"include_uses", true},
    });
    const auto &where = req.where.value();
    ASSERT_EQ(where.or_.value().size(), 2);
    ASSERT_EQ(where.and_.value().size(), 1);
    ASSERT_EQ(req.order.value().field, ORDER_FIELD_NAME);
    ASSERT_EQ(req.after.value().name.value(), "Breaker");
    ASSERT_EQ(req.limit.value(), 10);
    ASSERT_TRUE(req.include_uses);
    expect_round_trips(req);
}

/// @brief it should reject a cursor key that is not a UUID.
TEST(Cursor, RejectsInvalidKeyFromProto) {
    ::api::enumeration::pb::Cursor pb;
    pb.set_key("breaker");
    const auto [_, err] = Cursor::from_proto(pb);
    ASSERT_OCCURRED_AS(err, x::uuid::INVALID);
    ASSERT_EQ(err.data(), "invalid UUID \"breaker\": hex digit expected at position 1");
}

/// @brief it should reject an order field that it does not know, in either direction.
TEST(Order, RejectsUnknownFieldProto) {
    ASSERT_OCCURRED_AS_P(
        Order{.field = "color"}.to_proto(),
        x::errors::Error("unrecognized OrderField value: color")
    );
    ::api::enumeration::pb::Order pb;
    pb.set_field(static_cast<::api::enumeration::pb::OrderField>(7));
    ASSERT_OCCURRED_AS_P(
        Order::from_proto(pb),
        x::errors::Error("unrecognized OrderField protobuf value")
    );
}

/// @brief it should round trip a retrieve response through protobuf.
TEST(RetrieveResponse, RoundTripsProto) {
    const auto res = parse<RetrieveResponse>({{"enumerations", {BREAKER}}});
    ASSERT_EQ(res.enumerations.size(), 1);
    expect_round_trips(res);
}
}
