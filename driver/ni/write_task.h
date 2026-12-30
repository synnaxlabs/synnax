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
#include <condition_variable>
#include <functional>
#include <iterator>
#include <map>
#include <memory>
#include <mutex>
#include <optional>
#include <sstream>
#include <string>
#include <thread>
#include <type_traits>
#include <utility>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/synnax.h"
#include "x/cpp/json/json.h"
#include "x/cpp/thread/rt/rt.h"

#include "driver/common/claims.h"
#include "driver/common/common.h"
#include "driver/common/holders.h"
#include "driver/common/output.h"
#include "driver/common/write_task.h"
#include "driver/ni/channel/channels.h"
#include "driver/ni/hardware/hardware.h"
#include "driver/ni/ni.h"
#include "driver/pipeline/control.h"

namespace driver::ni {
/// @brief WriteTaskConfig is the configuration for creating an NI Write Task.
struct WriteTaskConfig : ::synnax::ni::WriteConfig {
    /// @brief a map of command channel keys to the configurations for each output
    /// channel in the task.
    std::map<synnax::channel::Key, std::unique_ptr<channel::Output>> channels;
    /// @brief the free-running outputs of the task, which have no command channel.
    std::vector<std::unique_ptr<channel::Output>> generators;
    /// @brief a map of channel keys to their index positions within the tasks
    /// write buffer. Dynamically populated during parsing.
    std::unordered_map<synnax::channel::Key, std::size_t> buf_indexes;

    /// @brief move constructor to deal with output channel unique pointers.
    WriteTaskConfig(WriteTaskConfig &&other) noexcept:
        ::synnax::ni::WriteConfig(std::move(other)),
        channels(std::move(other.channels)),
        generators(std::move(other.generators)),
        buf_indexes(std::move(other.buf_indexes)) {}

    /// @brief delete copy constructor and copy assignment to prevent accidental
    /// copies.
    WriteTaskConfig(const WriteTaskConfig &) = delete;

    const WriteTaskConfig &operator=(const WriteTaskConfig &) = delete;

    /// @brief constructs the configuration from the provided JSON parser, using the
    /// client to fetch any remote data from the Synnax cluster.
    /// @param client - Synnax client used to fetch remote data from the cluster.
    /// @param cfg - The JSON configuration for the task.
    /// @details adds parse errors to cfg as field errors. Check cfg.error() after the
    /// constructor.
    explicit WriteTaskConfig(
        const std::shared_ptr<synnax::Synnax> &client,
        x::json::Parser &cfg,
        const std::string &task_type
    ):
        ::synnax::ni::WriteConfig(::synnax::ni::WriteConfig::parse(cfg)) {
        std::vector<std::unique_ptr<channel::Output>> commanded;
        cfg.iter("channels", [&](x::json::Parser &ch_cfg) {
            auto ch = channel::parse_output(ch_cfg, task_type);
            if (ch == nullptr || !ch->enabled) return;
            if (ch->free_running) {
                this->generators.push_back(std::move(ch));
                return;
            }
            commanded.push_back(std::move(ch));
        });
        if (commanded.empty() && generators.empty()) {
            cfg.field_err("channels", "task must have at least one enabled channel");
            return;
        }
        std::vector<std::optional<::synnax::ni::device::Key>> dev_keys;
        dev_keys.reserve(this->generators.size() + commanded.size());
        for (const auto &generator: this->generators)
            dev_keys.push_back(generator->dev_key);
        for (const auto &ch: commanded)
            dev_keys.push_back(ch->dev_key);
        const auto aliases = retrieve_aliases(client, cfg, dev_keys);
        if (aliases.empty()) return;
        std::size_t alias_index = 0;
        for (const auto &generator: this->generators)
            generator->dev_loc = aliases[alias_index++];
        common::ChannelClaims states, cmds;
        for (auto &ch: commanded) {
            ch->dev_loc = aliases[alias_index++];
            const auto name = ch->location();
            const auto cmd = ch->cmd_ch_key;
            if (states.claim(
                    client->channels,
                    cfg,
                    ch->path + ".state_channel",
                    ch->state_ch_key,
                    name
                ) &&
                cmds.claim(client->channels, cfg, ch->path + ".cmd_channel", cmd, name))
                this->channels.emplace(cmd, std::move(ch));
        }
        if (channels.empty()) return;

        std::vector<synnax::channel::Key> keys;
        keys.reserve(2 * this->channels.size());
        std::unordered_map<synnax::channel::Key, synnax::channel::Key> state_to_cmd;
        size_t index = 0;
        for (const auto &[_, ch]: this->channels) {
            keys.push_back(ch->state_ch_key);
            keys.push_back(ch->cmd_ch_key);
            state_to_cmd[ch->state_ch_key] = ch->cmd_ch_key;
            buf_indexes[ch->cmd_ch_key] = index++;
        }
        auto [remote, ch_err] = client->channels.retrieve(keys);
        if (ch_err) {
            cfg.field_err("channels", "failed to retrieve channels: " + ch_err.data());
            return;
        }
        std::vector<common::ScaledOutput> scaled;
        for (const auto &c: remote) {
            if (const auto it = state_to_cmd.find(c.key); it != state_to_cmd.end()) {
                auto &ch = this->channels[it->second];
                ch->bind_remote_info(c, ch->dev_loc);
            }
            const auto it = this->channels.find(c.key);
            if (it == this->channels.end()) continue;
            it->second->cmd_ch_name = c.name;
            it->second->cmd_ch_unit = common::unit_of(c);
            if (const auto &scale = it->second->scale; scale.has_value())
                scaled.push_back({c, *scale, it->second->range()});
        }
        auto [inverses, scale_err] = common::invert_scales(client->scales, scaled);
        if (scale_err) cfg.field_err("channels", scale_err.data());
        for (auto &[key, inverse]: inverses)
            this->channels.at(key)->inverse = std::move(inverse);
    }

