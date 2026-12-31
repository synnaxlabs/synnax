// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <atomic>
#include <chrono>
#include <condition_variable>
#include <memory>
#include <mutex>
#include <optional>
#include <string>
#include <thread>
#include <vector>

#include "absl/log/scoped_mock_log.h"
#include "gmock/gmock.h"
#include "gtest/gtest.h"

#include "client/cpp/auth/renewer/renewer.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::auth::renewer {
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

/// @brief records the events of a Renewer.
struct Events {
    std::mutex mu;
    std::vector<Event> events;

    Observe observe() {
        return [this](const Event event, const apikey::APIKey &, const auto &) {
            std::lock_guard lock(this->mu);
            this->events.push_back(event);
        };
    }

    size_t count(const Event event) {
        std::lock_guard lock(this->mu);
        return std::ranges::count(this->events, event);
    }

    /// @brief returns the number of events that report a problem.
    size_t problems() {
        std::lock_guard lock(this->mu);
        return this->events.size() - std::ranges::count(this->events, Event::RENEWED);
    }
};

x::errors::Error log_in(const std::string &token) {
    auto cfg = test_client_config();
    cfg.api_key = token;
    return synnax::Synnax(cfg).auth->authenticate();
}
}

/// @brief it should wait until the lead by the clock of the Core, also when the clock
/// of this host differs.
TEST(RenewerTest, WaitsByTheClockOfTheCore) {
    const auto rotated = x::telem::Timestamp(1700000000 * x::telem::SECOND);
    const apikey::APIKey key{
        .expires = rotated + 100 * x::telem::SECOND,
        .rotated = rotated,
    };
    const auto wait = [&](const x::telem::TimeSpan &skew) {
        return until_due(key, 0.2, rotated + 10 * x::telem::SECOND + skew, skew);
    };
    ASSERT_EQ(wait(x::telem::TimeSpan(0)), 70 * x::telem::SECOND);
    ASSERT_EQ(wait(x::telem::HOUR), 70 * x::telem::SECOND);
    ASSERT_EQ(wait(x::telem::TimeSpan(0) - x::telem::HOUR), 70 * x::telem::SECOND);
}

/// @brief it should measure the lifetime from the last rotation, not from the creation.
TEST(RenewerTest, MeasuresLifetimeFromTheRotation) {
    const auto rotated = x::telem::Timestamp(1700000000 * x::telem::SECOND);
    const apikey::APIKey key{
        .created = rotated - 1000 * x::telem::SECOND,
        .expires = rotated + 100 * x::telem::SECOND,
        .rotated = rotated,
    };
    const auto wait = until_due(key, 0.2, rotated, x::telem::TimeSpan(0));
    ASSERT_EQ(wait, 80 * x::telem::SECOND);
}

/// @brief it should refuse settings that would make it retry or rotate with no wait.
TEST(RenewerTest, RefusesInvalidConfig) {
    const auto client = std::make_shared<synnax::Synnax>(test_client_config());
    for (const double lead: {0.0, 1.0})
        ASSERT_OCCURRED_AS_P(
            Renewer::open(Config{.renew_lead = lead}, client, nullptr),
            x::errors::VALIDATION
        );
    const auto [_, err] = Renewer::open(
        Config{
            .retry_base_interval = x::telem::TimeSpan(0),
            .retry_max_interval = x::telem::TimeSpan(-1),
        },
        client,
        nullptr
    );
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    ASSERT_EQ(
        err.data(),
        "renew_retry_base_interval must be positive, renew_retry_max_interval must be "
        "at least renew_retry_base_interval"
    );
}

/// @brief it should rotate the key before it expires, save the new token, and keep its
/// session. The old token should log in until the new token does, and later logins
/// should use the new token.
TEST(RenewerTest, RotatesBeforeExpiry) {
    const auto token = rack_token(4 * x::telem::SECOND);
    const auto client = token_client(token);
    ASSERT_NIL(client->auth->authenticate());
    const auto session = client->auth->current_session();
    HeldSaves saves;
    Events events;
    const auto renewer = ASSERT_NIL_P(
        Renewer::open(FAST, client, saves.save(), events.observe())
    );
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
    ASSERT_EQ(events.problems(), 0);
}

