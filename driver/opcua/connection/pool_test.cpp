// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <chrono>
#include <functional>
#include <string>
#include <thread>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/defer/defer.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/opcua/connection/connection.h"
#include "driver/opcua/errors/errors.h"
#include "driver/opcua/testutil/server.h"
#include "driver/opcua/testutil/testutil.h"

namespace driver::opcua::connection {
const std::string BREAKER_OPEN_TEXT = "The Driver paused new connections to the server "
                                      "after too many failed attempts in a row.";

class ConnectionPoolTest : public ::testing::Test {
protected:
    void SetUp() override {
        server_cfg = testutil::ServerConfig::create_default();
        this->server = std::make_unique<testutil::Server>(server_cfg);
        ASSERT_TRUE(this->server->start_and_wait());
        // Servers made again from server_cfg keep the port.
        server_cfg.port = this->server->port();

        conn_cfg.endpoint = server->endpoint();
    }

    void TearDown() override {
        if (this->server) { this->server->stop(); }
    }

    /// @brief starts the server again with server_cfg.
    void restart_server() {
        this->server->stop();
        this->server = std::make_unique<testutil::Server>(server_cfg);
        ASSERT_TRUE(this->server->start_and_wait());
    }

    testutil::ServerConfig server_cfg;
    std::unique_ptr<testutil::Server> server;
    Config conn_cfg;
};

/// @brief it should acquire a new connection from empty pool.
TEST_F(ConnectionPoolTest, AcquireNewConnection) {
    Pool pool(testutil::create_store());

    const auto connection = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    ASSERT_NE(connection.get(), nullptr);

    EXPECT_EQ(pool.size(), 1);
    EXPECT_EQ(pool.available_count(conn_cfg.endpoint), 0);
}

/// @brief it should reuse released connection from pool.
TEST_F(ConnectionPoolTest, ReuseConnection) {
    Pool pool(testutil::create_store());

    { auto conn1 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] ")); }

    EXPECT_EQ(pool.available_count(conn_cfg.endpoint), 1);

    auto conn2 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));

    EXPECT_EQ(pool.size(), 1);
    EXPECT_EQ(pool.available_count(conn_cfg.endpoint), 0);
}

/// @brief it should create multiple simultaneous connections.
TEST_F(ConnectionPoolTest, MultipleSimultaneousConnections) {
    Pool pool(testutil::create_store());

    auto conn1 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    auto conn2 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));

    EXPECT_EQ(pool.size(), 2);
    EXPECT_EQ(pool.available_count(conn_cfg.endpoint), 0);

    EXPECT_NE(conn1.get(), conn2.get());
}

/// @brief it should create separate connections for different endpoints.
TEST_F(ConnectionPoolTest, DifferentEndpoints) {
    testutil::Server server2(testutil::ServerConfig::create_default());
    ASSERT_TRUE(server2.start_and_wait());

    Config cfg2 = conn_cfg;
    cfg2.endpoint = server2.endpoint();

    Pool pool(testutil::create_store());

    auto conn1 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    auto conn2 = ASSERT_NIL_P(pool.acquire(cfg2, "[test] "));

    EXPECT_EQ(pool.size(), 2);
    EXPECT_NE(conn1.get(), conn2.get());

    server2.stop();
}

/// @brief it should properly transfer ownership with move semantics.
// NOLINTBEGIN(bugprone-use-after-move): the tests check the moved-from state.
TEST_F(ConnectionPoolTest, MoveSemantics) {
    Pool pool(testutil::create_store());

    auto conn1 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));

    auto *original_ptr = conn1.get();

    Pool::Connection conn2 = std::move(conn1);
    EXPECT_EQ(conn2.get(), original_ptr);
    EXPECT_FALSE(conn1);

    Pool::Connection conn3(std::move(conn2));
    EXPECT_EQ(conn3.get(), original_ptr);
    EXPECT_FALSE(conn2);
}
// NOLINTEND(bugprone-use-after-move)

/// @brief it should handle concurrent access from multiple threads safely.
TEST_F(ConnectionPoolTest, ThreadSafety) {
    Pool pool(testutil::create_store());
    const int num_threads = 10;
    const int acquisitions_per_thread = 5;

    std::vector<std::thread> threads;
    std::atomic<int> success_count{0};

    threads.reserve(num_threads);
    for (int i = 0; i < num_threads; ++i) {
        threads.emplace_back([&pool, &success_count, this]() {
            for (int j = 0; j < acquisitions_per_thread; ++j) {
                auto [connection, err] = pool.acquire(conn_cfg, "[test] ");
                if (!err && connection) {
                    success_count++;
                    std::this_thread::sleep_for(std::chrono::milliseconds(10));
                }
            }
        });
    }

    for (auto &t: threads) {
        t.join();
    }

    EXPECT_EQ(success_count, num_threads * acquisitions_per_thread);
}

/// @brief it should connect a closed connection again in place.
TEST_F(ConnectionPoolTest, ConnectionInvalidation) {
    Pool pool(testutil::create_store());

    auto conn1 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    auto client_ptr = conn1.shared();

    { Pool::Connection temp = std::move(conn1); }

    UA_Client_disconnect(client_ptr.get());

    auto conn2 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));

    EXPECT_EQ(conn2.get(), client_ptr.get());
    ASSERT_NIL(lost(conn2.get()));
    EXPECT_EQ(pool.size(), 1);
}

/// @brief it should create separate connections for different credentials.
TEST_F(ConnectionPoolTest, DifferentCredentials) {
    Pool pool(testutil::create_store());

    auto conn1 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));

    Config cfg_with_user = conn_cfg;
    cfg_with_user.security_mode = "Sign";
    cfg_with_user.security_policy = "Basic256";
    cfg_with_user.certificate_validation_disabled = true;

    auto [conn2, err2] = pool.acquire(cfg_with_user, "[test] ");
    if (err2) {
        GTEST_SKIP()
            << "Skipping credentials test - server doesn't support alternate security: "
            << err2.message();
    }

    EXPECT_NE(conn1.get(), conn2.get());
    EXPECT_EQ(pool.size(), 2);
}

/// @brief it should not reuse an idle connection for a config with other timeouts.
TEST_F(ConnectionPoolTest, DifferentTimeouts) {
    for (const auto &change: std::vector<std::function<void(Config &)>>{
             [](Config &c) { c.client_timeout_ms = 15000; },
             [](Config &c) { c.session_timeout_ms = 60000; },
             [](Config &c) { c.secure_channel_lifetime_ms = 30000; },
         }) {
        Pool pool(testutil::create_store());
        { auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] ")); }
        Config other = conn_cfg;
        change(other);
        const auto conn = ASSERT_NIL_P(pool.acquire(other, "[test] "));
        EXPECT_EQ(pool.size(), 2);
    }
}

/// @brief it should return error when connecting to unavailable server.
TEST_F(ConnectionPoolTest, AcquireFromBadServer) {
    Pool pool(testutil::create_store());
    Config bad_cfg = conn_cfg;
    bad_cfg.endpoint = "opc.tcp://localhost:9999";

    ASSERT_OCCURRED_AS_P(pool.acquire(bad_cfg, "[test] "), errors::UNREACHABLE);
    EXPECT_EQ(pool.size(), 0);
}

/// @brief it should automatically reconnect when stale connection is detected.
TEST_F(ConnectionPoolTest, StaleConnectionAutoReconnect) {
    Pool pool(testutil::create_store());

    auto conn1 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));

    conn1 = Pool::Connection(nullptr, nullptr, "");
    EXPECT_EQ(pool.available_count(conn_cfg.endpoint), 1);

    this->server->stop();
    this->server.reset();

    this->server = std::make_unique<testutil::Server>(server_cfg);
    ASSERT_TRUE(this->server->start_and_wait());

    auto conn2 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
}