    /// @brief returns the command and state channel of each output.
    /// @param data_type the data type that the hardware takes for each output.
    [[nodiscard]] std::vector<common::Sink::Output>
    output_channels(const x::telem::DataType &data_type) const {
        std::vector<common::Sink::Output> outs;
        outs.reserve(this->channels.size());
        for (const auto &[_, ch]: this->channels)
            outs.push_back(
                {ch->cmd_ch_key,
                 ch->state_ch,
                 data_type,
                 ch->cmd_ch_name,
                 ch->cmd_ch_unit}
            );
        return outs;
    }

    /// @brief parses the task from the given configuration, returning an error
    /// if the task could not be parsed.
    static std::pair<WriteTaskConfig, x::errors::Error> parse(
        const std::shared_ptr<synnax::Synnax> &client,
        const synnax::task::Task &task,
        /// We include this ignored parameter to make the parse method have the
        /// same signature as the read task, so we can save code duplication in
        /// the factory.
        common::TimingConfig
    ) {
        auto parser = x::json::Parser(task.config);
        return {WriteTaskConfig(client, parser, task.type), parser.error()};
    }

    /// @brief returns the commanded outputs, then the generators. Positions in this
    /// order match buf_indexes.
    [[nodiscard]] std::vector<const channel::Output *> outputs() const {
        std::vector<const channel::Output *> outs;
        outs.reserve(this->channels.size() + this->generators.size());
        for (const auto &[_, ch]: this->channels)
            outs.push_back(ch.get());
        for (const auto &generator: this->generators)
            outs.push_back(generator.get());
        return outs;
    }

    /// @brief returns whether a hardware clock applies commands to the outputs.
    [[nodiscard]] bool clocked() const { return this->execution_rate.hz() > 0; }

    /// @brief returns the positions of the outputs of each DAQmx task the task runs
    /// as. Clocked outputs share one clock, so they run as one DAQmx task. Other
    /// outputs run as one DAQmx task per device: they share no clock, so the split
    /// changes no timing.
    [[nodiscard]] std::vector<std::vector<std::size_t>> daqmx_tasks() const {
        const auto outs = this->outputs();
        if (this->clocked()) {
            std::vector<std::size_t> all;
            all.reserve(outs.size());
            for (std::size_t i = 0; i < outs.size(); i++)
                all.push_back(i);
            return {all};
        }
        std::vector<std::string> locations;
        locations.reserve(outs.size());
        for (const auto *out: outs)
            locations.push_back(out->dev_loc);
        return group_by_key(locations);
    }

