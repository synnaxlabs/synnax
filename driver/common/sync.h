// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <cstdint>
#include <functional>
#include <memory>
#include <mutex>
#include <optional>
#include <ranges>
#include <string>
#include <unordered_map>
#include <unordered_set>
#include <utility>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/rack/key.h"
#include "client/cpp/status/text.h"
#include "client/cpp/status/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/patch/types.gen.h"
#include "x/cpp/telem/telem.h"

#include "driver/common/common.h"
#include "driver/errors/errors.h"

namespace driver::common {
/// @brief how long a resource's status must stay unchanged before a scan on another
/// rack takes the resource over.
const auto TAKEOVER_THRESHOLD = x::telem::SECOND * 30;

/// @brief how long Sync waits before it sends again a resource that the Core refused.
/// The wait doubles each time the Core refuses the resource again, up to
/// MAX_REFUSAL_BACKOFF.
const auto REFUSAL_BACKOFF = x::telem::SECOND * 30;
/// @brief the longest wait before Sync sends a refused resource again.
const auto MAX_REFUSAL_BACKOFF = x::telem::MINUTE * 10;

/// @brief returned by a scanner whose scan failed in part. The scan task reports the
/// error as a warning.
inline const x::errors::Error PARTIAL_SCAN_ERROR = driver::errors::BASE_ERROR.sub(
    "partial_scan"
);

/// @brief returned by Sync::sync when it saved the scan, but the Core refused to create
/// some of the resources that the scan found.
inline const x::errors::Error REFUSED_ERROR = PARTIAL_SCAN_ERROR.sub("refused");

/// @brief returns one error for two sync errors. An error that is not REFUSED_ERROR
/// wins, and two REFUSED_ERROR errors join their descriptions.
inline x::errors::Error
join_sync_errors(const x::errors::Error &a, const x::errors::Error &b) {
    if (!a) return b;
    if (!b) return a;
    if (!a.matches(REFUSED_ERROR)) return a;
    if (!b.matches(REFUSED_ERROR)) return b;
    return {REFUSED_ERROR, a.data() + " " + b.data()};
}

/// @brief returns a set of each field that differs between the JSON objects stored and
/// merged. A field that merged lacks gets a null value.
inline std::vector<x::patch::Set>
diff_sets(const x::json::json &stored, const x::json::json &merged) {
    std::vector<x::patch::Set> sets;
    for (const auto &field: merged.items())
        if (!stored.contains(field.key()) || stored.at(field.key()) != field.value())
            sets.push_back({.path = {field.key()}, .value = field.value()});
    for (const auto &field: stored.items())
        if (!merged.contains(field.key())) sets.push_back({.path = {field.key()}});
    return sets;
}

/// @brief stores the resources of one type and tells them apart. One implementation
/// exists per resource type, such as the NI device or the NI chassis.
template<typename D>
struct Store {
    virtual ~Store() = default;

    /// @brief returns the key that matches found hardware to a stored resource, such as
    /// the serial number when the hardware has one.
    [[nodiscard]] virtual std::string match_key(const D &resource) const = 0;

    /// @brief returns stored with the identity group of found, and the configuration
    /// group of stored.
    [[nodiscard]] virtual D merge_identity(D stored, const D &found) const = 0;

    /// @brief retrieves the resources on the rack, with their statuses.
    virtual std::pair<std::vector<D>, x::errors::Error>
    retrieve(synnax::rack::Key rack) = 0;

    /// @brief retrieves the stored resource that matches found, on any rack, with its
    /// status.
    /// @returns no resource when none matches.
    virtual std::pair<std::optional<D>, x::errors::Error> find(const D &found) = 0;

    /// @brief creates the resources, and sets the key of each one. It creates all of
    /// them or none.
    virtual x::errors::Error create(std::vector<D> &resources) = 0;

    /// @brief writes the identity fields of merged that differ from stored, and keeps
    /// the configuration group as stored.
    virtual x::errors::Error update_identity(const D &stored, const D &merged) = 0;