/// @brief it should create new connection after server restart.
TEST_F(ConnectionPoolTest, NewConnectionAfterServerRestart) {
    Pool pool(testutil::create_store());

    auto conn1 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));

    conn1 = Pool::Connection(nullptr, nullptr, "");

    this->server->stop();
    this->server.reset();

    this->server = std::make_unique<testutil::Server>(server_cfg);
    ASSERT_TRUE(this->server->start_and_wait());

    auto conn2 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
}

/// @brief it should connect a cached connection that fails its probe again in place.
TEST_F(ConnectionPoolTest, RunIterateFailureFallsThrough) {
    Pool pool(testutil::create_store());

    // Create and release a connection
    auto conn1 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    auto client1_ptr = conn1.shared();
    conn1 = Pool::Connection(nullptr, nullptr, "");

    EXPECT_EQ(pool.available_count(conn_cfg.endpoint), 1);

    // Manually disconnect to simulate a connection that will fail run_iterate
    UA_Client_disconnect(client1_ptr.get());

    auto conn2 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));

    EXPECT_EQ(conn2.get(), client1_ptr.get());
    ASSERT_NIL(lost(conn2.get()));
    EXPECT_EQ(pool.size(), 1);
}

/// @brief it should connect a second connection while the first is in use.
TEST_F(ConnectionPoolTest, AllCachedFailCreateNew) {
    Pool pool(testutil::create_store());

    // Create and release a connection
    auto conn1 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    auto client1_ptr = conn1.shared();
    conn1 = Pool::Connection(nullptr, nullptr, "");

    EXPECT_EQ(pool.available_count(conn_cfg.endpoint), 1);

    // Manually disconnect to simulate broken cached connection
    UA_Client_disconnect(client1_ptr.get());

    auto conn2 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    auto conn3 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));

    EXPECT_EQ(conn2.get(), client1_ptr.get());
    EXPECT_NE(conn3.get(), client1_ptr.get());
    EXPECT_EQ(pool.size(), 2);
}

/// @brief it should return an error when the server stops, and keep the lost connection
/// to connect it again later.
TEST_F(ConnectionPoolTest, ServerStopsDuringAcquire) {
    Pool pool(testutil::create_store());

    // Create and release connection
    { auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] ")); }

    EXPECT_EQ(pool.available_count(conn_cfg.endpoint), 1);

    this->server->stop();
    this->server.reset();
    std::this_thread::sleep_for(std::chrono::milliseconds(100));

    ASSERT_OCCURRED_AS_P(pool.acquire(conn_cfg, "[test] "), errors::UNREACHABLE);
    EXPECT_EQ(pool.size(), 1);
    EXPECT_EQ(pool.available_count(conn_cfg.endpoint), 1);
}

/// @brief Tests that after a server restart, the pool can recover and
/// provide working connections.
TEST_F(ConnectionPoolTest, ServerRestartRecovery) {
    Pool pool(testutil::create_store());

    auto conn1 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));

    // Restart server while connection is held
    this->server->stop();
    this->server.reset();

    this->server = std::make_unique<testutil::Server>(server_cfg);
    ASSERT_TRUE(this->server->start_and_wait());

    // Release the now-broken connection
    conn1 = Pool::Connection(nullptr, nullptr, "");

    // Should be able to acquire new working connection
    auto conn2 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));

    // Verify connection is actually functional by checking session state
    UA_SessionState session_state = UA_SESSIONSTATE_CLOSED;
    UA_SecureChannelState channel_state = UA_SECURECHANNELSTATE_CLOSED;
    UA_Client_getState(conn2.get(), &channel_state, &session_state, nullptr);
    EXPECT_EQ(session_state, UA_SESSIONSTATE_ACTIVATED);
}

/// @brief Tests that connection errors are properly propagated with the
/// correct error type.
TEST_F(ConnectionPoolTest, ErrorStatusPropagation) {
    Pool pool(testutil::create_store());

    // Create and release connection
    { auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] ")); }

    // Stop server to make cached connection fail
    this->server->stop();
    this->server.reset();
    std::this_thread::sleep_for(std::chrono::milliseconds(100));

    // Acquire should return appropriate error
    auto [conn2, err2] = pool.acquire(conn_cfg, "[test] ");
    ASSERT_OCCURRED_AS(err2, errors::UNREACHABLE);

    // Error should be present and have a meaningful message
    EXPECT_FALSE(err2.message().empty());
}

/// @brief Tests that multiple threads can recover after server restart.
TEST_F(ConnectionPoolTest, ConcurrentRecoveryAfterFailure) {
    Pool pool(testutil::create_store());

    {
        auto conn1 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
        auto conn2 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    }

    EXPECT_EQ(pool.available_count(conn_cfg.endpoint), 2);

    // Restart server
    this->server->stop();
    this->server.reset();

    this->server = std::make_unique<testutil::Server>(server_cfg);
    ASSERT_TRUE(this->server->start_and_wait());

    // Multiple threads should all succeed with new connections
    const int num_threads = 5;
    std::vector<std::thread> threads;
    std::atomic<int> success_count{0};

    threads.reserve(num_threads);
    for (int i = 0; i < num_threads; ++i) {
        threads.emplace_back([&pool, &success_count, this]() {
            auto [conn, err] = pool.acquire(conn_cfg, "[test] ");
            if (!err && conn) {
                // Verify connection is functional
                UA_SessionState session_state = UA_SESSIONSTATE_CLOSED;
                UA_SecureChannelState channel_state = UA_SECURECHANNELSTATE_CLOSED;
                UA_Client_getState(conn.get(), &channel_state, &session_state, nullptr);
                if (session_state == UA_SESSIONSTATE_ACTIVATED) { success_count++; }
            }
        });
    }

    for (auto &t: threads) {
        t.join();
    }

    EXPECT_EQ(success_count, num_threads);
}

