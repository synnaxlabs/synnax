// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
#include <chrono>
#include <condition_variable>
#include <memory>
#include <mutex>
#include <optional>
#include <string>
#include <thread>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/rack/key/key.h"

namespace driver::rack::key {
namespace {
const Config FAST{
    .renew_lead = 0.5,
    .retry_base_interval = 50 * x::telem::MILLISECOND,
    .retry_max_interval = 100 * x::telem::MILLISECOND,
};

/// @brief records the tokens that a Renewer saves, and fails the first fail_count
/// saves.
struct Saved {
    std::mutex mu;
    std::vector<std::string> tokens;
    int fail_count = 0;
    int attempts = 0;

    Save save() {
        return [this](const std::string &token) {
            std::lock_guard lock(this->mu);
            if (this->attempts++ < this->fail_count)
                return x::errors::Error(x::errors::VALIDATION, "disk full");
            this->tokens.push_back(token);
            return x::errors::NIL;
        };
    }

    size_t count() {
        std::lock_guard lock(this->mu);
        return this->tokens.size();
    }

    std::string last() {
        std::lock_guard lock(this->mu);
        return this->tokens.back();
    }
};

/// @brief records the tokens that a Renewer saves, and holds each save until the test
/// releases it, so the Renewer cannot rotate again in between.
struct HeldSaves {
    std::mutex mu;
    std::condition_variable cv;
    std::vector<std::string> tokens;
    size_t released = 0;
    bool closed = false;

    Save save() {
        return [this](const std::string &token) {
            std::unique_lock lock(this->mu);
            this->tokens.push_back(token);
            const auto n = this->tokens.size();
            this->cv.notify_all();
            this->cv.wait(lock, [&] { return this->closed || this->released >= n; });
            return x::errors::NIL;
        };
    }

    /// @brief waits for the nth save and returns its token, or "" when none comes.
    std::string wait_for(const size_t n) {
        std::unique_lock lock(this->mu);
        this->cv.wait_for(lock, std::chrono::seconds(10), [&] {
            return this->tokens.size() >= n;
        });
        if (this->tokens.size() < n) return "";
        return this->tokens[n - 1];
    }

    /// @brief lets the oldest held save finish.
    void release() {
        std::lock_guard lock(this->mu);
        this->released++;
        this->cv.notify_all();
    }

