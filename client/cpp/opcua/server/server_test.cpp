// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "client/cpp/opcua/server/json.gen.h"
#include "client/cpp/opcua/server/proto.gen.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::opcua::server {
namespace {
x::json::json valid_server() {
    return x::json::json{
        {"key", "22222222-2222-4222-8222-222222222222"},
        {"rack", 1},
        {"name", "PLC"},
        {"connection", {{"endpoint", "opc.tcp://plc:4840"}}},
    };
}
}

/// @brief it should parse a server and apply the connection defaults.
TEST(Server, AppliesDefaults) {
    x::json::Parser parser(valid_server());
    const auto server = Server::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(server.connection.endpoint, "opc.tcp://plc:4840");
    ASSERT_TRUE(std::holds_alternative<AnonymousAuth>(server.connection.auth));
    ASSERT_TRUE(std::holds_alternative<NoneSecurity>(server.connection.security));
    ASSERT_EQ(server.connection.client_timeout, x::telem::SECOND * 5);
    ASSERT_TRUE(server.reads.empty());
    ASSERT_FALSE(server.status.has_value());
}

/// @brief it should round trip a secured server with bindings through JSON.
TEST(Server, RoundTrips) {
    x::json::Parser parser(valid_server());
    auto server = Server::parse(parser);
    ASSERT_NIL(parser.error());
    UsernameAuth auth;
    auth.username = "op";
    auth.password = x::uuid::create();
    server.connection.auth = auth;
    SignAndEncryptSecurity security;
    security.policy = SECURITY_POLICY_BASIC_256_SHA_256;
    PinnedServerTrust trust;
    trust.certificate = x::uuid::create();
    security.server_trust = trust;
    server.connection.security = security;
    server.reads.push_back(
        Read{.key = "4", .node = "nsu=urn:plc;s=Temp", .index = 3, .channel = 4}
    );
    server.writes.push_back(
        Write{.key = "5", .node = "nsu=urn:plc;s=Valve", .channel = 5}
    );
    x::json::Parser round(server.to_json());
    const auto parsed = Server::parse(round);
    ASSERT_NIL(round.error());
    const auto &parsed_auth = std::get<UsernameAuth>(parsed.connection.auth);
    ASSERT_EQ(parsed_auth.password, auth.password);
    const auto &parsed_security = std::get<SignAndEncryptSecurity>(
        parsed.connection.security
    );
    ASSERT_EQ(parsed_security.policy, SECURITY_POLICY_BASIC_256_SHA_256);
    ASSERT_EQ(
        std::get<PinnedServerTrust>(parsed_security.server_trust).certificate,
        trust.certificate
    );
    ASSERT_EQ(parsed.reads.at(0).index, 3);
    ASSERT_EQ(parsed.writes.at(0).node, "nsu=urn:plc;s=Valve");
}

/// @brief it should refuse a server whose rack is zero.
TEST(Server, RequiresRack) {
    auto j = valid_server();
    j["rack"] = 0;
    x::json::Parser parser(j);
    Server::parse(parser);
    ASSERT_EQ(parser.errors->size(), 1);
    EXPECT_EQ(parser.errors->at(0)["path"], "rack");
    EXPECT_EQ(parser.errors->at(0)["message"], "This field is required");
}

/// @brief it should refuse a certificate login whose certificate is the nil UUID.
TEST(Server, RequiresLoginCertificate) {
    auto j = valid_server();
    j["connection"]["auth"] = {
        {"type", "certificate"},
        {"certificate", "00000000-0000-0000-0000-000000000000"}
    };
    x::json::Parser parser(j);
    Server::parse(parser);
    ASSERT_EQ(parser.errors->size(), 1);
    EXPECT_EQ(parser.errors->at(0)["path"], "connection.auth.certificate");
    EXPECT_EQ(parser.errors->at(0)["message"], "This field is required");
}

/// @brief it should refuse a pinned trust whose certificate is the nil UUID.
TEST(Server, RequiresPinnedCertificate) {
    auto j = valid_server();
    j["connection"]["security"] = {
        {"mode", "sign"},
        {"policy", "Basic256Sha256"},
        {"server_trust",
         {{"type", "pinned"}, {"certificate", "00000000-0000-0000-0000-000000000000"}}},
    };
    x::json::Parser parser(j);
    Server::parse(parser);
    ASSERT_EQ(parser.errors->size(), 1);
    EXPECT_EQ(
        parser.errors->at(0)["path"],
        "connection.security.server_trust.certificate"
    );
    EXPECT_EQ(parser.errors->at(0)["message"], "This field is required");
}

