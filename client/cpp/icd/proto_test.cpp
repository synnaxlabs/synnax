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

#include "client/cpp/icd/json.gen.h"
#include "client/cpp/icd/proto.gen.h"
#include "x/cpp/json/json.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

namespace synnax::icd {
namespace {
ICD parse_icd(const x::json::json &j) {
    x::json::Parser parser(j);
    auto ic = ICD::parse(parser);
    EXPECT_NIL(parser.error());
    return ic;
}

const x::json::json BINARY_MESSAGE = {
    {"key", "7f1b3a52-8c1d-4f0e-9d5a-1a2b3c4d5e01"},
    {"name", "Engine"},
    {"payload",
     {{"format", "binary"},
      {"length", 8},
      {"identifier",
       {{"type", "can"},
        {"id", 256},
        {"extended", true},
        {"fd", true},
        {"bitrate_switched", true},
        {"mask", 2047},
        {"transport", {{"type", "j1939"}}}}},
      {"fields",
       {{{"key", "7f1b3a52-8c1d-4f0e-9d5a-1a2b3c4d5e02"},
         {"name", "mode"},
         {"scale", 1},
         {"offset", 0},
         {"units", ""},
         {"start_bit", 0},
         {"bit_length", 4},
         {"byte_order", "little_endian"},
         {"kind", "unsigned"},
         {"multiplex_values", x::json::json::array()},
         {"default", "1"}},
        {{"key", "7f1b3a52-8c1d-4f0e-9d5a-1a2b3c4d5e03"},
         {"name", "rpm"},
         {"scale", 0.25},
         {"offset", -40},
         {"units", "rpm"},
         {"min", 0},
         {"max", 8000},
         {"start_bit", 15},
         {"bit_length", 16},
         {"byte_order", "big_endian"},
         {"kind", "integer"},
         {"multiplexor", "7f1b3a52-8c1d-4f0e-9d5a-1a2b3c4d5e02"},
         {"multiplex_values", {1, 3}},
         {"default", "-5"}}}}}},
    {"replies", x::json::json::array()},
};

const x::json::json TEXT_MESSAGE = {
    {"key", "7f1b3a52-8c1d-4f0e-9d5a-1a2b3c4d5e04"},
    {"name", "Line"},
    {"payload",
     {{"format", "text"},
      {"delimiter", ";"},
      {"prefix", "$GP"},
      {"fields",
       {{{"key", "7f1b3a52-8c1d-4f0e-9d5a-1a2b3c4d5e05"},
         {"name", "speed"},
         {"scale", 1},
         {"offset", 0},
         {"units", "m/s"},
         {"encoding", "delimited"},
         {"position", 2},
         {"default", 0.5}},
        {{"key", "7f1b3a52-8c1d-4f0e-9d5a-1a2b3c4d5e06"},
         {"name", "heading"},
         {"scale", 1},
         {"offset", 0},
         {"units", ""},
         {"encoding", "tagged"},
         {"tag", "HDG="}}}}}},
    {"replies", x::json::json::array({"7f1b3a52-8c1d-4f0e-9d5a-1a2b3c4d5e01"})},
    {"reply_time", 250000000},
};

x::json::json json_field(
    const std::string &key,
    const std::string &type,
    const x::json::json &extra = x::json::json::object()
) {
    x::json::json f = {
        {"key", "7f1b3a52-8c1d-4f0e-9d5a-1a2b3c4d5f" + key},
        {"name", type},
        {"scale", 1},
        {"offset", 0},
        {"units", ""},
        {"pointer", "/" + type},
        {"type", type},
    };
    f.update(extra);
    return f;
}

/// @brief returns states that link an enumeration with one word, text.
x::json::json states(const std::string &text) {
    return {
        {"enumeration", "7f1b3a52-8c1d-4f0e-9d5a-1a2b3c4d5e10"},
        {"words", {{{"text", text}, {"entry", "e"}}}},
    };
}

const x::json::json JSON_MESSAGE = {
    {"key", "7f1b3a52-8c1d-4f0e-9d5a-1a2b3c4d5e07"},
    {"name", "Status"},
    {"payload",
     {{"format", "json"},
      {"match", {{"type", "string"}, {"pointer", "/kind"}, {"value", "status"}}},
      {"fields",
       {json_field(
            "01",
            "float",
            {{"states", states("HIGH")}, {"default", "Infinity"}}
        ),
        json_field(
            "02",
            "integer",
            {{"states", states("MIN")}, {"default", "-9223372036854775808"}}
        ),
        json_field(
            "03",
            "unsigned",
            {{"states", states("MAX")}, {"default", "18446744073709551615"}}
        ),
        json_field(
            "04",
            "string",
            {{"enum_values", {{{"label", "on"}, {"value", "ON"}}}}, {"default", "OFF"}}
        ),
        json_field("05", "boolean", {{"states", states("yes")}, {"default", false}}),
        json_field(
            "06",
            "timestamp",
            {{"time_format", "unix_ms"},
             {"default", {{"type", "constant"}, {"value", 1700000000000000000}}}}
        ),
        json_field("07", "json", {{"default", R"({"id":9007199254740993})"}}),
        json_field("08", "uuid", {{"default", {{"type", "random"}}}}),
        json_field("09", "bytes", {{"default", "AQI="}})}}}},
    {"replies", x::json::json::array()},
};

const x::json::json FULL_ICD = {
    {"key", "7f1b3a52-8c1d-4f0e-9d5a-1a2b3c4d5e00"},
    {"handle", "rig"},
    {"name", "Rig"},
    {"messages", {BINARY_MESSAGE, TEXT_MESSAGE, JSON_MESSAGE}},
};

void expect_round_trips(const x::json::json &j) {
    x::testutil::expect_proto_round_trip(parse_icd(j));
}

/// @brief expects the value that j parses to to come back from protobuf as j.
template<typename T>
void expect_request_round_trips(const x::json::json &j) {
    x::json::Parser parser(j);
    const auto v = T::parse(parser);
    ASSERT_NIL(parser.error());
    const auto pb = ASSERT_NIL_P(v.to_proto());
    const auto parsed = ASSERT_NIL_P(T::from_proto(pb));
    EXPECT_EQ(parsed.to_json(), j);
}

const std::string KEY_A = "7f1b3a52-8c1d-4f0e-9d5a-1a2b3c4d5ea1";
const std::string KEY_B = "7f1b3a52-8c1d-4f0e-9d5a-1a2b3c4d5ea2";

x::json::json with_framing(const x::json::json &framing) {
    auto j = FULL_ICD;
    j["framing"] = framing;
    return j;
}

x::json::json with_match(const x::json::json &match) {
    auto j = FULL_ICD;
    j["messages"] = x::json::json::array({JSON_MESSAGE});
    j["messages"][0]["payload"]["match"] = match;
    return j;
}
}

/// @brief it should round trip an ICD with every payload and field variant through
/// protobuf.
TEST(ICD, RoundTripsProto) {
    expect_round_trips(FULL_ICD);
}

/// @brief it should parse a base64 sync sequence and an absent checksum from JSON.
TEST(Framing, ParsesBase64SyncWithoutChecksum) {
    const auto ic = parse_icd(with_framing({
        {"type", "sync"},
        {"sync", "qlU="},
        {"length_offset", 2},
        {"length_size", "two"},
        {"byte_order", "big_endian"},
        {"length_adjustment", -1},
        {"max_length", 256},
    }));
    ASSERT_TRUE(ic.framing.has_value());
    const auto &sync = std::get<SyncFraming>(ic.framing.value());
    EXPECT_EQ(sync.sync, (std::vector<std::uint8_t>{0xAA, 0x55}));
    EXPECT_EQ(sync.length_offset, 2);
    EXPECT_EQ(sync.length_size, LENGTH_SIZE_TWO);
    EXPECT_EQ(sync.byte_order, BYTE_ORDER_BIG_ENDIAN);
    EXPECT_EQ(sync.length_adjustment, -1);
    EXPECT_EQ(sync.max_length, 256);
    EXPECT_FALSE(sync.checksum.has_value());
    EXPECT_EQ(ic.to_json()["framing"]["sync"], "qlU=");
}

/// @brief it should parse an ICD without framing as one with no framing.
TEST(Framing, ParsesAbsentFraming) {
    EXPECT_FALSE(parse_icd(FULL_ICD).framing.has_value());
}

/// @brief it should round trip each kind of framing through protobuf.
TEST(Framing, RoundTripsEachKindProto) {
    const std::vector<x::json::json> framings = {
        {{"type", "delimited"}, {"delimiter", "\r\n"}},
        {{"type", "fixed"}, {"length", 12}},
        {{"type", "sync"},
         {"sync", "qlU="},
         {"length_size", "four"},
         {"checksum", {{"algorithm", "crc16_modbus"}, {"byte_order", "big_endian"}}}},
        {{"type", "sync"}, {"sync", "fg=="}},
        {{"type", "cobs"}},
        {{"type", "slip"}},
    };
    for (const auto &framing: framings) {
        SCOPED_TRACE(framing.dump());
        expect_round_trips(with_framing(framing));
    }
}

/// @brief it should round trip a float match through protobuf.
TEST(JSONMatch, RoundTripsFloatProto) {
    expect_round_trips(
        with_match({{"type", "float"}, {"pointer", "/a"}, {"value", "NaN"}})
    );
}

/// @brief it should round trip an integer match through protobuf.
TEST(JSONMatch, RoundTripsIntegerProto) {
    expect_round_trips(
        with_match({{"type", "integer"}, {"pointer", "/a"}, {"value", "-1"}})
    );
}

/// @brief it should round trip an unsigned integer match through protobuf.
TEST(JSONMatch, RoundTripsUnsignedProto) {
    expect_round_trips(
        with_match({{"type", "unsigned"}, {"pointer", "/a"}, {"value", "1"}})
    );
}

/// @brief it should round trip a boolean match through protobuf.
TEST(JSONMatch, RoundTripsBooleanProto) {
    expect_round_trips(
        with_match({{"type", "boolean"}, {"pointer", "/a"}, {"value", true}})
    );
}

/// @brief it should round trip a present match through protobuf.
TEST(JSONMatch, RoundTripsPresentProto) {
    expect_round_trips(with_match({{"type", "present"}, {"pointer", "/a"}}));
}

/// @brief it should round trip a field identifier through protobuf.
TEST(Identifier, RoundTripsFieldVariantProto) {
    auto j = FULL_ICD;
    j["messages"] = x::json::json::array({BINARY_MESSAGE});
    j["messages"][0]["payload"]["identifier"] = {
        {"type", "field"},
        {"field", "7f1b3a52-8c1d-4f0e-9d5a-1a2b3c4d5e02"},
        {"value", {{"type", "integer"}, {"value", "-2"}}},
    };
    expect_round_trips(j);
}

/// @brief it should round trip a filter with no clauses through protobuf.
TEST(Where, RoundTripsEmptyProto) {
    expect_request_round_trips<Where>(x::json::json::object());
}

/// @brief it should round trip a filter of one key through protobuf.
TEST(Where, RoundTripsOneKeyProto) {
    expect_request_round_trips<Where>({{"key", {{"eq", KEY_A}}}});
}

/// @brief it should round trip a filter of several keys through protobuf.
TEST(Where, RoundTripsKeySetProto) {
    expect_request_round_trips<Where>({{"key", {{"in", {KEY_A, KEY_B}}}}});
}

/// @brief it should round trip a filter of no keys through protobuf, apart from an
/// absent key set.
TEST(Where, RoundTripsEmptyKeySetProto) {
    expect_request_round_trips<Where>({{"key", {{"in", x::json::json::array()}}}});
}

/// @brief it should round trip a key set with no operators through protobuf.
TEST(Where, RoundTripsAbsentKeySetProto) {
    expect_request_round_trips<Where>({{"key", x::json::json::object()}});
}

/// @brief it should round trip nested clauses through protobuf.
TEST(Where, RoundTripsNestedClausesProto) {
    expect_request_round_trips<Where>({
        {"and", {{{"key", {{"eq", KEY_A}}}}, {{"not", {{"key", {{"in", {KEY_B}}}}}}}}},
        {"or", {{{"key", {{"eq", KEY_B}}}}}},
    });
}

/// @brief it should round trip empty clause lists through protobuf.
TEST(Where, RoundTripsEmptyClausesProto) {
    expect_request_round_trips<Where>(
        {{"and", x::json::json::array()}, {"or", x::json::json::array()}}
    );
}

/// @brief it should round trip a retrieve request that filters, searches, and pages
/// through protobuf.
TEST(RetrieveRequest, RoundTripsProto) {
    expect_request_round_trips<RetrieveRequest>({
        {"where", {{"key", {{"in", {KEY_A}}}}}},
        {"search_term", "rig"},
        {"after", {{"key", KEY_B}}},
        {"limit", 10},
        {"include_uses", true},
    });
}

/// @brief it should round trip a retrieve request that selects every ICD through
/// protobuf.
TEST(RetrieveRequest, RoundTripsEmptyProto) {
    expect_request_round_trips<RetrieveRequest>({
        {"search_term", ""},
        {"include_uses", false},
    });
}

/// @brief it should round trip a retrieve response through protobuf.
TEST(RetrieveResponse, RoundTripsProto) {
    expect_request_round_trips<RetrieveResponse>({{"icds", {FULL_ICD}}, {"seq", 7}});
}

/// @brief it should reject a cursor key that is not a UUID.
TEST(Cursor, RejectsInvalidKeyFromProto) {
    ::api::icd::pb::Cursor pb;
    pb.set_key("rig");
    const auto [_, err] = Cursor::from_proto(pb);
    ASSERT_OCCURRED_AS(err, x::uuid::INVALID);
    ASSERT_EQ(err.data(), "invalid UUID \"rig\": hex digit expected at position 0");
}

/// @brief it should reject a binary field with an unknown byte order.
TEST(BinaryField, RejectsUnknownByteOrderToProto) {
    x::json::Parser parser(BINARY_MESSAGE["payload"]["fields"][0]);
    auto f = parse_binary_field(parser);
    ASSERT_NIL(parser.error());
    std::get<UnsignedBinaryField>(f).byte_order = "diagonal";
    ASSERT_OCCURRED_AS_P(
        to_proto(f),
        x::errors::Error("unrecognized ByteOrder value: diagonal")
    );
}

/// @brief it should reject a timestamp field with an unknown time format.
TEST(TimestampJSONField, RejectsUnknownTimeFormatToProto) {
    TimestampJSONField f;
    f.time_format = "fortnight";
    ASSERT_OCCURRED_AS_P(
        f.to_proto(),
        x::errors::Error("unrecognized TimeFormat value: fortnight")
    );
}

/// @brief it should reject a message with no key.
TEST(Message, RejectsEmptyKeyFromProto) {
    const ::service::icd::pb::Message pb;
    const auto [_, err] = Message::from_proto(pb);
    ASSERT_OCCURRED_AS(err, x::uuid::INVALID);
    ASSERT_EQ(err.data(), "empty string");
}
}