/// @brief One endpoint's slow/failed health probe must not block acquisition
/// from a different healthy endpoint.
///
/// On main: health probe runs inside the mutex, so a thread probing an
/// endpoint holds the lock for the entire probe duration. Any other thread
/// trying to acquire from a different endpoint must wait behind that lock.
///
/// With the update: health probe runs outside the mutex, so the second
/// thread grabs the lock, picks its candidate, releases the lock, and
/// probes its connection concurrently.
///
/// We inject an artificial 2s delay into the mock server's iterate cycle via
/// server->probe_delay to simulate a slow server (TCP SYN hang). Without
/// this, localhost probes return instantly and mutex contention is unobservable.
/// After thread A enters its delayed probe, we clear the server delay so
/// thread B's probe against server2 completes instantly.
///
/// Expected timings:
///   main:   thread B waits ~2s behind thread A's lock      → FAIL
///   update: thread B runs concurrently, completes quickly   → PASS
TEST_F(ConnectionPoolTest, HealthyEndpointNotBlockedBySlowProbe) {
    testutil::Server server2(testutil::ServerConfig::create_default());
    ASSERT_TRUE(server2.start_and_wait());

    Config cfg2 = conn_cfg;
    cfg2.endpoint = server2.endpoint();

    Pool pool(testutil::create_store());

    // Prime both endpoints with cached connections
    { auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] ")); }
    { auto conn = ASSERT_NIL_P(pool.acquire(cfg2, "[test] ")); }

    EXPECT_EQ(pool.available_count(conn_cfg.endpoint), 1);
    EXPECT_EQ(pool.available_count(cfg2.endpoint), 1);

    // Inject a 2-second delay into the mock server's iterate cycle to simulate
    // a slow/unreachable server where health probes hang.
    this->server->probe_delay = 2 * x::telem::SECOND;

    // Thread A: acquire from server1 (will hit the slow probe on cached conn)
    std::thread thread_a([&pool, this]() {
        auto [conn, err] = pool.acquire(conn_cfg, "[A] ");
        (void) conn;
        (void) err;
    });

    // Give thread A time to grab its candidate and enter the delayed probe
    std::this_thread::sleep_for(std::chrono::milliseconds(200));

    // Clear the server delay so subsequent iterate cycles are fast.
    // Thread A is already blocked waiting for server1's response.
    this->server->probe_delay = x::telem::TimeSpan{};

    std::chrono::milliseconds thread_b_elapsed{0};

    // Thread B: acquire from server2 (should not be blocked by A's probe)
    std::thread thread_b([&pool, &cfg2, &thread_b_elapsed]() {
        auto start = std::chrono::steady_clock::now();
        auto [conn, err] = pool.acquire(cfg2, "[B] ");
        thread_b_elapsed = std::chrono::duration_cast<std::chrono::milliseconds>(
            std::chrono::steady_clock::now() - start
        );
    });

    thread_a.join();
    thread_b.join();

    // With the update (probe outside lock): thread A holds the lock only
    // briefly to find its candidate, then releases and enters the slow
    // probe. Thread B acquires the lock immediately, finds its candidate,
    // and runs its own (instant) probe. Total: well under 1 second.
    //
    // On main (probe inside lock): thread A holds the lock for the entire
    // 2-second probe. Thread B blocks on the lock until A finishes, so it
    // takes >= 2 seconds (the injected probe delay).
    EXPECT_LT(thread_b_elapsed.count(), 1500)
        << "Thread B took " << thread_b_elapsed.count()
        << "ms, suggesting it was blocked by thread A's slow health probe. "
        << "The health probe should run outside the mutex.";

    server2.stop();
}

/// @brief Tests that the default client timeout is 5 seconds when
/// client_timeout_ms is 0 (the default).
TEST_F(ConnectionPoolTest, DefaultClientTimeout) {
    Pool pool(testutil::create_store());
    Config cfg = conn_cfg;
    cfg.client_timeout_ms = 0; // Use default

    auto conn = ASSERT_NIL_P(pool.acquire(cfg, "[test] "));
    auto *config = UA_Client_getConfig(conn.get());
    EXPECT_EQ(config->timeout, 5000);
}

/// @brief Tests that custom client timeout overrides the default.
TEST_F(ConnectionPoolTest, CustomClientTimeout) {
    Pool pool(testutil::create_store());
    Config cfg = conn_cfg;
    cfg.client_timeout_ms = 15000;

    auto conn = ASSERT_NIL_P(pool.acquire(cfg, "[test] "));
    auto *config = UA_Client_getConfig(conn.get());
    EXPECT_EQ(config->timeout, 15000);
}

/// @brief Tests that the default secure channel lifetime is 10 minutes
/// and session timeout is 20 minutes.
TEST_F(ConnectionPoolTest, DefaultSessionAndChannelTimeouts) {
    Pool pool(testutil::create_store());
    Config cfg = conn_cfg;
    cfg.secure_channel_lifetime_ms = 0;
    cfg.session_timeout_ms = 0;

    auto conn = ASSERT_NIL_P(pool.acquire(cfg, "[test] "));
    auto *config = UA_Client_getConfig(conn.get());
    EXPECT_EQ(config->secureChannelLifeTime, 600000); // 10 minutes
    EXPECT_EQ(config->requestedSessionTimeout, 1200000); // 20 minutes
}

/// @brief Tests that custom secure channel and session timeouts override defaults.
TEST_F(ConnectionPoolTest, CustomSessionAndChannelTimeouts) {
    Pool pool(testutil::create_store());
    Config cfg = conn_cfg;
    cfg.secure_channel_lifetime_ms = 30000;
    cfg.session_timeout_ms = 60000;

    auto conn = ASSERT_NIL_P(pool.acquire(cfg, "[test] "));
    auto *config = UA_Client_getConfig(conn.get());
    EXPECT_EQ(config->secureChannelLifeTime, 30000);
    EXPECT_EQ(config->requestedSessionTimeout, 60000);
}

/// @brief it should read the namespace array and operation limits of the server.
TEST_F(ConnectionPoolTest, ReadsServerFacts) {
    server_cfg.namespaces = {"urn:synnax:test"};
    server_cfg.max_nodes_per_read = 7;
    server_cfg.max_nodes_per_write = 3;
    server_cfg.max_nodes_per_browse = 5;
    restart_server();
    Pool pool(testutil::create_store());
    const auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    const auto &server = conn.server();
    EXPECT_EQ(
        server.namespaces,
        std::vector<std::string>(
            {"http://opcfoundation.org/UA/",
             "urn:open62541.server.application",
             "urn:synnax:test"}
        )
    );
    EXPECT_EQ(server.max_nodes_per_read, 7);
    EXPECT_EQ(server.max_nodes_per_write, 3);
    EXPECT_EQ(server.max_nodes_per_browse, 5);
}

/// @brief it should read the server facts from a server that allows one node per Read
/// request.
TEST_F(ConnectionPoolTest, ReadsServerFactsOneNodePerRead) {
    server_cfg.namespaces = {"urn:synnax:test"};
    server_cfg.max_nodes_per_read = 1;
    server_cfg.max_nodes_per_write = 3;
    restart_server();
    Pool pool(testutil::create_store());
    const auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    ASSERT_EQ(conn.server().namespaces.size(), 3);
    EXPECT_EQ(conn.server().namespaces[2], "urn:synnax:test");
    EXPECT_EQ(conn.server().max_nodes_per_read, 1);
    EXPECT_EQ(conn.server().max_nodes_per_write, 3);
}

/// @brief it should read the server facts from a server that refuses to read them in
/// one request but reports no limit.
TEST_F(ConnectionPoolTest, ReadsServerFactsAtHiddenLimit) {
    server_cfg.namespaces = {"urn:synnax:test"};
    server_cfg.max_nodes_per_read = 2;
    server_cfg.limits_hidden = true;
    restart_server();
    Pool pool(testutil::create_store());
    const auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    ASSERT_EQ(conn.server().namespaces.size(), 3);
    EXPECT_EQ(conn.server().namespaces[2], "urn:synnax:test");
    EXPECT_EQ(conn.server().max_nodes_per_read, 1);
    EXPECT_EQ(conn.server().max_nodes_per_write, 0);
}

/// @brief it should keep the server facts of an idle connection that it reuses.
TEST_F(ConnectionPoolTest, ReuseKeepsServerFacts) {
    server_cfg.namespaces = {"urn:synnax:test"};
    restart_server();
    Pool pool(testutil::create_store());
    { auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] ")); }
    const auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    EXPECT_EQ(pool.size(), 1);
    ASSERT_EQ(conn.server().namespaces.size(), 3);
    EXPECT_EQ(conn.server().namespaces[2], "urn:synnax:test");
}

