// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
#include <cstdint>
#include <limits>
#include <mutex>
#include <sstream>
#include <string>

#include "absl/log/log_entry.h"
#include "absl/log/log_sink.h"
#include "absl/log/log_sink_registry.h"
#include "google/protobuf/empty.pb.h"
#include "gtest/gtest.h"
#include <grpcpp/grpcpp.h>

#include "client/cpp/synnax.h"
#include "freighter/cpp/grpc/grpc.h"
#include "freighter/cpp/grpc/testutil/freighter/cpp/grpc/testutil/service.grpc.pb.h"
#include "freighter/cpp/grpc/testutil/server.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/env/env.h"
#include "x/cpp/fs/fs.h"
#include "x/cpp/json/json.h"
#include "x/cpp/testutil/testutil.h"

#include "core/pkg/transport/grpc/auth/auth.grpc.pb.h"
#include "core/pkg/transport/grpc/channel/channel.grpc.pb.h"
#include "core/pkg/transport/grpc/channel/channel.pb.h"
#include "core/pkg/transport/grpc/connectivity/connectivity.grpc.pb.h"

/// @brief loads a JSON string into a fresh Config via override.
synnax::Config load(const std::string &json) {
    synnax::Config cfg;
    auto parser = x::json::Parser(json);
    cfg.override(parser);
    return cfg;
}

/// @brief it should leave secure unset and connect without TLS by default.
TEST(ConfigSecure, InsecureByDefault) {
    const synnax::Config cfg;
    EXPECT_EQ(cfg.secure, std::nullopt);
    const auto tls = ASSERT_NIL_P(cfg.tls());
    EXPECT_FALSE(tls.enabled);
}

/// @brief secure persists across a save/load.
TEST(ConfigPersist, SecureFlagTrue) {
    synnax::Config cfg;
    cfg.secure = true;
    const auto loaded = load(cfg.to_json().dump());
    EXPECT_EQ(loaded.secure, true);
}

/// @brief insecure persists across a save/load.
TEST(ConfigPersist, SecureFlagFalse) {
    synnax::Config cfg;
    cfg.secure = false;
    const auto loaded = load(cfg.to_json().dump());
    EXPECT_EQ(loaded.secure, false);
}

/// @brief it should keep an unset secure unset across a save and load.
TEST(ConfigPersist, SecureUnset) {
    const synnax::Config cfg;
    const auto loaded = load(cfg.to_json().dump());
    EXPECT_EQ(loaded.secure, std::nullopt);
}

/// @brief every field survives the round-trip.
TEST(ConfigPersist, AllFields) {
    synnax::Config cfg;
    cfg.host = "example.com";
    cfg.port = 8080;
    cfg.username = "op";
    cfg.password = "op123";
    cfg.secure = true;
    cfg.ca_cert = "/etc/synnax/ca.pem";
    cfg.max_retries = 9;
    cfg.api_key = "syk_key";
    cfg.clock_skew_threshold = 250 * x::telem::MILLISECOND;

    const auto loaded = load(cfg.to_json().dump());
    EXPECT_EQ(loaded.host, "example.com");
    EXPECT_EQ(loaded.port, 8080);
    EXPECT_EQ(loaded.username, "op");
    EXPECT_EQ(loaded.password, "op123");
    EXPECT_EQ(loaded.secure, true);
    EXPECT_EQ(loaded.ca_cert, "/etc/synnax/ca.pem");
    EXPECT_EQ(loaded.max_retries, 9);
    EXPECT_EQ(loaded.api_key, "syk_key");
    EXPECT_EQ(loaded.clock_skew_threshold, 250 * x::telem::MILLISECOND);
}

/// @brief it should read the clock skew threshold as text or as nanoseconds.
TEST(ConfigOverride, ClockSkewThresholdTextOrNanoseconds) {
    EXPECT_EQ(
        load(R"({"clock_skew_threshold":"2s"})").clock_skew_threshold,
        2 * x::telem::SECOND
    );
    EXPECT_EQ(
        load(R"({"clock_skew_threshold":500000000})").clock_skew_threshold,
        500 * x::telem::MILLISECOND
    );
}

/// @brief it should leave secure unset when the config has no secure flag.
TEST(ConfigOverride, AbsentFlagIsUnset) {
    const auto cfg = load(R"({"username":"op"})");
    EXPECT_EQ(cfg.secure, std::nullopt);
}

