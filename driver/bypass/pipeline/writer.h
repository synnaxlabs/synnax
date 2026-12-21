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
#include <functional>
#include <memory>
#include <mutex>
#include <unordered_map>
#include <unordered_set>
#include <utility>
#include <vector>

#include "absl/log/log.h"

#include "driver/bypass/bypass.h"
#include "driver/bypass/pipeline/forwarder.h"
#include "driver/control/state.h"
#include "driver/pipeline/acquisition.h"
#include "driver/spool/spool.h"

namespace driver::bypass::pipeline {
/// @returns fn of fr, or of a shallow copy of fr that holds the time group of each
/// channel of origin when fr holds times but no groups. A filter of that copy drops the
/// time of a group with no channel left.
template<typename Fn>
auto with_groups(const Origin &origin, const x::telem::Frame &fr, const Fn &fn) {
    if (fr.groups != nullptr || fr.times == nullptr || fr.times->empty() ||
        origin.time_groups.empty())
        return fn(fr);
    auto grouped = fr.shallow_copy();
    origin.group(grouped);
    return fn(grouped);
}

/// @brief keeps the channels of a frame that a subject may write, and the time of each
/// time group that keeps a channel. Once frozen, it keeps the channels that the subject
/// held at the freeze. Safe for concurrent use.
class SubjectFilter {
    std::shared_ptr<control::States> states;
    x::control::Subject subject;
    std::shared_ptr<const Origin> origin;
    mutable std::mutex mu;
    std::shared_ptr<const std::unordered_set<synnax::channel::Key>> frozen;

public:
    /// @param time_groups the time groups of the writer of the frames.
    SubjectFilter(
        std::shared_ptr<control::States> states,
        x::control::Subject subject,
        std::vector<std::vector<synnax::channel::Key>> time_groups = {}
    ):
        states(std::move(states)),
        subject(std::move(subject)),
        origin(std::make_shared<const Origin>(0, std::move(time_groups))) {}

    [[nodiscard]] x::telem::Frame operator()(const x::telem::Frame &fr) const {
        return with_groups(*this->origin, fr, [this](const x::telem::Frame &f) {
            std::shared_ptr<const std::unordered_set<synnax::channel::Key>> held;
            {
                // Held through the read of states, so a freeze and the gate close
                // after it cannot come between the check and the read.
                std::lock_guard lock(this->mu);
                if (this->frozen == nullptr)
                    return this->states->filter(f, this->subject);
                held = this->frozen;
            }
            return keep(*held, f);
        });
    }

    /// @returns a filter that keeps the channels of keys that the subject holds now,
    /// or at the freeze once frozen.
    [[nodiscard]] Filter pin(const std::vector<synnax::channel::Key> &keys) const {
        std::shared_ptr<const std::unordered_set<synnax::channel::Key>> held;
        {
            std::lock_guard lock(this->mu);
            held = this->frozen != nullptr ? this->frozen : this->held(keys);
        }
        return [held, origin = this->origin](const x::telem::Frame &fr) {
            return with_groups(*origin, fr, [&held](const x::telem::Frame &f) {
                return keep(*held, f);
            });
        };
    }

    /// @brief keeps the channels of keys that the subject holds now for every later
    /// call.
    void freeze(const std::vector<synnax::channel::Key> &keys) {
        auto set = this->held(keys);
        std::lock_guard lock(this->mu);
        this->frozen = std::move(set);
    }

private:
    [[nodiscard]] std::shared_ptr<const std::unordered_set<synnax::channel::Key>>
    held(const std::vector<synnax::channel::Key> &keys) const {
        const auto writable = this->states->writable(this->subject, keys);
        return std::make_shared<const std::unordered_set<synnax::channel::Key>>(
            writable.begin(),
            writable.end()
        );
    }

