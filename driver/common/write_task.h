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
#include <chrono>
#include <condition_variable>
#include <cstddef>
#include <format>
#include <functional>
#include <map>
#include <mutex>
#include <optional>
#include <ranges>
#include <set>
#include <stdexcept>
#include <string>
#include <thread>
#include <unordered_map>
#include <utility>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/task/json.gen.h"
#include "x/cpp/strings/strings.h"
#include "x/cpp/telem/convert.h"
#include "x/cpp/thread/thread.h"

#include "driver/bypass/pipeline/factory.h"
#include "driver/common/command_log.h"
#include "driver/common/common.h"
#include "driver/common/data_types.h"
#include "driver/common/status.h"
#include "driver/common/units.h"
#include "driver/control/state.h"
#include "driver/errors/errors.h"
#include "driver/pipeline/acquisition.h"
#include "driver/pipeline/control.h"
#include "driver/task/task.h"

namespace driver::common {
class Sink : public pipeline::Sink, public pipeline::Source {
public:
    /// @brief an output of a write task.
    struct Output {
        /// @brief the channel the output receives commands from.
        synnax::channel::Key command = 0;
        /// @brief the channel the output writes its state to, if it has one.
        std::optional<synnax::channel::Channel> state;
        /// @brief the data type that the hardware takes. The sink reads each command of
        /// the output as this type from convert().
        x::telem::DataType data_type;
        /// @brief the name of the command channel, which warnings show.
        std::string name;
        /// @brief the unit of the command channel. The sink gets each command in it.
        synnax::channel::Unit unit;
    };

    /// @brief the commands of one write, each converted to the data type of every
    /// output that receives it.
    class Commands {
        /// @brief a command converted to one data type.
        struct Converted {
            x::telem::DataType data_type;
            /// @brief empty when the write has no command for the channel, or the
            /// command does not convert to data_type.
            std::optional<x::telem::SampleValue> value;
        };
        /// @brief a command channel and the data types of its outputs.
        struct Channel {
            std::string name;
            std::vector<Converted> converted;
        };
        std::unordered_map<synnax::channel::Key, Channel> channels;
        friend class Sink;

    public:
        /// @returns the last command of the channel in the write as data_type, or
        /// nullptr when the write has no command for the channel or the command does
        /// not convert to data_type.
        [[nodiscard]] const x::telem::SampleValue *find(
            const synnax::channel::Key command,
            const x::telem::DataType &data_type
        ) const {
            const auto it = this->channels.find(command);
            if (it == this->channels.end()) return nullptr;
            for (const auto &c: it->second.converted)
                if (c.data_type == data_type) return c.value ? &*c.value : nullptr;
            return nullptr;
        }
    };

private:
    /// @brief the vector of channels to stream for commands.
    std::vector<synnax::channel::Key> cmd_channels;
    /// @brief the outputs of the sink. Several outputs may share a command channel.
    std::vector<Output> outputs;
    /// @brief the name of each command channel that has one, which the task logs.
    std::unordered_map<synnax::channel::Key, std::string> names;
    /// @brief the unit of each command channel, which each open of the stream names.
    synnax::framer::Units units;
    /// @brief the commands of the current write.
    Commands commands;
    /// @brief the state channels, by key.
    std::map<synnax::channel::Key, synnax::channel::Channel> states;
    /// @brief whether the Core stores a state channel, so each state frame holds the
    /// time of the group of stored states.
    bool timed = false;
    /// @brief whether data saving is disabled for the task.
    bool data_saving_disabled;
    /// @brief the warning reported during the current write.
    Warning warning;
    /// @brief the command channels that refuse() named during the current write.
    std::set<synnax::channel::Key> refused;
    /// @brief called by warning_changed(). Set by the task before the sink starts.
    std::function<void()> on_warning_changed;
    /// @brief true when the task logs the current write.
    bool answers_logged = false;
    /// @brief the answers of the device to the current write.
    std::vector<std::string> answers;
    /// @brief true when the current write sent no command to the device.
    bool write_unsent = false;
    /// @brief called by log_command(). Set by the task before the sink starts.
    std::function<void(const std::string &)> on_log_command;
    friend class WriteTask;

protected:
    /// @brief converts the last command of each channel in frame to the data type of
    /// each output of the channel, once for each data type. Warns with the channel and
    /// the value of each command that does not convert, so that the sink skips the
    /// write and the state of those outputs and writes the others.
    /// @returns the commands of the write, which set_state() echoes.
    const Commands &convert(const x::telem::Frame &frame) {
        for (auto &[_, ch]: this->commands.channels)
            for (auto &c: ch.converted)
                c.value.reset();
        std::vector<std::string> refused;
        for (const auto &[key, s]: frame) {
            const auto it = this->commands.channels.find(key);
            if (it == this->commands.channels.end() || s.empty()) continue;
            for (auto &c: it->second.converted) {
                if (s.data_type() == c.data_type) {
                    c.value = s.at(-1);
                    continue;
                }
                auto [converted, err] = x::telem::convert(s.sample(-1), c.data_type);
                if (err) {
                    this->refused.insert(key);
                    refused.push_back(
                        err.wrap("channel " + it->second.name).data() + "."
                    );
                    continue;
                }
                c.value = converted.at(0);
            }
        }
        if (!refused.empty())
            this->warn({
                .message = "Skipped invalid command",
                .description = x::strings::join(refused, " "),
            });
        return this->commands;
    }

    /// @brief reports a problem with the frame in the current write that does not stop
    /// the task, such as a command the sink skipped. The task shows it as a warning
    /// without a retry wait. The next write without a warning clears it.
    void warn(Warning warning) { this->warning = std::move(warning); }

