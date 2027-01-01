// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <atomic>
#include <chrono>
#include <condition_variable>
#include <deque>
#include <functional>
#include <memory>
#include <mutex>
#include <optional>
#include <thread>
#include <utility>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/errors/errors.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/breaker/breaker.h"

#include "driver/bypass/bypass.h"
#include "driver/bypass/units.h"
#include "driver/pipeline/control.h"

namespace driver::bypass::pipeline {
/// @brief whether the Core half reopens after err. A stream only reads, so an
/// interrupted open or read reopens too.
inline bool reopens(const x::errors::Error &err) {
    const auto kind = synnax::errors::classify(err);
    return kind == synnax::errors::Kind::TRANSIENT ||
           kind == synnax::errors::Kind::INTERRUPTED;
}

/// @brief a pipeline Streamer that merges local bus frames with Core frames. The Core
/// half reads on a background thread, so bus frames never wait for the Core. No
/// authority filtering is applied here; the bypass Writer filters unauthorized channels
/// before it publishes to the bus.
///
/// The Core converts its frames into the units that the config names, and the streamer
/// converts bus frames into the same units, so a sample reads the same on both paths.
///
/// After a Core error for which reopens() holds, the Core half reopens with backoff and
/// no retry limit, and read() keeps returning bus frames. Any other Core error ends
/// read() with that error.
class Streamer final : public ::driver::pipeline::Streamer {
    std::shared_ptr<::driver::pipeline::StreamerFactory> factory;
    std::shared_ptr<Subscription> subscription;
    x::breaker::Breaker breaker;
    /// @brief ends a reopen of the Core half that waits on the Core.
    std::shared_ptr<freighter::Canceler>
        reopen_canceler = std::make_shared<freighter::Canceler>();
    std::thread core_thread;

    std::mutex core_mu;
    /// @brief the open Core streamer, if any. Guarded by core_mu, and changed only on
    /// core_thread after construction.
    std::unique_ptr<::driver::pipeline::Streamer> core;
    /// @brief the config of the next Core open. Guarded by core_mu.
    synnax::framer::StreamerConfig config;

    std::mutex units_mu;
    /// @brief converts bus frames. Guarded by units_mu.
    UnitReader units;

    std::mutex server_mu;
    std::deque<::driver::pipeline::Arrival> server_frames;
    bool server_done = false;
    std::atomic<bool> closed{false};
    x::errors::Error server_err{x::errors::NIL};

    std::mutex notify_mu;
    std::condition_variable notify_cv;

    /// @brief guards on_core_change and last_core_change.
    std::mutex watch_mu;
    std::function<void(const x::errors::Error &)> on_core_change;
    /// @brief the last change of the Core half, which watch_core replays, since the
    /// core thread can report one before the watcher is set.
    std::optional<x::errors::Error> last_core_change;

    void core_changed(const x::errors::Error &err) {
        std::lock_guard lock(this->watch_mu);
        this->last_core_change = err;
        if (this->on_core_change) this->on_core_change(err);
    }

public:
    /// @param core the Core streamer, or nullptr if its first open failed with a
    /// transient error.
    /// @param open_err the error of the first open, or NIL.
    Streamer(
        std::shared_ptr<::driver::pipeline::StreamerFactory> factory,
        synnax::framer::StreamerConfig config,
        std::unique_ptr<::driver::pipeline::Streamer> core,
        const x::errors::Error &open_err,
        std::shared_ptr<Subscription> subscription,
        const x::breaker::Config &breaker_config
    ):
        factory(std::move(factory)),
        subscription(std::move(subscription)),
        breaker(breaker_config),
        core(std::move(core)),
        config(std::move(config)),
        units(this->config.units) {
        this->breaker.start();
        this->subscription->set_on_push([this] { this->notify_cv.notify_one(); });
        this->core_thread = std::thread([this, open_err] { this->run_core(open_err); });
    }

    ~Streamer() override { this->close(); }