    static x::telem::Frame keep(
        const std::unordered_set<synnax::channel::Key> &held,
        const x::telem::Frame &fr
    ) {
        return fr.keep([&held](const synnax::channel::Key key) {
            return held.contains(key);
        });
    }
};

/// @brief a pipeline Writer that publishes frames to the local bus, then hands them to
/// a Forwarder that delivers them to the Core in the background. It keeps a gate in
/// control::States, so its authority changes and its close hand channels between local
/// writers while the Core is lost.
class Writer final : public ::driver::pipeline::Writer {
    std::unique_ptr<Forwarder> forwarder;
    std::shared_ptr<control::States> states;
    synnax::framer::WriterConfig cfg;
    /// @brief the id of this writer in states.
    std::uint64_t id;
    /// @brief the spool filter of the forwarder, or null without a spool.
    std::shared_ptr<SubjectFilter> filter;
    std::shared_ptr<Bus> bus;
    /// @brief this writer and its time groups, as the bus reads them.
    std::shared_ptr<const Origin> origin;
    /// @brief publishes to the bus. It owns the bus and the origin, since a held frame
    /// publishes after write returns, and can publish after close.
    control::Publish publish;

    /// @brief routes fr through the states. A frame with times is routed as a copy
    /// that holds the time group of each channel, so each filter drops the time of a
    /// group with no channel left.
    control::Routed route(const x::telem::Frame &fr) {
        return with_groups(*this->origin, fr, [this](const x::telem::Frame &f) {
            return this->states->route(f, this->cfg.subject, this->publish);
        });
    }

public:
    Writer(
        std::unique_ptr<Forwarder> forwarder,
        std::shared_ptr<Bus> bus,
        std::shared_ptr<control::States> states,
        synnax::framer::WriterConfig cfg,
        const std::uint64_t id,
        std::shared_ptr<SubjectFilter> filter
    ):
        forwarder(std::move(forwarder)),
        states(std::move(states)),
        cfg(std::move(cfg)),
        id(id),
        filter(std::move(filter)),
        bus(std::move(bus)),
        origin(std::make_shared<const Origin>(id, this->cfg.time_groups)),
        publish([bus = this->bus, origin = this->origin](const x::telem::Frame &f) {
            bus->publish(f, *origin);
        }) {
        this->bus->open_writer(this->origin);
    }

    /// @brief publishes fr to the bus and queues a copy of it for the Core.
    /// @returns the Core error that stopped delivery, if any.
    [[nodiscard]] x::errors::Error write(const x::telem::Frame &fr) override {
        // The Core gets the full frame and decides what to take. The spool keeps the
        // channels that the bus took, as the Core cannot decide during an outage.
        auto routed = this->route(fr);
        return this->forwarder->write(fr, std::move(routed));
    }

    /// @brief publishes fr to the bus and moves it into the queue for the Core.
    /// @returns the Core error that stopped delivery, if any.
    [[nodiscard]] x::errors::Error write_and_clear(x::telem::Frame &fr) override {
        auto routed = this->route(fr);
        if (auto err = this->forwarder->write(fr, std::move(routed))) return err;
        fr.clear();
        return x::errors::NIL;
    }

    /// @brief the bus already has the frame, so it goes to the Core only.
    [[nodiscard]] x::errors::Error rewrite(const x::telem::Frame &fr) override {
        return this->forwarder->write(fr);
    }

    void interrupt() override { this->forwarder->interrupt(); }

    [[nodiscard]] x::errors::Error
    set_authority(const ::driver::pipeline::Authorities &authorities) override {
        if (auto err = authorities.validate()) return err;
        // The frames queued before the change spool with the channels held before it.
        // The forwarder queues the change before states changes, so it can tell which
        // frames came before.
        Filter before;
        if (this->filter != nullptr) before = this->filter->pin(this->cfg.channels);
        auto err = this->forwarder->set_authority(authorities, std::move(before));
        this->states->set_authority(
            this->cfg.subject,
            this->id,
            authorities.keys.empty() ? this->cfg.channels : authorities.keys,
            authorities.authorities
        );
        return err;
    }

    ~Writer() override { this->close_gate(); }