    /// @brief tells the task that the hardware did not take the command of channel in
    /// the current write, although write() returns no error. The task then keeps its
    /// warning about an earlier command of the channel, and set_state() keeps the state
    /// of the outputs of the channel.
    void refuse(const synnax::channel::Key channel) {
        this->refused.insert(channel);
        const auto it = this->commands.channels.find(channel);
        if (it == this->commands.channels.end()) return;
        for (auto &c: it->second.converted)
            c.value.reset();
    }

    /// @returns out_of_range with the warning about the commands of the same write that
    /// did not convert, so that the task shows both.
    static Warning with_invalid(const Warning &invalid, Warning out_of_range) {
        if (invalid.empty()) return out_of_range;
        return {
            .message = "Skipped invalid and out-of-range commands",
            .description = invalid.description + " " + out_of_range.description,
        };
    }

    /// @returns true when the task logs the current write. Check it before building an
    /// answer, so that a write the log skips costs nothing.
    [[nodiscard]] bool logging_answers() const { return this->answers_logged; }

    /// @brief adds the answer of the device, such as the status code of an HTTP
    /// response, to the log line of the current write. Call it only from write().
    void answer(std::string text) {
        if (this->answers_logged) this->answers.push_back(std::move(text));
    }

    /// @brief marks the current write as one that sent no command to the device, such
    /// as when it returns the error of an earlier send. Its log line says so. Call it
    /// only from write().
    void unsent() { this->write_unsent = true; }

    /// @brief logs a line about a command that the sink sends outside of write(), such
    /// as a retry. The rate limit of the task applies. Thread-safe.
    void log_command(const std::string &line) const {
        if (this->on_log_command) this->on_log_command(line);
    }

    /// @brief tells the task that held_warning() changed, so that its status shows the
    /// change at once instead of at the next write. Thread-safe. Never blocks on the
    /// network, so a hardware thread can call it.
    void warning_changed() const {
        if (this->on_warning_changed) this->on_warning_changed();
    }

public:
    /// @brief the rate at which to communicate state values down the channel.
    x::telem::Rate state_rate;
    /// @brief used to lock concurrent access to the channel state.
    std::mutex chan_state_lock;
    /// @brief used to signal the state source to send values whenever a command
    /// has been executed.
    std::condition_variable chan_state_cv;
    /// @brief the current state of all the outputs. This is shared between
    /// the command sink and state source.
    std::unordered_map<synnax::channel::Key, x::telem::SampleValue> chan_state;
    /// @brief whether a command has changed the state since the last read.
    bool chan_state_changed = false;

    explicit Sink(std::vector<synnax::channel::Key> cmd_channels):
        cmd_channels(std::move(cmd_channels)),
        data_saving_disabled(false),
        state_rate(0) {}

    /// @brief constructs a sink that takes commands from channels and writes no state.
    /// The task names each channel in its log and in its warnings.
    explicit Sink(const std::vector<synnax::channel::Channel> &channels):
        Sink(std::vector<synnax::channel::Key>{}) {
        for (const auto &ch: channels) {
            this->cmd_channels.push_back(ch.key);
            this->units.emplace(ch.key, unit_of(ch));
            if (const auto &name = synnax::channel::display_name(ch); !name.empty())
                this->names.emplace(ch.key, name);
        }
    }

    /// @brief constructs a sink whose outputs write no state.
    /// @throws std::invalid_argument when an output has no data type.
    explicit Sink(const std::vector<Output> &outputs):
        Sink(x::telem::Rate(0), outputs, false) {}

    /// @brief constructs a sink that writes the state of its outputs at state_rate.
    /// @throws std::invalid_argument when an output has no data type.
    Sink(
        const x::telem::Rate state_rate,
        const std::vector<Output> &outputs,
        const bool data_saving_disabled
    ):
        data_saving_disabled(data_saving_disabled), state_rate(state_rate) {
        for (const auto &out: outputs) {
            if (out.data_type.name().empty())
                throw std::invalid_argument(
                    "the output of command channel " + std::to_string(out.command) +
                    " has no data type"
                );
            auto &ch = this->commands.channels[out.command];
            if (ch.converted.empty()) {
                this->cmd_channels.push_back(out.command);
                this->units.emplace(out.command, out.unit);
                ch.name = out.name;
                if (!out.name.empty()) this->names.emplace(out.command, out.name);
            }
            if (std::ranges::none_of(ch.converted, [&](const auto &c) {
                    return c.data_type == out.data_type;
                }))
                ch.converted.push_back({out.data_type, std::nullopt});
            this->outputs.push_back(out);
            if (!out.state) continue;
            this->chan_state[out.state->key] = out.state->data_type.cast(0);
            this->states.emplace(out.state->key, *out.state);
        }
        this->timed = !this->writer_config().time_groups.empty();
    }

    /// @brief an optional function called to start the sink.
    /// @param cmd_key the key of the start command, or driver::task::NO_COMMAND for an
    /// auto-start.
    /// @param cancel stops running when the Driver cancels the start.
    /// @returns an error if the sink fails to start, at which point the task will not
    /// proceed with the rest of startup.
    virtual x::errors::Error
    start(const std::string &cmd_key, x::breaker::Breaker &cancel) {
        return x::errors::NIL;
    }

    /// @brief returns the warning reported during the last write, and clears it. Empty
    /// if the write reported none.
    Warning take_warning() { return std::exchange(this->warning, {}); }

    /// @brief returns the command channels that the last write refused, and clears
    /// them.
    std::set<synnax::channel::Key> take_refused() {
        return std::exchange(this->refused, {});
    }

