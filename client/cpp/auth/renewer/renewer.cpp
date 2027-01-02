// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <utility>

#include "absl/log/log.h"

#include "client/cpp/auth/renewer/renewer.h"
#include "x/cpp/thread/thread.h"

namespace synnax::auth::renewer {
x::telem::TimeSpan until_due(
    const apikey::APIKey &key,
    const double lead,
    const x::telem::Timestamp now,
    const x::telem::TimeSpan clock_skew
) {
    const auto lifetime = key.expires - key.rotated;
    return key.expires - lifetime * lead - (now - clock_skew);
}

Renewer::Renewer(
    const Config &cfg,
    std::shared_ptr<Synnax> client,
    Save save,
    Observe observe
):
    cfg(cfg),
    client(std::move(client)),
    save(std::move(save)),
    observe(std::move(observe)),
    breaker(x::breaker::Config{.name = "api_key"}) {
    this->breaker.start();
    this->thread = std::thread([this] { this->run(); });
}

std::pair<std::unique_ptr<Renewer>, x::errors::Error> Renewer::open(
    const Config &cfg,
    std::shared_ptr<Synnax> client,
    Save save,
    Observe observe
) {
    if (const auto err = cfg.validate()) return {nullptr, err};
    // The constructor is private, so make_unique cannot call it.
    return {
        std::unique_ptr<Renewer>(
            new Renewer(cfg, std::move(client), std::move(save), std::move(observe))
        ),
        x::errors::NIL
    };
}

Renewer::~Renewer() {
    this->stop();
}

void Renewer::stop() {
    this->breaker.stop();
    if (this->thread.joinable()) this->thread.join();
}

void Renewer::notify(
    const Event event,
    const apikey::APIKey &key,
    const x::errors::Error &err
) {
    if (this->observe) this->observe(event, key, err);
}

void Renewer::back_off(const size_t failures) {
    const x::breaker::Config retry{
        .base_interval = this->cfg.retry_base_interval,
        .scale = 2,
        .max_interval = this->cfg.retry_max_interval,
    };
    this->breaker.wait_for(retry.interval(failures));
}

std::optional<apikey::APIKey> Renewer::own_key() {
    for (size_t failures = 1; this->breaker.running(); failures++) {
        auto [keys, err] = this->client->api_keys.retrieve();
        if (!err) {
            const auto credential = this->client->auth->current_session().credential;
            const auto it = std::ranges::find_if(keys, [&](const auto &k) {
                return k.key == credential;
            });
            if (it != keys.end()) return *it;
            err = x::errors::Error(
                x::errors::NOT_FOUND,
                "the key that the client logged in with was not found"
            );
        }
        LOG(WARNING) << "[api_key] failed to retrieve the API key: " << err;
        this->back_off(failures);
    }
    return std::nullopt;
}

std::optional<apikey::APIKey> Renewer::rotate(const apikey::APIKey &key) {
    for (size_t failures = 1; this->breaker.running(); failures++) {
        // The client logs in with the old key until the save, so a crash before it
        // leaves a saved key that works.
        auto [rotated, err] = this->client->auth->rotate_api_key(
            [&](const std::string &token) { return this->save_rotated(token, key); }
        );
        if (!this->breaker.running()) return std::nullopt;
        if (err.matches(ERR_INVALID_CREDENTIALS)) {
            LOG(ERROR) << "[api_key] the Core no longer accepts the API key";
            this->notify(Event::REFUSED, key, err);
            return std::nullopt;
        }
        if (err) {
            LOG(WARNING) << "[api_key] failed to rotate the API key: " << err;
            this->notify(Event::ROTATE_FAILED, key, err);
            this->back_off(failures);
            continue;
        }
        LOG(INFO) << "[api_key] rotated the API key. The new key expires at "
                  << rotated.key.expires.iso8601();
        this->notify(Event::RENEWED, rotated.key, x::errors::NIL);
        return rotated.key;
    }
    return std::nullopt;
}

x::errors::Error
Renewer::save_rotated(const std::string &token, const apikey::APIKey &key) {
    for (size_t failures = 1; this->breaker.running(); failures++) {
        const auto err = this->save(token);
        if (!err) return x::errors::NIL;
        LOG(ERROR) << "[api_key] failed to save the rotated API key: " << err;
        this->notify(Event::SAVE_FAILED, key, err);
        this->back_off(failures);
    }
    return x::errors::CANCELLED;
}

void Renewer::wait_until_due(const apikey::APIKey &key) {
    while (this->breaker.running()) {
        const auto left = until_due(
            key,
            this->cfg.renew_lead,
            x::telem::Timestamp::now(),
            this->client->connectivity->state().clock_skew
        );
        if (left <= x::telem::TimeSpan::ZERO()) return;
        // A later connectivity check can measure another skew.
        this->breaker.wait_for(std::min(left, x::telem::TimeSpan(x::telem::MINUTE)));
    }
}

void Renewer::run() {
    x::thread::set_name("api_key");
    if (!this->client->auth->uses_api_key()) return;
    auto key = this->own_key();
    while (key && key->expires != x::telem::TIMESTAMP_MAX) {
        this->wait_until_due(*key);
        if (!this->breaker.running()) return;
        if (!this->save) {
            LOG(WARNING) << "[api_key] the API key expires at "
                         << key->expires.iso8601()
                         << ". The Core then ends its sessions and closes their "
                            "streams.";
            this->notify(Event::EXPIRES_SOON, *key, x::errors::NIL);
            return;
        }
        key = this->rotate(*key);
    }
}
}