/// @brief it should keep a namespace that the server adds later for the next user of
/// the connection.
TEST_F(ConnectionPoolTest, ReuseKeepsUpdatedNamespaces) {
    Pool pool(testutil::create_store());
    {
        auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
        server->add_namespace("urn:late", {});
        types::ReadRequestBuilder builder;
        builder.add_node(UA_NODEID_NUMERIC(0, UA_NS0ID_SERVER_NAMESPACEARRAY));
        const auto res = ASSERT_NIL_P(conn.read(builder.build()));
        const auto changed = ASSERT_NIL_P(conn.update_namespaces(res.get().results[0]));
        EXPECT_TRUE(changed);
        EXPECT_EQ(conn.server().namespaces.back(), "urn:late");
    }
    const auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    EXPECT_EQ(pool.size(), 1);
    EXPECT_EQ(conn.server().namespaces.back(), "urn:late");
}

/// @brief it should read the server facts again when it connects a lost connection
/// again, since a restarted server can order its namespaces differently.
TEST_F(ConnectionPoolTest, ReconnectReadsServerFactsAgain) {
    server_cfg.namespaces = {"urn:a", "urn:b"};
    restart_server();
    Pool pool(testutil::create_store());
    {
        const auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
        EXPECT_EQ(conn.server().namespaces[2], "urn:a");
    }
    server_cfg.namespaces = {"urn:b", "urn:a"};
    restart_server();
    const auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    EXPECT_EQ(pool.size(), 1);
    ASSERT_EQ(conn.server().namespaces.size(), 4);
    EXPECT_EQ(conn.server().namespaces[2], "urn:b");
    EXPECT_EQ(conn.server().namespaces[3], "urn:a");
}

/// @brief it should split a read that names more nodes than the server allows, and
/// return the results in the order of the request.
TEST_F(ConnectionPoolTest, ReadSplitsAtServerLimit) {
    server_cfg.max_nodes_per_read = 2;
    restart_server();
    Pool pool(testutil::create_store());
    const auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    const std::vector<std::string> names = {
        "TestUInt16",
        "TestUInt32",
        "TestInt16",
        "TestInt32",
        "TestDouble",
    };
    std::vector<types::NodeId> ids;
    ids.reserve(names.size());
    types::ReadRequestBuilder builder;
    for (const auto &name: names) {
        ids.push_back(ASSERT_NIL_P(types::NodeId::parse("ns=1;s=" + name)));
        builder.add_node(ids.back().resolve({}).value());
    }
    const auto res = ASSERT_NIL_P(conn.read(builder.build()));
    const auto &raw = res.get();
    ASSERT_EQ(raw.resultsSize, names.size());
    for (size_t i = 0; i < raw.resultsSize; ++i)
        EXPECT_EQ(raw.results[i].status, UA_STATUSCODE_GOOD) << names[i];
    EXPECT_EQ(*static_cast<UA_UInt16 *>(raw.results[0].value.data), 42);
    EXPECT_EQ(*static_cast<UA_UInt32 *>(raw.results[1].value.data), 12345);
    EXPECT_EQ(*static_cast<UA_Int16 *>(raw.results[2].value.data), 42);
    EXPECT_EQ(*static_cast<UA_Int32 *>(raw.results[3].value.data), 12345);
    EXPECT_DOUBLE_EQ(*static_cast<UA_Double *>(raw.results[4].value.data), 2.71828);
}

/// @brief it should split a read that the server refuses as too large when the server
/// reports no limit, and keep the smaller size for the next user of the connection.
TEST_F(ConnectionPoolTest, ReadSplitsAtHiddenLimit) {
    server_cfg.max_nodes_per_read = 3;
    server_cfg.limits_hidden = true;
    restart_server();
    Pool pool(testutil::create_store());
    {
        const auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
        EXPECT_EQ(conn.server().max_nodes_per_read, 0);
        std::vector<types::NodeId> ids;
        types::ReadRequestBuilder builder;
        for (const std::string name:
             {"TestUInt16", "TestUInt32", "TestInt16", "TestInt32", "TestDouble"}) {
            ids.push_back(ASSERT_NIL_P(types::NodeId::parse("ns=1;s=" + name)));
            builder.add_node(ids.back().resolve({}).value());
        }
        const auto res = ASSERT_NIL_P(conn.read(builder.build()));
        const auto &raw = res.get();
        ASSERT_EQ(raw.resultsSize, 5);
        EXPECT_EQ(*static_cast<UA_UInt16 *>(raw.results[0].value.data), 42);
        EXPECT_EQ(*static_cast<UA_UInt32 *>(raw.results[1].value.data), 12345);
        EXPECT_EQ(*static_cast<UA_Int16 *>(raw.results[2].value.data), 42);
        EXPECT_EQ(*static_cast<UA_Int32 *>(raw.results[3].value.data), 12345);
        EXPECT_DOUBLE_EQ(*static_cast<UA_Double *>(raw.results[4].value.data), 2.71828);
        EXPECT_EQ(conn.server().max_nodes_per_read, 2);
    }
    const auto again = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    EXPECT_EQ(pool.size(), 1);
    EXPECT_EQ(again.server().max_nodes_per_read, 2);
}

/// @brief it should lower the limit once and return the refusal when the caller asks
/// the read to stop there.
TEST_F(ConnectionPoolTest, ReadStopsWhenRefused) {
    server_cfg.max_nodes_per_read = 3;
    server_cfg.limits_hidden = true;
    restart_server();
    Pool pool(testutil::create_store());
    const auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    const auto id = ASSERT_NIL_P(types::NodeId::parse("ns=1;s=TestDouble"));
    types::ReadRequestBuilder builder;
    for (int i = 0; i < 20; ++i)
        builder.add_node(id.resolve({}).value());
    const auto req = builder.build();
    constexpr auto NO_DEADLINE = std::chrono::steady_clock::time_point::max();
    ASSERT_OCCURRED_AS_P(
        conn.read(req, NO_DEADLINE, true),
        errors::TOO_MANY_OPERATIONS
    );
    EXPECT_EQ(conn.server().max_nodes_per_read, 10);
    const auto res = ASSERT_NIL_P(conn.read(req));
    EXPECT_EQ(res.get().resultsSize, 20);
}

/// @brief it should split a write that names more nodes than the server allows.
TEST_F(ConnectionPoolTest, WriteSplitsAtServerLimit) {
    server_cfg.max_nodes_per_write = 2;
    restart_server();
    Pool pool(testutil::create_store());
    const auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    const auto id = ASSERT_NIL_P(types::NodeId::parse("ns=1;s=TestUInt32"));
    types::WriteRequestBuilder builder;
    for (const uint32_t value: {1U, 2U, 3U})
        ASSERT_NIL(builder.add_value(
            id.resolve({}).value(),
            x::telem::Series(value, x::telem::UINT32_T),
            nullptr
        ));
    const auto res = ASSERT_NIL_P(conn.write(builder.build()));
    ASSERT_EQ(res.get().resultsSize, 3);
    for (size_t i = 0; i < 3; ++i)
        EXPECT_EQ(res.get().results[i], UA_STATUSCODE_GOOD);
    const auto value = ASSERT_NIL_P(
        testutil::simple_read(conn.shared(), "NS=1;S=TestUInt32")
    );
    EXPECT_EQ(value.at<uint32_t>(0), 3);
}

