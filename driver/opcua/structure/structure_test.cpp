// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <memory>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/testutil/testutil.h"

#include "driver/opcua/connection/connection.h"
#include "driver/opcua/errors/errors.h"
#include "driver/opcua/structure/structure.h"
#include "driver/opcua/testutil/server.h"
#include "driver/opcua/testutil/testutil.h"
#include "driver/opcua/types/types.h"

namespace driver::opcua::structure {
/// @brief it should split a field into member names.
TEST(Parse, testSplitsMembers) {
    const auto path = ASSERT_NIL_P(parse("Position.Y"));
    EXPECT_EQ(path, (Path{"Position", "Y"}));
}

/// @brief it should read the character after '&' as part of a name.
TEST(Parse, testEscapes) {
    const auto path = ASSERT_NIL_P(parse("a&.b.c&&d"));
    EXPECT_EQ(path, (Path{"a.b", "c&d"}));
}

/// @brief it should reject a field with an empty name.
TEST(Parse, testRejectsEmptyName) {
    for (const auto *field: {"", "a..b", ".a", "a."}) {
        auto [path, err] = parse(field);
        ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
        EXPECT_EQ(err.data(), "the field " + std::string(field) + " has an empty name");
    }
}

/// @brief it should reject a field that ends in '&'.
TEST(Parse, testRejectsTrailingEscape) {
    auto [path, err] = parse("a&");
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_EQ(err.data(), "the field a& ends in &");
}

/// @brief it should escape names so that parse returns the same path.
TEST(ToString, testRoundTrips) {
    const Path path{"a.b", "c&d", "e"};
    EXPECT_EQ(to_string(path), "a&.b.c&&d.e");
    EXPECT_EQ(ASSERT_NIL_P(parse(to_string(path))), path);
}

class TypesTest : public ::testing::Test {
protected:
    void SetUp() override {
        auto server_cfg = testutil::ServerConfig::create_default();
        server_cfg.motor = testutil::Motor{
            .speed = 1500.0,
            .running = true,
            .position = {.x = 1.5F, .y = 2.5F},
        };
        server_cfg.sensor = std::vector<UA_Double>{1.5, 2.5};
        this->server = std::make_unique<testutil::Server>(server_cfg);
        ASSERT_TRUE(this->server->start_and_wait());
        connection::Config cfg;
        cfg.endpoint = server->endpoint();
        this->pool = std::make_unique<connection::Pool>(testutil::create_store());
        this->conn = ASSERT_NIL_P(this->pool->acquire(cfg, "[test] "));
    }

    void TearDown() override {
        this->conn = connection::Pool::Connection(nullptr, nullptr, "");
        this->server->stop();
    }

    /// @returns the value of the node.
    [[nodiscard]] types::ReadResponse read(const UA_NodeId &node) const {
        types::ReadRequestBuilder req;
        req.add_node(node);
        auto res = ASSERT_NIL_P(this->conn.read(req.build()));
        EXPECT_EQ(res.get().resultsSize, 1);
        return res;
    }

    /// @returns the data type in namespace 1 with the numeric ID.
    [[nodiscard]] static UA_NodeId type_id(const UA_UInt32 id) {
        return UA_NODEID_NUMERIC(1, id);
    }

