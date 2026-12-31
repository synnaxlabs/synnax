// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstddef>
#include <cstring>
#include <memory>
#include <string>
#include <vector>

#include "google/protobuf/empty.pb.h"
#include "gtest/gtest.h"
#include <grpcpp/client_context.h>
#include <grpcpp/create_channel.h>
#include <grpcpp/security/credentials.h>
#include <grpcpp/server.h>
#include <grpcpp/server_builder.h>
#include <grpcpp/server_context.h>

#include "client/clib/internal.h"
#include "client/clib/synnax.h"
#include "client/clib/testutil/testutil.h"
#include "client/cpp/auth/auth.h"
#include "client/cpp/testutil/testutil.h"
#include "freighter/cpp/freighter.h"
#include "freighter/cpp/grpc/testutil/server.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/env/env.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/testutil/testutil.h"

#include "core/pkg/transport/grpc/auth/auth.grpc.pb.h"
#include "core/pkg/transport/grpc/connectivity/connectivity.grpc.pb.h"

namespace synnax::clib {
/// @brief it should keep the SynnaxError byte layout the LabVIEW Array Data Pointer
/// parse depends on: 644 bytes, code at 0, type at 4, message at 132.
TEST(ClibError, testSynnaxErrorLayoutMatchesLabVIEWContract) {
    EXPECT_EQ(sizeof(SynnaxError), 644u);
    EXPECT_EQ(offsetof(SynnaxError, code), 0u);
    EXPECT_EQ(offsetof(SynnaxError, type), 4u);
    EXPECT_EQ(offsetof(SynnaxError, message), 132u);
}

/// @brief it should split a '\n'-delimited string into its tokens.
TEST(ClibInternal, testSplitNewlinesSplitsTokens) {
    const std::vector<std::string> expected = {"a", "b", "c"};
    EXPECT_EQ(split_newlines("a\nb\nc"), expected);
}

/// @brief it should return a single token when there is no delimiter.
TEST(ClibInternal, testSplitNewlinesSingleToken) {
    const std::vector<std::string> expected = {"abc"};
    EXPECT_EQ(split_newlines("abc"), expected);
}

/// @brief it should return an empty vector for an empty or null string.
TEST(ClibInternal, testSplitNewlinesEmptyAndNull) {
    EXPECT_TRUE(split_newlines("").empty());
    EXPECT_TRUE(split_newlines(nullptr).empty());
}

/// @brief it should preserve empty tokens between consecutive delimiters.
TEST(ClibInternal, testSplitNewlinesPreservesEmptyTokens) {
    const std::vector<std::string> expected = {"a", "", "b"};
    EXPECT_EQ(split_newlines("a\n\nb"), expected);
}

/// @brief it should return a non-empty version string.
TEST(ClibClient, testReturnsNonEmptyVersion) {
    const char *version = synnax_client_version();
    ASSERT_NE(version, nullptr);
    EXPECT_GT(std::strlen(version), 0u);
}

/// @brief it should return the interface version of the header.
TEST(ClibClient, ReturnsInterfaceVersionOfHeader) {
    EXPECT_EQ(synnax_interface_version(), SYNNAX_INTERFACE_VERSION);
}

/// @brief it should safely ignore a free of null options.
TEST(ClibOptions, FreeOnNullIsSafe) {
    synnax_options_free(nullptr);
}

/// @brief it should reject a setter call on null options.
TEST(ClibOptions, SetOnNullOptionsReturnsValidationError) {
    SynnaxError err;
    const int32_t code = synnax_options_set_host(nullptr, "localhost", &err);
    EXPECT_EQ(code, SYNNAX_CODE_VALIDATION);
    EXPECT_EQ(err.code, code);
    EXPECT_STREQ(err.type, "sy.validation");
}

/// @brief it should reject a port outside 1 to 65535.
TEST(ClibOptions, SetPortOutOfRangeReturnsValidationError) {
    const auto options = new_options();
    for (const int32_t port: {0, -1, 65536}) {
        SynnaxError err;
        EXPECT_EQ(
            synnax_options_set_port(options.get(), port, &err),
            SYNNAX_CODE_VALIDATION
        );
        EXPECT_STREQ(err.type, "sy.validation");
    }
    SynnaxError err;
    EXPECT_EQ(synnax_options_set_port(options.get(), 65535, &err), OK);
    EXPECT_EQ(err.code, OK);
}

/// @brief it should reject an empty host.
TEST(ClibOptions, SetEmptyHostReturnsValidationError) {
    const auto options = new_options();
    SynnaxError err;
    EXPECT_EQ(synnax_options_set_host(options.get(), "", &err), SYNNAX_CODE_VALIDATION);
    EXPECT_STREQ(err.type, "sy.validation");
}

/// @brief it should reject a clock skew threshold of zero or less.
TEST(ClibOptions, SetNonPositiveClockSkewThresholdReturnsValidationError) {
    const auto options = new_options();
    for (const int64_t threshold: {int64_t{0}, int64_t{-1}}) {
        SynnaxError err;
        EXPECT_EQ(
            synnax_options_set_clock_skew_threshold(options.get(), threshold, &err),
            SYNNAX_CODE_VALIDATION
        );
        EXPECT_STREQ(err.type, "sy.validation");
    }
}

/// @brief it should reject a client open with null options.
TEST(ClibClient, OpenWithNullOptionsReturnsValidationError) {
    SynnaxError err;
    SynnaxClient *client = nullptr;
    const int32_t code = synnax_client_open(nullptr, &client, &err);
    EXPECT_EQ(code, SYNNAX_CODE_VALIDATION);
    EXPECT_EQ(client, nullptr);
    EXPECT_STREQ(err.type, "sy.validation");
}

/// @brief it should reject a client open with a null out_client pointer.
TEST(ClibClient, testOpenWithNullOutClientReturnsValidationError) {
    SynnaxError err;
    const int32_t code = synnax_client_open(new_options().get(), nullptr, &err);
    EXPECT_EQ(code, SYNNAX_CODE_VALIDATION);
    EXPECT_EQ(err.code, code);
    EXPECT_STREQ(err.type, "sy.validation");
}

/// @brief it should tolerate a null error pointer on a failing client open.
TEST(ClibClient, testOpenWithNullErrorDoesNotCrash) {
    EXPECT_NE(synnax_client_open(new_options().get(), nullptr, nullptr), OK);
}

/// @brief it should safely ignore a close on a null client.
TEST(ClibClient, testCloseClientOnNullIsSafe) {
    synnax_client_close(nullptr);
}

/// @brief it should connect to the local test cluster and return a handle.
TEST(ClibClient, testConnectsToLocalCluster) {
    SynnaxError err;
    SynnaxClient *client = nullptr;
    const int32_t code = synnax_client_open(new_test_options().get(), &client, &err);
    ASSERT_EQ(code, OK) << err.message;
    ASSERT_NE(client, nullptr);
    synnax_client_close(client);
}

/// @brief it should copy each string, so the caller may free its buffer at once.
TEST(ClibClient, OpensAfterCallerFreesStrings) {
    const auto options = new_test_options();
    auto password = std::make_unique<std::string>(test_client_config().password);
    ASSERT_EQ(
        synnax_options_set_password(options.get(), password->c_str(), nullptr),
        OK
    );
    password.reset();
    SynnaxError err;
    SynnaxClient *client = nullptr;
    ASSERT_EQ(synnax_client_open(options.get(), &client, &err), OK) << err.message;
    synnax_client_close(client);
}

/// @brief it should connect with an API key in place of a username and password.
TEST(ClibClient, ConnectsWithAPIKey) {
    auto admin = new_test_client();
    const auto created = ASSERT_NIL_P(admin.api_keys.create("clib"));
    const auto options = new_test_options();
    ASSERT_EQ(synnax_options_set_username(options.get(), nullptr, nullptr), OK);
    ASSERT_EQ(synnax_options_set_password(options.get(), nullptr, nullptr), OK);
    ASSERT_EQ(
        synnax_options_set_api_key(options.get(), created.token.c_str(), nullptr),
        OK
    );
    SynnaxError err;
    SynnaxClient *client = nullptr;
    const int32_t code = synnax_client_open(options.get(), &client, &err);
    ASSERT_EQ(code, OK) << err.message;
    ASSERT_NE(client, nullptr);
    synnax_client_close(client);
    ASSERT_NIL(admin.api_keys.del({created.key.key}));
}

/// @brief it should reject an API key given alongside a username and password.
TEST(ClibClient, OpenWithAPIKeyAndPasswordReturnsValidationError) {
    const auto options = new_test_options();
    ASSERT_EQ(synnax_options_set_api_key(options.get(), "syk_key", nullptr), OK);
    SynnaxError err;
    SynnaxClient *client = nullptr;
    const int32_t code = synnax_client_open(options.get(), &client, &err);
    EXPECT_EQ(code, SYNNAX_CODE_VALIDATION);
    EXPECT_EQ(client, nullptr);
    EXPECT_STREQ(err.type, "sy.validation");
}

/// @brief it should reject an open with no API key and no password before it reaches
/// for the Core. An open that tried port 1 would fail with a connection error.
TEST(ClibClient, OpenWithoutCredentialsReturnsValidationError) {
    for (const char *password: {static_cast<const char *>(nullptr), ""}) {
        const auto options = new_options();
        ASSERT_EQ(synnax_options_set_port(options.get(), 1, nullptr), OK);
        ASSERT_EQ(synnax_options_set_password(options.get(), password, nullptr), OK);
        SynnaxError err;
        SynnaxClient *client = nullptr;
        const int32_t code = synnax_client_open(options.get(), &client, &err);
        EXPECT_EQ(code, SYNNAX_CODE_VALIDATION);
        EXPECT_EQ(client, nullptr);
        EXPECT_STREQ(err.type, "sy.validation");
        EXPECT_STREQ(
            err.message,
            "No credentials were given. Give an API key or a username and password."
        );
    }
}

/// @brief it should report a connection error and leave out_client null (without
/// leaking) when the target cluster is unreachable.
TEST(ClibClient, testOpenAgainstUnreachableClusterReturnsError) {
    const auto options = new_options();
    ASSERT_EQ(synnax_options_set_port(options.get(), 59999, nullptr), OK);
    ASSERT_EQ(synnax_options_set_password(options.get(), "test-password", nullptr), OK);
    ASSERT_EQ(synnax_options_set_max_retries(options.get(), 1, nullptr), OK);
    SynnaxError err;
    SynnaxClient *client = nullptr;
    const int32_t code = synnax_client_open(options.get(), &client, &err);
    EXPECT_NE(code, OK);
    EXPECT_EQ(client, nullptr);
}

/// @brief it should fail with the login error when the password is wrong.
TEST(ClibClient, OpenWithWrongPasswordReturnsLoginError) {
    const auto options = new_test_options();
    ASSERT_EQ(synnax_options_set_password(options.get(), "wrong", nullptr), OK);
    SynnaxError err;
    SynnaxClient *client = nullptr;
    const int32_t code = synnax_client_open(options.get(), &client, &err);
    EXPECT_EQ(code, SYNNAX_CODE_ERROR);
    EXPECT_EQ(err.code, code);
    EXPECT_EQ(client, nullptr);
    EXPECT_EQ(err.type, auth::ERR_INVALID_CREDENTIALS.type());
    EXPECT_STRNE(err.message, "");
}

/// @brief it should fail with a login error when the API key is wrong.
TEST(ClibClient, OpenWithWrongAPIKeyReturnsLoginError) {
    const auto options = new_test_options();
    ASSERT_EQ(synnax_options_set_username(options.get(), nullptr, nullptr), OK);
    ASSERT_EQ(synnax_options_set_password(options.get(), nullptr, nullptr), OK);
    ASSERT_EQ(synnax_options_set_api_key(options.get(), "syk_wrong", nullptr), OK);
    SynnaxError err;
    SynnaxClient *client = nullptr;
    const int32_t code = synnax_client_open(options.get(), &client, &err);
    EXPECT_NE(code, OK);
    EXPECT_EQ(client, nullptr);
    EXPECT_EQ(err.type, auth::ERR_INVALID_CREDENTIALS.type());
}

/// @brief it should use TLS when insecure is unset, so it fails with the no_tls error
/// against a Core without TLS.
TEST(ClibClient, OpenUsesTLSByDefault) {
    const freighter::grpc::testutil::Server server;
    const auto options = new_options();
    ASSERT_EQ(synnax_options_set_host(options.get(), "127.0.0.1", nullptr), OK);
    ASSERT_EQ(synnax_options_set_port(options.get(), server.port, nullptr), OK);
    ASSERT_EQ(synnax_options_set_password(options.get(), "test-password", nullptr), OK);
    SynnaxError err;
    SynnaxClient *client = nullptr;
    EXPECT_NE(synnax_client_open(options.get(), &client, &err), OK);
    EXPECT_EQ(client, nullptr);
    EXPECT_STREQ(err.type, "freighter.unreachable.no_tls");
}

/// @brief it should read SYNNAX_CLIENT_INSECURE when neither insecure nor a CA
/// certificate is set, as the C++ client does.
TEST(ClibClient, OpenReadsInsecureFromEnvironment) {
    x::env::set("SYNNAX_CLIENT_INSECURE", "true");
    x::defer::defer unset_env([] { x::env::unset("SYNNAX_CLIENT_INSECURE"); });
    const auto cfg = test_client_config();
    const auto options = new_options();
    ASSERT_EQ(synnax_options_set_host(options.get(), cfg.host.c_str(), nullptr), OK);
    ASSERT_EQ(synnax_options_set_port(options.get(), cfg.port, nullptr), OK);
    ASSERT_EQ(
        synnax_options_set_username(options.get(), cfg.username.c_str(), nullptr),
        OK
    );
    ASSERT_EQ(
        synnax_options_set_password(options.get(), cfg.password.c_str(), nullptr),
        OK
    );
    SynnaxError err;
    SynnaxClient *client = nullptr;
    ASSERT_EQ(synnax_client_open(options.get(), &client, &err), OK) << err.message;
    ASSERT_NE(client, nullptr);
    synnax_client_close(client);
}

/// @brief it should reject a CA certificate given with TLS off.
TEST(ClibClient, OpenWithCACertAndNoTLSReturnsValidationError) {
    const auto options = new_options();
    ASSERT_EQ(synnax_options_set_password(options.get(), "test-password", nullptr), OK);
    ASSERT_EQ(synnax_options_set_insecure(options.get(), 1, nullptr), OK);
    ASSERT_EQ(
        synnax_options_set_ca_cert(options.get(), "/etc/synnax/ca.pem", nullptr),
        OK
    );
    SynnaxError err;
    SynnaxClient *client = nullptr;
    const int32_t code = synnax_client_open(options.get(), &client, &err);
    EXPECT_EQ(code, SYNNAX_CODE_VALIDATION);
    EXPECT_EQ(client, nullptr);
    EXPECT_EQ(err.type, x::errors::VALIDATION.type());
}

namespace {
const std::string CA_CERT_PATH = "freighter/cpp/grpc/testutil/test_ca_cert.pem";
/// A leaf certificate signed by the CA at CA_CERT_PATH.
const std::string LEAF_CERT_PATH = "freighter/cpp/grpc/testutil/test_leaf_cert.pem";
const std::string LEAF_KEY_PATH = "freighter/cpp/grpc/testutil/test_leaf_key.pem";

/// @brief forwards each call of one unary service to the Core of the test config.
template<typename S, typename RQ, typename RS>
class Forward final : public S::Service {
    std::unique_ptr<typename S::Stub> stub = S::NewStub(
        ::grpc::CreateChannel(
            test_client_config().address(),
            ::grpc::InsecureChannelCredentials()
        )
    );