/// @brief a later override without the secure flag keeps the earlier value.
TEST(ConfigOverride, SecureSurvivesLaterOverride) {
    synnax::Config cfg;
    auto first = x::json::Parser(std::string(R"({"secure":true})"));
    cfg.override(first);
    auto second = x::json::Parser(std::string(R"({"host":"node1"})"));
    cfg.override(second);
    EXPECT_EQ(cfg.secure, true);
    EXPECT_EQ(cfg.host, "node1");
}

/// @brief a later override with an explicit secure flag replaces the earlier value.
TEST(ConfigOverride, LaterExplicitFlagWins) {
    synnax::Config cfg;
    auto first = x::json::Parser(std::string(R"({"secure":true})"));
    cfg.override(first);
    auto second = x::json::Parser(std::string(R"({"secure":false})"));
    cfg.override(second);
    EXPECT_EQ(cfg.secure, false);
}

/// @brief it should replace both secure and ca_cert when a later source sets only
/// the CA certificate.
TEST(ConfigOverride, CACertReplacesEarlierSecure) {
    synnax::Config cfg;
    auto saved = x::json::Parser(std::string(R"({"secure":false})"));
    cfg.override(saved);
    auto later = x::json::Parser(std::string(R"({"ca_cert":"/etc/synnax/ca.pem"})"));
    cfg.override(later);
    EXPECT_EQ(cfg.secure, std::nullopt);
    EXPECT_EQ(cfg.ca_cert, "/etc/synnax/ca.pem");
    const auto tls = ASSERT_NIL_P(cfg.tls());
    EXPECT_TRUE(tls.enabled);
}

/// @brief it should drop an earlier CA certificate when a later source sets only
/// secure.
TEST(ConfigOverride, SecureReplacesEarlierCACert) {
    synnax::Config cfg;
    auto saved = x::json::Parser(std::string(R"({"ca_cert":"/etc/synnax/ca.pem"})"));
    cfg.override(saved);
    auto later = x::json::Parser(std::string(R"({"secure":false})"));
    cfg.override(later);
    EXPECT_EQ(cfg.secure, false);
    EXPECT_EQ(cfg.ca_cert, "");
    const auto tls = ASSERT_NIL_P(cfg.tls());
    EXPECT_FALSE(tls.enabled);
}

/// @brief it should keep the earlier pair when a later source sets neither field.
TEST(ConfigOverride, PairSurvivesLaterOverride) {
    synnax::Config cfg;
    auto saved = x::json::Parser(
        std::string(R"({"secure":true,"ca_cert":"/etc/synnax/ca.pem"})")
    );
    cfg.override(saved);
    auto later = x::json::Parser(std::string(R"({"host":"node1"})"));
    cfg.override(later);
    EXPECT_EQ(cfg.secure, true);
    EXPECT_EQ(cfg.ca_cert, "/etc/synnax/ca.pem");
}

/// @brief it should fail when one source sets secure false and a CA certificate.
TEST(ConfigOverride, SecureFalseWithCACertInOneSourceIsError) {
    const auto cfg = load(R"({"secure":false,"ca_cert":"/etc/synnax/ca.pem"})");
    ASSERT_OCCURRED_AS_P(cfg.tls(), x::errors::VALIDATION);
}

/// @brief absent keys keep their defaults.
TEST(ConfigOverride, EmptyKeepsDefaults) {
    const auto cfg = load("{}");
    EXPECT_EQ(cfg.host, "localhost");
    EXPECT_EQ(cfg.port, 9090);
    EXPECT_EQ(cfg.secure, std::nullopt);
}

/// @brief present keys override, absent keys are untouched.
TEST(ConfigOverride, PartialDoesNotClobber) {
    const auto cfg = load(R"({"secure":true})");
    EXPECT_EQ(cfg.secure, true);
    EXPECT_EQ(cfg.host, "localhost");
}

/// @brief the secure field always prints.
TEST(ConfigStream, AlwaysShowsSecure) {
    const synnax::Config cfg;
    std::ostringstream os;
    os << cfg;
    EXPECT_NE(os.str().find("secure"), std::string::npos);
}