    /// @brief writes the status of each resource. It sets the owner and the details of
    /// each status from the resource and the status variant.
    virtual x::errors::Error set_statuses(const std::vector<D> &resources) = 0;
};

/// @brief keeps the stored resources of one type in step with the hardware that a scan
/// finds on a rack. It creates new hardware with both field groups, writes only the
/// identity group after that, takes hardware over from a rack that has gone silent,
/// and marks hardware that a scan no longer finds as disconnected. It never deletes.
/// When the status details of D have a `connected` field, Sync sets it: true for
/// hardware that the latest scan found, false otherwise.
/// When the Core refuses to create a resource as invalid, Sync creates the others. It
/// sends the refused resource again once a scan finds it with a changed identity, or
/// once its backoff ends.
/// Sync is safe for concurrent use. Calls to sync run one at a time, and signals do not
/// wait for the store calls of a scan.
template<typename D>
class Sync {
    std::unique_ptr<Store<D>> store;
    synnax::rack::Key rack;
    std::string log_prefix;
    x::telem::TimeSpan takeover_threshold;
    std::function<x::telem::Timestamp()> now;
    /// @brief held for a whole scan, so two scans do not create the same hardware.
    std::mutex scan_mu;
    std::mutex mu;
    /// @brief the tracked resources by match key.
    std::unordered_map<std::string, D> tracked;
    /// @brief the epoch of the last set or delete signal for each match key, so that
    /// a scan keeps a change that a signal made while the scan called the store.
    std::unordered_map<std::string, std::uint64_t> versions;
    /// @brief the epoch of the delete signal for each deleted key, as a scan can find
    /// hardware under the key of a resource that Sync does not track.
    std::unordered_map<decltype(D::key), std::uint64_t> deleted;
    /// @brief counts every set and delete signal.
    std::uint64_t epoch = 0;
    /// @brief the last status time that another rack reported for each match key, and
    /// the local time this Sync first saw it. Requires scan_mu.
    std::unordered_map<std::string, std::pair<x::telem::Timestamp, x::telem::Timestamp>>
        reports;

    /// @brief a resource that the Core refused to create, and the error it gave.
    struct Refusal {
        D resource;
        x::errors::Error err;
        x::telem::TimeSpan backoff;
        /// @brief when Sync can send the resource again.
        x::telem::Timestamp retry_at;
    };

    /// @brief the refused resources that the latest scan found, by match key. Sync
    /// writes it under scan_mu and mu.
    std::unordered_map<std::string, Refusal> refusals;

    /// @brief a found resource and what the scan decided for it.
    struct Result {
        std::string match;
        std::uint64_t version = 0;
        D resource;
    };

    /// @brief returns the error that a scan reports for a refused resource, as one
    /// sentence.
    static x::errors::Error refused_error(const std::string &match, const Refusal &r) {
        return {
            r.err,
            "The Core refused to create " + r.resource.name + " (" + match +
                "): " + error_sentence(r.err),
        };
    }

    /// @brief creates the resources of to_create, and drops each one that it fails to
    /// create. When the Core refuses the batch, it creates them one at a time, so that
    /// one refused resource does not block the others. Requires scan_mu.
    void create(
        std::vector<Result> &to_create,
        std::vector<x::errors::Error> &refused,
        const std::function<void(const x::errors::Error &)> &keep
    ) {
        std::vector<D> batch;
        batch.reserve(to_create.size());
        for (auto &res: to_create) {
            synnax::status::make_displayable(res.resource.status.value());
            batch.push_back(res.resource);
        }
        const auto err = this->store->create(batch);
        if (!err) {
            for (std::size_t i = 0; i < batch.size(); i++)
                to_create[i].resource = std::move(batch[i]);
            return;
        }
        if (to_create.size() == 1 || !invalid(err)) {
            LOG(WARNING) << this->log_prefix << "failed to create resources: " << err;
            if (to_create.size() == 1 && invalid(err))
                this->refuse(to_create.front(), err, refused);
            else
                keep(err);
            to_create.clear();
            return;
        }
        std::vector<Result> created;
        for (auto &res: to_create) {
            std::vector<D> one{res.resource};
            if (const auto one_err = this->store->create(one)) {
                LOG(WARNING) << this->log_prefix << "failed to create "
                             << res.resource.name << ": " << one_err;
                if (invalid(one_err))
                    this->refuse(res, one_err, refused);
                else
                    keep(one_err);
                continue;
            }
            res.resource = std::move(one.at(0));
            created.push_back(std::move(res));
        }
        to_create = std::move(created);
    }

    /// @brief returns whether the Core refused a resource for its own fields, and not
    /// for a cause that applies to the whole request, such as a permission.
    [[nodiscard]] static bool invalid(const x::errors::Error &err) {
        return err.matches(x::errors::VALIDATION);
    }

