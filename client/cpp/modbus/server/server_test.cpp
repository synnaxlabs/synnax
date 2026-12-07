// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "client/cpp/modbus/server/json.gen.h"
#include "client/cpp/modbus/server/proto.gen.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::modbus::server {
namespace {
x::json::json valid_server() {
    return x::json::json{
        {"key", "22222222-2222-4222-8222-222222222222"},
        {"rack", 1},
        {"name", "PLC"},
        {"connection", {{"transport", "tcp"}, {"address", {{"host", "plc"}}}}},
    };
}
}

/// @brief it should round trip a where with and, or, and not children through JSON.
TEST(Where, RoundTrips) {
    const auto where = (Where{.name = "PLC"} && Where{.rack = 1}) ||
                       !Where{.name = "spare"};
    x::json::Parser parser(where.to_json());
    const auto parsed = Where::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(parsed.to_json(), where.to_json());
    const auto &ors = parsed.or_.value();
    ASSERT_EQ(ors.size(), 2U);
    ASSERT_EQ(ors.at(0).and_.value().size(), 2U);
    ASSERT_TRUE(ors.at(1).not_.has_value());
}

/// @brief it should round trip a retrieve request through JSON.
TEST(RetrieveRequest, RoundTrips) {
    const auto req = RetrieveRequest::from(
        Where{.name = "PLC"},
        RetrieveOptions{.search_term = "PL", .limit = 5, .include_status = true}
    );
    x::json::Parser parser(req.to_json());
    const auto parsed = RetrieveRequest::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(parsed.to_json(), req.to_json());
    ASSERT_EQ(parsed.limit, 5U);
    ASSERT_TRUE(parsed.include_status);
}

/// @brief it should parse a TCP server and apply the defaults.
TEST(Server, AppliesTCPDefaults) {
    x::json::Parser parser(valid_server());
    const auto server = Server::parse(parser);
    ASSERT_NIL(parser.error());
    const auto &tcp = std::get<TCPConnection>(server.connection);
    ASSERT_EQ(tcp.address.host, "plc");
    ASSERT_FALSE(tcp.address.port.has_value());
    ASSERT_EQ(tcp.unit_id, 255);
    ASSERT_EQ(tcp.timeout, x::telem::SECOND);
    ASSERT_EQ(server.request_policy.write_function, WRITE_FUNCTION_MULTIPLE);
    ASSERT_EQ(server.request_policy.max_write_registers, 123);
    ASSERT_TRUE(server.reads.empty());
    ASSERT_TRUE(server.writes.empty());
    ASSERT_FALSE(server.status.has_value());
}

/// @brief it should parse an RTU server and apply its line defaults.
TEST(Server, AppliesRTUDefaults) {
    auto j = valid_server();
    j["connection"] = {{"transport", "rtu"}, {"serial_port", "COM3"}};
    x::json::Parser parser(j);
    const auto server = Server::parse(parser);
    ASSERT_NIL(parser.error());
    const auto &rtu = std::get<RtuConnection>(server.connection);
    ASSERT_EQ(rtu.baud_rate, BaudRate::B19200_);
    ASSERT_EQ(rtu.parity, PARITY_EVEN_);
    ASSERT_EQ(rtu.stop_bits, StopBits::One);
    ASSERT_EQ(rtu.unit_id, 1);
}

/// @brief it should round trip a server through JSON.
TEST(Server, RoundTrips) {
    x::json::Parser parser(valid_server());
    auto server = Server::parse(parser);
    ASSERT_NIL(parser.error());
    HoldingRegisterLocation holding;
    holding.address = 5;
    WholeValue whole_value;
    whole_value.data_type = x::telem::NUMERIC_DATA_TYPE_FLOAT_32;
    whole_value.words_swapped = true;
    holding.value = whole_value;
    server.reads.push_back(Read{.location = holding, .index = 3, .channel = 4});
    HoldingRegisterWriteLocation bit;
    bit.address = 1;
    BitWriteValue bit_value;
    bit_value.bit = 3;
    bit.value = bit_value;
    server.writes.push_back(Write{.location = bit, .channel = 5});
    x::json::Parser round(server.to_json());
    const auto parsed = Server::parse(round);
    ASSERT_NIL(round.error());
    ASSERT_EQ(std::get<TCPConnection>(parsed.connection).address.host, "plc");
    const auto &read = std::get<HoldingRegisterLocation>(parsed.reads.at(0).location);
    ASSERT_EQ(read.address, 5);
    const auto &whole = std::get<WholeValue>(read.value);
    ASSERT_EQ(whole.data_type, x::telem::NUMERIC_DATA_TYPE_FLOAT_32);
    ASSERT_EQ(whole.words_swapped, true);
    ASSERT_FALSE(whole.bytes_swapped.has_value());
    ASSERT_EQ(parsed.reads.at(0).index, 3);
    ASSERT_EQ(parsed.reads.at(0).channel, 4);
    const auto &write = std::get<HoldingRegisterWriteLocation>(
        parsed.writes.at(0).location
    );
    ASSERT_EQ(std::get<BitWriteValue>(write.value).bit, 3);
    ASSERT_EQ(parsed.writes.at(0).channel, 5);
}