/// @brief address joins host and port.
TEST(ConfigAddress, FormatsHostPort) {
    synnax::Config cfg;
    cfg.host = "node1";
    cfg.port = 9091;
    EXPECT_EQ(cfg.address(), "node1:9091");
}

/// @brief a middleware that counts how many times it runs.
class CountingMiddleware final : public freighter::PassthroughMiddleware {
public:
    int calls = 0;

    std::pair<freighter::Context, x::errors::Error>
    operator()(freighter::Context context, freighter::Next &next) override {
        this->calls++;
        return next(context);
    }
};

/// @brief the connectivity check skips client middleware so it can probe a Core before
/// authenticating.
TEST(TransportMiddleware, ConnectivityCheckSkipsMiddleware) {
    synnax::details::Transport t(
        1,
        "localhost",
        std::make_shared<freighter::grpc::Pool>(),
        std::make_shared<synnax::connection::Versions>(synnax::version::get())
    );
    auto mw = std::make_shared<CountingMiddleware>();
    t.use(mw);
    grpc::connectivity::CheckRequest req;
    const auto err = t.connectivity_check->send("/connectivity/check", req).second;
    EXPECT_TRUE(err.matches(freighter::UNREACHABLE));
    EXPECT_EQ(mw->calls, 0);
}

/// @brief every other client runs middleware.
TEST(TransportMiddleware, OtherClientsRunMiddleware) {
    synnax::details::Transport t(
        1,
        "localhost",
        std::make_shared<freighter::grpc::Pool>(),
        std::make_shared<synnax::connection::Versions>(synnax::version::get())
    );
    auto mw = std::make_shared<CountingMiddleware>();
    t.use(mw);
    grpc::channel::RetrieveRequest req;
    const auto err = t.chan_retrieve->send("/channel/retrieve", req).second;
    EXPECT_TRUE(err.matches(freighter::UNREACHABLE));
    EXPECT_EQ(mw->calls, 1);
}

/// @brief middleware runs once per call, so repeated requests each pass
/// through it.
TEST(TransportMiddleware, MiddlewareRunsPerCall) {
    synnax::details::Transport t(
        1,
        "localhost",
        std::make_shared<freighter::grpc::Pool>(),
        std::make_shared<synnax::connection::Versions>(synnax::version::get())
    );
    auto mw = std::make_shared<CountingMiddleware>();
    t.use(mw);
    grpc::channel::RetrieveRequest req;
    (void) t.chan_retrieve->send("/channel/retrieve", req);
    (void) t.chan_retrieve->send("/channel/retrieve", req);
    grpc::connectivity::CheckRequest check_req;
    (void) t.connectivity_check->send("/connectivity/check", check_req);
    EXPECT_EQ(mw->calls, 2);
}

/// @brief the full client probes connectivity against an unreachable Core without
/// needing credentials, mirroring the login flow.
TEST(SynnaxConnectivity, ProbeFailsAgainstUnreachableCore) {
    synnax::Config cfg;
    cfg.port = 1;
    cfg.username = "";
    cfg.password = "";
    const synnax::Synnax client(cfg);
    const auto state = client.connectivity->check();
    EXPECT_EQ(state.status, synnax::connection::Status::FAILED);
    EXPECT_TRUE(state.error.matches(freighter::UNREACHABLE));
    EXPECT_FALSE(state.message.empty());
}

namespace {
/// @brief answers each check with the channel retrieve as the only replayable route.
class CheckService final : public grpc::connectivity::ConnectivityService::Service {
public:
    grpc::Status Exec(
        grpc::ServerContext *,
        const grpc::connectivity::CheckRequest *,
        grpc::connectivity::CheckResponse *res
    ) override {
        res->set_node_version(synnax::version::get());
        res->set_node_time(x::telem::Timestamp::now().nanoseconds());
        res->set_replayable_hash("hash");
        res->add_replayable_routes()->set_path("/channel/retrieve");
        return grpc::Status::OK;
    }
};

/// @brief opens a session for every login.
class LoginService final : public grpc::auth::AuthSessionCreateService::Service {
public:
    grpc::Status Exec(
        grpc::ServerContext *,
        const grpc::auth::SessionCreateRequest *,
        grpc::auth::SessionCreateResponse *res
    ) override {
        res->set_token("token");
        res->mutable_session()->set_key("3f3a1b0e-7c2e-4a8f-9d6b-2a1c5e8f0b41");
        res->mutable_session()->set_credential("8c1d2e4f-5a6b-4c7d-8e9f-0a1b2c3d4e5f");
        return grpc::Status::OK;
    }
};

/// @brief fails every request as a Core that the client cannot reach.
class UnavailableService final : public grpc::channel::ChannelRetrieveService::Service {
public:
    std::atomic<std::uint32_t> requests = 0;