    /// @brief returns a field error on out when the DAQmx task does not hold expected
    /// channels. A write gives DAQmx one value for each output, and DAQmx reads one
    /// value for each of its channels, so the two counts must match.
    [[nodiscard]] static x::errors::Error check_channel_count(
        const std::shared_ptr<daqmx::SugaredAPI> &dmx,
        TaskHandle task_handle,
        const channel::Output &out,
        const std::size_t expected
    ) {
        auto count = static_cast<uInt32>(expected);
        if (const auto err = dmx->GetTaskAttributeUInt32(
                task_handle,
                DAQmx_Task_NumChans,
                &count
            ))
            return err;
        if (count == expected) return x::errors::NIL;
        return channel::field_err(
            out.path,
            "the device " + out.dev_loc +
                " names more than one physical channel. Give the device an NI-MAX "
                "alias with no comma, colon, or slash"
        );
    }

    /// @brief applies the outputs at positions to the DAQmx task, and the sample clock
    /// of a clocked task, then verifies the task. A value that DAQmx rejects comes
    /// back as a field error.
    [[nodiscard]] x::errors::Error apply(
        const std::shared_ptr<daqmx::SugaredAPI> &dmx,
        TaskHandle task_handle,
        const std::vector<std::size_t> &positions
    ) const {
        const auto outs = this->outputs();
        std::vector<const channel::Output *> applied;
        applied.reserve(positions.size());
        for (const auto i: positions) {
            if (const auto err = outs[i]->apply(dmx, task_handle)) return err;
            applied.push_back(outs[i]);
            if (const auto err = check_channel_count(
                    dmx,
                    task_handle,
                    *outs[i],
                    applied.size()
                ))
                return err;
        }
        if (this->clocked())
            if (const auto err = channel::at_task(
                    dmx->CfgSampClkTiming(
                        task_handle,
                        nullptr,
                        this->execution_rate.hz(),
                        DAQmx_Val_Rising,
                        DAQmx_Val_HWTimedSinglePoint,
                        1
                    ),
                    channel::WRITE_TASK_FIELDS
                ))
                return err;
        return channel::verify(dmx, task_handle, applied, channel::WRITE_TASK_FIELDS);
    }
};

/// @brief the warning a clocked write task shows after it misses a tick of its clock.
/// It holds until the task restarts.
inline const common::Warning MISSED_CLOCK_TICKS{
    .message = "Missed clock ticks",
    .description = "The task wrote commands later than its clock. Lower the execution "
                   "rate.",
};

/// @brief sink is passed to the command pipeline to receive incoming data from Synnax,
/// write it to the device, and update the state. A clocked sink writes from a loop
/// thread at the ticks of the hardware clock: at most one write per tick, with the
/// latest command of each output.
template<typename T>
class WriteTaskSink final : public common::Sink {
    const WriteTaskConfig cfg;

public:
    /// @brief the hardware interface this sink writes to.
    using Hardware = hardware::Writer<T>;
    /// @brief the hardware of a task that runs as several DAQmx tasks.
    using Split = hardware::SplitWriter<T>;
    /// @brief builds the hardware for a run. Called on every start so each run
    /// claims a fresh DAQmx task instead of reusing a handle from a prior run.
    using MakeHardware = std::function<
        std::pair<std::unique_ptr<Hardware>, x::errors::Error>(const WriteTaskConfig
                                                                   &)>;