    /// @brief returns a warning about the hardware that holds until the hardware
    /// changes, such as a lost device, or an empty warning. The task shows it after
    /// warning_changed(), and after each write that reports no warning of its own. The
    /// task calls it while the sink runs, from the write thread and another thread.
    [[nodiscard]] virtual Warning held_warning() { return {}; }

    /// @brief returns the channel of each command that the sink dropped by itself after
    /// write() took it, because the hardware did not take it within MAX_COMMAND_AGE. A
    /// channel stays until the hardware takes a later command of it. The task names the
    /// channels in its "Dropped command" warning. Called as held_warning() is, so the
    /// sink reports a change with warning_changed().
    [[nodiscard]] virtual std::vector<synnax::channel::Key> held_drops() { return {}; }

    /// @brief ends the commands that the sink still holds or sends in the background,
    /// by writing them or dropping them. The task calls it after the last write() and
    /// before stop().
    /// @returns the error of the last write to the hardware, if no write() returned it.
    virtual x::errors::Error flush() { return x::errors::NIL; }

    virtual x::errors::Error stop() { return x::errors::NIL; }

    [[nodiscard]] synnax::framer::StreamerConfig streamer_config() const {
        return synnax::framer::StreamerConfig{
            .channels = this->cmd_channels,
            .units = this->units,
        };
    }

    /// @returns the name of the command channel with key, or text with its key when the
    /// sink has no name for it. Nothing when the sink takes no commands from the
    /// channel, such as the index that the Core streams with a command.
    [[nodiscard]] std::optional<std::string>
    command_name(const synnax::channel::Key key) const {
        if (!std::ranges::contains(this->cmd_channels, key)) return std::nullopt;
        if (const auto it = this->commands.channels.find(key);
            it != this->commands.channels.end() && !it->second.name.empty())
            return it->second.name;
        if (const auto it = this->names.find(key); it != this->names.end())
            return it->second;
        return "channel " + std::to_string(key);
    }

    [[nodiscard]] synnax::framer::WriterConfig writer_config() const {
        std::vector<synnax::channel::Channel> chs;
        chs.reserve(this->states.size());
        for (const auto &ch: this->states | std::views::values)
            chs.push_back(ch);
        auto cfg = one_group_writer_config(
            chs,
            data_saving_writer_mode(this->data_saving_disabled)
        );
        name_data_types(cfg, chs);
        name_units(cfg, chs);
        return cfg;
    }

    /// @brief echoes the command that the last convert() gave each output to the state
    /// channel of the output, and wakes the state source.
    void set_state() {
        std::lock_guard lock{this->chan_state_lock};
        this->chan_state_changed = true;
        this->chan_state_cv.notify_all();
        for (const auto &out: this->outputs) {
            if (!out.state) continue;
            if (const auto *value = this->commands.find(out.command, out.data_type))
                this->chan_state[out.state->key] = out.state->data_type.cast(*value);
        }
    }

    x::errors::Error read(
        x::breaker::Breaker &breaker,
        x::telem::Frame &fr,
        pipeline::Authorities &authorities
    ) override {
        std::unique_lock lock(chan_state_lock);
        this->chan_state_cv.wait_for(lock, this->state_rate.period().chrono(), [this] {
            return this->chan_state_changed;
        });
        this->chan_state_changed = false;
        fr.clear();
        fr.reserve(this->chan_state.size());
        for (const auto &[key, value]: this->chan_state)
            fr.emplace(key, x::telem::Series(value));
        if (this->timed)
            fr.emplace_time(0, x::telem::Series(x::telem::Timestamp::now()));
        return x::errors::NIL;
    }
};

/// @brief the warning a write task shows when the Core dropped commands sent to it. It
/// holds until the task restarts or another warning replaces it.
inline const Warning MISSED_COMMANDS{
    .message = "Missed commands",
    .description = "The task fell behind, so the Core dropped commands sent to it. "
                   "Check the state of the outputs, and send the commands again.",
};

/// @brief a write task that can write to both digital and analog output channels,
/// and communicate their state back to Synnax.
class WriteTask final : public driver::task::Task {
    class WrappedSink final : public driver::pipeline::Sink {
    public:
        /// @brief the parent write task.
        WriteTask &p;
        /// @brief the underlying wrapped sink that actually executes commands on
        /// the hardware.
        std::unique_ptr<common::Sink> internal;

    private:
        /// @brief guards last_warning, last_logged, warning_limits, write_warned, and
        /// each status change of the sink.
        std::mutex logged_mu;
        /// @brief the last warning, logged or skipped. Empty if there is none.
        Warning last_warning;
        /// @brief true when last_warning was written to the log.
        bool last_logged = false;
        /// @brief the limit of the lines of each warning message, so that a warning
        /// that changes with each command hides no other one.
        std::unordered_map<std::string, LineLimit> warning_limits;
        /// @brief the clock of warning_limits.
        std::function<std::chrono::steady_clock::time_point()> now;
        /// @brief true while the status shows the warning or temporary error of the
        /// latest write.
        bool write_warned = false;
        /// @brief true while the status shows MISSED_COMMANDS. A clean write does not
        /// clear it, so the operator sees it.
        bool missed_shown = false;
        /// @brief the name of each channel whose newest command was dropped, until the
        /// hardware takes a later command of the channel.
        std::map<synnax::channel::Key, std::string> dropped_names;
        /// @brief the error of the last write, or nil after a clean write.
        x::errors::Error last_err;
        /// @brief the channels whose command the hardware refused in the last write.
        std::set<synnax::channel::Key> refused;
        /// @brief the value of last_err when the pipeline last dropped a command.
        x::errors::Error dropped_err;
        /// @brief the name of each channel whose newest command replaced others that
        /// the hardware may have missed, until it takes a later command of the channel.
        std::map<synnax::channel::Key, std::string> skipped_names;