    /// @brief returns the next bus frame, or the next Core frame when no bus frame
    /// waits.
    std::optional<::driver::pipeline::Arrival> poll() override {
        Delivery local;
        while (this->subscription->try_pop(local)) {
            if (local.frame.empty()) continue;
            {
                static const synnax::framer::Units UNNAMED{};
                std::lock_guard lock(this->units_mu);
                this->units.convert(local.frame, local.units ? *local.units : UNNAMED);
            }
            VLOG(1) << "[bus.streamer] delivering local frame with "
                    << local.frame.size() << " channels (bypassed Core)";
            return ::driver::pipeline::Arrival{std::move(local.frame), local.at};
        }
        std::lock_guard lock(this->server_mu);
        if (!this->server_frames.empty()) {
            auto core = std::move(this->server_frames.front());
            this->server_frames.pop_front();
            VLOG(1) << "[bus.streamer] delivering Core frame with " << core.frame.size()
                    << " channels";
            return core;
        }
        return std::nullopt;
    }

    std::pair<x::telem::Frame, x::errors::Error> read() override {
        while (true) {
            if (auto next = this->poll())
                return {std::move(next->frame), x::errors::NIL};
            {
                std::lock_guard lock(this->server_mu);
                if (this->server_done && this->server_frames.empty())
                    return {x::telem::Frame{}, this->server_err};
            }
            std::unique_lock lock(this->notify_mu);
            this->notify_cv.wait_for(lock, std::chrono::milliseconds(5), [this] {
                if (!this->subscription->empty()) return true;
                std::lock_guard sg(this->server_mu);
                return !this->server_frames.empty() || this->server_done;
            });
        }
    }

    x::errors::Error close() override {
        bool expected = false;
        if (!this->closed.compare_exchange_strong(expected, true))
            return x::errors::NIL;
        this->subscription->set_on_push(nullptr);
        this->close_send();
        if (this->core_thread.joinable()) this->core_thread.join();
        return this->server_err.skip({freighter::ERR_EOF, freighter::STREAM_CLOSED});
    }

    void watch_core(
        const std::function<void(const x::errors::Error &)> &on_change
    ) override {
        std::lock_guard lock(this->watch_mu);
        this->on_core_change = on_change;
        if (this->last_core_change.has_value())
            this->on_core_change(*this->last_core_change);
    }

    void close_send() override {
        std::lock_guard lock(this->core_mu);
        this->breaker.stop();
        this->reopen_canceler->cancel();
        if (this->core != nullptr) this->core->close_send();
    }

    /// @brief subscribes to the new channels on the bus, then sets them on the Core
    /// half. If the Core half rejects them, the streamer keeps the channels it had.
    x::errors::Error set_channels(
        const std::vector<synnax::channel::Key> &channels,
        const synnax::framer::Units &units
    ) override {
        std::lock_guard lock(this->core_mu);
        auto next = this->config;
        next.set_channels(channels, units);
        // Until the Core answers, bus frames of the old and the new channels can come.
        auto both = next.units;
        both.insert(this->config.units.begin(), this->config.units.end());
        this->set_units(std::move(both));
        this->subscription->set_keys(channels);
        x::errors::Error err;
        if (this->core != nullptr) err = this->core->set_channels(channels, units);
        if (err)
            this->subscription->set_keys(this->config.channels);
        else
            this->config = std::move(next);
        this->set_units(this->config.units);
        return err;
    }

private:
    void set_units(synnax::framer::Units next) {
        std::lock_guard lock(this->units_mu);
        this->units = UnitReader(std::move(next));
    }

    void run_core(x::errors::Error err) {
        if (this->core != nullptr) err = this->read_core();
        while (reopens(err) && this->breaker.running()) {
            this->core_changed(err);
            if (!this->breaker.wait_unlimited(err)) break;
            err = this->stream_core();
        }
        // A close_send() that ends the wait for the Core is not a Core failure.
        if (!this->breaker.running() &&
            (reopens(err) || err.matches(x::errors::CANCELLED)))
            err = freighter::STREAM_CLOSED;
        {
            std::lock_guard lock(this->server_mu);
            this->server_err = err;
            this->server_done = true;
        }
        this->notify_cv.notify_one();
    }

