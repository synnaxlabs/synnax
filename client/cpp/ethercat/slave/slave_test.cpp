// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "client/cpp/ethercat/slave/json.gen.h"
#include "client/cpp/ethercat/slave/proto.gen.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::ethercat::slave {
namespace {
x::json::json valid_slave() {
    return x::json::json{
        {"key", "22222222-2222-4222-8222-222222222222"},
        {"rack", 1},
        {"name", "EL3102"},
        {"vendor_id", 2},
        {"product_code", 0x0C1E3052},
        {"revision", 0x00110000},
        {"master", "33333333-3333-4333-8333-333333333333"},
    };
}
}

/// @brief it should parse an unconfigured slave and apply the defaults.
TEST(Slave, Parses) {
    x::json::Parser parser(valid_slave());
    const auto parsed = Slave::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(parsed.vendor_id, 2);
    ASSERT_EQ(parsed.serial, 0);
    ASSERT_EQ(parsed.identifier, "");
    ASSERT_FALSE(parsed.disabled);
    ASSERT_TRUE(parsed.pdos.inputs.empty());
    ASSERT_TRUE(parsed.read_bindings.empty());
    ASSERT_TRUE(parsed.op_modes.empty());
    ASSERT_FALSE(parsed.op_mode.has_value());
}

/// @brief it should reject a slave without a master.
TEST(Slave, RequiresMaster) {
    auto j = valid_slave();
    j.erase("master");
    x::json::Parser parser(j);
    Slave::parse(parser);
    ASSERT_FALSE(parser.ok());
    ASSERT_EQ(parser.errors->size(), 1);
    ASSERT_EQ(parser.errors->at(0)["path"], "master");
}

/// @brief it should round trip PDO entries and channel bindings through JSON.
TEST(Slave, RoundTrips) {
    x::json::Parser in(valid_slave());
    auto s = Slave::parse(in);
    ASSERT_NIL(in.error());
    s.pdos.inputs.push_back(
        InputEntry{
            PDOEntry{
                .name = "Value",
                .index = 0x6000,
                .sub_index = 0x11,
                .bit_length = 16,
                .data_type = x::telem::INT16_T,
            },
            0x1A00,
        }
    );
    s.read_bindings.push_back({.index = 0x6000, .sub_index = 0x11, .channel = 7});
    s.write_bindings.push_back({.index = 0x7000, .sub_index = 1, .command = 8});
    s.op_modes.push_back(
        {.name = "DC", .assign_activate = 0x300, .sync0_shift = x::telem::TimeSpan(-5)}
    );
    s.op_mode = OpModeChoice{.index = 0, .assign_activate = 0x300};
    s.switched_at = x::telem::TimeStamp(5);
    x::json::Parser parser(s.to_json());
    const auto parsed = Slave::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(parsed.pdos.inputs.size(), 1);
    ASSERT_EQ(parsed.pdos.inputs[0].data_type, x::telem::INT16_T);
    ASSERT_EQ(parsed.pdos.inputs[0].pdo_index, 0x1A00);
    ASSERT_EQ(parsed.read_bindings[0].samples, SAMPLES_RAW);
    ASSERT_EQ(parsed.read_bindings[0].channel, 7);
    ASSERT_EQ(parsed.write_bindings[0].command, 8);
    ASSERT_FALSE(parsed.write_bindings[0].state.has_value());
    ASSERT_EQ(parsed.op_modes[0].sync0_shift, x::telem::TimeSpan(-5));
    ASSERT_EQ(parsed.op_mode.value_or(OpModeChoice{}).assign_activate, 0x300);
    ASSERT_EQ(parsed.switched_at, x::telem::TimeStamp(5));
}

/// @brief it should parse the startup parameter variant that its data type names and
/// keep a 64-bit value exactly.
TEST(Slave, ParsesStartupParameterByDataType) {
    auto j = valid_slave();
    j["startup_parameters"] = x::json::json::array(
        {{{"index", 0x8000},
          {"sub_index", 1},
          {"data_type", "uint64"},
          {"value", 9223372036854775809ULL}}}
    );
    x::json::Parser parser(j);
    const auto parsed = Slave::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(parsed.startup_parameters.size(), 1);
    const auto *param = std::get_if<Uint64StartupParameter>(
        parsed.startup_parameters.data()
    );
    ASSERT_NE(param, nullptr);
    ASSERT_EQ(param->value, 9223372036854775809ULL);
}

/// @brief it should reject a startup parameter with a data type the slave cannot take.
TEST(Slave, RejectsUnknownStartupDataType) {
    auto j = valid_slave();
    j["startup_parameters"] = x::json::json::array(
        {{{"index", 0x8000}, {"sub_index", 1}, {"data_type", "bool"}, {"value", 1}}}
    );
    x::json::Parser parser(j);
    Slave::parse(parser);
    ASSERT_FALSE(parser.ok());
    ASSERT_EQ(parser.errors->size(), 1);
    ASSERT_EQ(parser.errors->at(0)["path"], "startup_parameters.0.data_type");
}

/// @brief it should reject a read binding without a channel.
TEST(Slave, RequiresReadBindingChannel) {
    auto j = valid_slave();
    j["read_bindings"] = x::json::json::array(
        {{{"index", 0x6000}, {"sub_index", 1}, {"channel", 0}}}
    );
    x::json::Parser parser(j);
    Slave::parse(parser);
    ASSERT_FALSE(parser.ok());
    ASSERT_EQ(parser.errors->size(), 1);
    ASSERT_EQ(parser.errors->at(0)["path"], "read_bindings.0.channel");
}