    std::unique_ptr<testutil::Server> server;
    std::unique_ptr<connection::Pool> pool;
    connection::Pool::Connection conn{nullptr, nullptr, ""};
    const UA_NodeId motor = UA_NODEID_STRING(1, const_cast<char *>("TestMotor"));
    const UA_NodeId motor_type = type_id(testutil::MOTOR_TYPE_ID);
    const UA_NodeId sensor = UA_NODEID_STRING(1, const_cast<char *>("TestSensor"));
    const UA_NodeId sensor_type = type_id(testutil::SENSOR_TYPE_ID);
};

/// @brief it should define a structure type that the client does not know, with the
/// types of its members.
TEST_F(TypesTest, testReadsDefinitions) {
    const auto types = ASSERT_NIL_P(Types::read(this->conn, {this->motor_type}));
    const auto *motor = types.find(this->motor_type);
    ASSERT_NE(motor, nullptr);
    const auto members = Types::members(*motor);
    ASSERT_EQ(members.size(), 3);
    EXPECT_EQ(members[0].name, "Speed");
    EXPECT_EQ(members[0].type, &UA_TYPES[UA_TYPES_DOUBLE]);
    EXPECT_EQ(members[1].name, "Running");
    EXPECT_EQ(members[2].name, "Position");
    EXPECT_FALSE(members[2].is_array);
    EXPECT_EQ(members[2].type, types.find(type_id(testutil::POINT_TYPE_ID)));
    const auto y = ASSERT_NIL_P(types.field(this->motor_type, {"Position", "Y"}));
    EXPECT_EQ(&y.type(), &UA_TYPES[UA_TYPES_FLOAT]);
}

/// @brief it should send no read once its deadline passes.
TEST_F(TypesTest, testReadStopsAtDeadline) {
    ASSERT_OCCURRED_AS_P(
        Types::read(this->conn, {this->motor_type}, std::chrono::steady_clock::now()),
        errors::DEADLINE_EXCEEDED
    );
}

/// @brief it should describe a member that holds an array, which a field cannot read.
TEST_F(TypesTest, testDescribesArrayMember) {
    const auto types = ASSERT_NIL_P(Types::read(this->conn, {this->sensor_type}));
    const auto readings = ASSERT_NIL_P(types.describe(this->sensor_type, {"Readings"}));
    EXPECT_EQ(readings.name, "Readings");
    EXPECT_EQ(readings.type, &UA_TYPES[UA_TYPES_DOUBLE]);
    EXPECT_TRUE(readings.is_array);
    const auto err = types.field(this->sensor_type, {"Readings"}).second;
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_EQ(err.data(), "Readings is an array");
}

/// @brief it should reject a path through a member that holds an array.
TEST_F(TypesTest, testRejectsMemberOfArray) {
    const auto types = ASSERT_NIL_P(Types::read(this->conn, {this->sensor_type}));
    const auto err = types.describe(this->sensor_type, {"Readings", "X"}).second;
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_EQ(err.data(), "Readings is an array");
}

/// @brief it should print a member that holds an array as a JSON array.
TEST_F(TypesTest, testPrintsArrayMember) {
    const auto types = ASSERT_NIL_P(Types::read(this->conn, {this->sensor_type}));
    const auto res = this->read(this->sensor);
    const auto text = ASSERT_NIL_P(
        types.print(res.get().results[0].value, {"Readings"})
    );
    EXPECT_EQ(text, "[1.5, 2.5]");
}

/// @brief it should reject a path to a member that does not exist.
TEST_F(TypesTest, testRejectsUnknownMember) {
    const auto types = ASSERT_NIL_P(Types::read(this->conn, {this->motor_type}));
    auto [field, err] = types.field(this->motor_type, {"Position", "Z"});
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_EQ(err.data(), "Point has no member Z");
}

/// @brief it should give the reason that a type the server defined does not build.
TEST_F(TypesTest, testReportsTypeThatDoesNotBuild) {
    const auto broken = type_id(testutil::BROKEN_TYPE_ID);
    const auto types = ASSERT_NIL_P(Types::read(this->conn, {broken}));
    EXPECT_EQ(types.find(broken), nullptr);
    auto [field, err] = types.field(broken, {"Inner"});
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_FALSE(err.matches(UNDEFINED));
    EXPECT_EQ(
        err.data(),
        "cannot decode Broken: the server did not define the type of a member"
    );
}

/// @returns why a field of data_type fails on a server with the config.
std::string field_failure(
    connection::Pool &pool,
    const testutil::ServerConfig &cfg,
    const UA_NodeId &data_type
) {
    testutil::Server server(cfg);
    EXPECT_TRUE(server.start_and_wait());
    connection::Config conn_cfg;
    conn_cfg.endpoint = server.endpoint();
    const auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    const auto types = ASSERT_NIL_P(Types::read(conn, {data_type}));
    EXPECT_EQ(types.find(data_type), nullptr);
    const auto err = types.field(data_type, {"Member"}).second;
    EXPECT_TRUE(err.matches(x::errors::VALIDATION));
    return err.data();
}

/// @brief it should reject a type that has two members with the same name.
TEST_F(TypesTest, testRejectsRepeatedMemberName) {
    auto cfg = testutil::ServerConfig::create_default();
    cfg.motor_running_name = "Speed";
    EXPECT_EQ(
        field_failure(*this->pool, cfg, this->motor_type),
        "cannot decode Motor: it has two members named Speed"
    );
}

/// @brief it should give a type the reason that the type of a member fails, at each
/// depth and through types that hold each other.
TEST_F(TypesTest, testReportsMemberTypeThatDoesNotBuild) {
    auto cfg = testutil::ServerConfig::create_default();
    cfg.point_y_name = "X";
    const std::string cause = "cannot decode Point: it has two members named X";
    EXPECT_EQ(
        field_failure(*this->pool, cfg, this->motor_type),
        "cannot decode Motor: " + cause
    );
    EXPECT_EQ(
        field_failure(*this->pool, cfg, type_id(testutil::MACHINE_TYPE_ID)),
        "cannot decode Machine: " + cause
    );
    EXPECT_EQ(
        field_failure(*this->pool, cfg, type_id(testutil::LINE_TYPE_ID)),
        "cannot decode Line: " + cause
    );
}

/// @brief it should reject a field of a type that the server gives no definition of.
TEST_F(TypesTest, testRejectsUndefinedType) {
    const auto opaque = type_id(testutil::OPAQUE_TYPE_ID);
    const auto types = ASSERT_NIL_P(Types::read(this->conn, {opaque}));
    auto [field, err] = types.field(opaque, {"X"});
    ASSERT_OCCURRED_AS(err, UNDEFINED);
    EXPECT_EQ(
        err.data(),
        "the server gives no definition of the data type of the node"
    );
}

/// @brief it should decode a structure value and convert the member at a field.
TEST_F(TypesTest, testSamplesMembers) {
    const auto types = ASSERT_NIL_P(Types::read(this->conn, {this->motor_type}));
    const auto res = this->read(this->motor);
    const auto value = ASSERT_NIL_P(types.decode(res.get().results[0].value));
    const auto sample = [&](const Path &path, const x::telem::DataType &dt) {
        const auto field = ASSERT_NIL_P(types.field(this->motor_type, path));
        return ASSERT_NIL_P(Types::sample(value.get(), field, dt));
    };
    EXPECT_EQ(std::get<double>(sample({"Speed"}, x::telem::FLOAT64_T)), 1500.0);
    EXPECT_EQ(std::get<uint8_t>(sample({"Running"}, x::telem::BOOLEAN_T)), 1);
    EXPECT_EQ(std::get<float>(sample({"Position", "Y"}, x::telem::FLOAT32_T)), 2.5F);
}

/// @brief it should reject a structure of another type than the field's.
TEST_F(TypesTest, testRejectsStructureOfOtherType) {
    const auto point = type_id(testutil::POINT_TYPE_ID);
    const auto types = ASSERT_NIL_P(Types::read(this->conn, {this->motor_type}));
    const auto res = this->read(this->motor);
    const auto value = ASSERT_NIL_P(types.decode(res.get().results[0].value));
    const auto field = ASSERT_NIL_P(types.field(point, {"X"}));
    auto [sample, err] = Types::sample(value.get(), field, x::telem::FLOAT32_T);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_EQ(err.data(), "the value is a Motor, not a Point");
}

/// @brief it should reject a value whose type the server did not define.
TEST_F(TypesTest, testRejectsUndefinedValue) {
    const Types types;
    const auto res = this->read(this->motor);
    auto [value, err] = types.decode(res.get().results[0].value);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_EQ(err.data(), "the server did not define the type of the value");
}

/// @brief it should convert members of a structure type that the client knows.
TEST_F(TypesTest, testSamplesKnownStructure) {
    const auto status_type = UA_NODEID_NUMERIC(0, UA_NS0ID_SERVERSTATUSDATATYPE);
    const auto types = ASSERT_NIL_P(Types::read(this->conn, {status_type}));
    const auto res = this->read(UA_NODEID_NUMERIC(0, UA_NS0ID_SERVER_SERVERSTATUS));
    const auto value = ASSERT_NIL_P(types.decode(res.get().results[0].value));
    const auto state_field = ASSERT_NIL_P(types.field(status_type, {"State"}));
    const auto state = ASSERT_NIL_P(
        Types::sample(value.get(), state_field, x::telem::INT32_T)
    );
    EXPECT_EQ(std::get<int32_t>(state), UA_SERVERSTATE_RUNNING);
    const auto product_field = ASSERT_NIL_P(
        types.field(status_type, {"BuildInfo", "ProductName"})
    );
    const auto product = ASSERT_NIL_P(
        Types::sample(value.get(), product_field, x::telem::STRING_T)
    );
    EXPECT_FALSE(std::get<std::string>(product).empty());
}
}
