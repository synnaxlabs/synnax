// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <optional>
#include <sstream>
#include <string>
#include <utility>

#include "absl/log/log.h"

#include "client/cpp/connection/checker.h"
#include "x/cpp/telem/clock_skew.h"

#include "core/pkg/transport/grpc/connectivity/connectivity.pb.h"

namespace synnax::connection {
const std::string TROUBLESHOOTING_URL =
    "https://docs.synnaxlabs.com/reference/client/troubleshooting";

/// @brief parses major.minor from a version string, or nullopt when it is malformed.
std::optional<std::pair<int, int>> parse_version(const std::string &v) {
    std::istringstream ss(v);
    int major = 0, minor = 0;
    char dot = 0;
    if (!(ss >> major >> dot >> minor) || dot != '.') return std::nullopt;
    return std::make_pair(major, minor);
}

/// @brief a 0.0 major.minor marks a development build, which pairs with anything.
constexpr std::pair<int, int> DEV_VERSION = {0, 0};

bool versions_compatible(const std::string &v1, const std::string &v2) {
    const auto a = parse_version(v1);
    const auto b = parse_version(v2);
    if (!a || !b) return false;
    return *a == DEV_VERSION || *b == DEV_VERSION || *a == *b;
}

bool client_is_newer(const std::string &client_ver, const std::string &node_ver) {
    return parse_version(client_ver).value_or(DEV_VERSION) >
           parse_version(node_ver).value_or(DEV_VERSION);
}

std::string create_version_warning(
    const std::string &node_version,
    const std::string &client_version,
    const bool is_client_newer
) {
    const auto *const to_upgrade = is_client_newer ? "Core" : "client";
    const auto *const slug = is_client_newer ? "core" : "client";
    const auto *const age = is_client_newer ? "old" : "new";
    std::ostringstream ss;
    ss << "The Synnax Core version ";
    if (!node_version.empty()) ss << node_version << " ";
    ss << "is too " << age << " for client version " << client_version
       << ". This may cause compatibility issues. We recommend updating the "
       << to_upgrade << ". For more information, see " << TROUBLESHOOTING_URL << "#old-"
       << slug << "-version";
    return ss.str();
}

Checker::Checker(
    std::unique_ptr<CheckClient> client,
    const x::telem::TimeSpan poll_freq,
    std::shared_ptr<Versions> versions,
    std::string name,
    const x::telem::TimeSpan clock_skew_threshold,
    std::shared_ptr<Replayable> replayable
):
    client(std::move(client)),
    poll_freq(poll_freq),
    versions(std::move(versions)),
    client_version(this->versions->client_version()),
    name(std::move(name)),
    clock_skew_threshold(clock_skew_threshold.abs()),
    replayable(std::move(replayable)),
    running(true) {
    this->current_state.client_version = this->client_version;
    this->current_state.clock_skew_threshold = this->clock_skew_threshold;
    this->check();
    this->poll_thread = std::thread([this] { this->run(); });
}

std::shared_ptr<Replayable> Checker::routes() const {
    return this->replayable;
}

Checker::~Checker() {
    this->stop();
}

void Checker::stop() {
    {
        std::lock_guard lk(this->cv_mu);
        this->running = false;
    }
    this->cv.notify_all();
    if (this->poll_thread.joinable()) this->poll_thread.join();
}

State Checker::check() {
    auto prev_status = Status::DISCONNECTED;
    bool prev_skew_exceeded = false;
    {
        std::lock_guard lk(this->mu);
        prev_status = this->current_state.status;
        prev_skew_exceeded = this->current_state.clock_skew_exceeded;
    }

    x::telem::ClockSkewCalculator skew_calc;
    skew_calc.start();
    grpc::connectivity::CheckRequest req;
    req.set_replayable_hash(this->replayable->hash());
    auto [res, err] = this->client->send("/connectivity/check", req);

    State snapshot;
    {
        std::lock_guard lk(this->mu);
        if (err) {
            this->versions->forget_core();
            this->current_state.status = Status::FAILED;
            this->current_state.error = err;
            this->current_state.message = err.message();
        } else {
            this->replayable->update(res);
            skew_calc.end(x::telem::Timestamp(res.node_time()));
            // The skew is off by up to half the round trip. A check too slow to tell
            // whether the skew is excessive keeps the last skew, unless the two differ
            // by more than the round trip.
            const auto skew = skew_calc.skew();
            const auto error = skew_calc.round_trip() / 2;
            const bool exceeded = skew_calc.exceeds(this->clock_skew_threshold + error);
            const bool in_sync = skew.abs() + error <= this->clock_skew_threshold;
            const auto change = skew - this->current_state.clock_skew;
            if (exceeded || in_sync || change.abs() > skew_calc.round_trip()) {
                this->current_state.clock_skew = skew;
                this->current_state.clock_skew_exceeded = exceeded;
            }
            if (exceeded && !prev_skew_exceeded) {
                const auto *direction = skew > x::telem::TimeSpan::ZERO() ? "ahead of"
                                                                          : "behind";
                LOG(WARNING) << "Measured excessive clock skew between this host and "
                                "the Synnax Core. This host is "
                             << direction << " the Synnax Core by approximately "
                             << skew.abs() << ".";
            }
            const auto &nv = res.node_version();
            this->versions->set_core(nv);
            if (nv.empty()) {
                this->current_state.client_server_compatible = false;
                if (!this->version_warned) {
                    LOG(WARNING)
                        << create_version_warning("", this->client_version, true);
                    this->version_warned = true;
                }
            } else if (!versions_compatible(this->client_version, nv)) {
                this->current_state.client_server_compatible = false;
                if (!this->version_warned) {
                    LOG(WARNING) << create_version_warning(
                        nv,
                        this->client_version,
                        client_is_newer(this->client_version, nv)
                    );
                    this->version_warned = true;
                }
            } else {
                this->current_state.client_server_compatible = true;
            }
            this->current_state.status = Status::CONNECTED;
            this->current_state.error = x::errors::NIL;
            this->current_state.message = "Connected to " +
                                          (this->name.empty() ? "cluster" : this->name);
            this->current_state.cluster_key = res.cluster_key();
            this->current_state.node_version = nv;
        }
        snapshot = this->current_state;
    }

    const bool changed = prev_status != snapshot.status ||
                         prev_skew_exceeded != snapshot.clock_skew_exceeded;
    if (changed) this->fire_handlers(snapshot);
    return snapshot;
}

State Checker::state() const {
    std::lock_guard lk(this->mu);
    return this->current_state;
}

void Checker::on_change(std::function<void(const State &)> handler) {
    std::lock_guard lk(this->mu);
    this->on_change_handlers.push_back(std::move(handler));
}

void Checker::run() {
    while (true) {
        std::unique_lock lk(this->cv_mu);
        const auto nanos = this->poll_freq.nanoseconds();
        if (this->cv.wait_for(lk, std::chrono::nanoseconds(nanos), [this] {
                return !this->running.load();
            }))
            return;
        lk.unlock();
        this->check();
    }
}

void Checker::fire_handlers(const State &s) {
    std::vector<std::function<void(const State &)>> handlers;
    {
        std::lock_guard lk(this->mu);
        handlers = this->on_change_handlers;
    }
    for (const auto &handler: handlers)
        handler(s);
}
}