    grpc::Status Exec(
        grpc::ServerContext *,
        const grpc::channel::RetrieveRequest *,
        api::channel::pb::RetrieveResponse *
    ) override {
        ++this->requests;
        return {grpc::StatusCode::UNAVAILABLE, "unavailable"};
    }
};

/// @brief retrieves a channel with cfg from a Core that fails each retrieve as
/// unreachable.
/// @returns the number of times the client sent the retrieve.
std::uint32_t sends_with(synnax::Config cfg) {
    CheckService checks;
    LoginService logins;
    UnavailableService channels;
    int port = 0;
    grpc::ServerBuilder builder;
    builder.AddListeningPort("127.0.0.1:0", grpc::InsecureServerCredentials(), &port);
    builder.RegisterService(&checks);
    builder.RegisterService(&logins);
    builder.RegisterService(&channels);
    const auto server = builder.BuildAndStart();
    cfg.host = "127.0.0.1";
    cfg.port = static_cast<std::uint16_t>(port);
    cfg.secure = false;
    const synnax::Synnax client(cfg);
    const auto err = client.channels.retrieve("pressure").second;
    EXPECT_TRUE(err.matches(freighter::UNREACHABLE)) << err;
    return channels.requests;
}
}

/// @brief it should send a request that cannot reach the Core again max_retries times.
TEST(SynnaxReplay, MaxRetriesSetsResends) {
    EXPECT_EQ(sends_with({.max_retries = 0}), 1);
    EXPECT_EQ(sends_with({.max_retries = 1}), 2);
}

/// @brief it should send a request again three times by default.
TEST(SynnaxReplay, DefaultResends) {
    EXPECT_EQ(sends_with({}), 4);
}

/// @brief it should keep the largest max_retries as a limit that the breaker can hold.
TEST(SynnaxReplay, LargestMaxRetries) {
    constexpr auto largest = std::numeric_limits<std::uint32_t>::max();
    EXPECT_EQ(
        synnax::replay_breaker(largest).max_retries,
        std::numeric_limits<int>::max()
    );
}

namespace {
const std::string CA_CERT_PATH = "freighter/cpp/grpc/testutil/test_ca_cert.pem";
/// A leaf certificate signed by the CA at CA_CERT_PATH.
const std::string LEAF_CERT_PATH = "freighter/cpp/grpc/testutil/test_leaf_cert.pem";
const std::string LEAF_KEY_PATH = "freighter/cpp/grpc/testutil/test_leaf_key.pem";

/// @brief serves the Freighter test service over TLS with a certificate that the test
/// CA signs.
class ConfigTLS : public ::testing::Test {
protected:
    const freighter::grpc::testutil::Server server{
        freighter::grpc::testutil::tls_credentials(LEAF_CERT_PATH, LEAF_KEY_PATH)
    };

    void SetUp() override {
        x::env::unset("SYNNAX_CLIENT_CA_CERT");
        x::env::unset("SYNNAX_CA_CERT");
    }

    /// @brief sends one request to the TLS server through the pool for cfg.
    [[nodiscard]] std::pair<test::Message, x::errors::Error>
    send(const synnax::Config &cfg) const {
        auto client = freighter::grpc::
            UnaryClient<test::Message, test::Message, test::UnaryMessageService>(
                synnax::details::new_pool(cfg),
                this->server.target
            );
        test::Message req;
        req.set_payload("ping");
        return client.send("", req);
    }
};
}

/// @brief it should turn TLS on for a CA certificate with secure unset.
TEST_F(ConfigTLS, CACertAloneUsesTLS) {
    synnax::Config cfg;
    cfg.ca_cert = CA_CERT_PATH;
    const auto tls = ASSERT_NIL_P(cfg.tls());
    EXPECT_TRUE(tls.enabled);
    EXPECT_EQ(tls.ca_cert, CA_CERT_PATH);
    const auto res = ASSERT_NIL_P(send(cfg));
    EXPECT_EQ(res.payload(), "Read request: ping");
}

