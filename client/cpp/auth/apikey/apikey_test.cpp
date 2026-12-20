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
#include <thread>

#include "gtest/gtest.h"

#include "client/cpp/auth/apikey/apikey.h"
#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::auth::apikey {
namespace {
synnax::Synnax keyed_client(const std::string &token) {
    auto cfg = test_client_config();
    cfg.api_key = token;
    return synnax::Synnax(cfg);
}

bool holds(const std::vector<APIKey> &keys, const Key &key) {
    return std::ranges::any_of(keys, [&](const APIKey &k) { return k.key == key; });
}
}

/// @brief it should create a key, log in with it, list it, and delete it.
TEST(TestAPIKeys, Lifecycle) {
    auto client = new_test_client();
    const auto created = ASSERT_NIL_P(client.api_keys.create("cpp"));
    ASSERT_TRUE(created.token.starts_with("syk_"));
    ASSERT_EQ(created.key.name, "cpp");
    ASSERT_EQ(created.key.subject.type, "user");
    const auto keyed = keyed_client(created.token);
    ASSERT_NIL(keyed.auth->authenticate());
    const auto session = keyed.auth->current_session();
    ASSERT_EQ(session.credential, created.key.key);
    ASSERT_EQ(session.subject.key, created.key.subject.key);
    ASSERT_TRUE(holds(ASSERT_NIL_P(client.api_keys.retrieve()), created.key.key));
    ASSERT_NIL(client.api_keys.del({created.key.key}));
    ASSERT_FALSE(holds(ASSERT_NIL_P(client.api_keys.retrieve()), created.key.key));
}

/// @brief it should fail the next request of a client whose key was deleted.
TEST(TestAPIKeys, DeletedKey) {
    auto client = new_test_client();
    const auto created = ASSERT_NIL_P(client.api_keys.create("deleted"));
    const auto keyed = keyed_client(created.token);
    ASSERT_NIL(keyed.auth->authenticate());
    ASSERT_NIL(client.api_keys.del({created.key.key}));
    ASSERT_OCCURRED_AS_P(keyed.api_keys.retrieve(), ERR);
}

/// @brief it should create a key with an expiry and fail requests once it passes.
TEST(TestAPIKeys, Expiry) {
    auto client = new_test_client();
    const auto never = ASSERT_NIL_P(client.api_keys.create("never"));
    ASSERT_EQ(never.key.expires, x::telem::TIMESTAMP_MAX);
    const auto at = x::telem::Timestamp::now() + x::telem::DAY;
    const auto fixed = ASSERT_NIL_P(client.api_keys.create("at", {}, at));
    ASSERT_EQ(fixed.key.expires, at);
    const auto day = ASSERT_NIL_P(client.api_keys.create("day", {}, x::telem::DAY));
    ASSERT_EQ(day.key.expires, day.key.created + x::telem::DAY);
    ASSERT_NIL(client.api_keys.del({fixed.key.key, day.key.key}));
    const auto created = ASSERT_NIL_P(
        client.api_keys.create("short", {}, x::telem::SECOND)
    );
    ASSERT_EQ(created.key.expires, created.key.created + x::telem::SECOND);
    const auto keyed = keyed_client(created.token);
    ASSERT_NIL(keyed.auth->authenticate());
    std::this_thread::sleep_for(std::chrono::milliseconds(1500));
    ASSERT_OCCURRED_AS_P(keyed.api_keys.retrieve(), ERR);
    ASSERT_NIL(client.api_keys.del({never.key.key, created.key.key}));
}

/// @brief it should replace the key the client logged in with and keep its session.
/// The old key should log in until the new key does, and later logins should use the
/// new key.
TEST(TestAPIKeys, Rotate) {
    auto client = new_test_client();
    const auto created = ASSERT_NIL_P(client.api_keys.create("rotated"));
    const auto keyed = keyed_client(created.token);
    ASSERT_NIL(keyed.auth->authenticate());
    const auto session = keyed.auth->current_session();
    const auto rotated = ASSERT_NIL_P(keyed.auth->rotate_api_key());
    ASSERT_EQ(rotated.key.key, created.key.key);
    ASSERT_NE(rotated.token, created.token);
    ASSERT_EQ(rotated.key.name, "rotated");
    ASSERT_EQ(rotated.key.subject, created.key.subject);
    ASSERT_NIL_P(keyed.api_keys.retrieve());
    ASSERT_EQ(keyed.auth->current_session().key, session.key);
    ASSERT_NIL(keyed_client(created.token).auth->authenticate());
    ASSERT_NIL(keyed_client(rotated.token).auth->authenticate());
    ASSERT_OCCURRED_AS(
        keyed_client(created.token).auth->authenticate(),
        ERR_INVALID_CREDENTIALS
    );
    const auto again = ASSERT_NIL_P(keyed.auth->rotate_api_key());
    ASSERT_NE(again.token, rotated.token);
    ASSERT_EQ(keyed.auth->current_session().key, session.key);
    ASSERT_NIL(keyed.auth->log_out());
    ASSERT_NIL(keyed.auth->authenticate());
    ASSERT_EQ(keyed.auth->current_session().credential, again.key.key);
    ASSERT_NIL(client.api_keys.del({again.key.key}));
}

/// @brief it should log in with the new key on a client that shares the login of the
/// client that rotated it.
TEST(TestAPIKeys, RotateSharedLogin) {
    const auto client = new_test_client();
    const auto created = ASSERT_NIL_P(client.api_keys.create("shared"));
    const auto owner = keyed_client(created.token);
    auto cfg = test_client_config();
    cfg.api_key = created.token;
    const synnax::Synnax sharer(cfg, {}, owner.auth);
    ASSERT_NIL_P(sharer.api_keys.retrieve());
    const auto rotated = ASSERT_NIL_P(owner.auth->rotate_api_key());
    // The old key stops working once the new one logs in.
    ASSERT_NIL(keyed_client(rotated.token).auth->authenticate());
    ASSERT_NIL(owner.auth->log_out());
    ASSERT_NIL_P(sharer.api_keys.retrieve());
    ASSERT_NIL(client.api_keys.del({created.key.key}));
}

/// @brief it should keep the session open when a client that shares it closes.
TEST(TestAPIKeys, SharedLoginOutlivesSharer) {
    const auto owner = new_test_client();
    ASSERT_NIL(owner.auth->authenticate());
    const auto session = owner.auth->current_session().key;
    {
        const synnax::Synnax sharer(test_client_config(), {}, owner.auth);
        ASSERT_NIL_P(sharer.api_keys.retrieve());
    }
    ASSERT_NIL_P(owner.api_keys.retrieve());
    ASSERT_EQ(owner.auth->current_session().key, session);
}

/// @brief it should refuse to rotate when the client logged in with a password.
TEST(TestAPIKeys, RotatePasswordSession) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(client.auth->rotate_api_key(), x::errors::VALIDATION);
}

/// @brief it should reject a key the Core never issued.
TEST(TestAPIKeys, UnknownKey) {
    const auto keyed = keyed_client("syk_00000000-0000-0000-0000-000000000000secret");
    ASSERT_OCCURRED_AS(keyed.auth->authenticate(), ERR);
}
}