    /// @brief records that the Core refused to create res. Requires scan_mu.
    void refuse(
        Result &res,
        const x::errors::Error &err,
        std::vector<x::errors::Error> &refused
    ) {
        auto backoff = REFUSAL_BACKOFF;
        if (const auto it = this->refusals.find(res.match); it != this->refusals.end())
            backoff = std::min(it->second.backoff * 2, MAX_REFUSAL_BACKOFF);
        Refusal refusal{
            .resource = std::move(res.resource),
            .err = err,
            .backoff = backoff,
            .retry_at = this->now() + backoff,
        };
        refused.push_back(refused_error(res.match, refusal));
        std::lock_guard lock(this->mu);
        this->refusals.insert_or_assign(res.match, std::move(refusal));
    }

    /// @brief returns whether a scan on this rack can move stored to this rack. A
    /// resource moves when another rack has not changed its status for the takeover
    /// threshold. It measures with the local clock only, as rack clocks can differ.
    /// Requires scan_mu.
    [[nodiscard]] bool can_take_over(const std::string &match, const D &stored) {
        if (stored.rack == this->rack) return true;
        if (!stored.status.has_value()) return true;
        const auto now = this->now();
        auto [it, inserted] = this->reports
                                  .try_emplace(match, stored.status->time, now);
        if (inserted || it->second.first != stored.status->time) {
            it->second = {stored.status->time, now};
            return false;
        }
        return now - it->second.second >= this->takeover_threshold;
    }

    static void set_connected(D &resource, const bool connected) {
        if constexpr (requires { resource.status->details.connected; })
            resource.status->details.connected = connected;
    }

    /// @brief gives present the status that the scanner reported for found, or a
    /// success when the scanner reported none. It marks present connected even when
    /// the scanner reported an error or not connected, as a scan that finds hardware
    /// is the one source of `connected`.
    static void set_present(D &present, const D &found) {
        if (found.status.has_value())
            present.status = found.status;
        else {
            if (!present.status.has_value()) present.status.emplace();
            present.status->variant = synnax::status::VARIANT_SUCCESS;
            present.status->message = "Device present";
            present.status->description = "";
        }
        present.status->name = present.name;
        present.status->time = x::telem::Timestamp::now();
        set_connected(present, true);
    }

    /// @brief marks resource as disconnected, and keeps the time it was last seen. A
    /// resource with no status gets the current time, as the Core refuses a zero time.
    static void set_missing(D &resource) {
        if (!resource.status.has_value()) resource.status.emplace();
        resource.status->name = resource.name;
        resource.status->variant = synnax::status::VARIANT_WARNING;
        resource.status->message = "Device disconnected";
        resource.status->description = "";
        set_connected(resource, false);
    }

    /// @brief returns whether a signal after start dropped the resource with the match
    /// key or the key, as a delete or a move to another rack does. Requires mu.
    [[nodiscard]] bool dropped(
        const std::string &match,
        const decltype(D::key) &key,
        const std::uint64_t start
    ) {
        if (const auto it = this->deleted.find(key);
            it != this->deleted.end() && it->second > start)
            return true;
        const auto it = this->versions.find(match);
        return it != this->versions.end() && it->second > start &&
               !this->tracked.contains(match);
    }

    /// @brief stores the result of a scan. When a signal changed the resource while
    /// the scan called the store, it keeps the configuration group of the signal, and
    /// it skips a resource that a signal dropped. Requires mu.
    void apply(Result &res) {
        if (this->versions[res.match] == res.version) {
            this->tracked[res.match] = std::move(res.resource);
            return;
        }
        const auto it = this->tracked.find(res.match);
        if (it == this->tracked.end()) return;
        auto merged = this->store->merge_identity(it->second, res.resource);
        merged.status = std::move(res.resource.status);
        it->second = std::move(merged);
    }

