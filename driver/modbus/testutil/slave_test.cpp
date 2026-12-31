// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
#include <memory>

#include "gtest/gtest.h"
#include "modbus/modbus.h"
#if defined(__linux__)
#include "absl/log/scoped_mock_log.h"
#include "gmock/gmock.h"
#include <sys/syscall.h>
#endif

#if defined(__linux__)
#include "x/cpp/testutil/syscall.h"
#endif
#include "x/cpp/testutil/testutil.h"

#include "driver/modbus/testutil/slave.h"

namespace driver::modbus::testutil {
namespace {
using Client = std::unique_ptr<modbus_t, decltype(&modbus_free)>;

Client connect(const int port) {
    Client client(modbus_new_tcp("127.0.0.1", port), modbus_free);
    EXPECT_NE(client, nullptr);
    EXPECT_EQ(modbus_connect(client.get()), 0) << modbus_strerror(errno);
    return client;
}

void expect_coil_set(const Client &client) {
    uint8_t bit = 0;
    EXPECT_EQ(modbus_read_bits(client.get(), 0, 1, &bit), 1) << modbus_strerror(errno);
    EXPECT_EQ(bit, 1);
}
}

/// @brief it should serve a new client after an earlier client disconnects.
TEST(Slave, ServesNewClientAfterClientDisconnects) {
    SlaveConfig config;
    config.port = 0;
    config.coils[0] = 1;
    Slave slave(config);
    ASSERT_NIL(slave.start());

    auto first = connect(slave.port());
    expect_coil_set(first);
    modbus_close(first.get());

    const auto second = connect(slave.port());
    expect_coil_set(second);
    modbus_close(second.get());
}

/// @brief it should listen on the same port again after a stop.
TEST(Slave, RestartsOnTheSamePortAfterStop) {
    SlaveConfig config;
    config.coils[0] = 1;
    const auto slave = ASSERT_NIL_P(start_restartable(config));
    EXPECT_EQ(slave->port(), config.port);
    EXPECT_LT(config.port, EPHEMERAL_PORT_START);
    slave->stop();
    ASSERT_NIL(slave->start());

    const auto client = connect(config.port);
    expect_coil_set(client);
    modbus_close(client.get());
}

#if defined(__linux__)
namespace {
/// @brief starts a slave on a thread with refusals, which its server loop inherits.
void start_refused(Slave &slave, const std::vector<x::testutil::Refusal> &refusals) {
    x::testutil::with_refused(refusals, [&] { ASSERT_NIL(slave.start()); });
}
}

/// @brief it should log why it cannot accept a client, and still stop.
TEST(Slave, LogsARefusedAccept) {
    absl::ScopedMockLog log(absl::MockLogDefault::kIgnoreUnexpected);
    std::atomic<bool> logged = false;
    EXPECT_CALL(log, Log(testing::_, testing::_, "Accept error: Too many open files"))
        .Times(testing::AtLeast(1))
        .WillRepeatedly([&] { logged = true; });
    log.StartCapturingLogs();
    SlaveConfig config;
    config.port = 0;
    Slave slave(config);
    ASSERT_NO_FATAL_FAILURE(start_refused(
        slave,
        {
            {.call = SYS_accept, .err = EMFILE},
            {.call = SYS_accept4, .err = EMFILE},
        }
    ));
    const auto client = connect(slave.port());
    ASSERT_EVENTUALLY_TRUE(logged.load());
    slave.stop();
    EXPECT_EQ(slave.connections(), 0);
    modbus_close(client.get());
}

/// @brief it should log why it cannot wait for clients, and still stop.
TEST(Slave, LogsARefusedSelect) {
    absl::ScopedMockLog log(absl::MockLogDefault::kIgnoreUnexpected);
    std::atomic<bool> logged = false;
    EXPECT_CALL(log, Log(testing::_, testing::_, "Select error: Bad file descriptor"))
        .WillOnce([&] { logged = true; });
    log.StartCapturingLogs();
    SlaveConfig config;
    config.port = 0;
    Slave slave(config);
    ASSERT_NO_FATAL_FAILURE(start_refused(
        slave,
        {
#ifdef SYS_select
            {.call = SYS_select, .err = EBADF},
#endif
            {.call = SYS_pselect6, .err = EBADF},
        }
    ));
    ASSERT_EVENTUALLY_TRUE(logged.load());
    slave.stop();
}

/// @brief it should return why it cannot open the pseudo-terminal of a serial slave.
TEST(Slave, SerialStartReturnsTheErrorOfThePseudoTerminal) {
    SlaveConfig config;
    config.serial = true;
    Slave slave(config);
    x::testutil::with_refused({{.call = SYS_openat, .err = EMFILE}}, [&] {
        EXPECT_EQ(
            slave.start().type(),
            "Failed to open a pseudo-terminal: Too many open files"
        );
    });
    ASSERT_NIL(slave.start());
}
#endif
}
