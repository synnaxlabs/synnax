// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cmath>
#include <cstdint>
#include <functional>
#include <memory>
#include <optional>
#include <ostream>
#include <string>
#include <thread>
#include <utility>

#include "client/cpp/auth/apikey/apikey.h"
#include "client/cpp/synnax.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/log/log.h"
#include "x/cpp/telem/telem.h"

namespace synnax::auth::renewer {
/// @brief settings for the renewal of an API key.
struct Config {
    /// @brief the part of the key's lifetime that is left when it is rotated.
    double renew_lead = 0.2;
    /// @brief the wait after the first failed rotation or save.
    x::telem::TimeSpan retry_base_interval = 10 * x::telem::SECOND;
    /// @brief the longest wait between attempts.
    x::telem::TimeSpan retry_max_interval = 10 * x::telem::MINUTE;

    template<typename Parser>
    void override(Parser &p) {
        this->renew_lead = p.field("renew_lead", this->renew_lead);
        this->retry_base_interval = x::telem::span_field(
            p,
            "renew_retry_base_interval",
            this->retry_base_interval,
            x::telem::SECOND
        );
        this->retry_max_interval = x::telem::span_field(
            p,
            "renew_retry_max_interval",
            this->retry_max_interval,
            x::telem::SECOND
        );
        this->check(
            "renew_",
            [&p](const std::string &field, const std::string &message) {
                p.field_err(field, message);
            }
        );
    }

    /// @returns a validation error that names each setting out of range.
    [[nodiscard]] x::errors::Error validate() const {
        std::string message;
        this->check(
            "",
            [&message](const std::string &field, const std::string &problem) {
                if (!message.empty()) message += ", ";
                message += field + " " + problem;
            }
        );
        if (message.empty()) return x::errors::NIL;
        return x::errors::Error(x::errors::VALIDATION, message);
    }

    friend std::ostream &operator<<(std::ostream &os, const Config &cfg) {
        os << "  " << x::log::SHALE() << "API key renew lead" << x::log::RESET() << ": "
           << cfg.renew_lead << "\n"
           << "  " << x::log::SHALE() << "API key renew retry" << x::log::RESET()
           << ": " << cfg.retry_base_interval << " to " << cfg.retry_max_interval;
        return os;
    }

private:
    /// @brief calls report with the name and the problem of each setting out of range.
    /// @param retry_prefix comes before the names of the retry settings, which a config
    /// file spells differently from the fields.
    template<typename Report>
    void check(const std::string &retry_prefix, const Report &report) const {
        const auto base = retry_prefix + "retry_base_interval";
        if (std::isnan(this->renew_lead) || this->renew_lead <= 0 ||
            this->renew_lead >= 1)
            report("renew_lead", "must be greater than 0 and less than 1");
        if (this->retry_base_interval <= x::telem::TimeSpan(0))
            report(base, "must be positive");
        if (this->retry_max_interval < this->retry_base_interval)
            report(retry_prefix + "retry_max_interval", "must be at least " + base);
    }
};

/// @brief saves the token of a rotated key where the program loads its key from.
using Save = std::function<x::errors::Error(const std::string &token)>;

/// @brief what happened to the key.
enum class Event : std::uint8_t {
    /// @brief the key has a new token, and the client uses it.
    RENEWED,
    /// @brief the key expires soon, and the Renewer has no way to save a new one.
    EXPIRES_SOON,
    /// @brief a rotation failed. The Renewer tries again.
    ROTATE_FAILED,
    /// @brief the Core rotated the key, but the save failed. The Renewer saves it
    /// again, and the client uses the old token until then.
    SAVE_FAILED,
    /// @brief the Core no longer accepts the key. The Renewer stops.
    REFUSED,
};

/// @brief receives each event on the thread of the Renewer, with the key and the error
/// that caused the event. The key is the one before the rotation, except in RENEWED.
using Observe = std::function<
    void(Event event, const apikey::APIKey &key, const x::errors::Error &err)>;

/// @brief returns how long to wait before the key is due for renewal.
/// @param key the key, with times from the clock of the Core.
/// @param lead the part of the lifetime of the key that is left when it is renewed.
/// @param now the time by the clock of this host.
/// @param clock_skew how far the clock of this host is ahead of the clock of the Core.
[[nodiscard]] x::telem::TimeSpan until_due(
    const apikey::APIKey &key,
    double lead,
    x::telem::Timestamp now,
    x::telem::TimeSpan clock_skew
);

/// @brief rotates the API key that a client logged in with before the key expires, so
/// its session and streams stay open. A key that never expires is never rotated, and a
/// client that logs in another way has nothing to renew. Give
/// each process its own key: the first login with a new token ends the use of the old
/// one in every other process.
class Renewer {
    Config cfg;
    std::shared_ptr<Synnax> client;
    Save save;
    Observe observe;
    x::breaker::Breaker breaker;
    std::thread thread;

    void run();
    /// @brief waits until the key is due for renewal, or until the renewer stops.
    void wait_until_due(const apikey::APIKey &key);
    void notify(Event event, const apikey::APIKey &key, const x::errors::Error &err);
    /// @brief returns the key the client logged in with, retrying until it succeeds.
    /// Returns nothing when stopped first.
    std::optional<apikey::APIKey> own_key();
    /// @brief rotates the key, saves the new one, and returns it. Retries until it
    /// succeeds. Returns nothing when stopped first or when the Core refuses the key.
    std::optional<apikey::APIKey> rotate(const apikey::APIKey &key);
    /// @brief saves the token of a rotated key, retrying until it succeeds. Returns
    /// x::errors::CANCELLED when stopped first.
    x::errors::Error save_rotated(const std::string &token, const apikey::APIKey &key);
    /// @brief waits the backoff interval after the given number of failures.
    void back_off(size_t failures);

    Renewer(
        const Config &cfg,
        std::shared_ptr<Synnax> client,
        Save save,
        Observe observe
    );

public:
    /// @brief makes a renewer and starts it.
    /// @param save saves each new token before the client uses it, and runs again when
    /// it fails. Null when the program cannot save a key: the renewer then does not
    /// rotate it, and warns before it expires.
    /// @param observe receives what happens to the key. The renewer also logs each
    /// event. Null means that nothing receives them.
    /// @returns the renewer, or a validation error when cfg is not valid.
    static std::pair<std::unique_ptr<Renewer>, x::errors::Error> open(
        const Config &cfg,
        std::shared_ptr<Synnax> client,
        Save save,
        Observe observe = nullptr
    );

    ~Renewer();

    /// @brief stops renewal and waits for it to exit. Idempotent.
    void stop();

    Renewer(const Renewer &) = delete;
    Renewer &operator=(const Renewer &) = delete;
};
}