/// @brief it should reject two writes that bind the same channel.
TEST(Server, RejectsDuplicateWriteChannel) {
    x::json::Parser parser(valid_server());
    auto server = Server::parse(parser);
    ASSERT_NIL(parser.error());
    HoldingRegisterWriteLocation first;
    first.address = 1;
    HoldingRegisterWriteLocation second;
    second.address = 2;
    server.writes.push_back(Write{.location = first, .channel = 5});
    server.writes.push_back(Write{.location = second, .channel = 5});
    x::json::Parser round(server.to_json());
    Server::parse(round);
    ASSERT_EQ(round.errors->size(), 1);
    ASSERT_EQ(round.errors->at(0)["path"], "writes.1.channel");
    ASSERT_EQ(round.errors->at(0)["message"], "must be unique");
}

/// @brief it should round trip a server with every location and value variant through
/// protobuf.
TEST(Server, RoundTripsProto) {
    x::json::Parser parser(valid_server());
    auto server = Server::parse(parser);
    ASSERT_NIL(parser.error());
    WholeValue whole;
    whole.data_type = ::x::telem::NUMERIC_DATA_TYPE_FLOAT_32;
    whole.words_swapped = true;
    HoldingRegisterLocation holding;
    holding.address = 40;
    holding.value = whole;
    StringValue text;
    text.length = 8;
    InputRegisterLocation input;
    input.value = text;
    DiscreteInputLocation discrete;
    discrete.address = 7;
    server.reads = {
        Read{.location = holding, .index = 1, .channel = 2},
        Read{.location = input, .index = 1, .channel = 3},
        Read{.location = discrete, .index = 1, .channel = 4},
        Read{.location = CoilLocation{}, .index = 1, .channel = 5},
    };
    BitWriteValue bit;
    bit.bit = 3;
    HoldingRegisterWriteLocation write;
    write.value = bit;
    server.writes = {
        Write{.location = write, .channel = 6},
        Write{.location = CoilWriteLocation{}, .channel = 7},
    };
    const auto pb = ASSERT_NIL_P(server.to_proto());
    const auto parsed = ASSERT_NIL_P(Server::from_proto(pb));
    ASSERT_EQ(parsed.to_json(), server.to_json());
}

/// @brief it should round trip an RTU connection through protobuf.
TEST(Connection, RoundTripsRTUProto) {
    RtuConnection rtu;
    rtu.serial_port = "/dev/ttyUSB0";
    rtu.baud_rate = BaudRate::B9600_;
    rtu.parity = PARITY_NONE_;
    rtu.stop_bits = StopBits::Two;
    rtu.unit_id = 7;
    const Connection conn = rtu;
    const auto pb = ASSERT_NIL_P(to_proto(conn));
    const auto parsed = ASSERT_NIL_P(connection_from_proto(pb));
    ASSERT_EQ(to_json(parsed), to_json(conn));
}

/// @brief it should reject a union message with no variant set.
TEST(Union, RejectsProtoWithoutVariant) {
    namespace pb = ::service::modbus_server::pb;
    ASSERT_OCCURRED_AS_P(
        connection_from_proto(pb::Connection{}),
        x::errors::VALIDATION
    );
    ASSERT_OCCURRED_AS_P(location_from_proto(pb::Location{}), x::errors::VALIDATION);
    ASSERT_OCCURRED_AS_P(value_from_proto(pb::Value{}), x::errors::VALIDATION);
    ASSERT_OCCURRED_AS_P(
        write_location_from_proto(pb::WriteLocation{}),
        x::errors::VALIDATION
    );
    ASSERT_OCCURRED_AS_P(
        write_value_from_proto(pb::WriteValue{}),
        x::errors::VALIDATION
    );
}

/// @brief it should reject a data type that is not a fixed-width number.
TEST(Number, RejectsUnknownDataType) {
    Number number;
    number.data_type = "string";
    ASSERT_EQ(
        number.to_proto().second.type(),
        "unrecognized NumericDataType value: string"
    );
}

/// @brief it should round trip a filter tree through protobuf.
TEST(Where, RoundTripsProto) {
    const auto where = (Where{.name = "PLC"} && Where{.rack = 1}) ||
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
            .search_term = "PLC",
            .order = Order{.field = ORDER_FIELD_NAME, .descending = true},
            .after = Cursor{.key = key, .name = "PLC"},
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
    x::json::Parser parser(valid_server());
    auto server = Server::parse(parser);
    ASSERT_NIL(parser.error());
    Status status;
    status.key = "status";
    status.variant = "success";
    status.message = "Connected";
    status.details = StatusDetails{.rack = 1, .server = server.key, .connected = true};
    server.status = status;
    const RetrieveResponse res{.servers = {server}};
    const auto pb = ASSERT_NIL_P(res.to_proto());
    const auto parsed = ASSERT_NIL_P(RetrieveResponse::from_proto(pb));
    ASSERT_EQ(parsed.to_json(), res.to_json());
}
}