        /// @returns the names in by_channel, joined for a sentence.
        static std::string
        join(const std::map<synnax::channel::Key, std::string> &by_channel) {
            std::vector<std::string> names;
            names.reserve(by_channel.size());
            for (const auto &[_, name]: by_channel)
                names.push_back(name);
            return x::strings::join(names, ", ");
        }

        /// @brief adds the name of channel to by_channel when it is a command channel.
        void add_name(
            std::map<synnax::channel::Key, std::string> &by_channel,
            const synnax::channel::Key channel
        ) const {
            if (auto name = this->internal->command_name(channel))
                by_channel.emplace(channel, std::move(*name));
        }

        /// @brief records that the hardware did not take the newest command of channel.
        void add_dropped(const synnax::channel::Key channel) {
            this->skipped_names.erase(channel);
            this->add_name(this->dropped_names, channel);
        }

        /// @returns the warning that holds with no write: the dropped and skipped
        /// commands, with the held warning of the internal sink. Requires logged_mu.
        [[nodiscard]] Warning standing_locked() const {
            auto held = this->internal->held_warning();
            auto dropped = this->dropped_names;
            for (const auto channel: this->internal->held_drops())
                this->add_name(dropped, channel);
            if (dropped.empty() && this->skipped_names.empty()) return held;
            auto lost = this->lost_locked(dropped);
            if (!held.empty())
                lost.description += " " + held.message + ": " + held.description;
            return lost;
        }

        /// @returns the warning about the skipped commands and those in dropped, of
        /// which there is at least one. Requires logged_mu.
        [[nodiscard]] Warning
        lost_locked(const std::map<synnax::channel::Key, std::string> &dropped) const {
            std::string skips;
            if (!this->skipped_names.empty())
                skips = "The hardware took the last command on " +
                        join(this->skipped_names) +
                        ", but may have missed earlier ones, which came while it was "
                        "away or busy. Check its state, and send them again if you "
                        "need them.";
            if (dropped.empty())
                return {.message = "Skipped earlier commands", .description = skips};
            const bool one = dropped.size() == 1;
            auto description = std::format(
                "The hardware did not take the last {} on {} within {:g} s.",
                one ? "command" : "commands",
                join(dropped),
                this->p.max_command_age.seconds()
            );
            if (!this->dropped_names.empty() && this->dropped_err)
                description += " " + error_sentence(this->dropped_err);
            description += std::string(" Check the hardware, then send the ") +
                           (one ? "command" : "commands") + " again.";
            if (!skips.empty()) description += " " + skips;
            return {
                .message = one ? "Dropped command" : "Dropped commands",
                .description = std::move(description),
            };
        }

        /// @brief shows warning as the task status, or clears the warning status when
        /// warning is empty. Logs a warning that differs from the last one, within the
        /// limit of its message. Requires logged_mu.
        void show_locked(const Warning &warning) {
            if (warning.empty()) {
                if (this->missed_shown) return;
                this->last_warning = {};
                this->p.state.clear_warning();
                return;
            }
            const bool repeat = warning == this->last_warning;
            if (!repeat || !this->last_logged) {
                const x::telem::Timestamp t(
                    x::telem::TimeSpan(this->now().time_since_epoch())
                );
                auto &limit = this->warning_limits[warning.message];
                // A repeat of a skipped warning is not one more line.
                if (repeat) limit.retry();
                const auto skipped = limit.take(t);
                if (skipped)
                    LOG(WARNING) << this->p.name() << ": " << warning.message << ": "
                                 << warning.description << LineLimit::note(*skipped);
                this->last_logged = skipped.has_value();
                this->last_warning = warning;
            }
            this->missed_shown = warning == MISSED_COMMANDS;
            this->p.state.send_warning(warning.message, warning.description);
        }

    public:
        WrappedSink(
            WriteTask &p,
            std::unique_ptr<common::Sink> sink,
            std::function<std::chrono::steady_clock::time_point()> now
        ):
            p(p), internal(std::move(sink)), now(std::move(now)) {
            state_units(
                this->internal->units,
                this->internal->cmd_channels,
                p.state.task
            );
        }

        /// @brief takes the commands out of frame whose unit does not convert to the
        /// unit of their output, since their numbers mean something else.
        /// @returns the warning that names them, or an empty one.
        Warning drop_foreign(x::telem::Frame &frame) {
            std::vector<std::string> foreign;
            for (const auto &[key, s]: frame) {
                const auto unit = this->internal->units.find(key);
                if (unit == this->internal->units.end()) continue;
                if (is_in(unit->second, s.unit_key)) continue;
                this->internal->refused.insert(key);
                foreign.push_back(
                    std::format(
                        "The unit of the last command on {} does not convert to {}.",
                        this->internal->command_name(key).value_or("a channel"),
                        unit->second.text
                    )
                );
            }
            if (foreign.empty()) return {};
            frame = std::move(frame).keep([this](const synnax::channel::Key key) {
                return !this->internal->refused.contains(key);
            });
            return {
                .message = "Skipped invalid command",
                .description = x::strings::join(foreign, " "),
            };
        }

        /// @brief forgets the last warning and the skipped lines, so that the next
        /// warning is logged again.
        void forget_warning() {
            std::lock_guard lock(this->logged_mu);
            this->last_warning = {};
            this->warning_limits.clear();
            this->write_warned = false;
            this->missed_shown = false;
            this->dropped_names.clear();
            this->skipped_names.clear();
            this->refused.clear();
            this->last_err = x::errors::NIL;
        }