/// @brief it should split a write that the server refuses as too large when the server
/// reports no limit, and write the values in order.
TEST_F(ConnectionPoolTest, WriteSplitsAtHiddenLimit) {
    server_cfg.max_nodes_per_write = 2;
    server_cfg.limits_hidden = true;
    restart_server();
    Pool pool(testutil::create_store());
    const auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    const auto id = ASSERT_NIL_P(types::NodeId::parse("ns=1;s=TestUInt32"));
    types::WriteRequestBuilder builder;
    for (const uint32_t value: {1U, 2U, 3U, 4U, 5U})
        ASSERT_NIL(builder.add_value(
            id.resolve({}).value(),
            x::telem::Series(value, x::telem::UINT32_T),
            nullptr
        ));
    const auto res = ASSERT_NIL_P(conn.write(builder.build()));
    ASSERT_EQ(res.get().resultsSize, 5);
    for (size_t i = 0; i < 5; ++i)
        EXPECT_EQ(res.get().results[i], UA_STATUSCODE_GOOD);
    const auto value = ASSERT_NIL_P(
        testutil::simple_read(conn.shared(), "NS=1;S=TestUInt32")
    );
    EXPECT_EQ(value.at<uint32_t>(0), 5);
    EXPECT_EQ(conn.server().max_nodes_per_write, 2);
}

/// @returns the browse names of the children in result.
std::vector<std::string> names(const types::BrowseResult &result) {
    std::vector<std::string> out;
    out.reserve(result.references.size());
    for (const auto &ref: result.references)
        out.push_back(ref.browse_name);
    return out;
}

/// @brief it should list the forward hierarchical children of a node, without the
/// target of its HasTypeDefinition reference.
TEST_F(ConnectionPoolTest, BrowseListsChildren) {
    server_cfg.generated_variables = 2;
    restart_server();
    Pool pool(testutil::create_store());
    const auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    const auto results = ASSERT_NIL_P(
        conn.browse({UA_NODEID_STRING(1, const_cast<char *>("Generated"))})
    );
    ASSERT_EQ(results.size(), 1);
    ASSERT_NIL(results[0].err);
    EXPECT_EQ(names(results[0]), std::vector<std::string>({"V0", "V1", "Inner"}));
    const auto &v0 = results[0].references[0];
    EXPECT_EQ(v0.node_class, UA_NODECLASS_VARIABLE);
    EXPECT_EQ(v0.node.to_string(), "NS=1;S=Generated.V0");
    EXPECT_EQ(results[0].references[2].node_class, UA_NODECLASS_OBJECT);
}

/// @brief it should leave out and count a child whose identifier is not valid UTF-8,
/// and list the other children.
TEST_F(ConnectionPoolTest, BrowseLeavesOutInvalidIdentifiers) {
    UA_Double value = 1.0;
    UA_Variant variant;
    UA_Variant_setScalar(&variant, &value, &UA_TYPES[UA_TYPES_DOUBLE]);
    server_cfg.test_nodes = {
        {1, "Bad\xFF", &UA_TYPES[UA_TYPES_DOUBLE], variant, "Bad"},
        {1, "Good", &UA_TYPES[UA_TYPES_DOUBLE], variant, "Good"},
    };
    restart_server();
    Pool pool(testutil::create_store());
    const auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    const auto results = ASSERT_NIL_P(
        conn.browse({UA_NODEID_NUMERIC(0, UA_NS0ID_OBJECTSFOLDER)})
    );
    ASSERT_NIL(results[0].err);
    const auto found = names(results[0]);
    EXPECT_TRUE(std::ranges::contains(found, "Good"));
    EXPECT_FALSE(std::ranges::contains(found, "Bad\xFF"));
    EXPECT_EQ(results[0].unnamed, 1);
}

/// @brief it should follow continuation points until the server returns every child.
TEST_F(ConnectionPoolTest, BrowseFollowsContinuationPoints) {
    server_cfg.generated_variables = 7;
    server_cfg.max_references_per_node = 2;
    restart_server();
    Pool pool(testutil::create_store());
    const auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    const auto results = ASSERT_NIL_P(
        conn.browse({UA_NODEID_STRING(1, const_cast<char *>("Generated"))})
    );
    ASSERT_NIL(results[0].err);
    EXPECT_EQ(
        names(results[0]),
        std::vector<std::string>({"V0", "V1", "V2", "V3", "V4", "V5", "V6", "Inner"})
    );
    EXPECT_FALSE(results[0].truncated);
}

/// @brief it should stop when the children of all of its nodes reach MAX_CHILDREN, and
/// mark each node that it cut short.
TEST_F(ConnectionPoolTest, BrowseStopsAtChildLimit) {
    server_cfg.generated_variables = MAX_CHILDREN + 1;
    server_cfg.max_nodes_per_browse = 1;
    server_cfg.max_references_per_node = 2500;
    restart_server();
    Pool pool(testutil::create_store());
    const auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    const auto inner = UA_NODEID_STRING(1, const_cast<char *>("Generated.Inner"));
    const auto results = ASSERT_NIL_P(
        conn.browse({UA_NODEID_STRING(1, const_cast<char *>("Generated")), inner})
    );
    ASSERT_EQ(results[0].references.size(), MAX_CHILDREN);
    EXPECT_TRUE(results[0].truncated);
    EXPECT_TRUE(results[1].references.empty());
    EXPECT_TRUE(results[1].truncated);
    const auto again = ASSERT_NIL_P(conn.browse({inner}));
    EXPECT_EQ(names(again[0]), std::vector<std::string>({"Deep", "Generated"}));
    EXPECT_FALSE(again[0].truncated);
}

/// @brief it should stop sending the parts of a read once its deadline passes.
TEST_F(ConnectionPoolTest, ReadStopsAtDeadline) {
    server_cfg.max_nodes_per_read = 1;
    restart_server();
    Pool pool(testutil::create_store());
    const auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    const auto id = ASSERT_NIL_P(types::NodeId::parse("ns=1;s=TestDouble"));
    types::ReadRequestBuilder builder;
    for (int i = 0; i < 20; ++i)
        builder.add_node(id.resolve({}).value());
    const auto req = builder.build();
    server->probe_delay = 100 * x::telem::MILLISECOND;
    const auto deadline = std::chrono::steady_clock::now() +
                          std::chrono::milliseconds(300);
    ASSERT_OCCURRED_AS_P(conn.read(req, deadline), errors::DEADLINE_EXCEEDED);
    server->probe_delay = x::telem::TimeSpan{};
    ASSERT_NIL_P(conn.read(req));
}

/// @brief it should not try to connect once its deadline passes.
TEST_F(ConnectionPoolTest, AcquireFailsAfterDeadline) {
    Pool pool(testutil::create_store());
    const auto sessions = server->sessions_created.load();
    ASSERT_OCCURRED_AS_P(
        pool.acquire(conn_cfg, "[test] ", std::chrono::steady_clock::now()),
        errors::DEADLINE_EXCEEDED
    );
    EXPECT_EQ(server->sessions_created.load(), sessions);
    ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
}

/// @brief it should keep a connection that opens after its deadline, so the next
/// caller uses it without a new session.
TEST_F(ConnectionPoolTest, AcquireKeepsConnectionOpenedAfterDeadline) {
    Pool pool(testutil::create_store());
    server->probe_delay = 50 * x::telem::MILLISECOND;
    const auto sessions = server->sessions_created.load();
    ASSERT_NIL_P(pool.acquire(
        conn_cfg,
        "[test] ",
        std::chrono::steady_clock::now() + std::chrono::milliseconds(20)
    ));
    server->probe_delay = x::telem::TimeSpan{};
    ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    EXPECT_EQ(server->sessions_created.load(), sessions + 1);
}

