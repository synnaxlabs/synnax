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
#include <atomic>
#include <chrono>
#include <condition_variable>
#include <cstdint>
#include <deque>
#include <functional>
#include <limits>
#include <memory>
#include <mutex>
#include <optional>
#include <thread>
#include <unordered_map>
#include <utility>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/errors/errors.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/breaker/breaker.h"

#include "driver/bypass/bypass.h"
#include "driver/pipeline/control.h"

namespace driver::bypass::pipeline {
/// @brief whether the Core half reopens after err. A stream only reads, so an
/// interrupted open or read reopens too.
inline bool reopens(const x::errors::Error &err) {
    const auto kind = synnax::errors::classify(err);
    return kind == synnax::errors::Kind::TRANSIENT ||
           kind == synnax::errors::Kind::INTERRUPTED;
}

/// @brief the stamps of an index that the bus gave. It keeps at least the newest KEPT
/// and at most twice as many, so it does not grow with the stream. Of the older ones it
/// keeps only the first and the last, and counts each stamp between them as given: a
/// stamp of another writer in a gap comes from the Core soon after the gap, while data
/// on an old stamp of the bus can come at any time.
class Shown {
public:
    static constexpr size_t KEPT = 1 << 14;

private:
    /// @brief the newest stamps, in order.
    std::vector<std::int64_t> newest;
    /// @brief the first and the last of the older stamps.
    std::int64_t first = std::numeric_limits<std::int64_t>::max();
    std::int64_t last = std::numeric_limits<std::int64_t>::min();

public:
    /// @brief adds stamps, which are in order.
    void add(const std::vector<std::int64_t> &stamps) {
        const auto size = static_cast<std::ptrdiff_t>(this->newest.size());
        const bool follows = size == 0 || this->newest.back() <= stamps.front();
        this->newest.insert(this->newest.end(), stamps.begin(), stamps.end());
        if (!follows)
            std::ranges::inplace_merge(this->newest, this->newest.begin() + size);
        if (this->newest.size() <= 2 * KEPT) return;
        const auto kept = this->newest.end() - KEPT;
        this->first = std::min(this->first, this->newest.front());
        this->last = std::max(this->last, *(kept - 1));
        this->newest.erase(this->newest.begin(), kept);
    }

    /// @brief reports whether the bus gave each of stamps, which are in order.
    [[nodiscard]] bool holds(const std::vector<std::int64_t> &stamps) const {
        auto at = std::ranges::lower_bound(this->newest, stamps.front());
        return std::ranges::all_of(stamps, [&](const std::int64_t stamp) {
            if (this->first <= stamp && stamp <= this->last) return true;
            at = std::find_if(at, this->newest.end(), [stamp](const std::int64_t s) {
                return s >= stamp;
            });
            return at != this->newest.end() && *at == stamp;
        });
    }
};

/// @brief a pipeline Streamer that merges local bus frames with Core frames. The Core
/// half reads on a background thread, so bus frames never wait for the Core. No
/// authority filtering is applied here; the bypass Writer filters unauthorized channels
/// before it publishes to the bus.
///
/// After a Core error for which reopens() holds, the Core half reopens with backoff and
/// no retry limit, and read() keeps returning bus frames. Any other Core error ends
/// read() with that error.
class Streamer final : public ::driver::pipeline::Streamer {
    std::shared_ptr<::driver::pipeline::StreamerFactory> factory;
    synnax::framer::StreamerConfig config;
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
    /// @brief the channels of the next Core open. Guarded by core_mu.
    std::vector<synnax::channel::Key> channels;

    std::mutex server_mu;
    std::deque<::driver::pipeline::Arrival> server_frames;
    bool server_done = false;
    std::atomic<bool> closed{false};
    x::errors::Error server_err{x::errors::NIL};

    /// @brief the stamps of each index that the bus gave. Used only by poll().
    std::unordered_map<synnax::channel::Key, Shown> shown;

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
        config(std::move(config)),
        subscription(std::move(subscription)),
        breaker(breaker_config),
        core(std::move(core)),
        channels(this->config.channels) {
        this->breaker.start();
        this->subscription->set_on_push([this] { this->notify_cv.notify_one(); });
        this->core_thread = std::thread([this, open_err] { this->run_core(open_err); });
    }

    ~Streamer() override { this->close(); }

    /// @brief returns the next bus frame, or the next Core frame when no bus frame
    /// waits.
    std::optional<::driver::pipeline::Arrival> poll() override {
        ::driver::pipeline::Arrival local;
        while (this->subscription->try_pop(local.frame, local.at)) {
            if (local.frame.empty()) continue;
            VLOG(1) << "[bus.streamer] delivering local frame with "
                    << local.frame.size() << " channels (bypassed Core)";
            this->record_shown(local.frame);
            return local;
        }
        std::lock_guard lock(this->server_mu);
        while (!this->server_frames.empty()) {
            auto core = std::move(this->server_frames.front());
            this->server_frames.pop_front();
            const bool sent_empty = core.frame.empty();
            core.frame = this->drop_shown(std::move(core.frame));
            if (core.frame.empty() && !sent_empty) continue;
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
    x::errors::Error
    set_channels(const std::vector<synnax::channel::Key> &channels) override {
        std::lock_guard lock(this->core_mu);
        this->subscription->set_keys(channels);
        if (this->core != nullptr)
            if (const auto err = this->core->set_channels(channels)) {
                this->subscription->set_keys(this->channels);
                return err;
            }
        this->channels = channels;
        return x::errors::NIL;
    }

private:
    /// @brief whether series holds the stamps of the index key.
    static bool
    is_index(const synnax::channel::Key key, const x::telem::Series &series) {
        return key != 0 && series.clock == key && !series.empty();
    }

    /// @brief records the stamps of each index in a frame of the bus.
    void record_shown(const x::telem::Frame &frame) {
        for (const auto &[key, series]: frame) {
            if (is_index(key, series))
                this->shown[key].add(series.values<std::int64_t>());
        }
    }

    /// @brief removes from the channels of a Core frame each index whose stamps the bus
    /// already gave, which the Core sends again beside the data of another writer. They
    /// stay the time of that data.
    [[nodiscard]] x::telem::Frame drop_shown(x::telem::Frame &&frame) const {
        if (this->shown.empty()) return std::move(frame);
        const auto was_shown = [this](const auto key, const auto &series) {
            if (!is_index(key, series)) return false;
            const auto it = this->shown.find(key);
            return it != this->shown.end() &&
                   it->second.holds(series.template values<std::int64_t>());
        };
        std::vector<synnax::channel::Key> repeated;
        for (const auto &[key, series]: frame)
            if (was_shown(key, series)) repeated.push_back(key);
        if (repeated.empty()) return std::move(frame);
        return std::move(frame).keep([&repeated](const synnax::channel::Key key) {
            return !std::ranges::contains(repeated, key);
        });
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
        auto config = this->config;
        {
            std::lock_guard lock(this->core_mu);
            config.channels = this->channels;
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
            else if (this->channels != config.channels)
                set_err = this->core->set_channels(this->channels);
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
            if (err || frame.empty()) continue;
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
    x::control::Subject subject;
    x::breaker::Config breaker_config;

public:
    /// @param breaker_config the backoff of each streamer's Core half between reopens.
    StreamerFactory(
        std::shared_ptr<::driver::pipeline::StreamerFactory> server,
        const std::shared_ptr<Bus> &bus,
        x::control::Subject subject,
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