        /// @brief shows the dropped and skipped commands and the held warning of the
        /// internal sink. With none, it keeps the warning of the latest write.
        void show_held() {
            std::lock_guard lock(this->logged_mu);
            const auto held = this->standing_locked();
            if (held.empty() && this->write_warned) return;
            this->write_warned = false;
            this->show_locked(held);
        }

        /// @brief implements pipeline::Sink.
        void stopped_with_err(const x::errors::Error &err) override {
            std::lock_guard lock(this->p.state_mu);
            if (this->p.opening) {
                this->p.state.error(err, "Failed to start task");
                this->p.answer_pending_starts();
            } else if (
                err.matches(errors::TEMPORARY_HARDWARE_ERROR) &&
                this->p.cmd_write_pipe.running()
            )
                this->p.state.error(
                    {err,
                     error_sentence(err) +
                         " The task stopped after too many failed tries. Check the "
                         "hardware, then start the task again."},
                    "Failed to write commands"
                );
            else
                this->p.state.error(err, "Failed to write commands");
            this->p.request_stop();
        }

        // The start status waits for the streamer, so a client that waits for it can
        // send commands at once.
        void opened() override {
            this->cmd_opened();
            std::lock_guard lock(this->p.state_mu);
            if (!this->p.opening) return;
            this->p.answer_pending_starts();
            // The start answer hides a warning that the sink held before it.
            this->show_held();
        }

        void missed() override {
            std::lock_guard lock(this->logged_mu);
            this->show_locked(MISSED_COMMANDS);
        }

        void dropped(const std::vector<synnax::channel::Key> &channels) override {
            std::lock_guard lock(this->logged_mu);
            for (const auto channel: channels)
                this->add_dropped(channel);
            this->dropped_err = this->last_err;
            this->write_warned = false;
            this->show_locked(this->standing_locked());
        }

        void skipped(const std::vector<synnax::channel::Key> &channels) override {
            std::lock_guard lock(this->logged_mu);
            if (this->dropped_names.empty()) this->dropped_err = x::errors::NIL;
            for (const auto channel: channels)
                // When the hardware refused the newest command, it took none of them.
                if (this->refused.contains(channel))
                    this->add_dropped(channel);
                else
                    this->add_name(this->skipped_names, channel);
            // The write that took the newest command can hold a warning of its own.
            if (!this->write_warned) this->show_locked(this->standing_locked());
        }

        void waiting_for_core(const x::errors::Error &err) override {
            this->p.wait_failed(this->p.cmd_wait, this->p.cmd_wait_warning, err);
        }

        void core_reopened() override { this->cmd_opened(); }

        /// @brief records that the command streamer reached the Core.
        void cmd_opened() {
            this->p.wait_opened(this->p.cmd_wait, this->p.cmd_wait_warning);
        }

        void arrived(const pipeline::ArrivalTimes &times) override {
            this->internal->arrived(times);
        }

        x::errors::Error write(x::telem::Frame &frame) override {
            if (frame.empty()) return x::errors::NIL;
            auto &log = this->p.command_log;
            const auto skipped = log.take();
            // The sink may take the series of frame, so describe them first.
            const auto commands = skipped ? log.describe(frame) : std::string();
            this->internal->answers_logged = skipped.has_value();
            this->internal->write_unsent = false;
            const auto foreign = this->drop_foreign(frame);
            x::errors::Error err;
            if (frame.empty())
                this->internal->write_unsent = true;
            else
                err = this->internal->write(frame);
            auto warning = this->internal->take_warning();
            if (warning.empty())
                warning = foreign;
            else if (!foreign.empty())
                warning.description += " " + foreign.description;
            if (skipped) {
                log.log(
                    CommandLog::write_line(
                        commands,
                        !this->internal->write_unsent,
                        err,
                        warning,
                        this->internal->answers
                    ),
                    *skipped
                );
                this->internal->answers.clear();
            }
            std::lock_guard lock(this->logged_mu);
            this->refused = this->internal->take_refused();
            this->last_err = err;
            if (err) {
                this->last_warning = {};
                this->missed_shown = false;
                this->write_warned = err.matches(errors::TEMPORARY_HARDWARE_ERROR);
                if (this->write_warned)
                    this->p.state.send_warning("Failed to write commands", err.data());
                return err;
            }
            for (const auto &[key, _]: frame) {
                if (this->refused.contains(key)) continue;
                this->dropped_names.erase(key);
                this->skipped_names.erase(key);
            }
            this->write_warned = !warning.empty();
            this->show_locked(this->write_warned ? warning : this->standing_locked());
            return x::errors::NIL;
        }
    };

    /// @brief reads output state from the sink for the state pipeline.
    class StateSource final : public driver::pipeline::Source {
        /// @brief the parent write task.
        WriteTask &p;

    public:
        /// @brief whether the writer opened since the task last started. Guarded by
        /// state_mu.
        bool writer_open = false;

        explicit StateSource(WriteTask &p): p(p) {}

        void writer_opened() override {
            this->p.wait_opened(this->p.state_wait, this->p.state_wait_warning);
            std::lock_guard lock(this->p.state_mu);
            this->writer_open = true;
        }

        void waiting_for_core(const x::errors::Error &err) override {
            this->p.wait_failed(this->p.state_wait, this->p.state_wait_warning, err);
        }