    /// @brief constructs a sink that writes with the hardware that make_hw creates.
    /// @param rt_manager gives the loop thread of a clocked sink a real-time core.
    /// Nullptr runs the loop as a normal thread.
    /// @param task the task that claims the outputs while the sink runs.
    /// @param outputs the claims of every write task of the integration.
    WriteTaskSink(
        WriteTaskConfig cfg,
        MakeHardware make_hw,
        std::shared_ptr<x::thread::rt::Manager> rt_manager,
        synnax::task::Task task,
        common::OutputClaims outputs
    ):
        Sink(
            cfg.state_rate,
            cfg.output_channels(command_type()),
            cfg.data_saving_disabled
        ),
        cfg(std::move(cfg)),
        data_type(command_type()),
        make_hw(std::move(make_hw)),
        rt_manager(std::move(rt_manager)),
        task(std::move(task)),
        outputs(std::move(outputs)),
        buf(this->cfg.channels.size() + this->cfg.generators.size()),
        written(this->buf.size()),
        active(this->buf.size()),
        signals(this->buf.size()),
        staged(this->buf.size()) {
        // DAQmx takes a value for every output in each write, and refuses the write
        // when one is out of range, so an output with no command needs a valid value.
        for (const auto &[key, i]: this->cfg.buf_indexes) {
            const auto &out = *this->cfg.channels.at(key);
            const auto value = out.initial_value();
            this->written[i] = static_cast<T>(value);
            const auto state = this->chan_state.find(out.state_ch.key);
            if (state != this->chan_state.end())
                state->second = out.state_ch.data_type.cast(
                    x::telem::SampleValue(value)
                );
        }
        this->buf = this->written;
    }

    WriteTaskSink(const WriteTaskSink &) = delete;
    WriteTaskSink &operator=(const WriteTaskSink &) = delete;

    ~WriteTaskSink() override { this->stop_loop(); }

private:
    /// @returns the data type of the command of each output. A digital line takes a
    /// boolean, so any nonzero command turns it on.
    static x::telem::DataType command_type() {
        if constexpr (std::is_same_v<T, uint8_t>) return x::telem::BOOLEAN_T;
        return x::telem::DataType::infer<T>();
    }

    /// @brief the data type of the command of each output.
    x::telem::DataType data_type;
    /// @brief builds the hardware for each run.
    MakeHardware make_hw;
    std::shared_ptr<x::thread::rt::Manager> rt_manager;
    /// @brief the task that claims the outputs.
    const synnax::task::Task task;
    /// @brief the claims of every write task of the integration.
    common::OutputClaims outputs;
    /// @brief the claim on each output. Set on start and released on stop, after the
    /// hardware.
    std::vector<std::unique_ptr<common::Holders::Claim>> claims;
    /// @brief the underlying DAQmx hardware we write data to. Populated on start
    /// and released on stop.
    std::unique_ptr<Hardware> hw_writer;
    /// @brief the latest commanded values, in the units of their channels. DAQmx reads
    /// one value for each channel of the task, so generators hold unused slots at the
    /// end. Guarded by mu in a clocked sink.
    std::vector<T> buf;
    /// @brief the values of the last write that the hardware accepted. Owned by the
    /// loop thread of a clocked sink while it runs.
    std::vector<T> written;
    /// @brief the values the loop thread writes. Owned by the loop thread.
    std::vector<T> active;
    /// @brief the values of the current write as the hardware takes them, such as
    /// volts. Owned by the thread that writes.
    std::vector<T> signals;
    /// @brief marks each output of buf that a command set after the loop thread
    /// copied buf to active. A failed write keeps these outputs. Guarded by mu.
    std::vector<bool> staged;

    /// @brief guards buf, staged, staged_invalid, pending, stopping, held_err,
    /// refused, and late.
    std::mutex mu;
    /// @brief wakes the loop thread when values are pending or the sink stops.
    std::condition_variable cv;
    /// @brief whether buf holds values the loop thread has not written.
    bool pending = false;
    /// @brief whether the loop thread should exit once it writes the pending values.
    bool stopping = false;
    /// @brief the error of the last write of the loop thread, until write() or flush()
    /// returns it. A later write that succeeds clears it.
    x::errors::Error held_err = x::errors::NIL;
    /// @brief the warning about the commands that the last write of the loop thread
    /// refused as out of range. A later write that succeeds clears it.
    common::Warning refused;
    /// @brief the warning about the commands that did not convert in the writes that
    /// staged buf. Guarded by mu.
    common::Warning staged_invalid;
    /// @brief staged_invalid of the values the loop thread writes. Owned by the loop
    /// thread.
    common::Warning active_invalid;
    /// @brief whether the loop thread missed a tick since the sink started.
    bool late = false;
    /// @brief writes at the ticks of the hardware clock.
    std::thread loop;