/// @brief it should stop waiting for the connection attempt of another caller once its
/// deadline passes.
TEST_F(ConnectionPoolTest, AcquireStopsWaitingAtDeadline) {
    Pool pool(testutil::create_store());
    server->pause_after_next_session();
    std::jthread first([&] { ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] ")); });
    // Declared after first, so the server resumes before first joins.
    x::defer::defer resume([&] { server->resume(); });
    ASSERT_TRUE(server->wait_paused());
    ASSERT_OCCURRED_AS_P(
        pool.acquire(
            conn_cfg,
            "[test] ",
            std::chrono::steady_clock::now() + std::chrono::milliseconds(50)
        ),
        errors::DEADLINE_EXCEEDED
    );
}

/// @brief it should stop following continuation points once its deadline passes, and
/// mark each node that it cut short.
TEST_F(ConnectionPoolTest, BrowseStopsAtDeadline) {
    server_cfg.generated_variables = 50;
    server_cfg.max_nodes_per_browse = 1;
    server_cfg.max_references_per_node = 1;
    restart_server();
    Pool pool(testutil::create_store());
    const auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    this->server->probe_delay = 100 * x::telem::MILLISECOND;
    const auto start = std::chrono::steady_clock::now();
    const auto results = ASSERT_NIL_P(conn.browse(
        {UA_NODEID_STRING(1, const_cast<char *>("Generated")),
         UA_NODEID_STRING(1, const_cast<char *>("Generated.Inner"))},
        start + std::chrono::seconds(1)
    ));
    EXPECT_LT(std::chrono::steady_clock::now() - start, std::chrono::seconds(5));
    EXPECT_GT(results[0].references.size(), 0);
    EXPECT_LT(results[0].references.size(), 51);
    EXPECT_TRUE(results[0].truncated);
    EXPECT_TRUE(results[1].references.empty());
    EXPECT_TRUE(results[1].truncated);
    this->server->probe_delay = x::telem::TimeSpan{};
}

/// @brief it should split a browse that names more nodes than the server allows, and
/// keep the error of a node that fails without failing the others.
TEST_F(ConnectionPoolTest, BrowseSplitsAtServerLimit) {
    server_cfg.generated_variables = 1;
    server_cfg.max_nodes_per_browse = 1;
    server_cfg.max_references_per_node = 1;
    restart_server();
    Pool pool(testutil::create_store());
    const auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    const auto results = ASSERT_NIL_P(conn.browse({
        UA_NODEID_STRING(1, const_cast<char *>("Generated")),
        UA_NODEID_STRING(1, const_cast<char *>("Missing")),
        UA_NODEID_STRING(1, const_cast<char *>("Generated.Inner")),
    }));
    ASSERT_EQ(results.size(), 3);
    EXPECT_EQ(names(results[0]), std::vector<std::string>({"V0", "Inner"}));
    ASSERT_OCCURRED_AS(results[1].err, errors::CRITICAL.sub("BadNodeIdUnknown"));
    EXPECT_EQ(
        results[1].err.data(),
        "The node id refers to a node that does not exist in the server address space."
    );
    EXPECT_TRUE(results[1].references.empty());
    EXPECT_EQ(names(results[2]), std::vector<std::string>({"Deep", "Generated"}));
}

/// @brief it should split a browse that the server refuses as too large when the server
/// reports no limit.
TEST_F(ConnectionPoolTest, BrowseSplitsAtHiddenLimit) {
    server_cfg.generated_variables = 1;
    server_cfg.max_nodes_per_browse = 1;
    server_cfg.max_references_per_node = 1;
    server_cfg.limits_hidden = true;
    restart_server();
    Pool pool(testutil::create_store());
    const auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    const auto results = ASSERT_NIL_P(conn.browse({
        UA_NODEID_STRING(1, const_cast<char *>("Generated")),
        UA_NODEID_STRING(1, const_cast<char *>("Generated.Inner")),
    }));
    ASSERT_EQ(results.size(), 2);
    EXPECT_EQ(names(results[0]), std::vector<std::string>({"V0", "Inner"}));
    EXPECT_EQ(names(results[1]), std::vector<std::string>({"Deep", "Generated"}));
    EXPECT_EQ(conn.server().max_nodes_per_browse, 1);
}

class SessionLimitPoolTest : public ::testing::Test {
protected:
    void SetUp() override {
        server_cfg = testutil::ServerConfig::create_default();
        server_cfg.max_sessions = 2;
        this->server = std::make_unique<testutil::Server>(server_cfg);
        ASSERT_TRUE(this->server->start_and_wait());
        // Servers made again from server_cfg keep the port.
        server_cfg.port = this->server->port();

        conn_cfg.endpoint = server->endpoint();
    }

    void TearDown() override {
        if (this->server) this->server->stop();
    }

    testutil::ServerConfig server_cfg;
    std::unique_ptr<testutil::Server> server;
    Config conn_cfg;
};

/// @brief it should reject connections when server session limit is reached.
TEST_F(SessionLimitPoolTest, ServerRejectsWhenSessionLimitReached) {
    Pool pool(testutil::create_store());

    auto conn1 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    auto conn2 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));

    // Third connection should fail — server only allows 2 sessions
    const auto conn3 = ASSERT_OCCURRED_AS_P(
        pool.acquire(conn_cfg, "[test] "),
        errors::SESSION_REJECTED
    );
    EXPECT_FALSE(conn3);

    // Pool should only have the 2 successful connections
    EXPECT_EQ(pool.size(), 2);
}

/// @brief it should reuse connections within session limit instead of creating
/// new ones.
TEST_F(SessionLimitPoolTest, ReusePreventsSessionExhaustion) {
    Pool pool(testutil::create_store());

    // Acquire and release — connection goes back to pool as cached
    { auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] ")); }

    EXPECT_EQ(pool.available_count(conn_cfg.endpoint), 1);

    // Acquire again — should reuse, not create a new session
    auto conn2 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    EXPECT_EQ(pool.size(), 1);

    // Can still acquire a second (limit is 2)
    auto conn3 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    EXPECT_EQ(pool.size(), 2);
}

/// @brief it should connect lost connections again in place after the server restarts,
/// so the pool stays within the server's Session limit.
TEST_F(SessionLimitPoolTest, ReconnectKeepsSessionCount) {
    Pool pool(testutil::create_store());

    // Acquire and release 2 connections — they go back to pool as cached
    {
        auto conn1 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
        auto conn2 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    }
    EXPECT_EQ(pool.available_count(conn_cfg.endpoint), 2);

    // Simulate broken cached connections by disconnecting them
    // (mirrors what happens when a PLC becomes unresponsive and health
    // probes fail)
    this->server->stop();
    this->server.reset();

    server_cfg.max_sessions = 2;
    this->server = std::make_unique<testutil::Server>(server_cfg);
    ASSERT_TRUE(this->server->start_and_wait());

    // Each acquire connects one lost entry again, which opens one Session on the new
    // server.
    auto conn1 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    auto conn2 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));

    // Both should work since we're within the limit
    EXPECT_EQ(pool.size(), 2);

    conn1 = Pool::Connection(nullptr, nullptr, "");
    conn2 = Pool::Connection(nullptr, nullptr, "");

    // Verify they're reusable (no churn needed)
    auto conn3 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    auto conn4 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    EXPECT_EQ(pool.size(), 2);
}

/// @brief it should activate the same Session again after the channel drops, so a flaky
/// network does not fill the server's Session table.
TEST_F(SessionLimitPoolTest, ReconnectKeepsSession) {
    Pool pool(testutil::create_store());
    auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    const auto client = conn.shared();
    for (int i = 0; i < 4; ++i) {
        UA_Client_disconnectSecureChannel(client.get());
        conn = Pool::Connection(nullptr, nullptr, "");
        conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
        ASSERT_EQ(conn.get(), client.get());
    }
    auto other = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    EXPECT_EQ(pool.size(), 2);
}