        void stopped_with_err(const x::errors::Error &err) override {
            std::lock_guard lock(this->p.state_mu);
            if (this->p.opening || !this->writer_open)
                this->p.state.error(err, "Failed to start task");
            else
                this->p.state.error(err, "Failed to write commands");
            if (this->p.opening) this->p.answer_pending_starts();
            this->p.request_stop();
        }

        x::errors::Error read(
            x::breaker::Breaker &breaker,
            x::telem::Frame &fr,
            pipeline::Authorities &authorities
        ) override {
            return this->p.sink->internal->read(breaker, fr, authorities);
        }

        [[nodiscard]] synnax::framer::WriterConfig writer_config() const {
            auto cfg = this->p.sink->internal->writer_config();
            state_units(cfg.units, cfg.channels, this->p.state.task);
            cfg.subject.source = control::task_source(this->p.state.task.key);
            if (cfg.subject.name.empty()) cfg.subject.name = this->p.name();
            return cfg;
        }
    };

    /// @brief guards state, opening, and pending_starts, which the command and
    /// pipeline threads both touch.
    std::mutex state_mu;
    /// @brief used to manage and communicate the task's state.
    StatusHandler state;
    /// @brief how long the task retries a Core error before it shows a warning.
    x::telem::TimeSpan core_warning_delay;
    /// @brief the longest time that a command waits for the hardware.
    x::telem::TimeSpan max_command_age;
    /// @brief guards cmd_wait, state_wait, and their warnings.
    std::mutex wait_mu;
    /// @brief the waits for the Core of the command pipeline and the state pipeline,
    /// and the warning that each shows.
    CoreWait cmd_wait;
    CoreWait state_wait;
    Warning cmd_wait_warning;
    Warning state_wait_warning;

    /// @brief shows the warning of either wait, the command pipeline's first. Requires
    /// wait_mu.
    void show_wait_locked() {
        this->state.set_background_warning(
            common::Background::CoreWait,
            this->cmd_wait_warning.empty() ? this->state_wait_warning
                                           : this->cmd_wait_warning
        );
    }

    /// @brief records a failed request to the Core of one pipeline.
    void wait_failed(CoreWait &wait, Warning &slot, const x::errors::Error &err) {
        std::lock_guard lock(this->wait_mu);
        slot = wait.failed(err, x::telem::Timestamp::now());
        this->show_wait_locked();
    }

    /// @brief records that the writer or streamer of one pipeline reached the Core,
    /// and has the notifier clear its warning once the wait ends.
    void wait_opened(CoreWait &wait, const Warning &slot) {
        x::telem::Timestamp ends;
        {
            std::lock_guard lock(this->wait_mu);
            wait.opened(x::telem::Timestamp::now());
            if (slot.empty()) return;
            ends = wait.ends_at();
        }
        this->recheck_waits_at(ends);
    }

    /// @brief forgets both waits and their warning before the pipelines start.
    void forget_waits() {
        std::lock_guard lock(this->wait_mu);
        this->cmd_wait.reset();
        this->state_wait.reset();
        this->cmd_wait_warning = {};
        this->state_wait_warning = {};
        this->show_wait_locked();
    }

    /// @brief clears the warning of each wait that its pipeline has recovered from,
    /// and has the notifier check again when the next open wait ends.
    void clear_recovered() {
        auto next = x::telem::Timestamp(0);
        {
            std::lock_guard lock(this->wait_mu);
            const auto now = x::telem::Timestamp::now();
            bool changed = false;
            for (auto [wait, slot]: {
                     std::pair{&this->cmd_wait, &this->cmd_wait_warning},
                     std::pair{&this->state_wait, &this->state_wait_warning},
                 }) {
                if (slot->empty()) continue;
                if (wait->recovered(now)) {
                    *slot = {};
                    changed = true;
                } else if (
                    const auto ends = wait->ends_at();
                    ends != x::telem::Timestamp(0) &&
                    (next == x::telem::Timestamp(0) || ends < next)
                )
                    next = ends;
            }
            if (changed) this->show_wait_locked();
        }
        if (next != x::telem::Timestamp(0)) this->recheck_waits_at(next);
    }
    /// @brief true from a start until the command streamer opens or fails to open.
    bool opening = false;
    /// @brief true while a sink with no command channels holds its hardware. Such a
    /// sink never starts the command pipe.
    bool running_without_commands = false;
    /// @brief true from a successful sink start until the task stops.
    bool sink_started = false;
    /// @brief the start commands to answer once the command streamer opens.
    std::vector<std::string> pending_starts;
    /// @brief guards notice_pending, notice_closing, and notifier. They outlive sink,
    /// so a sink can report a change while it is destroyed.
    std::mutex notice_mu;
    std::condition_variable notice_cv;
    /// @brief true from a warning_changed() of the sink until the notifier shows it.
    bool notice_pending = false;
    /// @brief when the notifier next clears the warning of each recovered wait. Zero
    /// if it has none to clear.
    x::telem::Timestamp recheck_at = x::telem::Timestamp(0);
    /// @brief true once the task is destroyed.
    bool notice_closing = false;
    /// @brief shows the held warning of the sink after a change. The thread that
    /// reports the change can be a hardware thread, so it never sends the status.
    std::thread notifier;
    /// @brief logs each command that the task sends. It outlives sink, so a sink can
    /// log while it is destroyed.
    CommandLog command_log;
    /// @brief the hardware interface for writing data
    std::shared_ptr<WrappedSink> sink;
    /// @brief the source of output state for the state pipeline.
    std::shared_ptr<StateSource> state_source;
    /// @brief the pipeline used to receive commands from Synnax and write them to
    /// the device.
    driver::pipeline::Control cmd_write_pipe;
    /// @brief the pipeline used to receive state changes from the device and write
    /// to Synnax.
    driver::pipeline::Acquisition state_write_pipe;