    [[nodiscard]] x::errors::Error close() override {
        this->close_gate();
        return this->forwarder->close();
    }

private:
    /// @brief closes the gate of this writer and removes its counters from the bus.
    /// The spool filter first keeps the authority that this writer holds now, so the
    /// queue spools with it.
    void close_gate() {
        if (this->filter != nullptr) this->filter->freeze(this->cfg.channels);
        this->states->close_gate(this->cfg.subject, this->id);
        this->bus->close_writer(this->id);
    }
};

/// @brief returns the channels with the given keys. The canceler ends a retrieve that
/// waits on the Core.
using RetrieveChannels = std::function<
    std::pair<std::vector<synnax::channel::Channel>, x::errors::Error>(
        const std::vector<synnax::channel::Key> &,
        const std::shared_ptr<freighter::Canceler> &
    )>;

/// @brief retrieves the channels of a writer and registers their clocks with the bus
/// before it opens the writer on the Core, so a transient Core error fails the open and
/// the forwarder backs off. A failed retrieve gives the channels the clocks that the
/// bus kept from an earlier retrieve. Once the clocks are registered, it only opens,
/// and each open names the data types of the first retrieve for its channels.
/// open_writer is called from one forwarder thread, and channels from any thread.
class ClockFactory final : public ::driver::pipeline::WriterFactory {
    std::shared_ptr<::driver::pipeline::WriterFactory> server;
    std::shared_ptr<Bus> bus;
    RetrieveChannels retrieve_channels;
    mutable std::mutex mu;
    std::vector<synnax::channel::Channel> retrieved;

public:
    ClockFactory(
        std::shared_ptr<::driver::pipeline::WriterFactory> server,
        std::shared_ptr<Bus> bus,
        RetrieveChannels retrieve_channels
    ):
        server(std::move(server)),
        bus(std::move(bus)),
        retrieve_channels(std::move(retrieve_channels)) {}

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &config,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        if (this->channels().empty()) {
            auto [channels, err] = this->retrieve_channels(config.channels, canceler);
            if (err) {
                this->bus->restore_clocks(config.channels);
                return {nullptr, err};
            }
            this->bus->register_channels(channels);
            std::lock_guard lock(this->mu);
            this->retrieved = std::move(channels);
        }
        // A task writes the types its channels had when it started, so every open of
        // its writer, a reopen or a drain of its spool, names them after a channel
        // edit.
        auto cfg = config;
        for (const auto &ch: this->channels())
            if (std::ranges::find(cfg.channels, ch.key) != cfg.channels.end())
                cfg.data_types.try_emplace(ch.key, ch.data_type);
        return this->server->open_writer(cfg, canceler);
    }

    /// @returns the channels of the writer, or none before the first retrieve
    /// succeeds.
    [[nodiscard]] std::vector<synnax::channel::Channel> channels() const {
        std::lock_guard lock(this->mu);
        return this->retrieved;
    }
};

/// @brief where a WriterFactory spools the frames that the Core could not take.
struct SpoolConfig {
    /// @brief the spool of the Driver. Null drops and counts the frames.
    std::shared_ptr<spool::Spool> spool;
    /// @brief the cluster, task, rack, and Driver version of each segment.
    spool::Header header;
};

/// @returns the header of a segment for a writer: base with the channels, time groups,
/// and subject of the writer, and the time now.
inline spool::Header segment_header(
    spool::Header base,
    const std::vector<synnax::channel::Channel> &channels,
    const x::control::Subject &subject,
    const std::vector<std::vector<synnax::channel::Key>> &time_groups
) {
    std::unordered_set<synnax::channel::Key> keys;
    for (const auto &ch: channels)
        keys.insert(ch.key);
    for (const auto &ch: channels) {
        const auto index = ch.is_index ? ch.key : ch.index;
        base.channels.push_back(ch.key);
        base.indexes.push_back(keys.contains(index) ? index : 0);
        base.data_types.push_back(ch.data_type);
    }
    base.time_groups.assign(time_groups.begin(), time_groups.end());
    base.subject = subject;
    base.created = x::telem::Timestamp::now();
    return base;
}