/// @brief it should reject a write binding without a command channel.
TEST(Slave, RequiresWriteBindingCommand) {
    auto j = valid_slave();
    j["write_bindings"] = x::json::json::array({{{"index", 0x7000}, {"sub_index", 1}}});
    x::json::Parser parser(j);
    Slave::parse(parser);
    ASSERT_FALSE(parser.ok());
    ASSERT_EQ(parser.errors->size(), 1);
    ASSERT_EQ(parser.errors->at(0)["path"], "write_bindings.0.command");
}

/// @brief it should round trip a where tree through JSON.
TEST(Where, RoundTrips) {
    const auto m = x::uuid::create();
    Where where{.serial = 1001, .master = m};
    x::json::Parser parser(where.to_json());
    const auto parsed = Where::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(parsed.to_json(), where.to_json());
}

/// @brief it should round trip a retrieve request through JSON.
TEST(RetrieveRequest, RoundTrips) {
    const auto req = RetrieveRequest::from(
        Where{.name = "EL3102"},
        RetrieveOptions{.search_term = "EL", .limit = 5, .include_status = true}
    );
    x::json::Parser parser(req.to_json());
    const auto parsed = RetrieveRequest::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(parsed.to_json(), req.to_json());
    ASSERT_EQ(parsed.limit, 5U);
    ASSERT_TRUE(parsed.include_status);
}

/// @brief it should round trip a slave with startup parameters, bindings, and op
/// modes through protobuf.
TEST(Slave, RoundTripsThroughProto) {
    x::json::Parser in(valid_slave());
    auto s = Slave::parse(in);
    ASSERT_NIL(in.error());
    Int8StartupParameter filter;
    filter.index = 0x8000;
    filter.sub_index = 1;
    filter.name = "Filter";
    filter.value = -5;
    Uint64StartupParameter mask;
    mask.index = 0x8010;
    mask.sub_index = 2;
    mask.name = "Mask";
    mask.value = 9223372036854775809ULL;
    s.startup_parameters = {filter, mask};
    s.read_bindings.push_back(
        {.index = 0x6000, .sub_index = 0x11, .samples = SAMPLES_SCALED, .channel = 7}
    );
    s.write_bindings.push_back({.index = 0x7000, .sub_index = 1, .command = 8});
    s.op_modes.push_back(
        {.name = "DC", .assign_activate = 0x300, .sync0_shift = x::telem::TimeSpan(-5)}
    );
    s.op_mode = OpModeChoice{.index = 0, .assign_activate = 0x300};
    const auto pb = ASSERT_NIL_P(s.to_proto());
    const auto parsed = ASSERT_NIL_P(Slave::from_proto(pb));
    ASSERT_EQ(parsed.to_json(), s.to_json());
}

/// @brief it should keep a serial number wider than 32 bits through JSON and protobuf.
TEST(Slave, KeepsWideSerial) {
    auto j = valid_slave();
    j["serial"] = (1ULL << 40) + 1;
    x::json::Parser parser(j);
    const auto parsed = Slave::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(parsed.serial, (1ULL << 40) + 1);
    const auto pb = ASSERT_NIL_P(parsed.to_proto());
    ASSERT_EQ(ASSERT_NIL_P(Slave::from_proto(pb)).serial, (1ULL << 40) + 1);
}

/// @brief it should reject a serial number above 2^53 - 1.
TEST(Slave, RejectsSerialAboveCap) {
    auto j = valid_slave();
    j["serial"] = 1ULL << 53;
    x::json::Parser parser(j);
    Slave::parse(parser);
    ASSERT_FALSE(parser.ok());
    ASSERT_EQ(parser.errors->size(), 1);
    ASSERT_EQ(parser.errors->at(0)["path"], "serial");
}

/// @brief it should round trip a where tree through protobuf.
TEST(Where, RoundTripsThroughProto) {
    Where where;
    where.and_ = std::vector{Where{.serial = 1001}};
    where.or_ = std::vector{Where{.name = "EL3102"}};
    where.not_ = Where{.master = x::uuid::create()};
    const auto pb = ASSERT_NIL_P(where.to_proto());
    const auto parsed = ASSERT_NIL_P(Where::from_proto(pb));
    ASSERT_EQ(parsed.to_json(), where.to_json());
}

/// @brief it should round trip a retrieve request through protobuf.
TEST(RetrieveRequest, RoundTripsThroughProto) {
    const auto req = RetrieveRequest::from(
        Where{.name = "EL3102"},
        RetrieveOptions{.search_term = "EL", .limit = 5, .include_status = true}
    );
    const auto pb = ASSERT_NIL_P(req.to_proto());
    const auto parsed = ASSERT_NIL_P(RetrieveRequest::from_proto(pb));
    ASSERT_EQ(parsed.to_json(), req.to_json());
}

/// @brief it should reject a startup parameter with no variant set.
TEST(Slave, RejectsProtoUnionWithoutVariant) {
    ASSERT_OCCURRED_AS_P(
        startup_parameter_from_proto(::service::ethercat_slave::pb::StartupParameter{}),
        x::errors::VALIDATION
    );
}

/// @brief it should reject a read binding with an unknown samples value.
TEST(Slave, RejectsUnknownSamplesInProto) {
    ASSERT_OCCURRED_AS_P(
        samples_to_pb("unknown"),
        x::errors::Error("unrecognized Samples value: unknown")
    );
}
}