    /// @brief serializes starts and stops. Acquire before state_mu.
    std::mutex run_mu;
    /// @brief true from a pipeline failure until the task stops. Guarded by state_mu.
    bool failed = false;
    /// @brief true once the task is destroyed. Guarded by state_mu.
    bool closing = false;
    /// @brief wakes the stopper when failed or closing changes.
    std::condition_variable stopper_cv;
    /// @brief stops the task after a pipeline fails. A pipeline thread cannot stop the
    /// task itself, since the stop joins the other pipeline, which may be stopping the
    /// task too. Guarded by state_mu.
    std::thread stopper;

    /// @brief asks the stopper to stop the task. Requires state_mu.
    void request_stop() {
        this->failed = true;
        if (!this->stopper.joinable())
            this->stopper = std::thread(&WriteTask::run_stopper, this);
        this->stopper_cv.notify_one();
    }

    void run_stopper() {
        std::unique_lock lock(this->state_mu);
        while (true) {
            this->stopper_cv.wait(lock, [this] {
                return this->failed || this->closing;
            });
            if (this->closing) return;
            lock.unlock();
            {
                std::lock_guard run_lock(this->run_mu);
                // A start or stop may have ended the failed run while this waited.
                if (this->is_failed()) this->stop_run("", true);
            }
            lock.lock();
        }
    }

    bool is_failed() {
        std::lock_guard lock(this->state_mu);
        return this->failed;
    }

    /// @brief asks the notifier to show the held warning of the sink. Thread-safe.
    void notice() {
        std::lock_guard lock(this->notice_mu);
        if (this->notice_closing) return;
        this->notice_pending = true;
        this->wake_notifier();
    }

    /// @brief asks the notifier to clear the warning of each recovered wait at at, or
    /// at an earlier time already asked for. Thread-safe.
    void recheck_waits_at(const x::telem::Timestamp at) {
        std::lock_guard lock(this->notice_mu);
        if (this->notice_closing) return;
        if (this->recheck_at != x::telem::Timestamp(0) && this->recheck_at <= at)
            return;
        this->recheck_at = at;
        this->wake_notifier();
    }

    /// @brief starts the notifier on first use and wakes it. Requires notice_mu.
    void wake_notifier() {
        if (!this->notifier.joinable())
            this->notifier = std::thread(&WriteTask::run_notifier, this);
        this->notice_cv.notify_one();
    }

    void run_notifier() {
        std::unique_lock lock(this->notice_mu);
        while (true) {
            const auto target = this->recheck_at;
            const auto woken = [this, target] {
                return this->notice_pending || this->notice_closing ||
                       this->recheck_at != target;
            };
            if (target == x::telem::Timestamp(0))
                this->notice_cv.wait(lock, woken);
            else if (
                const auto left = target - x::telem::Timestamp::now();
                left > x::telem::TimeSpan::ZERO()
            )
                this->notice_cv.wait_for(lock, left.chrono(), woken);
            if (this->notice_closing) return;
            const bool show = std::exchange(this->notice_pending, false);
            const bool recheck = this->recheck_at != x::telem::Timestamp(0) &&
                                 x::telem::Timestamp::now() >= this->recheck_at;
            if (recheck) this->recheck_at = x::telem::Timestamp(0);
            lock.unlock();
            if (recheck) this->clear_recovered();
            if (show) {
                // The sink starts and stops under state_mu. opened() shows the held
                // warning once the start is answered.
                std::lock_guard state_lock(this->state_mu);
                if (this->sink_started && !this->opening) this->sink->show_held();
            }
            lock.lock();
        }
    }

    /// @brief stops the task. Requires run_mu.
    bool stop_run(const std::string &cmd_key, const bool propagate_state) {
        this->cmd_write_pipe.stop();
        this->state_write_pipe.stop();
        std::lock_guard lock(this->state_mu);
        this->failed = false;
        this->running_without_commands = false;
        const auto stopped = std::exchange(this->sink_started, false);
        if (stopped) {
            const auto write_err = this->sink->internal->flush();
            const auto stop_err = this->sink->internal->stop();
            if (write_err && stop_err)
                LOG(ERROR) << this->name() << ": failed to stop task: " << stop_err;
            if (write_err)
                this->state.error(write_err, "Failed to write commands");
            else
                this->state.error(stop_err, "Failed to stop task");
        }
        // A start the streamer never answered still needs its reply.
        for (const auto &key: this->pending_starts)
            this->state.ack(key, false);
        this->pending_starts.clear();
        this->opening = false;
        if (propagate_state) this->state.send_stop(cmd_key);
        return stopped;
    }