    /// @returns the error that ended this session with the Core.
    x::errors::Error stream_core() {
        synnax::framer::StreamerConfig config;
        {
            std::lock_guard lock(this->core_mu);
            config = this->config;
        }
        auto [opened, open_err] = this->factory->open_streamer(
            config,
            this->reopen_canceler
        );
        if (open_err) return open_err;
        x::errors::Error set_err;
        std::unique_ptr<::driver::pipeline::Streamer> rejected;
        {
            std::lock_guard lock(this->core_mu);
            this->core = std::move(opened);
            if (!this->breaker.running()) this->core->close_send();
            // A set_channels that ran during the open missed this streamer.
            else if (
                this->config.channels != config.channels ||
                this->config.units != config.units
            )
                set_err = this->core->set_channels(
                    this->config.channels,
                    this->config.units
                );
            if (set_err) rejected = std::move(this->core);
        }
        if (set_err) {
            if (const auto close_err = rejected->close()) return close_err;
            return set_err;
        }
        this->core_changed(x::errors::NIL);
        return this->read_core();
    }

    /// @returns the error that ended the read of the open Core streamer.
    x::errors::Error read_core() {
        this->breaker.reset_unlimited();
        auto err = x::errors::NIL;
        while (!err) {
            auto [frame, read_err] = this->core->read();
            err = read_err;
            if (err || (frame.empty() && !frame.has_times())) continue;
            {
                std::lock_guard lock(this->server_mu);
                this->server_frames.push_back(
                    {std::move(frame), std::chrono::steady_clock::now()}
                );
            }
            this->notify_cv.notify_one();
        }
        std::unique_ptr<::driver::pipeline::Streamer> done;
        {
            std::lock_guard lock(this->core_mu);
            done = std::move(this->core);
        }
        if (const auto close_err = done->close(); close_err) return close_err;
        return err;
    }
};

/// @brief a StreamerFactory that wraps streamers with bus subscription capability.
/// Injects the subject's group into exclude_groups for Core-side deduplication.
class StreamerFactory final : public ::driver::pipeline::StreamerFactory {
    std::shared_ptr<::driver::pipeline::StreamerFactory> server;
    std::shared_ptr<Bus> bus;
    x::control::WriterSubject subject;
    x::breaker::Config breaker_config;

public:
    /// @param breaker_config the backoff of each streamer's Core half between reopens.
    StreamerFactory(
        std::shared_ptr<::driver::pipeline::StreamerFactory> server,
        const std::shared_ptr<Bus> &bus,
        x::control::WriterSubject subject,
        x::breaker::Config breaker_config
    ):
        server(std::move(server)),
        bus(bus),
        subject(std::move(subject)),
        breaker_config(std::move(breaker_config)) {}

    /// @brief opens the Core streamer and subscribes to the bus. If the open fails with
    /// a transient error, returns the streamer anyway, and the streamer reopens its
    /// Core half in the background. Sink::opened() then means only that bus frames
    /// reach the sink. Core frames reach it once the Core half opens.
    /// @returns any Core open error that is not transient.
    std::pair<std::unique_ptr<::driver::pipeline::Streamer>, x::errors::Error>
    open_streamer(
        synnax::framer::StreamerConfig config,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        if (this->subject.group != 0)
            config.exclude_groups.push_back(this->subject.group);
        auto [core, open_err] = this->server->open_streamer(config, canceler);
        if (open_err && !reopens(open_err)) return {nullptr, open_err};
        auto subscription = this->bus->subscribe(config.channels);
        VLOG(1) << "[bus.streamer_factory] opened streamer for "
                << config.channels.size() << " channels, subject=" << this->subject.name
                << ", exclude_groups=" << this->subject.group;
        return {
            std::make_unique<Streamer>(
                this->server,
                std::move(config),
                std::move(core),
                open_err,
                std::move(subscription),
                this->breaker_config
            ),
            x::errors::NIL,
        };
    }
};
}
