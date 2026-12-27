// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <chrono>
#include <optional>
#include <utility>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/synnax.h"
#include "x/cpp/telem/uptime.h"

#include "driver/errors/errors.h"
#include "driver/pipeline/control.h"

namespace driver::pipeline {
namespace {
/// @returns the start of the age of each command of arrival: its event, or its arrival
/// when the event is unknown.
ArrivalTimes
times_of(const Arrival &arrival, const std::chrono::steady_clock::time_point now) {
    ArrivalTimes times{.at = arrival.at};
    const auto uptime = x::telem::uptime();
    for (const auto &[key, series]: arrival.frame) {
        if (series.event_time.nanoseconds() == 0) continue;
        const auto event = now - (uptime - series.event_time).chrono();
        times.by_channel.emplace_back(key, std::min(event, arrival.at));
    }
    return times;
}

/// @brief holds the newest series of each channel while the sink takes no commands.
class Held {
    struct Command {
        synnax::channel::Key channel;
        x::telem::Series series;
        std::chrono::steady_clock::time_point arrived;
        /// @brief the start of its age.
        std::chrono::steady_clock::time_point at;
        /// @brief true once the command replaced one with another value.
        bool skips = false;
        /// @brief the newest command of the channel, when it was too old to replace
        /// this one.
        std::optional<Drop> lost;

        [[nodiscard]] Drop drop(const x::telem::TimeSpan max_age) const {
            return {this->channel, this->arrived - this->at > max_age.chrono()};
        }
    };
    std::vector<Command> commands;

    /// @returns whether a and b end in the same command.
    static bool same(const x::telem::Series &a, const x::telem::Series &b) {
        if (a.empty() || b.empty()) return a.empty() == b.empty();
        return a.at(-1) == b.at(-1);
    }

public:
    [[nodiscard]] bool empty() const { return this->commands.empty(); }

    void clear() { this->commands.clear(); }

    /// @brief holds each command of arrival, unless a newer one of its channel is held,
    /// or one that is not older than oldest while the new one is.
    void
    add(const Arrival &arrival,
        const ArrivalTimes &times,
        const std::chrono::steady_clock::time_point oldest,
        const x::telem::TimeSpan max_age) {
        for (const auto &[key, series]: arrival.frame) {
            const auto at = times.of(key);
            Command next{key, series.shallow_copy(), arrival.at, at};
            const auto it = std::ranges::find(this->commands, key, &Command::channel);
            if (it == this->commands.end()) {
                this->commands.push_back(std::move(next));
                continue;
            }
            if (next.arrived >= it->arrived && at < oldest && it->at >= oldest) {
                it->lost = next.drop(max_age);
                continue;
            }
            next.skips = it->skips || !same(it->series, series);
            if (next.arrived < it->arrived)
                it->skips = next.skips;
            else
                *it = std::move(next);
        }
    }

    /// @returns the newest command of each channel that lost to the held one.
    [[nodiscard]] std::vector<Drop> lost() const {
        std::vector<Drop> drops;
        for (const auto &c: this->commands)
            if (c.lost.has_value()) drops.push_back(*c.lost);
        return drops;
    }

    /// @returns the channels whose held command is their newest one, and replaced one
    /// with another value.
    [[nodiscard]] std::vector<synnax::channel::Key> skipped() const {
        std::vector<synnax::channel::Key> channels;
        for (const auto &c: this->commands)
            if (c.skips && !c.lost.has_value()) channels.push_back(c.channel);
        return channels;
    }

    /// @brief removes the commands whose age started before oldest.
    /// @returns the newest command of each of their channels.
    std::vector<Drop> expire(
        const std::chrono::steady_clock::time_point oldest,
        const x::telem::TimeSpan max_age
    ) {
        std::vector<Drop> drops;
        std::erase_if(this->commands, [&](const Command &c) {
            if (c.at >= oldest) return false;
            drops.push_back(c.lost.value_or(c.drop(max_age)));
            return true;
        });
        return drops;
    }