    /// @brief answers every pending start with the current status. Requires state_mu.
    void answer_pending_starts() {
        for (const auto &key: this->pending_starts)
            this->state.send_start(key);
        this->pending_starts.clear();
        this->opening = false;
    }

public:
    /// @brief base constructor that takes in pipeline factories to allow the
    /// caller to stub cluster communication during tests.
    /// @param max_command_age the longest time from the arrival of a command to its
    /// write, after which the task drops it and warns.
    /// @param now the clock that measures the age of each command from its arrival, and
    /// that limits the lines of each warning.
    explicit WriteTask(
        const synnax::task::Task &task,
        const std::shared_ptr<task::Context> &ctx,
        const x::breaker::Config &breaker_cfg,
        std::unique_ptr<Sink> sink,
        const std::shared_ptr<driver::pipeline::WriterFactory> &writer_factory,
        const std::shared_ptr<driver::pipeline::StreamerFactory> &streamer_factory,
        const x::telem::TimeSpan max_command_age = MAX_COMMAND_AGE,
        std::function<std::chrono::steady_clock::time_point()> now =
            std::chrono::steady_clock::now
    ):
        state(ctx, task),
        core_warning_delay(ctx->core_warning_delay()),
        max_command_age(max_command_age),
        cmd_wait(this->core_warning_delay),
        state_wait(this->core_warning_delay),
        command_log(task.name + " (" + task.key.to_string() + ")", sink->names),
        sink(std::make_shared<WrappedSink>(*this, std::move(sink), now)),
        state_source(std::make_shared<StateSource>(*this)),
        cmd_write_pipe(
            streamer_factory,
            this->sink->internal->streamer_config(),
            this->sink,
            breaker_cfg,
            task.name,
            max_command_age,
            std::move(now)
        ),
        state_write_pipe(
            writer_factory,
            this->state_source->writer_config(),
            this->state_source,
            breaker_cfg,
            x::thread::suffixed_name(task.name, ":state")
        ) {
        this->sink->internal->on_warning_changed = [this] { this->notice(); };
        this->sink->internal->on_log_command = [this](const std::string &line) {
            this->command_log.log(line);
        };
    }

    /// @brief primary constructor that uses the task context's Synnax client for
    /// cluster communication.
    explicit WriteTask(
        const synnax::task::Task &task,
        const std::shared_ptr<task::Context> &ctx,
        const x::breaker::Config &breaker_cfg,
        std::unique_ptr<Sink> sink,
        const x::telem::TimeSpan max_command_age = MAX_COMMAND_AGE
    ):
        WriteTask(
            task,
            ctx,
            breaker_cfg,
            std::move(sink),
            bypass::pipeline::create_writer_factory(
                ctx,
                task.key,
                [this](const std::string &message, const std::string &description) {
                    this->state.set_background_warning(
                        common::Background::Forwarder,
                        {message, description}
                    );
                }
            ),
            bypass::pipeline::create_streamer_factory(ctx, task.name),
            max_command_age
        ) {}

    ~WriteTask() override {
        std::thread t;
        {
            std::lock_guard lock(this->state_mu);
            this->closing = true;
            t = std::move(this->stopper);
        }
        this->stopper_cv.notify_all();
        if (t.joinable()) t.join();
        std::thread n;
        {
            std::lock_guard lock(this->notice_mu);
            this->notice_closing = true;
            n = std::move(this->notifier);
        }
        this->notice_cv.notify_all();
        if (n.joinable()) n.join();
    }

    /// @brief implements driver::task::Task to execute the provided command on the
    /// task.
    void exec(synnax::task::Command &cmd, x::breaker::Breaker &cancel) override {
        if (cmd.type == synnax::task::START_CMD_TYPE)
            this->start(cmd.key, cancel);
        else if (cmd.type == synnax::task::STOP_CMD_TYPE)
            this->stop(cmd.key, true);
    }

    /// @brief implements driver::task::Task to stop the task.
    void stop(const bool will_reconfigure) override {
        if (will_reconfigure) this->state.close();
        this->stop("", !will_reconfigure);
    }

    /// @brief stops the task.
    /// @param cmd_key - A reference to the command key used to execute the stop.
    /// Will be used internally to communicate the task state.
    /// @param propagate_state whether the task will be reconfigured after it was
    /// stopped.
    bool stop(const std::string &cmd_key, const bool propagate_state) {
        std::lock_guard run_lock(this->run_mu);
        return this->stop_run(cmd_key, propagate_state);
    }

    /// @brief starts the task.
    /// @param cmd_key - A reference to the command key used to execute the start.
    /// Will be used internally to communicate the task state. A task that is
    /// already running is not restarted: the command is answered with the current
    /// status. The start is answered once the command streamer opens, so commands
    /// written after the answer reach the sink. A sink with no command channels is
    /// answered at once and runs without pipelines.
    bool start(const std::string &cmd_key, x::breaker::Breaker &cancel) {
        std::lock_guard run_lock(this->run_mu);
        bool restart = false;
        {
            std::lock_guard lock(this->state_mu);
            // A pipeline sets failed before it stops, so read running first.
            const auto running = this->cmd_write_pipe.running() ||
                                 this->running_without_commands;
            // A command pipeline can also exit without failing, such as when the Core
            // closes the streamer. Its sink is still started.
            restart = this->failed || (!running && this->sink_started);
            if (running && !restart) {
                if (this->opening)
                    this->pending_starts.push_back(cmd_key);
                else
                    this->state.ack(cmd_key, true);
                return false;
            }
        }
        if (restart) this->stop_run("", true);
        {
            std::lock_guard lock(this->state_mu);
            this->state.reset();
            this->sink->forget_warning();
            if (this->state.error(
                    this->sink->internal->start(cmd_key, cancel),
                    "Failed to start task"
                )) {
                this->state.send_start(cmd_key);
                return false;
            }
            this->sink_started = true;
            if (this->sink->internal->streamer_config().channels.empty()) {
                this->running_without_commands = true;
                this->state.send_start(cmd_key);
                this->sink->show_held();
                return true;
            }
            this->opening = true;
            this->state_source->writer_open = false;
            this->pending_starts = {cmd_key};
        }
        this->forget_waits();
        this->cmd_write_pipe.start();
        if (!this->sink->internal->writer_config().channels.empty())
            this->state_write_pipe.start();
        return true;
    }

    /// @brief implements driver::task::Task to return the task's name.
    std::string name() const override { return this->state.task.name; }
};
}