    /// @brief tracks the resources that the Core holds on the rack, except those that a
    /// signal changed while it read them. Requires scan_mu.
    x::errors::Error track_held() {
        std::uint64_t start = 0;
        {
            std::lock_guard lock(this->mu);
            start = this->epoch;
        }
        auto [held, err] = this->store->retrieve(this->rack);
        if (err) return err;
        std::lock_guard lock(this->mu);
        const auto signaled = [&](const std::string &match) {
            const auto it = this->versions.find(match);
            return it != this->versions.end() && it->second > start;
        };
        // The Core can lose or gain a row without a signal, such as on a restart.
        std::unordered_set<std::string> stored;
        for (auto &res: held) {
            auto match = this->store->match_key(res);
            stored.insert(match);
            if (!signaled(match)) this->tracked[match] = std::move(res);
        }
        std::erase_if(this->tracked, [&](const auto &entry) {
            return !stored.contains(entry.first) && !signaled(entry.first);
        });
        return x::errors::NIL;
    }

public:
    Sync(
        std::unique_ptr<Store<D>> store,
        const synnax::rack::Key rack,
        std::string log_prefix,
        const x::telem::TimeSpan takeover_threshold = TAKEOVER_THRESHOLD,
        std::function<x::telem::Timestamp()> now = x::telem::Timestamp::now
    ):
        store(std::move(store)),
        rack(rack),
        log_prefix(std::move(log_prefix)),
        takeover_threshold(takeover_threshold),
        now(std::move(now)) {}

    /// @brief saves the hardware that a scan found, and the status of every tracked
    /// resource. It first tracks the resources that the Core holds on the rack, except
    /// those that a signal changed while it read them.
    /// @param found the hardware that the scan found, with both field groups set to
    /// what a new resource holds, and the status the scanner reports, if any.
    /// @param since the signals() of the scan before it read the Core. Sync skips a
    /// resource that a signal dropped after it. Defaults to the start of the call.
    /// @returns the error of the rack retrieve, which ends the scan before it changes
    /// any resource. Otherwise, the first error, after it tries every resource. With no
    /// such error, a REFUSED_ERROR that names each found resource that the Core
    /// refused to create.
    x::errors::Error sync(
        std::vector<D> found,
        const std::optional<std::uint64_t> since = std::nullopt
    ) {
        std::lock_guard scan_lock(this->scan_mu);
        x::errors::Error first_err;
        const auto keep = [&](const x::errors::Error &err) {
            if (err && !first_err) first_err = err;
        };
        std::uint64_t start = 0;
        {
            std::lock_guard lock(this->mu);
            start = since.value_or(this->epoch);
        }
        if (const auto err = this->track_held()) return err;
        std::vector<x::errors::Error> refused;
        std::vector<Result> results;
        std::vector<std::optional<D>> snapshot;
        {
            std::lock_guard lock(this->mu);
            // The last report wins, as hardware that moves can show up in two places
            // for one scan.
            std::unordered_set<std::string> seen;
            for (auto &res: std::views::reverse(found)) {
                auto match = this->store->match_key(res);
                if (!seen.insert(match).second || this->dropped(match, res.key, start))
                    continue;
                const auto it = this->tracked.find(match);
                snapshot.push_back(
                    it == this->tracked.end() ? std::nullopt : std::optional(it->second)
                );
                const auto version = this->versions[match];
                results.push_back({
                    .match = std::move(match),
                    .version = version,
                    .resource = std::move(res),
                });
            }
            std::ranges::reverse(results);
            std::ranges::reverse(snapshot);
            std::erase_if(this->refusals, [&](const auto &entry) {
                return !seen.contains(entry.first);
            });
        }
        std::vector<Result> updated;
        std::vector<Result> to_create;
        for (std::size_t i = 0; i < results.size(); i++) {
            auto &res = results[i];
            auto stored = std::move(snapshot[i]);
            if (!stored.has_value()) {
                if (const auto it = this->refusals.find(res.match);
                    it != this->refusals.end()) {
                    const auto &refusal = it->second;
                    auto merged = this->store->merge_identity(
                        refusal.resource,
                        res.resource
                    );
                    if (merged.to_json() == refusal.resource.to_json() &&
                        this->now() < refusal.retry_at) {
                        refused.push_back(refused_error(res.match, refusal));
                        continue;
                    }
                    // The refused resource holds identity that the scanner read only
                    // once, such as NI hardware.
                    res.resource = this->store->merge_identity(res.resource, merged);
                }
                auto [got, err] = this->store->find(res.resource);
                if (err) {
                    keep(err);
                    continue;
                }
                stored = std::move(got);
            }
            if (!stored.has_value()) {
                set_present(res.resource, res.resource);
                to_create.push_back(std::move(res));
                continue;
            }
            if (!this->can_take_over(res.match, *stored)) continue;
            auto merged = this->store->merge_identity(*stored, res.resource);
            if (merged.to_json() != stored->to_json()) {
                if (const auto err = this->store->update_identity(*stored, merged)) {
                    {
                        std::lock_guard lock(this->mu);
                        if (this->dropped(res.match, stored->key, start)) continue;
                    }
                    LOG(WARNING) << this->log_prefix << "failed to update "
                                 << merged.name << ": " << err;
                    keep(err);
                    // A resource that did not move stays with the other rack.
                    if (stored->rack != this->rack) continue;
                    merged = *stored;
                }
            }
            set_present(merged, res.resource);
            res.resource = std::move(merged);
            updated.push_back(std::move(res));
        }
        {
            std::lock_guard lock(this->mu);
            std::erase_if(to_create, [&](const Result &res) {
                return this->dropped(res.match, res.resource.key, start);
            });
        }
        if (!to_create.empty()) this->create(to_create, refused, keep);
        std::vector<D> statuses;
        {
            std::lock_guard lock(this->mu);
            std::unordered_set<std::string> present;
            std::vector<decltype(D::key)> present_keys;
            for (auto *results: {&updated, &to_create})
                for (auto &res: *results) {
                    this->refusals.erase(res.match);
                    present.insert(res.match);
                    present_keys.push_back(res.resource.key);
                    this->apply(res);
                }
            // A scan can find a stored resource under a new match key. The entry under
            // the old match key then holds the same resource, so it drops.
            std::erase_if(this->tracked, [&](const auto &entry) {
                return !present.contains(entry.first) &&
                       std::ranges::find(present_keys, entry.second.key) !=
                           present_keys.end();
            });
            statuses.reserve(this->tracked.size());
            for (auto &[match, res]: this->tracked) {
                if (!present.contains(match)) set_missing(res);
                statuses.push_back(res);
            }
        }
        if (!statuses.empty()) keep(this->store->set_statuses(statuses));
        if (first_err || refused.empty()) return first_err;
        std::string desc;
        for (const auto &err: refused)
            desc += (desc.empty() ? "" : " ") + err.data();
        return {REFUSED_ERROR, desc};
    }