    /// @brief claims each output of the task, generators included. It claims all of
    /// them or none.
    x::errors::Error claim_outputs() {
        std::vector<std::unique_ptr<common::Holders::Claim>> taken;
        for (const auto *out: this->cfg.outputs()) {
            const auto port = out->port_name();
            auto [claims, err] = this->outputs.claim(
                this->task,
                out->dev_key.value().to_string(),
                out->dev_loc,
                {{.key = port, .name = port}}
            );
            if (err) return err;
            std::ranges::move(claims, std::back_inserter(taken));
        }
        this->claims = std::move(taken);
        return x::errors::NIL;
    }

    /// @brief implements common::Sink to claim the outputs and the hardware, and start
    /// it.
    /// @returns the error of common::OutputClaims::claim when another task holds an
    /// output.
    x::errors::Error start(const std::string &, x::breaker::Breaker &) override {
        // DAQmx rejects a second task with a live task's name.
        this->stop_loop();
        this->hw_writer.reset();
        this->claims.clear();
        if (auto err = this->claim_outputs()) return err;
        auto [hw, err] = this->make_hw(this->cfg);
        if (err) {
            this->claims.clear();
            return err;
        }
        this->hw_writer = std::move(hw);
        if (const auto start_err = this->hw_writer->start()) {
            this->hw_writer.reset();
            this->claims.clear();
            return start_err;
        }
        if (!this->cfg.clocked()) return x::errors::NIL;
        {
            std::lock_guard lock(this->mu);
            this->buf = this->written;
            std::ranges::fill(this->staged, false);
            this->pending = false;
            this->stopping = false;
            this->held_err = x::errors::NIL;
            this->refused = {};
            this->staged_invalid = {};
            this->late = false;
        }
        this->loop = std::thread(&WriteTaskSink::run, this);
        return x::errors::NIL;
    }

    /// @brief implements common::Sink to write the pending values of a clocked sink
    /// and wait for the tick that applies them.
    x::errors::Error flush() override {
        this->stop_loop();
        std::lock_guard lock(this->mu);
        return std::exchange(this->held_err, x::errors::NIL);
    }

    /// @brief implements common::Sink to stop the hardware, and release it and the
    /// outputs. A clocked sink first writes the pending values and waits for the tick
    /// that applies them.
    x::errors::Error stop() override {
        if (this->hw_writer == nullptr) return x::errors::NIL;
        this->stop_loop();
        const auto err = this->hw_writer->stop();
        this->hw_writer.reset();
        this->claims.clear();
        return err;
    }

    /// @brief ends the loop thread, if it runs.
    void stop_loop() {
        if (!this->loop.joinable()) return;
        {
            std::lock_guard lock(this->mu);
            this->stopping = true;
        }
        this->cv.notify_all();
        this->loop.join();
    }

    /// @brief implements common::Sink to show the error of the last write of the loop
    /// thread until write() or flush() returns it, then the commands it refused as out
    /// of range, then a missed tick until the task restarts.
    [[nodiscard]] common::Warning held_warning() override {
        std::lock_guard lock(this->mu);
        if (this->held_err)
            return {
                .message = "Failed to write commands",
                .description = common::error_sentence(this->held_err),
            };
        if (!this->refused.empty()) return this->refused;
        if (this->late) return MISSED_CLOCK_TICKS;
        return {};
    }

    /// @brief implements driver::pipeline::Sink to write the incoming frame to the
    /// underlying hardware. If the values are successfully written, updates
    /// the write tasks state to match the output values. A clocked sink stages the
    /// values for the next tick, and returns a held error of its loop thread instead.
    x::errors::Error write(x::telem::Frame &frame) override {
        if (this->cfg.clocked()) return this->stage(frame);
        if (!this->copy_commands(frame)) return x::errors::NIL;
        if (const auto err = this->write_signals(this->buf)) {
            if (err.matches(daqmx::ANALOG_WRITE_OUT_OF_BOUNDS))
                return this->write_in_range();
            this->buf = this->written;
            return translate_error(err);
        }
        this->written = this->buf;
        this->set_state();
        return x::errors::NIL;
    }

