// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <filesystem>
#include <fstream>
#include <string>
#include <utility>
#include <vector>

#include "grpc/grpc_security_constants.h"
#include "grpcpp/security/auth_context.h"
#include "gtest/gtest.h"

#include "freighter/cpp/freighter.h"
#include "freighter/cpp/grpc/grpc.h"
#include "freighter/cpp/grpc/testutil/freighter/cpp/grpc/testutil/service.grpc.pb.h"
#include "freighter/cpp/grpc/testutil/server.h"
#include "x/cpp/env/env.h"
#include "x/cpp/testutil/testutil.h"

namespace freighter::grpc {
using RQ = test::Message;
using RS = test::Message;
using UNARY_RPC = test::UnaryMessageService;

/// A self-signed certificate that is its own CA.
const std::string CERT_PATH = "freighter/cpp/grpc/testutil/test_cert.pem";
const std::string KEY_PATH = "freighter/cpp/grpc/testutil/test_key.pem";
/// A leaf certificate signed by test_ca_cert.pem.
const std::string LEAF_CERT_PATH = "freighter/cpp/grpc/testutil/test_leaf_cert.pem";
const std::string LEAF_KEY_PATH = "freighter/cpp/grpc/testutil/test_leaf_key.pem";
const std::string CA_CERT_PATH = "freighter/cpp/grpc/testutil/test_ca_cert.pem";
/// The certificates of a Core whose CA a new one replaces. Both CAs have the same name.
const std::string OLD_CA_CERT_PATH = "freighter/cpp/grpc/testutil/test_old_ca_cert.pem";
const std::string NEW_CA_CERT_PATH = "freighter/cpp/grpc/testutil/test_new_ca_cert.pem";
const std::string BOTH_CAS_CERT_PATH = "freighter/cpp/grpc/testutil/"
                                       "test_both_cas_cert.pem";
/// A leaf, then the CA that signed it.
const std::string OLD_CA_CHAIN_CERT_PATH = "freighter/cpp/grpc/testutil/"
                                           "test_old_ca_chain_cert.pem";
const std::string NEW_CA_CHAIN_CERT_PATH = "freighter/cpp/grpc/testutil/"
                                           "test_new_ca_chain_cert.pem";
/// A leaf from the new CA, the key of the new CA signed by the old one, the old CA, and
/// the new CA.
const std::string CROSS_SIGNED_CHAIN_CERT_PATH = "freighter/cpp/grpc/testutil/"
                                                 "test_cross_signed_chain_cert.pem";
/// The key of the leaf in each of the three chains.
const std::string REPLACED_CA_LEAF_KEY_PATH = "freighter/cpp/grpc/testutil/"
                                              "test_replaced_ca_leaf_key.pem";
/// ML-DSA-65 certificates, made with Go's crypto/x509 as the Core makes them.
const std::string ML_DSA_CA_CERT_PATH = "freighter/cpp/grpc/testutil/"
                                        "test_ml_dsa_ca_cert.pem";
const std::string RSA_CA_CERT_PATH = "freighter/cpp/grpc/testutil/test_rsa_ca_cert.pem";
const std::string ML_DSA_LEAF_CERT_PATH = "freighter/cpp/grpc/testutil/"
                                          "test_ml_dsa_leaf_cert.pem";
const std::string ML_DSA_LEAF_KEY_PATH = "freighter/cpp/grpc/testutil/"
                                         "test_ml_dsa_leaf_key.pem";
const std::string ML_DSA_SIGNED_RSA_LEAF_CERT_PATH = "freighter/cpp/grpc/testutil/"
                                                     "test_ml_dsa_signed_rsa_leaf_cert"
                                                     ".pem";
const std::string ML_DSA_SIGNED_RSA_LEAF_KEY_PATH = "freighter/cpp/grpc/testutil/"
                                                    "test_ml_dsa_signed_rsa_leaf_key"
                                                    ".pem";
const std::string RSA_SIGNED_ML_DSA_LEAF_CERT_PATH = "freighter/cpp/grpc/testutil/"
                                                     "test_rsa_signed_ml_dsa_leaf_cert"
                                                     ".pem";
const std::string RSA_SIGNED_ML_DSA_LEAF_KEY_PATH = "freighter/cpp/grpc/testutil/"
                                                    "test_rsa_signed_ml_dsa_leaf_key"
                                                    ".pem";

/// A self-signed certificate whose common name is a UTF8String that holds invalid
/// UTF-8, made with Go's crypto/x509.
const std::string INVALID_UTF8_CERT_PATH = "freighter/cpp/grpc/testutil/"
                                           "test_invalid_utf8_cert.pem";

test::Message message() {
    test::Message m;
    m.set_payload("Sending to Server");
    return m;
}

const std::string EXPECTED = "Read request: Sending to Server";

/// @brief sends one request to target over a pool with the given credentials.
std::pair<RS, x::errors::Error> send_with(
    const std::shared_ptr<::grpc::ChannelCredentials> &creds,
    const std::string &target
) {
    const auto pool = std::make_shared<Pool>(creds);
    auto client = UnaryClient<RQ, RS, UNARY_RPC>(pool, target);
    auto req = message();
    return client.send("", req);
}

/// @brief sends one request to target over a secure pool that trusts the given PEM
/// file.
std::pair<RS, x::errors::Error>
send_trusting(const std::string &ca_cert, const std::string &target) {
    const auto creds = ASSERT_NIL_P(ssl_credentials(ca_cert));
    return send_with(creds, target);
}

/// @brief a secure pool completes a request against a TLS server whose self-signed
/// certificate is the trust anchor.
TEST(testTLS, secureClientReachesTLSServer) {
    const testutil::Server server(testutil::tls_credentials(CERT_PATH, KEY_PATH));
    const auto res = ASSERT_NIL_P(send_trusting(CERT_PATH, server.target));
    ASSERT_EQ(res.payload(), EXPECTED);
}

/// @brief the auth context property that holds the TLS version. gRPC gives it no
/// public name.
const std::string TLS_VERSION_PROPERTY = "ssl_tls_version";

/// @brief returns the first value of the property name in ctx, or an empty string.
std::string auth_property(const ::grpc::AuthContext &ctx, const std::string &name) {
    const auto values = ctx.FindPropertyValues(name);
    if (values.empty()) return "";
    return {values.front().data(), values.front().size()};
}

/// @brief sends one request to server over a secure pool that trusts CERT_PATH, and
/// returns the auth context of the call.
std::shared_ptr<const ::grpc::AuthContext>
auth_context_of(const testutil::Server &server) {
    const auto creds = ASSERT_NIL_P(ssl_credentials(CERT_PATH));
    Pool pool(creds);
    const auto channel = ASSERT_NIL_P(pool.get_channel(x::url::URL(server.target)));
    const auto stub = UNARY_RPC::NewStub(channel);
    ::grpc::ClientContext ctx;
    RS res;
    const auto status = stub->Exec(&ctx, message(), &res);
    EXPECT_TRUE(status.ok()) << status.error_message();
    return ctx.auth_context();
}

/// @brief it should agree on the hybrid post-quantum key exchange group
/// X25519MLKEM768 with a TLS 1.3 server that supports it.
TEST(testTLS, secureClientNegotiatesHybridPostQuantumKeyExchange) {
    const testutil::Server server(testutil::tls_credentials(CERT_PATH, KEY_PATH));
    const auto auth = auth_context_of(server);
    ASSERT_EQ(auth_property(*auth, TLS_VERSION_PROPERTY), "TLSv1.3");
    ASSERT_EQ(
        auth_property(*auth, GRPC_SSL_NEGOTIATED_KEY_EXCHANGE_GROUP_PROPERTY_NAME),
        "X25519MLKEM768"
    );
}

/// @brief it should agree on MLKEM1024 with a server that accepts only the ML-KEM-1024
/// group of CNSA 2.0, as a Core does with --key-exchange=cnsa2.
TEST(testTLS, secureClientNegotiatesMLKEM1024) {
    const testutil::Server server(
        testutil::tls_credentials(CERT_PATH, KEY_PATH, {GRPC_TLS_GROUP_MLKEM1024})
    );
    const auto auth = auth_context_of(server);
    ASSERT_EQ(auth_property(*auth, TLS_VERSION_PROPERTY), "TLSv1.3");
    ASSERT_EQ(
        auth_property(*auth, GRPC_SSL_NEGOTIATED_KEY_EXCHANGE_GROUP_PROPERTY_NAME),
        "MLKEM1024"
    );
}

/// @brief it should still agree on a classical group with a server that offers no
/// post-quantum group.
TEST(testTLS, secureClientNegotiatesClassicalKeyExchange) {
    const testutil::Server server(
        testutil::tls_credentials(CERT_PATH, KEY_PATH, {GRPC_TLS_GROUP_SECP256R1})
    );
    const auto auth = auth_context_of(server);
    ASSERT_EQ(
        auth_property(*auth, GRPC_SSL_NEGOTIATED_KEY_EXCHANGE_GROUP_PROPERTY_NAME),
        "prime256v1"
    );
}

/// @brief a secure pool trusts a leaf certificate directly, without its issuing CA.
TEST(testTLS, leafCertificateIsTrustAnchor) {
    const testutil::Server server(
        testutil::tls_credentials(LEAF_CERT_PATH, LEAF_KEY_PATH)
    );
    const auto res = ASSERT_NIL_P(send_trusting(LEAF_CERT_PATH, server.target));
    ASSERT_EQ(res.payload(), EXPECTED);
}

/// @brief a secure pool trusts a leaf certificate through its issuing CA.
TEST(testTLS, issuingCAIsTrustAnchor) {
    const testutil::Server server(
        testutil::tls_credentials(LEAF_CERT_PATH, LEAF_KEY_PATH)
    );
    const auto res = ASSERT_NIL_P(send_trusting(CA_CERT_PATH, server.target));
    ASSERT_EQ(res.payload(), EXPECTED);
}

/// @brief a secure pool rejects a server whose certificate chains to no trust anchor.
TEST(testTLS, unrelatedTrustAnchorRejectsServer) {
    const testutil::Server server(
        testutil::tls_credentials(LEAF_CERT_PATH, LEAF_KEY_PATH)
    );
    ASSERT_OCCURRED_AS_P(send_trusting(CERT_PATH, server.target), UNREACHABLE);
}

/// @brief it should accept a leaf from either CA of a trust file with two.
TEST(testTLS, eachCAOfOneFileIsTrustAnchor) {
    for (const auto &chain: {OLD_CA_CHAIN_CERT_PATH, NEW_CA_CHAIN_CERT_PATH}) {
        const testutil::Server server(
            testutil::tls_credentials(chain, REPLACED_CA_LEAF_KEY_PATH)
        );
        const auto res = ASSERT_NIL_P(send_trusting(BOTH_CAS_CERT_PATH, server.target));
        ASSERT_EQ(res.payload(), EXPECTED);
    }
}

/// @brief it should accept a cross-signed chain with only the old CA, and with only the
/// new one.
TEST(testTLS, crossSignedChainReachesEitherCA) {
    const testutil::Server server(
        testutil::tls_credentials(
            CROSS_SIGNED_CHAIN_CERT_PATH,
            REPLACED_CA_LEAF_KEY_PATH
        )
    );
    for (const auto &ca: {OLD_CA_CERT_PATH, NEW_CA_CERT_PATH}) {
        const auto res = ASSERT_NIL_P(send_trusting(ca, server.target));
        ASSERT_EQ(res.payload(), EXPECTED);
    }
}

/// @brief it should reject a new CA that the trusted one did not sign, although both
/// have the same name.
TEST(testTLS, newCAWithTheSameNameIsNotTrustAnchor) {
    const testutil::Server server(
        testutil::tls_credentials(NEW_CA_CHAIN_CERT_PATH, REPLACED_CA_LEAF_KEY_PATH)
    );
    ASSERT_OCCURRED_AS_P(send_trusting(OLD_CA_CERT_PATH, server.target), UNREACHABLE);
}

/// @brief a secure pool verifies a chain whose CA and leaf both use ML-DSA.
TEST(testTLS, mlDSAChainIsVerified) {
    const testutil::Server server(
        testutil::tls_credentials(ML_DSA_LEAF_CERT_PATH, ML_DSA_LEAF_KEY_PATH)
    );
    const auto res = ASSERT_NIL_P(send_trusting(ML_DSA_CA_CERT_PATH, server.target));
    ASSERT_EQ(res.payload(), EXPECTED);
}

/// @brief a secure pool verifies an RSA leaf that an ML-DSA CA signed.
TEST(testTLS, mlDSASignatureIsVerified) {
    const testutil::Server server(
        testutil::tls_credentials(
            ML_DSA_SIGNED_RSA_LEAF_CERT_PATH,
            ML_DSA_SIGNED_RSA_LEAF_KEY_PATH
        )
    );
    const auto res = ASSERT_NIL_P(send_trusting(ML_DSA_CA_CERT_PATH, server.target));
    ASSERT_EQ(res.payload(), EXPECTED);
}

/// @brief a secure pool verifies an ML-DSA leaf that an RSA CA signed.
TEST(testTLS, mlDSAKeyIsVerified) {
    const testutil::Server server(
        testutil::tls_credentials(
            RSA_SIGNED_ML_DSA_LEAF_CERT_PATH,
            RSA_SIGNED_ML_DSA_LEAF_KEY_PATH
        )
    );
    const auto res = ASSERT_NIL_P(send_trusting(RSA_CA_CERT_PATH, server.target));
    ASSERT_EQ(res.payload(), EXPECTED);
}

/// @brief a secure pool rejects an ML-DSA chain that reaches no trust anchor.
TEST(testTLS, unrelatedTrustAnchorRejectsMLDSAServer) {
    const testutil::Server server(
        testutil::tls_credentials(ML_DSA_LEAF_CERT_PATH, ML_DSA_LEAF_KEY_PATH)
    );
    ASSERT_OCCURRED_AS_P(send_trusting(RSA_CA_CERT_PATH, server.target), UNREACHABLE);
}

/// @brief a plaintext pool cannot reach a TLS server.
TEST(testTLS, insecureClientFailsAgainstTLSServer) {
    const testutil::Server server(testutil::tls_credentials(CERT_PATH, KEY_PATH));
    ASSERT_OCCURRED_AS_P(
        send_with(::grpc::InsecureChannelCredentials(), server.target),
        UNREACHABLE
    );
}

/// @brief a secure pool fails against a plaintext server with NO_TLS.
TEST(testTLS, secureClientFailsAgainstPlaintextServer) {
    const testutil::Server server;
    const auto creds = ASSERT_NIL_P(ssl_credentials(CERT_PATH));
    const auto err = send_with(creds, server.target).second;
    ASSERT_OCCURRED_AS(err, NO_TLS);
    ASSERT_OCCURRED_AS(err, UNREACHABLE);
}

/// @brief with no CA, the credentials trust the file that the gRPC variable names.
TEST(testTLS, rootsFileVariableIsTrustAnchor) {
    const testutil::Server server(testutil::tls_credentials(CERT_PATH, KEY_PATH));
    x::env::set(priv::ROOTS_FILE_ENV, CERT_PATH);
    const auto creds = ASSERT_NIL_P(ssl_credentials(""));
    x::env::unset(priv::ROOTS_FILE_ENV);
    const auto res = ASSERT_NIL_P(send_with(creds, server.target));
    ASSERT_EQ(res.payload(), EXPECTED);
}

/// @brief the CA argument wins over the file that the gRPC variable names.
TEST(testTLS, caCertWinsOverRootsFileVariable) {
    const testutil::Server server(
        testutil::tls_credentials(LEAF_CERT_PATH, LEAF_KEY_PATH)
    );
    x::env::set(priv::ROOTS_FILE_ENV, CERT_PATH);
    const auto creds = ASSERT_NIL_P(ssl_credentials(CA_CERT_PATH));
    x::env::unset(priv::ROOTS_FILE_ENV);
    const auto res = ASSERT_NIL_P(send_with(creds, server.target));
    ASSERT_EQ(res.payload(), EXPECTED);
}

/// @brief it should return the error of a file that the gRPC variable names and that is
/// too large, not use the system trust store.
TEST(testTLS, unreadableRootsFileVariableIsError) {
    const auto path = (std::filesystem::temp_directory_path() / "large.pem").string();
    std::ofstream(path) << 'a';
    std::filesystem::resize_file(path, x::fs::MAX_READ_SIZE + 1);
    x::env::set(priv::ROOTS_FILE_ENV, path);
    auto res = ssl_credentials("");
    x::env::unset(priv::ROOTS_FILE_ENV);
    std::filesystem::remove(path);
    EXPECT_EQ(ASSERT_OCCURRED_AS_P(std::move(res), x::fs::READ_ERROR), nullptr);
}

/// @brief it should use the system trust store when the gRPC variable names a file that
/// does not exist.
TEST(testTLS, missingRootsFileVariableIsNotAnError) {
    x::env::set(priv::ROOTS_FILE_ENV, "freighter/cpp/grpc/testutil/missing.pem");
    auto res = ssl_credentials("");
    x::env::unset(priv::ROOTS_FILE_ENV);
    EXPECT_NE(ASSERT_NIL_P(std::move(res)), nullptr);
}

/// @brief a CA file that does not exist is an error.
TEST(testTLS, missingCACertIsError) {
    ASSERT_OCCURRED_AS_P(
        ssl_credentials("freighter/cpp/grpc/testutil/missing.pem"),
        x::fs::NOT_FOUND
    );
}

/// @brief a CA file with no certificates is an error, not the system trust store.
TEST(testTLS, emptyCACertIsError) {
    const auto dir = std::filesystem::temp_directory_path();
    for (const auto &[name, contents]: std::vector<std::pair<std::string, std::string>>{
             {"empty.pem", ""},
             {"blank.pem", " \n\t\r\n"},
         }) {
        const auto path = (dir / name).string();
        std::ofstream(path) << contents;
        const auto [creds, err] = ssl_credentials(path);
        ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
        EXPECT_NE(err.data().find(path), std::string::npos);
        EXPECT_EQ(creds, nullptr);
    }
}

/// @brief it should return an error that names the cause when a trust anchor's name
/// holds invalid UTF-8.
TEST(testTLS, invalidUTF8NameInTrustAnchorIsError) {
    const auto [creds, err] = ssl_credentials(INVALID_UTF8_CERT_PATH);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_NE(err.data().find("invalid utf8string"), std::string::npos) << err.data();
    EXPECT_EQ(creds, nullptr);
}

/// @brief trust anchors that are not valid PEM are an error, from the CA file or from
/// the roots file variable.
TEST(testTLS, invalidTrustAnchorsAreError) {
    const auto path = (std::filesystem::temp_directory_path() / "invalid.pem").string();
    std::ofstream(path) << "not a certificate";
    const auto [creds, err] = ssl_credentials(path);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_NE(err.data().find(path), std::string::npos);
    EXPECT_EQ(creds, nullptr);
    x::env::set(priv::ROOTS_FILE_ENV, path);
    const auto [env_creds, env_err] = ssl_credentials("");
    x::env::unset(priv::ROOTS_FILE_ENV);
    ASSERT_OCCURRED_AS(env_err, x::errors::VALIDATION);
    EXPECT_NE(env_err.data().find(path), std::string::npos);
    EXPECT_EQ(env_creds, nullptr);
}

/// @brief a pool built from an error fails unary calls and streams with it.
TEST(testTLS, errorPoolFailsEveryCall) {
    const auto err = x::errors::Error(x::errors::VALIDATION, "no credentials");
    const auto pool = std::make_shared<Pool>(err);
    auto unary = UnaryClient<RQ, RS, UNARY_RPC>(pool, testutil::UNREACHABLE_TARGET);
    auto req = message();
    ASSERT_OCCURRED_AS_P(unary.send("", req), x::errors::VALIDATION);
    auto stream = StreamClient<RQ, RS, test::StreamMessageService>(
        pool,
        testutil::UNREACHABLE_TARGET
    );
    ASSERT_OCCURRED_AS_P(stream.stream(""), x::errors::VALIDATION);
    ASSERT_EQ(pool->size(), 0);
}
}