/// @brief it should leave a connection that the server dropped lost while the client
/// handles network events, so only the Pool connects again.
TEST_F(SessionLimitPoolTest, DroppedConnectionStaysLost) {
    Pool pool(testutil::create_store());
    auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    this->server->stop();
    this->server = std::make_unique<testutil::Server>(server_cfg);
    ASSERT_TRUE(this->server->start_and_wait());
    for (int i = 0; i < 20; ++i)
        UA_Client_run_iterate(conn.get(), 50);
    const auto err = lost(conn.get());
    ASSERT_OCCURRED_AS(err, errors::NO_CONNECTION);
    EXPECT_EQ(err.data(), "The connection to the server is lost.");
}

/// @brief it should double the cooldown each time the breaker opens again.
TEST_F(SessionLimitPoolTest, CooldownDoubles) {
    auto now = std::chrono::steady_clock::now();
    Pool pool(
        testutil::create_store(),
        {.min_cooldown = std::chrono::milliseconds(200),
         .max_cooldown = std::chrono::seconds(1),
         .now = [&now] { return now; }}
    );
    auto held1 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    auto held2 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    for (int i = 0; i < 3; ++i)
        ASSERT_OCCURRED_AS_P(
            pool.acquire(conn_cfg, "[test] "),
            errors::SESSION_REJECTED
        );
    now += std::chrono::milliseconds(200);
    ASSERT_OCCURRED_AS_P(pool.acquire(conn_cfg, "[test] "), errors::SESSION_REJECTED);
    now += std::chrono::milliseconds(399);
    auto [conn, err] = pool.acquire(conn_cfg, "[test] ");
    EXPECT_EQ(err.data(), BREAKER_OPEN_TEXT);
    now += std::chrono::milliseconds(1);
    ASSERT_OCCURRED_AS_P(pool.acquire(conn_cfg, "[test] "), errors::SESSION_REJECTED);
}

/// @brief it should let a waiting command connect during the cooldown to a server that
/// is off, since that attempt holds no Session, and should not make the cooldown
/// longer for other callers.
TEST_F(SessionLimitPoolTest, WaitingCommandConnectsDuringCooldown) {
    constexpr auto NO_DEADLINE = std::chrono::steady_clock::time_point::max();
    auto now = std::chrono::steady_clock::now();
    Pool pool(
        testutil::create_store(),
        {.min_cooldown = std::chrono::seconds(5), .now = [&now] { return now; }}
    );
    this->server->stop();
    for (int i = 0; i < 3; ++i)
        ASSERT_OCCURRED_AS_P(pool.acquire(conn_cfg, "[test] "), errors::NOT_OPENED);
    auto [paused, err] = pool.acquire(conn_cfg, "[test] ");
    EXPECT_EQ(err.data(), BREAKER_OPEN_TEXT);
    now += std::chrono::seconds(4);
    ASSERT_OCCURRED_AS_P(
        pool.acquire(conn_cfg, "[test] ", NO_DEADLINE, true),
        errors::NOT_OPENED
    );
    now += std::chrono::seconds(1);
    ASSERT_OCCURRED_AS_P(pool.acquire(conn_cfg, "[test] "), errors::NOT_OPENED);
    this->server = std::make_unique<testutil::Server>(server_cfg);
    ASSERT_TRUE(this->server->start_and_wait());
    auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] ", NO_DEADLINE, true));
    EXPECT_TRUE(conn);
}

/// @brief it should make a waiting command wait out the cooldown of a server that
/// rejects Sessions, so the command does not use up its last ones.
TEST_F(SessionLimitPoolTest, WaitingCommandKeepsCooldownAfterRejectedSessions) {
    const auto now = std::chrono::steady_clock::now();
    Pool pool(testutil::create_store(), {.now = [now] { return now; }});
    auto held1 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    auto held2 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    for (int i = 0; i < 3; ++i)
        ASSERT_OCCURRED_AS_P(
            pool.acquire(conn_cfg, "[test] "),
            errors::SESSION_REJECTED
        );
    auto [conn, err] = pool.acquire(
        conn_cfg,
        "[test] ",
        std::chrono::steady_clock::time_point::max(),
        true
    );
    EXPECT_EQ(err.data(), BREAKER_OPEN_TEXT);
}

/// @brief it should close a connection that no one used for the idle timeout, with no
/// call to the Pool.
TEST_F(SessionLimitPoolTest, ClosesIdleConnections) {
    Pool pool(
        testutil::create_store(),
        {.idle_timeout = std::chrono::milliseconds(200)}
    );
    auto held = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    { auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] ")); }
    EXPECT_EQ(pool.size(), 2);
    ASSERT_EVENTUALLY_EQ(pool.size(), 1);
    held = Pool::Connection(nullptr, nullptr, "");
    EXPECT_EQ(pool.available_count(conn_cfg.endpoint), 1);
    ASSERT_EVENTUALLY_EQ(pool.size(), 0);
}

/// @brief it should close the channel of a call that the server does not answer in
/// time, so the next acquire connects again with the same Session instead of probing
/// first.
TEST_F(SessionLimitPoolTest, TimeoutClosesChannel) {
    Pool pool(testutil::create_store());
    conn_cfg.client_timeout_ms = 250;
    auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    const auto client = conn.shared();
    types::ReadRequestBuilder builder;
    builder.add_node(UA_NODEID_NUMERIC(0, UA_NS0ID_SERVER_SERVERSTATUS_CURRENTTIME));
    this->server->stall(x::telem::SECOND);
    ASSERT_OCCURRED_AS_P(conn.read(builder.build()), errors::UNREACHABLE);
    ASSERT_OCCURRED_AS(lost(conn.get()), errors::NO_CONNECTION);
    std::this_thread::sleep_for(std::chrono::milliseconds(1100));
    conn = Pool::Connection(nullptr, nullptr, "");
    conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    EXPECT_EQ(conn.get(), client.get());
    EXPECT_EQ(pool.size(), 1);
}

/// @brief it should record the time of the last reply from the server.
TEST_F(SessionLimitPoolTest, LastReply) {
    Pool pool(testutil::create_store());
    EXPECT_EQ(pool.last_reply(conn_cfg), x::telem::Timestamp());
    const auto before = x::telem::Timestamp::now();
    auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    EXPECT_GE(pool.last_reply(conn_cfg), before);
    Config other = conn_cfg;
    other.password = "other";
    EXPECT_EQ(pool.last_reply(other), x::telem::Timestamp());
}

/// @brief it should not send a request on a lost connection, since open62541 would
/// connect again inside the call.
TEST_F(SessionLimitPoolTest, ReadOnLostConnection) {
    Pool pool(testutil::create_store());
    auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    UA_Client_disconnectSecureChannel(conn.get());
    types::ReadRequestBuilder builder;
    builder.add_node(UA_NODEID_NUMERIC(0, UA_NS0ID_SERVER_SERVERSTATUS_CURRENTTIME));
    ASSERT_OCCURRED_AS_P(conn.read(builder.build()), errors::NO_CONNECTION);
    ASSERT_OCCURRED_AS(lost(conn.get()), errors::NO_CONNECTION);
}