    /// @brief lets every save finish at once, now and later.
    void close() {
        std::lock_guard lock(this->mu);
        this->closed = true;
        this->cv.notify_all();
    }
};

/// @brief closes saves when it goes out of scope, so a Renewer declared before it can
/// stop.
struct CloseOnExit {
    HeldSaves &saves;
    ~CloseOnExit() { this->saves.close(); }
};

/// @brief returns the token of a new rack's key that expires after lifetime, or never
/// when lifetime is empty.
std::string rack_token(const std::optional<x::telem::TimeSpan> &lifetime) {
    const auto admin = new_test_client();
    const auto rack = ASSERT_NIL_P(admin.racks.create("key renewal"));
    auto expires = x::telem::TIMESTAMP_MAX;
    if (lifetime) expires = x::telem::Timestamp::now() + *lifetime;
    const auto created = ASSERT_NIL_P(
        admin.api_keys.create("renewed", synnax::rack::resource_id(rack.key), expires)
    );
    return created.token;
}

std::shared_ptr<synnax::Synnax> token_client(const std::string &token) {
    auto cfg = test_client_config();
    cfg.api_key = token;
    return std::make_shared<synnax::Synnax>(cfg);
}

/// @brief returns a client that logs in as a new rack with a key that expires after
/// lifetime, or never when lifetime is empty.
std::shared_ptr<synnax::Synnax>
rack_client(const std::optional<x::telem::TimeSpan> &lifetime) {
    return token_client(rack_token(lifetime));
}

/// @brief returns the message of the key problem raised on alert, or "" for none.
std::string health_message(const std::shared_ptr<status::Alert> &alert) {
    const auto health = alert->get();
    if (!health) return "";
    return health->message;
}

x::errors::Error log_in(const std::string &token) {
    auto cfg = test_client_config();
    cfg.api_key = token;
    return synnax::Synnax(cfg).auth->authenticate();
}
}

/// @brief it should rotate the key before it expires, save the new token, and keep its
/// session. The old token should log in until the new token does, and later logins
/// should use the new token.
TEST(KeyRenewerTest, RotatesBeforeExpiry) {
    const auto token = rack_token(4 * x::telem::SECOND);
    const auto client = token_client(token);
    ASSERT_NIL(client->auth->authenticate());
    const auto session = client->auth->current_session();
    HeldSaves saves;
    const auto alert = std::make_shared<status::Alert>();
    const Renewer renewer(FAST, client, saves.save(), alert);
    const CloseOnExit close{saves};
    const auto first = saves.wait_for(1);
    ASSERT_FALSE(first.empty());
    ASSERT_EQ(client->auth->current_session().key, session.key);
    ASSERT_NIL_P(client->api_keys.retrieve());
    ASSERT_NIL(log_in(token));
    ASSERT_NIL(log_in(first));
    ASSERT_OCCURRED_AS(log_in(token), synnax::auth::ERR_INVALID_CREDENTIALS);
    saves.release();
    // The second rotation starts only after the first save finishes.
    ASSERT_FALSE(saves.wait_for(2).empty());
    ASSERT_NIL(client->auth->log_out());
    ASSERT_NIL(client->auth->authenticate());
    ASSERT_EQ(client->auth->current_session().credential, session.credential);
    ASSERT_EQ(health_message(alert), "");
}

/// @brief it should log in again with the old key until it saves the new key, so the
/// old key keeps working.
TEST(KeyRenewerTest, KeepsOldKeyUntilSaved) {
    const auto token = rack_token(4 * x::telem::SECOND);
    const auto client = token_client(token);
    ASSERT_NIL(client->auth->authenticate());
    HeldSaves saves;
    const Renewer
        renewer(FAST, client, saves.save(), std::make_shared<status::Alert>());
    const CloseOnExit close{saves};
    ASSERT_FALSE(saves.wait_for(1).empty());
    ASSERT_NIL(client->auth->log_out());
    ASSERT_NIL(client->auth->authenticate());
    ASSERT_NIL(log_in(token));
}

/// @brief it should never rotate a key that never expires.
TEST(KeyRenewerTest, KeepsKeyThatNeverExpires) {
    const auto client = rack_client(std::nullopt);
    Saved saved;
    const auto alert = std::make_shared<status::Alert>();
    const Renewer renewer(FAST, client, saved.save(), alert);
    std::this_thread::sleep_for(std::chrono::milliseconds(500));
    ASSERT_EQ(saved.count(), 0);
    ASSERT_EQ(health_message(alert), "");
}

/// @brief it should report a failed save and try the save again until it succeeds.
TEST(KeyRenewerTest, RetriesFailedSave) {
    // Long enough that the next rotation comes seconds after the save that succeeds.
    const auto client = rack_client(6 * x::telem::SECOND);
    Saved saved;
    saved.fail_count = 3;
    const auto alert = std::make_shared<status::Alert>();
    const Renewer renewer(
        Config{
            .renew_lead = 0.5,
            .retry_base_interval = 300 * x::telem::MILLISECOND,
            .retry_max_interval = 300 * x::telem::MILLISECOND,
        },
        client,
        saved.save(),
        alert
    );
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        health_message(alert),
        std::string("Failed to save API key"),
        std::chrono::seconds(6),
        std::chrono::milliseconds(20)
    );
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        saved.count(),
        1,
        std::chrono::seconds(8),
        std::chrono::milliseconds(50)
    );
    ASSERT_EVENTUALLY_EQ(health_message(alert), "");
    ASSERT_NIL(log_in(saved.last()));
}

