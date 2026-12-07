// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <functional>
#include <memory>
#include <utility>
#include <vector>

#include "absl/log/log.h"

#include "driver/bypass/bypass.h"
#include "driver/bypass/pipeline/forwarder.h"
#include "driver/control/state.h"
#include "driver/pipeline/acquisition.h"

namespace driver::bypass::pipeline {
/// @brief a pipeline Writer that publishes frames to the local bus, then hands them to
/// a Forwarder that delivers them to the Core in the background. When set_authority is
/// called with an authority higher than the current holder, the increase is applied
/// directly to the control::States before it goes to the Core, eliminating the
/// staleness window for authority increases.
class Writer final : public ::driver::pipeline::Writer {
    std::unique_ptr<Forwarder> forwarder;
    std::shared_ptr<Bus> bus;
    std::shared_ptr<control::States> states;
    synnax::framer::WriterConfig cfg;
    /// @brief publishes to the bus. It owns the bus, since a held frame publishes after
    /// write returns.
    control::Publish publish;
    std::shared_ptr<Drops> carried_drops;

public:
    /// @param carried_drops receives the drop counts on close, for a writer that the
    /// acquisition pipeline reopens in the same run. May be null.
    Writer(
        std::unique_ptr<Forwarder> forwarder,
        std::shared_ptr<Bus> bus,
        std::shared_ptr<control::States> states,
        synnax::framer::WriterConfig cfg,
        std::shared_ptr<Drops> carried_drops = nullptr
    ):
        forwarder(std::move(forwarder)),
        bus(std::move(bus)),
        states(std::move(states)),
        cfg(std::move(cfg)),
        publish([bus = this->bus](const x::telem::Frame &f) { bus->publish(f); }),
        carried_drops(std::move(carried_drops)) {}

    /// @brief publishes fr to the bus and queues a copy of it for the Core.
    /// @returns the Core error that stopped delivery, if any.
    [[nodiscard]] x::errors::Error write(const x::telem::Frame &fr) override {
        this->states->route(fr, this->cfg.subject, this->publish);
        auto copy = fr.shallow_copy();
        return this->forwarder->write(copy);
    }

    /// @brief publishes fr to the bus and moves it into the queue for the Core.
    /// @returns the Core error that stopped delivery, if any.
    [[nodiscard]] x::errors::Error write_and_clear(x::telem::Frame &fr) override {
        this->states->route(fr, this->cfg.subject, this->publish);
        if (auto err = this->forwarder->write(fr)) return err;
        fr.clear();
        return x::errors::NIL;
    }

    /// @brief the bus already has the frame, so it goes to the Core only.
    [[nodiscard]] x::errors::Error rewrite(const x::telem::Frame &fr) override {
        auto copy = fr.shallow_copy();
        return this->forwarder->write(copy);
    }

    [[nodiscard]] x::errors::Error
    set_authority(const ::driver::pipeline::Authorities &authorities) override {
        if (auto err = authorities.validate()) return err;
        auto keys = authorities.keys;
        if (keys.empty()) keys = this->cfg.channels;
        for (size_t i = 0; i < keys.size(); i++) {
            auto auth = authorities.authorities.size() == 1
                          ? authorities.authorities[0]
                          : authorities.authorities[i];
            this->states->apply_increase(this->cfg.subject, keys[i], auth);
        }
        return this->forwarder->set_authority(authorities);
    }

    [[nodiscard]] x::errors::Error close() override {
        auto err = this->forwarder->close();
        if (this->carried_drops != nullptr)
            *this->carried_drops = this->forwarder->dropped();
        return err;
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
/// the forwarder backs off. Once the clocks are registered, it only opens. Called from
/// one forwarder thread.
class ClockFactory final : public ::driver::pipeline::WriterFactory {
    std::shared_ptr<::driver::pipeline::WriterFactory> server;
    std::shared_ptr<Bus> bus;
    RetrieveChannels retrieve_channels;
    bool registered = false;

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
    open_writer(const synnax::framer::WriterConfig &config) override {
        if (!this->registered) {
            auto [channels, err] = this->retrieve_channels(config.channels);
            if (err) return {nullptr, err};
            this->bus->register_channels(channels);
            this->registered = true;
        }
        return this->server->open_writer(config);
    }
};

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
    /// @brief the drop counts that a reopened writer of the same run starts from. Only
    /// the acquisition thread touches them.
    std::shared_ptr<Drops> carried_drops = std::make_shared<Drops>();

public:
    WriterFactory(
        std::shared_ptr<::driver::pipeline::WriterFactory> server,
        const std::shared_ptr<Bus> &bus,
        const std::shared_ptr<control::States> &states,
        const std::uint32_t group,
        RetrieveChannels retrieve_channels,
        ForwarderConfig forwarder = {}
    ):
        server(std::move(server)),
        bus(bus),
        states(states),
        group(group),
        retrieve_channels(std::move(retrieve_channels)),
        forwarder(std::move(forwarder)) {}

    /// @brief starts the drop count of the run at 0.
    void begin_run() override { *this->carried_drops = {}; }

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &config,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        auto cfg = config;
        if (this->group != 0 && cfg.subject.group == 0) cfg.subject.group = this->group;
        this->bus->register_keys(cfg.channels);
        auto forwarder_cfg = this->forwarder;
        forwarder_cfg.dropped = *this->carried_drops;
        auto forwarder = std::make_unique<Forwarder>(
            std::make_shared<ClockFactory>(
                this->server,
                this->bus,
                this->retrieve_channels
            ),
            cfg,
            forwarder_cfg
        );
        if (auto err = forwarder->opened()) return {nullptr, err};
        // The Core gives control at open, before its control update reaches the mirror.
        for (size_t i = 0; i < cfg.channels.size(); i++) {
            auto auth = x::control::AUTHORITY_ABSOLUTE;
            if (cfg.authorities.size() == 1) auth = cfg.authorities[0];
            if (cfg.authorities.size() > 1) auth = cfg.authorities[i];
            this->states->apply_increase(cfg.subject, cfg.channels[i], auth);
        }
        VLOG(1) << "[bus.writer_factory] opened writer for " << cfg.channels.size()
                << " channels, group=" << this->group;
        return {
            std::make_unique<Writer>(
                std::move(forwarder),
                this->bus,
                this->states,
                cfg,
                this->carried_drops
            ),
            x::errors::NIL,
        };
    }
};
}