/// @brief it should keep an open stream past the first expiry of the key.
TEST(RenewerTest, KeepsStreamPastFirstExpiry) {
    auto admin = new_test_client();
    const auto channel = create_virtual_channel(admin);
    const auto client = rack_client(3 * x::telem::SECOND);
    const auto expires = x::telem::Timestamp::now() + 3 * x::telem::SECOND;
    Saved saved;
    const auto renewer = ASSERT_NIL_P(Renewer::open(FAST, client, saved.save()));
    auto streamer = ASSERT_NIL_P(
        client->telem.open_streamer(synnax::framer::StreamerConfig{{channel.key}})
    );
    auto writer = ASSERT_NIL_P(admin.telem.open_writer(
        absolute_writer_config({channel.key}, x::telem::Timestamp::now())
    ));
    float sent = 0;
    while (x::telem::Timestamp::now() < expires + x::telem::SECOND) {
        sent++;
        auto frame = x::telem::Frame(1);
        frame.emplace(channel.key, x::telem::Series(sent));
        ASSERT_NIL(writer.write(frame));
        const auto got = ASSERT_NIL_P(streamer.read());
        ASSERT_EQ(got.series->at(0).at<float>(-1), sent);
    }
    ASSERT_GE(saved.count(), 1);
    ASSERT_NIL(writer.close());
    ASSERT_NIL(streamer.close());
}

/// @brief it should log in again with the old key until it saves the new key, so the
/// old key keeps working.
TEST(RenewerTest, KeepsOldKeyUntilSaved) {
    const auto token = rack_token(4 * x::telem::SECOND);
    const auto client = token_client(token);
    ASSERT_NIL(client->auth->authenticate());
    HeldSaves saves;
    const auto renewer = ASSERT_NIL_P(
        Renewer::open(FAST, client, saves.save(), nullptr)
    );
    const CloseOnExit close{saves};
    ASSERT_FALSE(saves.wait_for(1).empty());
    ASSERT_NIL(client->auth->log_out());
    ASSERT_NIL(client->auth->authenticate());
    ASSERT_NIL(log_in(token));
}

/// @brief it should never rotate a key that never expires.
TEST(RenewerTest, KeepsKeyThatNeverExpires) {
    const auto client = rack_client(std::nullopt);
    Saved saved;
    Events events;
    const auto renewer = ASSERT_NIL_P(
        Renewer::open(FAST, client, saved.save(), events.observe())
    );
    std::this_thread::sleep_for(std::chrono::milliseconds(500));
    ASSERT_EQ(saved.count(), 0);
    ASSERT_EQ(events.problems(), 0);
}

/// @brief it should report a failed save and try the save again until it succeeds.
TEST(RenewerTest, RetriesFailedSave) {
    // Long enough that the next rotation comes seconds after the save that succeeds.
    const auto client = rack_client(6 * x::telem::SECOND);
    Saved saved;
    saved.fail_count = 3;
    Events events;
    const auto renewer = ASSERT_NIL_P(
        Renewer::open(
            Config{
                .renew_lead = 0.5,
                .retry_base_interval = 300 * x::telem::MILLISECOND,
                .retry_max_interval = 300 * x::telem::MILLISECOND,
            },
            client,
            saved.save(),
            events.observe()
        )
    );
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        events.count(Event::SAVE_FAILED),
        1,
        std::chrono::seconds(6),
        std::chrono::milliseconds(20)
    );
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        saved.count(),
        1,
        std::chrono::seconds(8),
        std::chrono::milliseconds(50)
    );
    ASSERT_EVENTUALLY_EQ(events.count(Event::RENEWED), 1);
    ASSERT_NIL(log_in(saved.last()));
}

