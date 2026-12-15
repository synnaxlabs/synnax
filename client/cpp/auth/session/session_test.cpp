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
}
