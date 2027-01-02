// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::auth::session {
/// @brief it should log in again on the next request after ending its own session.
TEST(TestSessions, DeleteOwnSessionLogsInAgain) {
    auto client = new_test_client();
    ASSERT_NIL(client.auth->authenticate());
    const auto ended = client.auth->current_session().key;
    ASSERT_NIL(client.sessions.del({ended}));
    ASSERT_NIL_P(client.api_keys.retrieve());
    const auto next = client.auth->current_session().key;
    ASSERT_FALSE(next.is_nil());
    ASSERT_NE(next.to_string(), ended.to_string());
}

/// @brief it should not log in again with a password when another client ends its
/// session, until the caller does.
TEST(TestSessions, RevokedPasswordSessionStaysEnded) {
    const auto admin = new_test_client();
    auto client = new_test_client();
    ASSERT_NIL(client.auth->authenticate());
    ASSERT_NIL(admin.sessions.del({client.auth->current_session().key}));
    ASSERT_OCCURRED_AS_P(client.api_keys.retrieve(), ERR_SESSION_REVOKED);
    ASSERT_OCCURRED_AS_P(client.api_keys.retrieve(), ERR_SESSION_REVOKED);
    ASSERT_NIL(client.auth->authenticate());
    ASSERT_NIL_P(client.api_keys.retrieve());
}

/// @brief it should bring a rack with a valid API key back after its session ends.
TEST(TestSessions, RevokedRackLogsInAgain) {
    const auto admin = new_test_client();
    const auto rack = ASSERT_NIL_P(admin.racks.create("revoked rack"));
    const auto key = ASSERT_NIL_P(
        admin.api_keys.create("rack key", synnax::rack::resource_id(rack.key))
    );
    auto conn = test_client_config();
    conn.username.clear();
    conn.password.clear();
    conn.api_key = key.token;
    const auto driver = Synnax(conn);
    ASSERT_NIL(driver.auth->authenticate());
    const auto ended = driver.auth->current_session().key;
    ASSERT_NIL(admin.sessions.del({ended}));
    ASSERT_NIL_P(driver.racks.retrieve(rack.key));
    ASSERT_NE(driver.auth->current_session().key.to_string(), ended.to_string());
    ASSERT_NIL(admin.api_keys.del({key.key.key}));
}
}