/// @brief it should use TLS for a CA certificate with secure true.
TEST_F(ConfigTLS, CACertWithSecureUsesTLS) {
    synnax::Config cfg;
    cfg.secure = true;
    cfg.ca_cert = CA_CERT_PATH;
    const auto res = ASSERT_NIL_P(send(cfg));
    EXPECT_EQ(res.payload(), "Read request: ping");
}

/// @brief it should fail every call for a CA certificate with secure false.
TEST_F(ConfigTLS, CACertWithSecureFalseIsError) {
    synnax::Config cfg;
    cfg.secure = false;
    cfg.ca_cert = CA_CERT_PATH;
    ASSERT_OCCURRED_AS_P(cfg.tls(), x::errors::VALIDATION);
    ASSERT_OCCURRED_AS_P(send(cfg), x::errors::VALIDATION);
}

/// @brief it should read SYNNAX_CLIENT_CA_CERT when secure and ca_cert are unset.
TEST_F(ConfigTLS, CACertFromEnvironmentUsesTLS) {
    x::env::set("SYNNAX_CLIENT_CA_CERT", CA_CERT_PATH);
    x::defer::defer unset_env([] { x::env::unset("SYNNAX_CLIENT_CA_CERT"); });
    const synnax::Config cfg;
    const auto res = ASSERT_NIL_P(send(cfg));
    EXPECT_EQ(res.payload(), "Read request: ping");
}

/// @brief it should read the deprecated SYNNAX_CA_CERT when it is set alone.
TEST_F(ConfigTLS, DeprecatedCACertFromEnvironmentUsesTLS) {
    x::env::set("SYNNAX_CA_CERT", CA_CERT_PATH);
    x::defer::defer unset_env([] { x::env::unset("SYNNAX_CA_CERT"); });
    const synnax::Config cfg;
    const auto res = ASSERT_NIL_P(send(cfg));
    EXPECT_EQ(res.payload(), "Read request: ping");
}

/// @brief it should ignore SYNNAX_CA_CERT when SYNNAX_CLIENT_CA_CERT is set.
TEST_F(ConfigTLS, ClientCACertOverridesDeprecatedCACert) {
    x::env::set("SYNNAX_CLIENT_CA_CERT", CA_CERT_PATH);
    x::env::set("SYNNAX_CA_CERT", "ca.crt");
    x::defer::defer unset_env([] {
        x::env::unset("SYNNAX_CLIENT_CA_CERT");
        x::env::unset("SYNNAX_CA_CERT");
    });
    EXPECT_EQ(synnax::env_ca_cert(), CA_CERT_PATH);
    const auto res = ASSERT_NIL_P(send(synnax::Config{}));
    EXPECT_EQ(res.payload(), "Read request: ping");
}

/// @brief it should read SYNNAX_CA_CERT when SYNNAX_CLIENT_CA_CERT is empty, because
/// Windows cannot tell an empty variable from an unset one.
TEST_F(ConfigTLS, EmptyClientCACertFallsBackToDeprecatedCACert) {
    x::env::set("SYNNAX_CLIENT_CA_CERT", "");
    x::env::set("SYNNAX_CA_CERT", CA_CERT_PATH);
    x::defer::defer unset_env([] {
        x::env::unset("SYNNAX_CLIENT_CA_CERT");
        x::env::unset("SYNNAX_CA_CERT");
    });
    EXPECT_EQ(synnax::env_ca_cert(), CA_CERT_PATH);
}

namespace {
/// @brief counts the log lines that contain a substring while in scope.
class CountSink final : public absl::LogSink {
    std::string substr;
    std::mutex mu;
    int matches = 0;

public:
    explicit CountSink(std::string substr): substr(std::move(substr)) {
        absl::AddLogSink(this);
    }

    ~CountSink() override { absl::RemoveLogSink(this); }

    void Send(const absl::LogEntry &entry) override {
        std::lock_guard lock(this->mu);
        if (entry.text_message().contains(this->substr)) this->matches++;
    }