    ::grpc::Status
    Exec(::grpc::ServerContext *server_ctx, const RQ *req, RS *res) override {
        ::grpc::ClientContext ctx;
        const auto &metadata = server_ctx->client_metadata();
        if (const auto it = metadata.find(auth::HEADER_KEY); it != metadata.end())
            ctx.AddMetadata(
                auth::HEADER_KEY,
                std::string(it->second.data(), it->second.size())
            );
        return this->stub->Exec(&ctx, *req, res);
    }
};

/// @brief serves the open and close of a client over TLS, with a certificate that only
/// the test CA signs, and forwards them to the Core of the test config.
class ClibTLS : public ::testing::Test {
    Forward<
        ::grpc::connectivity::ConnectivityService,
        ::grpc::connectivity::CheckRequest,
        ::grpc::connectivity::CheckResponse>
        check;
    Forward<
        ::grpc::auth::AuthSessionCreateService,
        ::grpc::auth::SessionCreateRequest,
        ::grpc::auth::SessionCreateResponse>
        log_in;
    Forward<
        ::grpc::auth::AuthSessionDeleteService,
        ::grpc::auth::SessionDeleteRequest,
        google::protobuf::Empty>
        log_out;
    int port = 0;
    std::unique_ptr<::grpc::Server> server;

protected:
    void SetUp() override {
        ::grpc::ServerBuilder builder;
        builder.AddListeningPort(
            "127.0.0.1:0",
            freighter::grpc::testutil::tls_credentials(LEAF_CERT_PATH, LEAF_KEY_PATH),
            &this->port
        );
        builder.RegisterService(&this->check);
        builder.RegisterService(&this->log_in);
        builder.RegisterService(&this->log_out);
        this->server = builder.BuildAndStart();
        ASSERT_NE(this->server, nullptr);
    }