    /// @brief writes values to the hardware. The value of an output with a scale goes
    /// backwards through the scale first.
    /// @returns ANALOG_WRITE_OUT_OF_BOUNDS, as DAQmx does, when no signal in the range
    /// of an output gives its value.
    x::errors::Error write_signals(const std::vector<T> &values) {
        std::ranges::copy(values, this->signals.begin());
        for (const auto &[key, i]: this->cfg.buf_indexes) {
            const auto &inverse = this->cfg.channels.at(key)->inverse;
            if (!inverse.has_value()) continue;
            const auto signal = inverse->evaluate(static_cast<double>(values[i]));
            if (!signal.has_value()) return daqmx::ANALOG_WRITE_OUT_OF_BOUNDS;
            this->signals[i] = static_cast<T>(*signal);
        }
        return this->hw_writer->write(this->signals);
    }

    /// @brief writes each changed output of buf alone after a write of buf was out of
    /// range, so that the values in range apply. Warns with the others, and keeps the
    /// state of their outputs.
    x::errors::Error write_in_range() {
        auto positions = this->changed(this->buf);
        auto err = x::errors::NIL;
        if (positions.size() > 1) {
            const auto tried = std::exchange(positions, {});
            for (const auto i: tried) {
                auto next = this->written;
                next[i] = this->buf[i];
                err = this->write_signals(next);
                if (!err) {
                    this->written[i] = this->buf[i];
                    continue;
                }
                if (!err.matches(daqmx::ANALOG_WRITE_OUT_OF_BOUNDS)) break;
                positions.push_back(i);
                err = x::errors::NIL;
            }
        }
        const auto warning = this->out_of_range(positions, this->buf);
        {
            std::lock_guard lock(this->mu);
            this->roll_back_locked();
        }
        if (err) return translate_error(err);
        this->warn(with_invalid(this->take_warning(), warning));
        return x::errors::NIL;
    }

    /// @returns the positions of the commanded outputs whose value in values differs
    /// from the last write that the hardware accepted, in order.
    [[nodiscard]] std::vector<std::size_t> changed(const std::vector<T> &values) const {
        std::vector<std::size_t> out;
        for (const auto &[_, i]: this->cfg.buf_indexes)
            if (values[i] != this->written[i]) out.push_back(i);
        std::ranges::sort(out);
        return out;
    }

    /// @returns the warning about the values at positions, which are out of range.
    [[nodiscard]] common::Warning out_of_range(
        const std::vector<std::size_t> &positions,
        const std::vector<T> &values
    ) const {
        std::ostringstream commands;
        for (const auto i: positions)
            for (const auto &[key, pos]: this->cfg.buf_indexes) {
                if (pos != i) continue;
                if (commands.tellp() > 0) commands << ", ";
                const auto &out = *this->cfg.channels.at(key);
                commands << static_cast<double>(values[i]) << " for channel "
                         << out.cmd_ch_name;
                if (!out.inverse.has_value()) continue;
                const auto [lower, upper] = out.inverse->values();
                commands << ", which takes " << lower << " to " << upper
                         << " through its scale";
            }
        if (commands.tellp() == 0) commands << "a command";
        return {
            .message = "Skipped out-of-range command",
            .description = "The task skipped " + commands.str() + ". " +
                           (positions.size() > 1
                                ? "One or more of the values are outside the range "
                                  "of their output."
                                : "The value is outside the range of the output.") +
                           " Send a value inside the range, or change the range of "
                           "the output.",
        };
    }

    /// @brief copies the latest value of each commanded output in frame into buf. A
    /// clocked sink also marks each output it copies as staged.
    /// @returns whether frame commanded any output.
    bool copy_commands(const x::telem::Frame &frame) {
        const auto &commands = this->convert(frame);
        bool commanded = false;
        for (const auto &[cmd_key, i]: this->cfg.buf_indexes) {
            const auto *value = commands.find(cmd_key, this->data_type);
            if (value == nullptr) continue;
            this->buf[i] = x::telem::cast<T>(*value);
            if (this->cfg.clocked()) this->staged[i] = true;
            commanded = true;
        }
        return commanded;
    }

