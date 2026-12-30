// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <filesystem>
#include <memory>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"
#include "open62541/client.h"

#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"
#include "x/cpp/x509/testutil/testutil.h"

#include "driver/opcua/certificate/certificate.h"
#include "driver/opcua/certificate/store.h"
#include "driver/opcua/connection/connection.h"
#include "driver/opcua/errors/errors.h"
#include "driver/opcua/testutil/server.h"
#include "driver/opcua/testutil/testutil.h"

namespace driver::opcua::connection {
namespace {
const std::string LOG_PREFIX = "[test] ";

bool activated(UA_Client *client) {
    UA_SessionState session = UA_SESSIONSTATE_CLOSED;
    UA_SecureChannelState channel = UA_SECURECHANNELSTATE_CLOSED;
    UA_Client_getState(client, &channel, &session, nullptr);
    return session == UA_SESSIONSTATE_ACTIVATED;
}

std::string mismatch_message(
    const x::x509::Certificate &received,
    const x::x509::Certificate &trusted
) {
    return "The server presented the certificate " + received.thumbprint() +
           " instead of the trusted certificate " + trusted.thumbprint() +
           ". If the server certificate changed on purpose, trust the new one in the "
           "device's connection settings.";
}

class SecurityTest : public ::testing::Test {
protected:
    /// @brief the certificate that the server presents.
    static inline certificate::Identity server_id;
    /// @brief a certificate that no server presents.
    static inline certificate::Identity other_id;
    /// @brief the certificate that the client presents.
    static inline certificate::Identity client_id;

    /// @brief a Store directory with one Driver identity. Each test copies it, since
    /// making a key takes seconds on Windows.
    static inline std::filesystem::path store_dir;

    std::filesystem::path dir;
    std::unique_ptr<testutil::Server> server;

    static void SetUpTestSuite() {
        store_dir = std::filesystem::temp_directory_path() /
                    ("opcua-security-store-" + x::uuid::create().to_string());
        ASSERT_NIL_P(
            certificate::Store(certificate::StoreConfig{.dir = store_dir}).current()
        );
        server_id = ASSERT_NIL_P(testutil::create_server_identity());
        other_id = ASSERT_NIL_P(testutil::create_server_identity());
        client_id = ASSERT_NIL_P(
            certificate::create(
                "urn:synnax:test:client",
                "Synnax Test Client",
                "localhost",
                x::telem::DAY
            )
        );
    }

    static void TearDownTestSuite() { std::filesystem::remove_all(store_dir); }

    void SetUp() override {
        this->dir = std::filesystem::temp_directory_path() /
                    ("opcua-security-" + x::uuid::create().to_string());
        std::filesystem::copy(
            store_dir,
            this->dir,
            std::filesystem::copy_options::recursive
        );
    }

    void TearDown() override {
        if (this->server) this->server->stop();
        std::filesystem::remove_all(this->dir);
    }

    void start_server(
        const certificate::Identity &id,
        std::vector<x::x509::Certificate> trusted_clients = {},
        const std::uint16_t max_sessions = 0,
        std::vector<std::pair<std::string, std::string>> users = {},
        const bool anonymous_disabled = false
    ) {
        auto cfg = testutil::ServerConfig::create_default();
        // A server started again keeps its port, as a real server does.
        if (this->server) {
            this->server->stop();
            cfg.port = this->server->port();
        }
        cfg.identity = id;
        cfg.trusted_clients = std::move(trusted_clients);
        cfg.max_sessions = max_sessions;
        cfg.users = std::move(users);
        cfg.anonymous_disabled = anonymous_disabled;
        this->server = std::make_unique<testutil::Server>(cfg);
        this->server->start();
        ASSERT_TRUE(this->server->wait_until_ready());
    }

    [[nodiscard]] std::shared_ptr<certificate::Store> store() const {
        return std::make_shared<certificate::Store>(
            certificate::StoreConfig{.dir = this->dir}
        );
    }

    [[nodiscard]] Config config(const std::string &policy = "Basic256Sha256") const {
        Config cfg;
        cfg.endpoint = this->server->endpoint();
        cfg.security_mode = "SignAndEncrypt";
        cfg.security_policy = policy;
        return cfg;
    }

    [[nodiscard]] static Security security() { return Security{.identity = client_id}; }