/// @brief a WriterFactory that wraps writers with bus publish capability. It waits for
/// the first Core open, and returns once it succeeds, fails for good, or fails with a
/// transient error; later opens run in the background. Injects the group identity
/// into writer configs for Core-side deduplication and threads control::States into
/// writers for short-circuit authority updates. The bus stamps the clock of each
/// channel as the Core does, once the Core gives the channel.
class WriterFactory final : public ::driver::pipeline::WriterFactory {
    std::shared_ptr<::driver::pipeline::WriterFactory> server;
    std::shared_ptr<Bus> bus;
    std::shared_ptr<control::States> states;
    std::uint32_t group;
    RetrieveChannels retrieve_channels;
    ForwarderConfig forwarder;
    SpoolConfig spool;

public:
    WriterFactory(
        std::shared_ptr<::driver::pipeline::WriterFactory> server,
        const std::shared_ptr<Bus> &bus,
        const std::shared_ptr<control::States> &states,
        const std::uint32_t group,
        RetrieveChannels retrieve_channels,
        ForwarderConfig forwarder = {},
        SpoolConfig spool = {}
    ):
        server(std::move(server)),
        bus(bus),
        states(states),
        group(group),
        retrieve_channels(std::move(retrieve_channels)),
        forwarder(std::move(forwarder)),
        spool(std::move(spool)) {}

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &config,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        auto cfg = config;
        if (this->group != 0 && cfg.subject.group == 0) cfg.subject.group = this->group;
        this->bus->register_keys(cfg.channels);
        auto forwarder_cfg = this->forwarder;
        const auto id = this->states->writer_id();
        forwarder_cfg.on_open = [states = this->states, subject = cfg.subject, id] {
            states->opened_on_core(subject, id);
        };
        forwarder_cfg.on_close = [states = this->states, subject = cfg.subject, id] {
            states->closed_on_core(subject, id);
        };
        auto clock = std::make_shared<ClockFactory>(
            this->server,
            this->bus,
            this->retrieve_channels
        );
        forwarder_cfg.channel_indexes = [clock] {
            std::unordered_map<std::uint32_t, std::uint32_t> known;
            for (const auto &ch: clock->channels())
                known[ch.key] = ch.is_index ? ch.key : ch.index;
            return known;
        };
        std::shared_ptr<SubjectFilter> filter;
        if (this->spool.spool != nullptr) {
            filter = std::make_shared<SubjectFilter>(
                this->states,
                cfg.subject,
                cfg.time_groups
            );
            forwarder_cfg.filter = [filter](const x::telem::Frame &fr) {
                return (*filter)(fr);
            };
            forwarder_cfg.spool = this->spool.spool;
            forwarder_cfg.segment_header = [clock,
                                            base = this->spool.header,
                                            subject = cfg.subject,
                                            time_groups = cfg.time_groups]()
                -> std::pair<spool::Header, x::errors::Error> {
                const auto channels = clock->channels();
                if (channels.empty())
                    return {
                        {},
                        x::errors::Error(
                            SPOOL_UNREADY,
                            "the Driver has not reached the Core to get the channels "
                            "of the task"
                        )
                    };
                return {
                    segment_header(base, channels, subject, time_groups),
                    x::errors::NIL
                };
            };
        }
        auto forwarder = std::make_unique<Forwarder>(
            clock,
            cfg,
            forwarder_cfg,
            canceler
        );
        if (auto err = forwarder->opened()) return {nullptr, err};
        // Writer closes the gate before it destroys the forwarder.
        this->states->open_gate(
            cfg.subject,
            id,
            cfg.channels,
            cfg.authorities,
            [f = forwarder.get()] { return f->retry(); }
        );
        VLOG(1) << "[bus.writer_factory] opened writer for " << cfg.channels.size()
                << " channels, group=" << this->group;
        return {
            std::make_unique<Writer>(
                std::move(forwarder),
                this->bus,
                this->states,
                cfg,
                id,
                std::move(filter)
            ),
            x::errors::NIL,
        };
    }
};
}