/// @brief it should warn before expiry, and not rotate, when it cannot save a key.
TEST(RenewerTest, WarnsWhenItCannotSave) {
    const auto client = rack_client(2 * x::telem::SECOND);
    ASSERT_NIL(client->auth->authenticate());
    const auto credential = client->auth->current_session().credential;
    Events events;
    const auto renewer = ASSERT_NIL_P(
        Renewer::open(FAST, client, nullptr, events.observe())
    );
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        events.count(Event::EXPIRES_SOON),
        1,
        std::chrono::seconds(3),
        std::chrono::milliseconds(20)
    );
    ASSERT_EQ(client->auth->current_session().credential, credential);
}

/// @brief it should report an error and stop rotating when the Core refuses the key
/// because another client rotated it.
TEST(RenewerTest, ReportsRefusedKey) {
    const auto token = rack_token(2 * x::telem::SECOND);
    const auto client = token_client(token);
    ASSERT_NIL(client->auth->authenticate());
    const auto rotated = ASSERT_NIL_P(token_client(token)->auth->rotate_api_key());
    ASSERT_NIL(log_in(rotated.token));
    Saved saved;
    Events events;
    const auto renewer = ASSERT_NIL_P(
        Renewer::open(FAST, client, saved.save(), events.observe())
    );
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        events.count(Event::REFUSED),
        1,
        std::chrono::seconds(3),
        std::chrono::milliseconds(20)
    );
    ASSERT_EQ(saved.count(), 0);
}

/// @brief it should report an error at the next rotation when the key is deleted after
/// it saves the new one.
TEST(RenewerTest, ReportsKeyDeletedAfterSave) {
    const auto admin = new_test_client();
    const auto rack = ASSERT_NIL_P(admin.racks.create("key renewal"));
    const auto created = ASSERT_NIL_P(admin.api_keys.create(
        "renewed",
        synnax::rack::resource_id(rack.key),
        x::telem::Timestamp::now() + 2 * x::telem::SECOND
    ));
    std::atomic<int> saves = 0;
    Events events;
    const auto save = [&](const std::string &) {
        saves++;
        return admin.api_keys.del({created.key.key});
    };
    const auto renewer = ASSERT_NIL_P(
        Renewer::open(FAST, token_client(created.token), save, events.observe())
    );
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        events.count(Event::REFUSED),
        1,
        std::chrono::seconds(6),
        std::chrono::milliseconds(20)
    );
    ASSERT_EQ(saves, 1);
}

/// @brief it should do nothing, and log nothing, when the client did not log in with an
/// API key.
TEST(RenewerTest, NeverRotatesWithoutAKey) {
    const auto client = std::make_shared<synnax::Synnax>(test_client_config());
    absl::ScopedMockLog log(absl::MockLogDefault::kIgnoreUnexpected);
    EXPECT_CALL(log, Log(::testing::_, ::testing::_, ::testing::HasSubstr("[api_key]")))
        .Times(0);
    log.StartCapturingLogs();
    Saved saved;
    Events events;
    const auto renewer = ASSERT_NIL_P(
        Renewer::open(FAST, client, saved.save(), events.observe())
    );
    std::this_thread::sleep_for(std::chrono::milliseconds(300));
    renewer->stop();
    ASSERT_EQ(saved.count(), 0);
    ASSERT_EQ(events.problems(), 0);
}

/// @brief it should stop without waiting for the key to expire.
TEST(RenewerTest, StopsPromptly) {
    const auto client = rack_client(x::telem::HOUR);
    Saved saved;
    Events events;
    const auto renewer = ASSERT_NIL_P(
        Renewer::open(FAST, client, saved.save(), events.observe())
    );
    const auto start = std::chrono::steady_clock::now();
    renewer->stop();
    ASSERT_LT(std::chrono::steady_clock::now() - start, std::chrono::seconds(5));
    ASSERT_EQ(saved.count(), 0);
}
}