    /// @returns the start of the age of each held command.
    [[nodiscard]] ArrivalTimes times() const {
        ArrivalTimes times;
        times.by_channel.reserve(this->commands.size());
        for (const auto &c: this->commands)
            times.by_channel.emplace_back(c.channel, c.at);
        return times;
    }

    [[nodiscard]] x::telem::Frame frame() const {
        x::telem::Frame frame(this->commands.size());
        for (const auto &c: this->commands)
            frame.emplace(c.channel, c.series.shallow_copy());
        return frame;
    }
};
}

Control::Control(
    const std::shared_ptr<synnax::Synnax> &client,
    const synnax::framer::StreamerConfig &streamer_config,
    const std::shared_ptr<Sink> &sink,
    const x::breaker::Config &breaker_config,
    std::string thread_name,
    const x::telem::TimeSpan max_command_age,
    std::function<std::chrono::steady_clock::time_point()> now
):
    Control(
        std::make_shared<SynnaxStreamerFactory>(client),
        streamer_config,
        sink,
        breaker_config,
        std::move(thread_name),
        max_command_age,
        std::move(now)
    ) {}

Control::Control(
    std::shared_ptr<StreamerFactory> streamer_factory,
    synnax::framer::StreamerConfig streamer_config,
    std::shared_ptr<Sink> sink,
    const x::breaker::Config &breaker_config,
    std::string thread_name,
    const x::telem::TimeSpan max_command_age,
    std::function<std::chrono::steady_clock::time_point()> now
):
    Base(breaker_config, std::move(thread_name)),
    factory(std::move(streamer_factory)),
    config(std::move(streamer_config)),
    sink(std::move(sink)),
    max_command_age(max_command_age),
    now(std::move(now)) {
    this->config.on_missed = [this] {
        LOG(WARNING) << "[control] the Core dropped commands because the pipeline "
                        "fell behind";
        this->sink->missed();
    };
}

void Control::interrupt() {
    std::lock_guard lock{this->streamer_mu};
    // A close_send alone lets a silent Core hold the pipeline until it answers.
    if (this->canceler != nullptr) this->canceler->cancel();
    if (this->streamer != nullptr) this->streamer->close_send();
}

void Control::run() {
    while (this->run_once()) {}
}

void Control::stopped_with_err(const x::errors::Error &err) {
    this->sink->stopped_with_err(err);
}

x::errors::Error
Control::set_channels(const std::vector<synnax::channel::Key> &channels) {
    std::lock_guard lock{this->streamer_mu};
    if (this->streamer != nullptr)
        if (const auto err = this->streamer->set_channels(channels)) return err;
    this->config.channels = channels;
    return x::errors::NIL;
}

void Control::waiting(const x::errors::Error &err) {
    this->sink->waiting_for_core(err);
}

bool Control::run_once() {
    synnax::framer::StreamerConfig config;
    const auto canceler = this->start_open();
    {
        std::lock_guard lock{this->streamer_mu};
        config = this->config;
        this->canceler = canceler;
    }
    auto [s, open_err] = this->factory->open_streamer(config, canceler);
    const bool cancelled = this->end_open();
    x::errors::Error set_err;
    {
        std::lock_guard lock{this->streamer_mu};
        this->streamer = std::move(s);
        // A set_channels that ran during the open missed this streamer.
        if (this->streamer != nullptr && this->config.channels != config.channels)
            set_err = this->streamer->set_channels(this->config.channels);
    }
    if (cancelled && open_err.matches(x::errors::CANCELLED)) return false;
    if (open_err) {
        if (this->wait_for_core(open_err, true)) return true;
        this->sink->stopped_with_err(open_err);
        return false;
    }
    if (set_err) {
        x::errors::Error close_err;
        {
            std::lock_guard lock{this->streamer_mu};
            close_err = this->streamer->close();
            this->streamer = nullptr;
        }
        const auto err = close_err ? close_err : set_err;
        if (this->wait_for_core(err, true)) return true;
        this->sink->stopped_with_err(err);
        return false;
    }
    this->breaker.reset_unlimited();
    // A streamer that opened only its local half reports its Core error after this, so
    // the sink never takes the open for a Core that it has not reached.
    this->sink->opened();
    this->streamer->watch_core([sink = this->sink](const x::errors::Error &err) {
        if (err)
            sink->waiting_for_core(err);
        else
            sink->core_reopened();
    });

    x::errors::Error sink_err = x::errors::NIL;
    const bool bounded = this->max_command_age > x::telem::TimeSpan::ZERO();
    Held held;
    while (breaker.running()) {
        Arrival cmd;
        if (held.empty()) {
            auto waiting = bounded ? this->streamer->poll() : std::nullopt;
            if (waiting.has_value())
                cmd = std::move(*waiting);
            else {
                auto [frame, cmd_err] = this->streamer->read();
                if (cmd_err) break;
                cmd = {std::move(frame), this->now()};
            }
        }
        const auto now = this->now();
        const auto oldest = now - this->max_command_age.chrono();
        const auto times = times_of(cmd, now);
        if (bounded && (!held.empty() || times.oldest() < oldest)) {
            held.add(cmd, times, oldest, this->max_command_age);
            while (const auto newer = this->streamer->poll())
                held.add(*newer, times_of(*newer, now), oldest, this->max_command_age);
            if (const auto late = held.expire(oldest, this->max_command_age);
                !late.empty()) {
                this->sink->dropped(late);
                // The report can wait on the Core, so the rest get a new age check.
                continue;
            }
            cmd.frame = held.frame();
        }
        this->sink->arrived(held.empty() ? times : held.times());
        if (auto err = this->sink->write(cmd.frame)) {
            if (err.matches(errors::TEMPORARY_HARDWARE_ERROR) &&
                breaker.wait(err.message())) {
                if (bounded && held.empty())
                    held.add(cmd, times, oldest, this->max_command_age);
                continue;
            }
            sink_err = err;
            break;
        }
        // The write clears the warning of an earlier drop, so this one comes after it.
        if (const auto lost = held.lost(); !lost.empty()) this->sink->dropped(lost);
        if (const auto skipped = held.skipped(); !skipped.empty())
            this->sink->skipped(skipped);
        held.clear();
        this->breaker.reset();
    }
    x::errors::Error close_err;
    {
        std::lock_guard lock{this->streamer_mu};
        close_err = this->streamer->close();
        // A set_channels while the pipeline waits for the Core then changes only the
        // channels of the next open.
        this->streamer = nullptr;
    }
    if (canceler->is_cancelled() && close_err.matches(x::errors::CANCELLED))
        close_err = x::errors::NIL;
    if (!sink_err && this->wait_for_core(close_err, true)) return true;
    if (sink_err)
        this->sink->stopped_with_err(sink_err);
    else if (close_err)
        this->sink->stopped_with_err(close_err);
    return false;
}

SynnaxStreamer::SynnaxStreamer(synnax::framer::Streamer internal):
    internal(std::move(internal)) {}

std::pair<x::telem::Frame, x::errors::Error> SynnaxStreamer::read() {
    return this->internal.read();
}

x::errors::Error SynnaxStreamer::close() {
    return this->internal.close();
}

void SynnaxStreamer::close_send() {
    this->internal.close_send();
}

x::errors::Error
SynnaxStreamer::set_channels(const std::vector<synnax::channel::Key> &channels) {
    return this->internal.set_channels(channels);
}

SynnaxStreamerFactory::SynnaxStreamerFactory(
    const std::shared_ptr<synnax::Synnax> &client
):
    client(client) {}

std::pair<std::unique_ptr<Streamer>, x::errors::Error>
SynnaxStreamerFactory::open_streamer(
    synnax::framer::StreamerConfig config,
    const std::shared_ptr<freighter::Canceler> &canceler
) {
    auto [ss, err] = client->telem.open_streamer(config, canceler);
    if (err) return {nullptr, err};
    return {std::make_unique<SynnaxStreamer>(std::move(ss)), x::errors::NIL};
}
}