    [[nodiscard]] int count() {
        std::lock_guard lock(this->mu);
        return this->matches;
    }
};
}

/// @brief it should log the SYNNAX_CA_CERT warning at most once per process. Other
/// tests in this binary can log it first, so the count can be zero.
TEST_F(ConfigTLS, DeprecatedCACertWarnsOnce) {
    x::env::set("SYNNAX_CA_CERT", CA_CERT_PATH);
    x::defer::defer unset_env([] { x::env::unset("SYNNAX_CA_CERT"); });
    CountSink sink("SYNNAX_CA_CERT is deprecated");
    for (int i = 0; i < 3; i++)
        EXPECT_EQ(synnax::env_ca_cert(), CA_CERT_PATH);
    EXPECT_LE(sink.count(), 1);
}

/// @brief it should resolve TLS from the fields alone, without the environment.
TEST(ConfigTLSPure, IgnoresEnvironment) {
    x::env::set("SYNNAX_CLIENT_CA_CERT", "/etc/synnax/ca.pem");
    x::defer::defer unset_env([] { x::env::unset("SYNNAX_CLIENT_CA_CERT"); });
    const synnax::Config cfg;
    const auto tls = ASSERT_NIL_P(cfg.tls());
    EXPECT_FALSE(tls.enabled);
}

/// @brief it should take the CA certificate from the environment only when neither
/// secure nor ca_cert is set.
TEST(ConfigOverrideTLSDefault, AppliesOnlyWhenPairIsUnset) {
    x::env::set("SYNNAX_CLIENT_CA_CERT", "/etc/synnax/env.pem");
    x::defer::defer unset_env([] { x::env::unset("SYNNAX_CLIENT_CA_CERT"); });
    synnax::Config unset;
    unset.override_tls_default();
    EXPECT_EQ(unset.ca_cert, "/etc/synnax/env.pem");
    synnax::Config secure;
    secure.secure = false;
    secure.override_tls_default();
    EXPECT_EQ(secure.ca_cert, "");
    synnax::Config ca;
    ca.ca_cert = "/etc/synnax/ca.pem";
    ca.override_tls_default();
    EXPECT_EQ(ca.ca_cert, "/etc/synnax/ca.pem");
}

/// @brief it should ignore SYNNAX_CLIENT_CA_CERT when the config sets secure.
TEST_F(ConfigTLS, SecureFromConfigIgnoresEnvironmentCACert) {
    x::env::set("SYNNAX_CLIENT_CA_CERT", CA_CERT_PATH);
    x::defer::defer unset_env([] { x::env::unset("SYNNAX_CLIENT_CA_CERT"); });
    synnax::Config cfg;
    cfg.secure = false;
    const auto tls = ASSERT_NIL_P(cfg.tls());
    EXPECT_FALSE(tls.enabled);
    ASSERT_OCCURRED_AS_P(send(cfg), freighter::UNREACHABLE);
}

/// @brief it should fail every call when the CA certificate does not exist.
TEST_F(ConfigTLS, MissingCACertIsError) {
    synnax::Config cfg;
    cfg.ca_cert = "freighter/cpp/grpc/testutil/missing.pem";
    ASSERT_OCCURRED_AS_P(send(cfg), x::fs::NOT_FOUND);
}

/// @brief it should connect without TLS when no CA certificate is set.
TEST_F(ConfigTLS, NoCACertIsPlaintext) {
    const synnax::Config cfg;
    ASSERT_OCCURRED_AS_P(send(cfg), freighter::UNREACHABLE);
}

/// @brief a middleware that fails every call with REFUSED.
class Refuser final : public freighter::Middleware {
public:
    const x::errors::Error REFUSED{"test.refused", "refused"};

    std::pair<freighter::Context, x::errors::Error>
    operator()(freighter::Context context, freighter::Next &) override {
        return {context, this->REFUSED};
    }
};

/// @brief it should run the given middleware before it logs in, so a middleware can
/// fail a call without reaching a Core.
TEST(SynnaxMiddleware, RunsBeforeLogin) {
    const auto refuser = std::make_shared<Refuser>();
    synnax::Config cfg;
    cfg.port = 1;
    const synnax::Synnax client(cfg, {refuser});
    ASSERT_OCCURRED_AS_P(client.channels.retrieve("missing"), refuser->REFUSED);
}