    /// @brief tracks the resources that the Core holds on the rack, so that get sees
    /// them before the first sync.
    /// @returns the error of the rack retrieve.
    x::errors::Error load() {
        std::lock_guard scan_lock(this->scan_mu);
        return this->track_held();
    }

    /// @brief returns the count of set and delete signals so far.
    [[nodiscard]] std::uint64_t signals() {
        std::lock_guard lock(this->mu);
        return this->epoch;
    }

    /// @brief returns the tracked resource with the match key.
    [[nodiscard]] std::optional<D> get(const std::string &match_key) {
        std::lock_guard lock(this->mu);
        const auto it = this->tracked.find(match_key);
        if (it == this->tracked.end()) return std::nullopt;
        return it->second;
    }

    /// @brief returns the resource with the match key that the Core refused to create,
    /// as Sync last sent it.
    [[nodiscard]] std::optional<D> refused(const std::string &match_key) {
        std::lock_guard lock(this->mu);
        const auto it = this->refusals.find(match_key);
        if (it == this->refusals.end()) return std::nullopt;
        return it->second.resource;
    }

    /// @brief tracks a resource that the Core reports as set, so that a scan keeps the
    /// configuration group that a user wrote. It keeps the tracked status. A resource
    /// on another rack drops from the tracked set.
    void on_set(const D &resource) {
        const auto match = this->store->match_key(resource);
        std::lock_guard lock(this->mu);
        this->versions[match] = ++this->epoch;
        if (resource.rack != this->rack) {
            this->tracked.erase(match);
            return;
        }
        auto &tracked = this->tracked[match];
        auto status = std::move(tracked.status);
        tracked = resource;
        if (status.has_value()) tracked.status = std::move(status);
    }

    /// @brief stops tracking the resource with the given key.
    template<typename Key>
    void on_delete(const Key &key) {
        std::lock_guard lock(this->mu);
        this->deleted[key] = ++this->epoch;
        for (auto it = this->tracked.begin(); it != this->tracked.end(); ++it) {
            if (it->second.key != key) continue;
            this->versions[it->first] = this->epoch;
            // A scan can find a created resource under a match key from its key.
            this->versions[this->store->match_key(it->second)] = this->epoch;
            this->tracked.erase(it);
            return;
        }
    }
};
}
