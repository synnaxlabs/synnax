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
/// a Forwarder that delivers them to the Core in the background. It keeps a gate in
/// control::States, so its authority changes and its close hand channels between local
/// writers while the Core is lost.
class Writer final : public ::driver::pipeline::Writer {
    std::unique_ptr<Forwarder> forwarder;
    std::shared_ptr<Bus> bus;
    std::shared_ptr<control::States> states;
    synnax::framer::WriterConfig cfg;
    /// @brief the id of this writer in states.
    std::uint64_t id;
    /// @brief publishes to the bus. It owns the bus, since a held frame publishes after
    /// write returns.
    control::Publish publish;

    /// @brief queues kept, the channels of a frame that the bus took, for the Core, so
    /// the Core records what the bus sent.
    x::errors::Error forward(x::telem::Frame &&kept) {
        if (kept.empty()) return x::errors::NIL;
        return this->forwarder->write(std::move(kept));
    }

public:
    Writer(
        std::unique_ptr<Forwarder> forwarder,
        std::shared_ptr<Bus> bus,
        std::shared_ptr<control::States> states,
        synnax::framer::WriterConfig cfg,
        const std::uint64_t id
    ):
        forwarder(std::move(forwarder)),
        bus(std::move(bus)),
        states(std::move(states)),
        cfg(std::move(cfg)),
        id(id),
        publish([bus = this->bus](const x::telem::Frame &f) { bus->publish(f); }) {}

    /// @brief publishes fr to the bus and queues a copy of it for the Core.
    /// @returns the Core error that stopped delivery, if any.
    [[nodiscard]] x::errors::Error write(const x::telem::Frame &fr) override {
        auto kept = this->states->route(fr, this->cfg.subject, this->publish);
        if (!kept) return this->forwarder->write(fr);
        return this->forward(std::move(*kept));
    }

    /// @brief publishes fr to the bus and moves it into the queue for the Core.
    /// @returns the Core error that stopped delivery, if any.
    [[nodiscard]] x::errors::Error write_and_clear(x::telem::Frame &fr) override {
        auto kept = this->states->route(fr, this->cfg.subject, this->publish);
        if (kept) {
            fr.clear();
            return this->forward(std::move(*kept));
        }
        if (auto err = this->forwarder->write(fr)) return err;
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
        this->states->set_authority(
            this->cfg.subject,
            this->id,
            authorities.keys.empty() ? this->cfg.channels : authorities.keys,
            authorities.authorities
        );
        return this->forwarder->set_authority(authorities);
    }

    ~Writer() override { this->states->close_gate(this->cfg.subject, this->id); }

    [[nodiscard]] x::errors::Error close() override {
        this->states->close_gate(this->cfg.subject, this->id);
        return this->forwarder->close();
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
    open_writer(
        const synnax::framer::WriterConfig &config,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        if (!this->registered) {
            auto [channels, err] = this->retrieve_channels(config.channels, canceler);
            if (err) return {nullptr, err};
            this->bus->register_channels(channels);
            this->registered = true;
        }
        return this->server->open_writer(config, canceler);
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
        auto forwarder = std::make_unique<Forwarder>(
            std::make_shared<ClockFactory>(
                this->server,
                this->bus,
                this->retrieve_channels
            ),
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
            std::make_unique<
                Writer>(std::move(forwarder), this->bus, this->states, cfg, id),
            x::errors::NIL,
        };
    }
};
}