    void connect_with_each_mode(const std::vector<std::string> &policies) {
        this->start_server(server_id);
        for (const auto &policy: policies)
            for (const std::string mode: {"Sign", "SignAndEncrypt"}) {
                SCOPED_TRACE(policy + " " + mode);
                auto cfg = this->config(policy);
                cfg.security_mode = mode;
                cfg.server_certificate = server_id.certificate;
                const auto client = ASSERT_NIL_P(connect(cfg, security(), "test"));
                ASSERT_TRUE(activated(client.get()));
            }
    }
};
}

/// @brief it should connect to a server that presents the trusted certificate.
TEST_F(SecurityTest, TrustedCertificate) {
    this->start_server(server_id);
    auto cfg = config();
    cfg.server_certificate = server_id.certificate;
    const auto client = ASSERT_NIL_P(connect(cfg, security(), "test"));
    ASSERT_TRUE(activated(client.get()));
    ASSERT_EQ(server_certificate(client.get()), server_id.certificate);
}

/// @brief it should connect with each current security policy and each mode that the
/// Console offers.
TEST_F(SecurityTest, EachSecurityPolicy) {
    this->connect_with_each_mode(
        {"Basic256Sha256", "Aes128_Sha256_RsaOaep", "Aes256_Sha256_RsaPss"}
    );
}

/// @brief it should connect with each SHA-1 policy, which old servers need.
TEST_F(SecurityTest, EachSha1SecurityPolicy) {
    this->connect_with_each_mode({"Basic128Rsa15", "Basic256"});
}

/// @brief it should reject a server that presents another certificate than the
/// trusted one, and keep the certificate that the server presented.
TEST_F(SecurityTest, CertificateMismatch) {
    this->start_server(server_id);
    auto cfg = config();
    cfg.server_certificate = other_id.certificate;
    const auto [client, err] = connect(cfg, security(), "test");
    ASSERT_MATCHES(err, errors::SERVER_CERTIFICATE_UNTRUSTED);
    ASSERT_EQ(
        err.data(),
        mismatch_message(server_id.certificate, other_id.certificate)
    );
    ASSERT_FALSE(activated(client.get()));
    ASSERT_EQ(server_certificate(client.get()), server_id.certificate);
}

/// @brief it should reject a server whose certificate holds the PEM of the trusted
/// certificate in an extension, as a forged certificate would.
TEST_F(SecurityTest, CertificateHoldingTrustedPem) {
    const auto der = x::x509::testutil::create_der_holding(
        server_id.private_key,
        testutil::SERVER_APPLICATION_URI,
        other_id.certificate.pem()
    );
    const certificate::Identity forged{
        .certificate = ASSERT_NIL_P(x::x509::Certificate::parse(der)),
        .private_key = server_id.private_key,
    };
    this->start_server(forged);
    auto cfg = config();
    cfg.server_certificate = other_id.certificate;
    const auto [client, err] = connect(cfg, security(), "test");
    ASSERT_MATCHES(err, errors::SERVER_CERTIFICATE_UNTRUSTED);
    ASSERT_EQ(err.data(), mismatch_message(forged.certificate, other_id.certificate));
    ASSERT_FALSE(activated(client.get()));
}

/// @brief it should reject every server certificate when it trusts none and does not
/// trust the first one.
TEST_F(SecurityTest, NoTrustedCertificate) {
    this->start_server(server_id);
    const auto [client, err] = connect(config(), security(), "test");
    ASSERT_MATCHES(err, errors::SERVER_CERTIFICATE_UNTRUSTED);
    ASSERT_EQ(
        err.data(),
        "The Driver does not trust the server certificate " +
            server_id.certificate.thumbprint() +
            " yet. Compare the thumbprint with the certificate on the server, then "
            "trust it."
    );
    ASSERT_EQ(server_certificate(client.get()), server_id.certificate);
}

/// @brief it should trust the first server certificate, then only that one when it
/// connects again.
TEST_F(SecurityTest, FirstCertificateLocks) {
    this->start_server(server_id);
    auto sec = security();
    sec.first_certificate_trusted = true;
    const auto client = ASSERT_NIL_P(connect(config(), sec, "test"));
    ASSERT_EQ(server_certificate(client.get()), server_id.certificate);
    UA_Client_disconnect(client.get());
    this->start_server(other_id);
    const auto err = reconnect(client, this->server->endpoint());
    ASSERT_MATCHES(err, errors::SERVER_CERTIFICATE_UNTRUSTED);
    ASSERT_EQ(
        err.data(),
        mismatch_message(other_id.certificate, server_id.certificate)
    );
    ASSERT_FALSE(activated(client.get()));
}

/// @brief it should accept any server certificate when validation is disabled.
TEST_F(SecurityTest, ValidationDisabled) {
    this->start_server(server_id);
    auto cfg = config();
    cfg.server_certificate = other_id.certificate;
    cfg.certificate_validation_disabled = true;
    const auto client = ASSERT_NIL_P(connect(cfg, security(), "test"));
    ASSERT_TRUE(activated(client.get()));
    ASSERT_EQ(server_certificate(client.get()), server_id.certificate);
}

/// @brief it should accept a server certificate with a name that Go refuses when
/// validation is disabled.
TEST_F(SecurityTest, ValidationDisabledNameGoRefuses) {
    auto id = ASSERT_NIL_P(
        certificate::create(
            testutil::SERVER_APPLICATION_URI,
            "PLC",
            "localhost",
            x::telem::DAY
        )
    );
    // A PrintableString CN=PLC_01, which Go refuses for its underscore.
    id.certificate = ASSERT_NIL_P(
        x::x509::Certificate::parse(
            x::x509::testutil::create_printable_named(
                id.certificate.pem(),
                id.private_key,
                "PLC_01"
            )
        )
    );
    ASSERT_EQ(id.certificate.subject(), "CN=PLC_01");
    this->start_server(id);
    auto cfg = config();
    cfg.certificate_validation_disabled = true;
    const auto client = ASSERT_NIL_P(connect(cfg, security(), "test"));
    ASSERT_TRUE(activated(client.get()));
    ASSERT_EQ(server_certificate(client.get()), id.certificate);
}

/// @brief it should fail to open a secure channel with a server whose certificate name
/// is not valid UTF-8.
TEST_F(SecurityTest, ServerNameNotUtf8) {
    auto id = ASSERT_NIL_P(
        certificate::create(
            testutil::SERVER_APPLICATION_URI,
            "Server",
            "localhost",
            x::telem::DAY
        )
    );
    id.certificate = ASSERT_NIL_P(
        x::x509::Certificate::parse(
            x::x509::testutil::create_invalid_utf8_named(
                id.certificate.pem(),
                id.private_key
            )
        )
    );
    ASSERT_EQ(id.certificate.subject(), "");
    this->start_server(id);
    auto cfg = config();
    cfg.certificate_validation_disabled = true;
    // open62541 parses the certificate with OpenSSL, which refuses the name, so the
    // server offers no secure policy.
    const auto [client, err] = connect(cfg, security(), "test");
    ASSERT_MATCHES(err, errors::SESSION_REJECTED.sub("BadIdentityTokenRejected"));
    ASSERT_FALSE(activated(client.get()));
}

/// @brief it should reject a trusted server certificate that is not valid at the
/// Driver's time.
TEST_F(SecurityTest, ExpiredCertificate) {
    this->start_server(server_id);
    auto cfg = config();
    cfg.server_certificate = server_id.certificate;
    const auto &cert = server_id.certificate;
    const auto now = cert.not_after() + x::telem::DAY;
    auto sec = security();
    sec.now = [now] { return now; };
    const auto err = connect(cfg, sec, "test").second;
    ASSERT_MATCHES(err, errors::SERVER_CERTIFICATE_TIME_INVALID);
    ASSERT_EQ(
        err.data(),
        "The server certificate is valid from " + cert.not_before().iso8601() + " to " +
            cert.not_after().iso8601() + ", and the Driver's clock reads " +
            now.iso8601() +
            ". Renew the server certificate, or correct the clock on the Driver's "
            "computer."
    );
}

/// @brief it should name the client certificate when the server rejects it.
TEST_F(SecurityTest, ServerRejectsClient) {
    this->start_server(server_id, {other_id.certificate});
    auto cfg = config();
    cfg.server_certificate = server_id.certificate;
    const auto err = connect(cfg, security(), "test").second;
    ASSERT_MATCHES(err, errors::CLIENT_CERTIFICATE_REJECTED);
    ASSERT_EQ(
        err.data(),
        "The server rejected the connection's security checks "
        "(BadSecurityChecksFailed). Most often, the server does not trust the client "
        "certificate " +
            client_id.certificate.thumbprint() +
            ". Approve it in the server's trusted certificates, then connect again."
    );
}

/// @brief it should name the key size limit of a SHA-1 policy when the server rejects
/// a larger client key.
TEST_F(SecurityTest, ServerRejectsClientKeyOverSha1Limit) {
    for (const std::string policy: {"Basic128Rsa15", "Basic256"}) {
        SCOPED_TRACE(policy);
        this->start_server(server_id, {other_id.certificate});
        auto cfg = config(policy);
        cfg.server_certificate = server_id.certificate;
        const auto err = connect(cfg, security(), "test").second;
        ASSERT_MATCHES(err, errors::CLIENT_CERTIFICATE_REJECTED);
        ASSERT_TRUE(err.data().ends_with(
            " The OPC UA specification allows " + policy +
            " RSA keys of at most 2048 bits, and the client certificate has 3072. If "
            "the server enforces this limit, select Basic256Sha256 or a newer policy, "
            "or a client certificate with a 2048-bit key."
        ));
    }
}

/// @brief it should connect to a server that trusts only the client certificate.
TEST_F(SecurityTest, ServerTrustsClient) {
    this->start_server(server_id, {client_id.certificate});
    auto cfg = config();
    cfg.server_certificate = server_id.certificate;
    const auto client = ASSERT_NIL_P(connect(cfg, security(), "test"));
    ASSERT_TRUE(activated(client.get()));
}

/// @brief it should present the client certificate that the configuration names
/// instead of a Driver certificate.
TEST_F(SecurityTest, ClientCertificate) {
    this->start_server(server_id, {client_id.certificate});
    auto cfg = config();
    cfg.server_certificate = server_id.certificate;
    cfg.client_certificate_item = x::uuid::create();
    cfg.client_identity = client_id;
    const auto pki = this->dir / "pki";
    certificate::Store store(certificate::StoreConfig{.dir = pki});
    const auto sec = ASSERT_NIL_P(resolve_security(cfg, store));
    ASSERT_EQ(sec.identity.value().certificate, client_id.certificate);
    ASSERT_FALSE(std::filesystem::exists(pki));
    const auto client = ASSERT_NIL_P(connect(cfg, sec, "test"));
    ASSERT_TRUE(activated(client.get()));
}

/// @brief it should present the Driver certificate to a server that trusts only it.
TEST_F(SecurityTest, DriverCertificate) {
    const auto store = this->store();
    const auto current = ASSERT_NIL_P(store->current());
    this->start_server(server_id, {current.certificate});
    auto cfg = config();
    cfg.server_certificate = server_id.certificate;
    const auto sec = ASSERT_NIL_P(resolve_security(cfg, *store));
    ASSERT_EQ(sec.identity.value().certificate, current.certificate);
    const auto client = ASSERT_NIL_P(connect(cfg, sec, "test"));
    ASSERT_TRUE(activated(client.get()));
}

/// @brief it should refuse a connection with no pinned server certificate without an
/// attempt, so that no caller other than the pin's health check trusts the first one.
TEST_F(SecurityTest, PoolRefusesUnpinnedServer) {
    this->start_server(server_id);
    Pool pool(this->store());
    ASSERT_OCCURRED_AS_P(
        pool.acquire(config(), LOG_PREFIX),
        errors::SERVER_CERTIFICATE_UNPINNED
    );
    ASSERT_EQ(pool.size(), 0);
}

/// @brief it should trust the first server certificate for the health check that
/// pins it.
TEST_F(SecurityTest, PoolTrustsFirstCertificateForPin) {
    this->start_server(server_id);
    Pool pool(this->store());
    const auto conn = ASSERT_NIL_P(pool.acquire_for_pin(config(), LOG_PREFIX));
    ASSERT_TRUE(activated(conn.get()));
    ASSERT_EQ(server_certificate(conn.get()), server_id.certificate);
}

/// @brief it should not give the idle connection of the pin's health check to a
/// caller while no certificate is pinned.
TEST_F(SecurityTest, PoolKeepsPinConnectionFromUnpinnedCaller) {
    this->start_server(server_id);
    Pool pool(this->store());
    const auto cfg = config();
    { const auto conn = ASSERT_NIL_P(pool.acquire_for_pin(cfg, LOG_PREFIX)); }
    ASSERT_OCCURRED_AS_P(
        pool.acquire(cfg, LOG_PREFIX),
        errors::SERVER_CERTIFICATE_UNPINNED
    );
    ASSERT_EQ(pool.available_count(this->server->endpoint()), 1);
}

/// @brief it should not let refused callers with no pin pause the health check that
/// pins the certificate.
TEST_F(SecurityTest, PoolUnpinnedRefusalsKeepBreakerClosed) {
    this->start_server(server_id);
    Pool pool(this->store());
    const auto cfg = config();
    for (int i = 0; i < 5; i++)
        ASSERT_OCCURRED_AS_P(
            pool.acquire(cfg, LOG_PREFIX),
            errors::SERVER_CERTIFICATE_UNPINNED
        );
    const auto conn = ASSERT_NIL_P(pool.acquire_for_pin(cfg, LOG_PREFIX));
    ASSERT_TRUE(activated(conn.get()));
}

/// @brief it should connect a caller with validation off and no pin.
TEST_F(SecurityTest, PoolConnectsUnpinnedWithValidationDisabled) {
    this->start_server(server_id);
    Pool pool(this->store());
    auto cfg = config();
    cfg.certificate_validation_disabled = true;
    const auto conn = ASSERT_NIL_P(pool.acquire(cfg, LOG_PREFIX));
    ASSERT_TRUE(activated(conn.get()));
}

/// @brief it should serve a device with the connection that trusted the first
/// certificate after the device pins that certificate.
TEST_F(SecurityTest, PoolReusesConnectionAfterPin) {
    this->start_server(server_id);
    Pool pool(this->store());
    auto cfg = config();
    UA_Client *first = nullptr;
    {
        const auto conn = ASSERT_NIL_P(pool.acquire_for_pin(cfg, LOG_PREFIX));
        first = conn.get();
        ASSERT_EQ(server_certificate(first), server_id.certificate);
    }
    cfg.server_certificate = server_id.certificate;
    const auto conn = ASSERT_NIL_P(pool.acquire(cfg, LOG_PREFIX));
    ASSERT_EQ(conn.get(), first);
    ASSERT_EQ(pool.size(), 1);
}

/// @brief it should not give a caller a connection to a server whose certificate the
/// caller does not trust, and keep that connection for callers that trust it.
TEST_F(SecurityTest, PoolSkipsUntrustedConnection) {
    this->start_server(server_id);
    Pool pool(this->store());
    const auto cfg = config();
    UA_Client *first = nullptr;
    {
        const auto conn = ASSERT_NIL_P(pool.acquire_for_pin(cfg, LOG_PREFIX));
        first = conn.get();
    }
    auto pinned = cfg;
    pinned.server_certificate = other_id.certificate;
    ASSERT_OCCURRED_AS_P(
        pool.acquire(pinned, LOG_PREFIX),
        errors::SERVER_CERTIFICATE_UNTRUSTED
    );
    ASSERT_EQ(pool.size(), 1);
    ASSERT_EQ(pool.available_count(this->server->endpoint()), 1);
    const auto conn = ASSERT_NIL_P(pool.acquire_for_pin(cfg, LOG_PREFIX));
    ASSERT_EQ(conn.get(), first);
}

/// @brief it should not give the connection of one login to another login, even when
/// their fields join into the same text.
TEST_F(SecurityTest, PoolSeparatesLogins) {
    this->start_server(server_id, {}, 0, {{"a|b", "c"}});
    Pool pool(this->store());
    auto first = config();
    first.server_certificate = server_id.certificate;
    first.username = "a|b";
    first.password = "c";
    { const auto conn = ASSERT_NIL_P(pool.acquire(first, LOG_PREFIX)); }
    auto second = first;
    second.username = "a";
    second.password = "b|c";
    ASSERT_OCCURRED_AS_P(pool.acquire(second, LOG_PREFIX), errors::SESSION_REJECTED);
    ASSERT_EQ(pool.available_count(this->server->endpoint()), 1);
}

/// @brief it should log in with a user certificate to a server that refuses anonymous
/// logins.
TEST_F(SecurityTest, CertificateLogin) {
    this->start_server(server_id, {}, 0, {{"op", "pw"}}, true);
    auto cfg = config();
    cfg.server_certificate = server_id.certificate;
    ASSERT_OCCURRED_AS_P(connect(cfg, security(), "test"), errors::SESSION_REJECTED);
    cfg.login_certificate_item = x::uuid::create();
    cfg.login_identity = other_id;
    const auto client = ASSERT_NIL_P(connect(cfg, security(), "test"));
    ASSERT_TRUE(activated(client.get()));
}

/// @brief it should not share a connection between two user certificates.
TEST_F(SecurityTest, PoolSeparatesCertificateLogins) {
    this->start_server(server_id, {}, 0, {{"op", "pw"}});
    Pool pool(this->store());
    auto first = config();
    first.certificate_validation_disabled = true;
    first.login_certificate_item = x::uuid::create();
    first.login_identity = other_id;
    { const auto conn = ASSERT_NIL_P(pool.acquire(first, LOG_PREFIX)); }
    auto second = first;
    second.login_identity = client_id;
    { const auto conn = ASSERT_NIL_P(pool.acquire(second, LOG_PREFIX)); }
    ASSERT_EQ(pool.available_count(this->server->endpoint()), 2);
}

/// @brief it should stop connecting after repeated certificate rejections, and repeat
/// the rejection while it waits.
TEST_F(SecurityTest, PoolBreakerCountsCertificateRejections) {
    this->start_server(server_id);
    Pool pool(this->store());
    auto cfg = config();
    cfg.server_certificate = other_id.certificate;
    const auto expected = mismatch_message(server_id.certificate, other_id.certificate);
    for (int i = 0; i < 3; i++) {
        const auto err = pool.acquire(cfg, LOG_PREFIX).second;
        ASSERT_MATCHES(err, errors::SERVER_CERTIFICATE_UNTRUSTED);
        ASSERT_EQ(err.data(), expected);
    }
    this->server->stop();
    const auto err = pool.acquire(cfg, LOG_PREFIX).second;
    ASSERT_MATCHES(err, errors::SERVER_CERTIFICATE_UNTRUSTED);
    ASSERT_EQ(err.data(), expected);
}

/// @brief it should connect at once when the configuration trusts a new certificate
/// after rejections of the old one opened the breaker.
TEST_F(SecurityTest, PoolBreakerResetsOnNewTrustedCertificate) {
    this->start_server(server_id);
    Pool pool(this->store());
    auto cfg = config();
    cfg.server_certificate = other_id.certificate;
    for (int i = 0; i < 3; i++)
        ASSERT_OCCURRED_AS_P(
            pool.acquire(cfg, LOG_PREFIX),
            errors::SERVER_CERTIFICATE_UNTRUSTED
        );
    cfg.server_certificate = server_id.certificate;
    const auto conn = ASSERT_NIL_P(pool.acquire(cfg, LOG_PREFIX));
    ASSERT_TRUE(activated(conn.get()));
    ASSERT_EQ(pool.size(), 1);
}

/// @brief it should close an idle connection with the old Driver certificate before it
/// connects with the new one.
TEST_F(SecurityTest, PoolClosesIdleConnectionAfterCertificateChange) {
    this->start_server(server_id, {}, 1);
    const auto store = this->store();
    Pool pool(store);
    auto cfg = config();
    cfg.server_certificate = server_id.certificate;
    { auto conn = ASSERT_NIL_P(pool.acquire(cfg, LOG_PREFIX)); }
    ASSERT_EQ(pool.available_count(this->server->endpoint()), 1);
    ASSERT_NIL_P(store->regenerate());
    const auto conn = ASSERT_NIL_P(pool.acquire(cfg, LOG_PREFIX));
    ASSERT_TRUE(activated(conn.get()));
    ASSERT_EQ(pool.size(), 1);
}

/// @brief it should keep a connection whose client certificate has not changed.
TEST_F(SecurityTest, PoolRefreshKeepsCurrentCertificate) {
    this->start_server(server_id);
    Pool pool(this->store());
    auto cfg = config();
    cfg.server_certificate = server_id.certificate;
    auto conn = ASSERT_NIL_P(pool.acquire(cfg, LOG_PREFIX));
    auto *const first = conn.get();
    const auto next = ASSERT_NIL_P(pool.refresh(conn, cfg, LOG_PREFIX));
    ASSERT_FALSE(next);
    ASSERT_EQ(conn.get(), first);
    ASSERT_EQ(pool.size(), 1);
}

/// @brief it should connect again with the new Driver certificate to a server that
/// trusts only the new certificate.
TEST_F(SecurityTest, PoolRefreshUsesNewDriverCertificate) {
    const auto store = this->store();
    const auto old = ASSERT_NIL_P(store->current());
    this->start_server(server_id, {old.certificate});
    Pool pool(store);
    auto cfg = config();
    cfg.server_certificate = server_id.certificate;
    auto conn = ASSERT_NIL_P(pool.acquire(cfg, LOG_PREFIX));
    const auto next = ASSERT_NIL_P(store->regenerate());
    this->start_server(server_id, {next.certificate});
    conn = ASSERT_NIL_P(pool.refresh(conn, cfg, LOG_PREFIX));
    ASSERT_TRUE(conn);
    ASSERT_NIL_P(testutil::simple_read(conn.shared(), "NS=1;S=TestUInt32"));
}

/// @brief it should close the old connection instead of keeping it idle after a
/// refresh.
TEST_F(SecurityTest, PoolRefreshClosesOldConnection) {
    this->start_server(server_id);
    const auto store = this->store();
    Pool pool(store);
    auto cfg = config();
    cfg.server_certificate = server_id.certificate;
    auto conn = ASSERT_NIL_P(pool.acquire(cfg, LOG_PREFIX));
    ASSERT_NIL_P(store->regenerate());
    conn = ASSERT_NIL_P(pool.refresh(conn, cfg, LOG_PREFIX));
    ASSERT_TRUE(conn);
    ASSERT_EQ(pool.size(), 1);
    ASSERT_EQ(pool.available_count(this->server->endpoint()), 0);
}

/// @brief it should keep the old connection when the server does not trust the new
/// Driver certificate yet.
TEST_F(SecurityTest, PoolRefreshKeepsConnectionWhenRejected) {
    const auto store = this->store();
    const auto old = ASSERT_NIL_P(store->current());
    this->start_server(server_id, {old.certificate});
    Pool pool(store);
    auto cfg = config();
    cfg.server_certificate = server_id.certificate;
    auto conn = ASSERT_NIL_P(pool.acquire(cfg, LOG_PREFIX));
    auto *const first = conn.get();
    const auto next = ASSERT_NIL_P(store->regenerate());
    const auto err = pool.refresh(conn, cfg, LOG_PREFIX).second;
    ASSERT_MATCHES(err, errors::CLIENT_CERTIFICATE_REJECTED);
    ASSERT_EQ(
        err.data(),
        "The server rejected the connection's security checks "
        "(BadSecurityChecksFailed). Most often, the server does not trust the client "
        "certificate " +
            next.certificate.thumbprint() +
            ". Approve it in the server's trusted certificates, then connect again."
    );
    ASSERT_EQ(conn.get(), first);
    ASSERT_NIL_P(testutil::simple_read(conn.shared(), "NS=1;S=TestUInt32"));
}

/// @brief it should connect again only to the server that the old connection trusted,
/// even when the configuration pins no certificate.
TEST_F(SecurityTest, PoolRefreshKeepsTrustedServer) {
    this->start_server(server_id);
    const auto store = this->store();
    Pool pool(store);
    const auto cfg = config();
    auto conn = ASSERT_NIL_P(pool.acquire_for_pin(cfg, LOG_PREFIX));
    auto *const first = conn.get();
    ASSERT_NIL_P(store->regenerate());
    this->start_server(other_id);
    const auto err = pool.refresh(conn, cfg, LOG_PREFIX).second;
    ASSERT_MATCHES(err, errors::SERVER_CERTIFICATE_UNTRUSTED);
    ASSERT_EQ(
        err.data(),
        mismatch_message(other_id.certificate, server_id.certificate)
    );
    ASSERT_EQ(conn.get(), first);
}
}