/// @brief it should warn before expiry, and not rotate, when it cannot save a key.
TEST(KeyRenewerTest, WarnsWhenItCannotSave) {
    const auto client = rack_client(2 * x::telem::SECOND);
    ASSERT_NIL(client->auth->authenticate());
    const auto credential = client->auth->current_session().credential;
    const auto alert = std::make_shared<status::Alert>();
    const Renewer renewer(FAST, client, nullptr, alert);
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        health_message(alert),
        std::string("API key expires soon"),
        std::chrono::seconds(3),
        std::chrono::milliseconds(20)
    );
    ASSERT_EQ(
        alert->get().value_or(status::Health{}).variant,
        synnax::status::VARIANT_WARNING
    );
    ASSERT_EQ(client->auth->current_session().credential, credential);
}

/// @brief it should report an error and stop rotating when the Core refuses the key
/// because another client rotated it.
TEST(KeyRenewerTest, ReportsRefusedKey) {
    const auto token = rack_token(2 * x::telem::SECOND);
    const auto client = token_client(token);
    ASSERT_NIL(client->auth->authenticate());
    const auto rotated = ASSERT_NIL_P(token_client(token)->auth->rotate_api_key());
    ASSERT_NIL(log_in(rotated.token));
    Saved saved;
    const auto alert = std::make_shared<status::Alert>();
    const Renewer renewer(FAST, client, saved.save(), alert);
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        health_message(alert),
        std::string("API key not accepted"),
        std::chrono::seconds(3),
        std::chrono::milliseconds(20)
    );
    ASSERT_EQ(
        alert->get().value_or(status::Health{}).variant,
        synnax::status::VARIANT_ERROR
    );
    ASSERT_EQ(saved.count(), 0);
}

/// @brief it should report an error at the next rotation when the key is deleted after
/// it saves the new one.
TEST(KeyRenewerTest, ReportsKeyDeletedAfterSave) {
    const auto admin = new_test_client();
    const auto rack = ASSERT_NIL_P(admin.racks.create("key renewal"));
    const auto created = ASSERT_NIL_P(admin.api_keys.create(
        "renewed",
        synnax::rack::resource_id(rack.key),
        x::telem::Timestamp::now() + 2 * x::telem::SECOND
    ));
    std::atomic<int> saves = 0;
    const auto alert = std::make_shared<status::Alert>();
    const Renewer renewer(
        FAST,
        token_client(created.token),
        [&](const std::string &) {
            saves++;
            return admin.api_keys.del({created.key.key});
        },
        alert
    );
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        health_message(alert),
        std::string("API key not accepted"),
        std::chrono::seconds(6),
        std::chrono::milliseconds(20)
    );
    ASSERT_EQ(saves, 1);
}

/// @brief it should never rotate when the client did not log in with an API key.
TEST(KeyRenewerTest, NeverRotatesWithoutAKey) {
    const auto client = std::make_shared<synnax::Synnax>(test_client_config());
    Saved saved;
    const auto alert = std::make_shared<status::Alert>();
    Renewer renewer(FAST, client, saved.save(), alert);
    std::this_thread::sleep_for(std::chrono::milliseconds(300));
    renewer.stop();
    ASSERT_EQ(saved.count(), 0);
    ASSERT_EQ(health_message(alert), "");
}

/// @brief it should stop without waiting for the key to expire.
TEST(KeyRenewerTest, StopsPromptly) {
    const auto client = rack_client(x::telem::HOUR);
    Saved saved;
    const auto alert = std::make_shared<status::Alert>();
    Renewer renewer(FAST, client, saved.save(), alert);
    const auto start = std::chrono::steady_clock::now();
    renewer.stop();
    ASSERT_LT(std::chrono::steady_clock::now() - start, std::chrono::seconds(5));
    ASSERT_EQ(saved.count(), 0);
}
}