    void TearDown() override {
        if (this->server != nullptr) this->server->Shutdown();
    }

    /// @brief opens a client with TLS and the given CA certificate.
    int32_t open(const char *ca_cert, SynnaxClient **client, SynnaxError *err) const {
        const auto options = new_test_options();
        EXPECT_EQ(synnax_options_set_host(options.get(), "127.0.0.1", nullptr), OK);
        EXPECT_EQ(synnax_options_set_port(options.get(), this->port, nullptr), OK);
        EXPECT_EQ(synnax_options_set_insecure(options.get(), 0, nullptr), OK);
        EXPECT_EQ(synnax_options_set_ca_cert(options.get(), ca_cert, nullptr), OK);
        return synnax_client_open(options.get(), client, err);
    }
};
}

/// @brief it should connect and log in to a Core whose private CA is given.
TEST_F(ClibTLS, ConnectsWithPrivateCA) {
    SynnaxError err;
    SynnaxClient *client = nullptr;
    ASSERT_EQ(open(CA_CERT_PATH.c_str(), &client, &err), OK) << err.message;
    ASSERT_NE(client, nullptr);
    synnax_client_close(client);
}

/// @brief it should use the system trust store, which does not hold the private CA,
/// when the CA certificate is null or empty.
TEST_F(ClibTLS, RefusesPrivateCAWithDefaultTrust) {
    for (const char *ca_cert: {static_cast<const char *>(nullptr), ""}) {
        SynnaxError err;
        SynnaxClient *client = nullptr;
        EXPECT_NE(open(ca_cert, &client, &err), OK);
        EXPECT_EQ(client, nullptr);
        EXPECT_EQ(err.type, freighter::UNREACHABLE.type());
    }
}
}