/// @brief it should round trip a server with its unions and bindings through
/// protobuf.
TEST(Server, RoundTripsProto) {
    x::json::Parser parser(valid_server());
    auto server = Server::parse(parser);
    ASSERT_NIL(parser.error());
    UsernameAuth auth;
    auth.username = "op";
    auth.password = x::uuid::create();
    server.connection.auth = auth;
    SignSecurity security;
    security.policy = SECURITY_POLICY_BASIC_256_SHA_256;
    security.client_certificate = x::uuid::create();
    server.connection.security = security;
    server.reads.push_back(
        Read{.node = "nsu=urn:plc;s=Temp", .field = "a.b", .index = 3, .channel = 4}
    );
    server.writes.push_back(Write{.node = "i=2258", .channel = 5});
    const auto pb = ASSERT_NIL_P(server.to_proto());
    const auto parsed = ASSERT_NIL_P(Server::from_proto(pb));
    ASSERT_EQ(parsed.to_json(), server.to_json());
}

/// @brief it should reject a login with no variant set.
TEST(Auth, RejectsProtoWithoutVariant) {
    ASSERT_OCCURRED_AS_P(
        auth_from_proto(::service::opcua_server::pb::Auth{}),
        x::errors::VALIDATION
    );
}

/// @brief it should reject a security policy that OPC UA does not define.
TEST(SecuredChannel, RejectsUnknownPolicy) {
    SecuredChannel channel;
    channel.policy = "None";
    const auto err = channel.to_proto().second;
    ASSERT_EQ(err.type(), "unrecognized SecurityPolicy value: None");
}

/// @brief it should reject a protobuf secured channel with no security policy.
TEST(SecuredChannel, RejectsProtoWithoutPolicy) {
    const ::service::opcua_server::pb::SecuredChannel pb;
    const auto err = SecuredChannel::from_proto(pb).second;
    ASSERT_EQ(err.type(), "unrecognized SecurityPolicy protobuf value");
}

/// @brief it should round trip a filter tree through protobuf.
TEST(Where, RoundTripsProto) {
    const auto key = x::uuid::create().to_string();
    x::json::Parser parser(
        x::json::json{
            {"and", {{{"key", {{"eq", key}}}}}},
            {"or", {{{"name", {{"eq", "PLC"}}}}, {{"rack", {{"in", {1, 2}}}}}}},
            {"not", {{"key", {{"in", {key}}}}}},
        }
    );
    const auto where = Where::parse(parser);
    ASSERT_NIL(parser.error());
    const auto pb = ASSERT_NIL_P(where.to_proto());
    const auto parsed = ASSERT_NIL_P(Where::from_proto(pb));
    ASSERT_EQ(parsed.to_json(), where.to_json());
}

/// @brief it should reject a security, server trust, or update with no variant set.
TEST(Union, RejectsProtoWithoutVariant) {
    ASSERT_OCCURRED_AS_P(
        security_from_proto(::service::opcua_server::pb::Security{}),
        x::errors::VALIDATION
    );
    ASSERT_OCCURRED_AS_P(
        server_trust_from_proto(::service::opcua_server::pb::ServerTrust{}),
        x::errors::VALIDATION
    );
    ASSERT_OCCURRED_AS_P(
        update_from_proto(::service::opcua_server::pb::Update{}),
        x::errors::VALIDATION
    );
}

/// @brief it should round trip a retrieve request with every option through protobuf.
TEST(RetrieveRequest, RoundTripsProto) {
    const auto key = x::uuid::create();
    x::json::Parser parser(x::json::json{{"key", {{"eq", key.to_string()}}}});
    const auto where = Where::parse(parser);
    ASSERT_NIL(parser.error());
    const auto req = RetrieveRequest::from(
        where,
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

/// @brief it should reject an order field that it does not know.
TEST(Order, RejectsUnknownField) {
    const auto err = Order{.field = "rack"}.to_proto().second;
    ASSERT_EQ(err.type(), "unrecognized OrderField value: rack");
    ASSERT_TRUE(Order::from_proto(::api::opcua_server::pb::Order{}).second);
}

/// @brief it should round trip a retrieve response with a pinned trust, unresolved
/// bindings, and a status through protobuf.
TEST(RetrieveResponse, RoundTripsProto) {
    x::json::Parser parser(valid_server());
    auto server = Server::parse(parser);
    ASSERT_NIL(parser.error());
    SignAndEncryptSecurity security;
    security.policy = SECURITY_POLICY_BASIC_256_SHA_256;
    security.server_trust = PinnedServerTrust{.certificate = x::uuid::create()};
    server.connection.security = security;
    ReadUnresolved read;
    read.node = "ns=2;s=Temp";
    read.channel = 4;
    WriteUnresolved write;
    write.node = "ns=2;s=Valve";
    write.channel = 5;
    server.unresolved = {read, write};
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

/// @brief it should round trip each update variant through protobuf.
TEST(Update, RoundTripsProto) {
    IdentityUpdate identity;
    identity.rack = 1;
    identity.name = "PLC";
    identity.connection.endpoint = "opc.tcp://plc:4840";
    ConfigurationUpdate configuration;
    configuration.reads.push_back(Read{.node = "i=2258", .channel = 4});
    for (const Update &update: std::vector<Update>{identity, configuration}) {
        const auto pb = ASSERT_NIL_P(to_proto(update));
        const auto parsed = ASSERT_NIL_P(update_from_proto(pb));
        ASSERT_EQ(to_json(parsed), to_json(update));
    }
}
}