/// @brief After 3 consecutive connection failures, the circuit breaker trips
/// and rejects acquire() immediately without attempting network I/O.
///
/// On main: no circuit breaker exists, so every acquire() attempts connect()
/// even when the server is down, hammering the endpoint.
///
/// With the update: after three failures, the breaker opens and acquire() returns an
/// error instantly during the cooldown window.
TEST_F(SessionLimitPoolTest, CircuitBreakerTripsAfterFailures) {
    const auto now = std::chrono::steady_clock::now();
    Pool pool(testutil::create_store(), {.now = [now] { return now; }});

    // Fill the server's Session table so all connection attempts fail.
    auto held1 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    auto held2 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));

    // First 3 failures should attempt connection (and fail)
    for (int i = 0; i < 3; ++i)
        ASSERT_OCCURRED_AS_P(
            pool.acquire(conn_cfg, "[test] "),
            errors::SESSION_REJECTED
        );

    // 4th attempt: breaker should be tripped — reject instantly
    auto start = std::chrono::steady_clock::now();
    auto [conn, err] = pool.acquire(conn_cfg, "[test] ");
    auto elapsed = std::chrono::duration_cast<std::chrono::milliseconds>(
        std::chrono::steady_clock::now() - start
    );

    ASSERT_OCCURRED_AS(err, errors::NO_CONNECTION);
    EXPECT_FALSE(conn);

    // Should complete in <500ms (no network I/O), proving breaker rejected it
    EXPECT_LT(elapsed.count(), 500)
        << "Breaker should reject instantly, but took " << elapsed.count() << "ms";

    // Error message should mention circuit breaker
    EXPECT_EQ(err.data(), BREAKER_OPEN_TEXT);
}

/// @brief it should reject an acquire at once after the breaker opens, even when the
/// pool holds a lost connection, since connecting that connection again waits on the
/// network.
TEST_F(SessionLimitPoolTest, CircuitBreakerSkipsCleanupWhenTripped) {
    const auto now = std::chrono::steady_clock::now();
    Pool pool(testutil::create_store(), {.now = [now] { return now; }});

    // Fill the server's Session table so new connections fail.
    auto held1 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    auto held2 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));

    // Trip the breaker via three consecutive failures
    for (int i = 0; i < 3; ++i)
        ASSERT_OCCURRED_AS_P(
            pool.acquire(conn_cfg, "[test] "),
            errors::SESSION_REJECTED
        );

    // Return a lost connection to the pool. Connecting it again would succeed.
    UA_Client_disconnectSecureChannel(held1.get());
    held1 = Pool::Connection(nullptr, nullptr, "");
    EXPECT_EQ(pool.available_count(conn_cfg.endpoint), 1);

    // The breaker is open, and the pool still holds the lost entry.
    auto start = std::chrono::steady_clock::now();
    auto [conn, err] = pool.acquire(conn_cfg, "[test] ");
    auto elapsed = std::chrono::duration_cast<std::chrono::milliseconds>(
        std::chrono::steady_clock::now() - start
    );

    ASSERT_OCCURRED_AS(err, errors::NO_CONNECTION);
    EXPECT_FALSE(conn);
    EXPECT_LT(elapsed.count(), 500)
        << "Breaker should reject before reconnecting, but took " << elapsed.count()
        << "ms";
    EXPECT_EQ(err.data(), BREAKER_OPEN_TEXT);
    EXPECT_EQ(pool.available_count(conn_cfg.endpoint), 1);
}

/// @brief After the circuit breaker trips and the cooldown expires, a
/// successful probe connection resets the breaker and restores normal
/// operation.
///
/// On main: no breaker, so this test structure doesn't apply — but it
/// validates that the breaker doesn't permanently lock out an endpoint.
TEST_F(SessionLimitPoolTest, CircuitBreakerResetsOnSuccess) {
    auto now = std::chrono::steady_clock::now();
    Pool pool(
        testutil::create_store(),
        {.min_cooldown = std::chrono::milliseconds(200), .now = [&now] { return now; }}
    );

    // Fill the server's Session table to trip the breaker
    auto held1 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    auto held2 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));

    // Trip the breaker: 3 consecutive failures
    for (int i = 0; i < 3; ++i)
        ASSERT_OCCURRED_AS_P(
            pool.acquire(conn_cfg, "[test] "),
            errors::SESSION_REJECTED
        );

    {
        auto [conn, err] = pool.acquire(conn_cfg, "[test] ");
        ASSERT_OCCURRED_AS(err, errors::NO_CONNECTION);
        EXPECT_EQ(err.data(), BREAKER_OPEN_TEXT);
    }

    // Return a lost connection to the pool, so the next acquire connects it again.
    const auto client = held1.shared();
    UA_Client_disconnectSecureChannel(client.get());
    held1 = Pool::Connection(nullptr, nullptr, "");

    now += std::chrono::milliseconds(200);

    // Now acquire should succeed — breaker enters half-open, probe succeeds,
    // breaker resets
    auto conn = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    ASSERT_EQ(conn.get(), client.get());

    // Verify connection is functional
    UA_SessionState ss = UA_SESSIONSTATE_CLOSED;
    UA_SecureChannelState cs = UA_SECURECHANNELSTATE_CLOSED;
    UA_Client_getState(conn.get(), &cs, &ss, nullptr);
    EXPECT_EQ(ss, UA_SESSIONSTATE_ACTIVATED);

    // The breaker counts failures from zero again, so it stays closed after one more
    // failure.
    for (int i = 0; i < 2; ++i)
        ASSERT_OCCURRED_AS_P(
            pool.acquire(conn_cfg, "[test] "),
            errors::SESSION_REJECTED
        );
}

/// @brief 4 threads race to reconnect after a server restart with
/// max_sessions=2. Serialized connection creation should prevent all 4
/// from calling connect() simultaneously and overwhelming the session table.
///
/// On main: all 4 threads call connect() concurrently, potentially
/// creating 4 sessions and exceeding the limit.
///
/// With the update: only one thread connects at a time (serialized via
/// connect_cv_). Other threads wait and reuse the newly created connection.
TEST_F(SessionLimitPoolTest, ConcurrentChurnExhaustsSessions) {
    Pool pool(testutil::create_store());

    // Prime with 2 cached connections
    {
        auto conn1 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
        auto conn2 = ASSERT_NIL_P(pool.acquire(conn_cfg, "[test] "));
    }
    EXPECT_EQ(pool.available_count(conn_cfg.endpoint), 2);

    // Restart server — cached connections become stale
    this->server->stop();
    this->server.reset();

    server_cfg.max_sessions = 2;
    this->server = std::make_unique<testutil::Server>(server_cfg);
    ASSERT_TRUE(this->server->start_and_wait());

    // 4 threads race to acquire — serialization should keep us within
    // the session limit
    const int num_threads = 4;
    std::vector<std::thread> threads;
    std::atomic<int> success_count{0};
    std::atomic<int> error_count{0};

    threads.reserve(num_threads);
    for (int i = 0; i < num_threads; ++i) {
        threads.emplace_back([&pool, &success_count, &error_count, this]() {
            auto [conn, err] = pool.acquire(conn_cfg, "[test] ");
            if (!err && conn) {
                success_count++;
                // Hold connection briefly to simulate task usage
                std::this_thread::sleep_for(std::chrono::milliseconds(100));
            } else {
                error_count++;
            }
        });
    }

    for (auto &t: threads)
        t.join();

    // With serialization: threads connect one at a time and share
    // connections. At least 2 should succeed (the session limit).
    // Without serialization: all 4 race and some may get rejected.
    EXPECT_GE(success_count.load(), 2)
        << "At least 2 threads should succeed (session limit is 2)";
}

}