    /// @brief stages the commands in frame for the next tick of a clocked sink.
    /// @returns the held error of the loop thread, if any.
    x::errors::Error stage(const x::telem::Frame &frame) {
        x::errors::Error err;
        bool commanded = false;
        {
            std::lock_guard lock(this->mu);
            commanded = this->copy_commands(frame);
            if (commanded) {
                if (auto invalid = this->take_warning(); !invalid.empty()) {
                    this->staged_invalid = invalid;
                    this->warn(std::move(invalid));
                }
                this->pending = true;
                // Under mu, so that a failed write puts back a state set before it.
                this->set_state();
            }
            err = std::exchange(this->held_err, x::errors::NIL);
        }
        if (commanded) this->cv.notify_one();
        return err;
    }

    /// @brief puts each output that is not staged back to its value in written, and
    /// its state with it. Requires mu.
    void roll_back_locked() {
        x::telem::Frame frame(this->cfg.buf_indexes.size());
        for (const auto &[cmd_key, i]: this->cfg.buf_indexes) {
            if (this->staged[i]) continue;
            this->buf[i] = this->written[i];
            frame.emplace(cmd_key, x::telem::Series(this->written[i]));
        }
        this->convert(frame);
        this->set_state();
    }

    /// @brief the loop of a clocked sink. It sleeps until values are pending, writes
    /// them once, and waits for the tick that applies them.
    void run() {
        std::optional<x::thread::rt::Handle> rt;
        if (this->rt_manager != nullptr) {
            rt.emplace(this->rt_manager->allocate({.enabled = true}));
            rt->apply();
        }
        const auto timeout = std::max(
            this->cfg.execution_rate.period() * 2,
            x::telem::SECOND
        );
        std::size_t late_ticks = 0;
        bool failed = false;
        // DAQmx flags a write and its wait as late when a tick passed with no write,
        // and still applies the values. So only a write right after the last tick
        // shows that the loop missed one.
        bool after_tick = false;
        while (true) {
            bool back_to_back = false;
            {
                std::unique_lock lock(this->mu);
                back_to_back = after_tick && this->pending;
                this->cv.wait(lock, [this] { return this->pending || this->stopping; });
                if (!this->pending) break;
                std::ranges::copy(this->buf, this->active.begin());
                std::ranges::fill(this->staged, false);
                this->active_invalid = std::exchange(this->staged_invalid, {});
                this->pending = false;
            }
            bool flagged = false;
            auto err = this->write_signals(this->active);
            // After a wait that reports two writes in one tick, DAQmx reports them
            // again on the next write, and still applies that write at its own tick.
            if (err.matches(daqmx::WRITE_LATE) ||
                err.matches(daqmx::MULTIPLE_WRITES_PER_CLOCK)) {
                flagged = true;
                err = x::errors::NIL;
            }
            if (!err) {
                std::ranges::copy(this->active, this->written.begin());
                auto [wait_late, wait_err] = this->hw_writer->wait(timeout);
                flagged = flagged || wait_late;
                err = std::move(wait_err);
            }
            after_tick = !err;
            if (flagged && back_to_back && late_ticks++ == 0) {
                {
                    std::lock_guard lock(this->mu);
                    this->late = true;
                }
                this->warning_changed();
            }
            if (!err && !failed) continue;
            failed = static_cast<bool>(err);
            common::Warning refusal;
            if (err.matches(daqmx::ANALOG_WRITE_OUT_OF_BOUNDS)) {
                refusal = with_invalid(
                    this->active_invalid,
                    this->out_of_range(this->changed(this->active), this->active)
                );
                err = x::errors::NIL;
            }
            {
                std::lock_guard lock(this->mu);
                if (failed) this->roll_back_locked();
                // A write that succeeds after a failed one clears its error.
                this->held_err = translate_error(err);
                this->refused = std::move(refusal);
            }
            this->warning_changed();
        }
        if (late_ticks > 0)
            LOG(WARNING) << "[ni] write task missed " << late_ticks << " clock ticks";
    }
};
}
