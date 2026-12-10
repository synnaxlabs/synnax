// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstdlib>

#include <algorithm>
#include <condition_variable>
#include <functional>
#include <map>
#include <mutex>
#include <optional>
#include <set>
#include <string>
#include <thread>
#include <type_traits>
#include <utility>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/synnax.h"
#include "x/cpp/json/json.h"
#include "x/cpp/thread/rt/rt.h"

#include "driver/common/common.h"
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
        cfg.iter("channels", [&](x::json::Parser &ch_cfg) {
            auto ch = channel::parse_output(ch_cfg, task_type);
            if (ch == nullptr || !ch->enabled) return;
            if (ch->free_running)
                this->generators.push_back(std::move(ch));
            else
                this->channels[ch->cmd_ch_key] = std::move(ch);
        });
        if (channels.empty() && generators.empty()) {
            cfg.field_err("channels", "task must have at least one enabled channel");
            return;
        }
        std::vector<std::optional<::synnax::ni::device::Key>> dev_keys;
        dev_keys.reserve(this->generators.size() + this->channels.size());
        for (const auto &generator: this->generators)
            dev_keys.push_back(generator->dev_key);
        for (const auto &[_, ch]: this->channels)
            dev_keys.push_back(ch->dev_key);
        const auto aliases = retrieve_aliases(client, cfg, dev_keys);
        if (aliases.empty()) return;
        std::size_t alias_index = 0;
        for (const auto &generator: this->generators)
            generator->dev_loc = aliases[alias_index++];
        for (const auto &[_, ch]: this->channels)
            ch->dev_loc = aliases[alias_index++];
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
        for (const auto &c: remote) {
            if (const auto it = state_to_cmd.find(c.key); it != state_to_cmd.end()) {
                auto &ch = this->channels[it->second];
                ch->bind_remote_info(c, ch->dev_loc);
            }
            if (const auto it = this->channels.find(c.key); it != this->channels.end())
                it->second->cmd_ch_name = c.name;
        }
    }

    /// @brief returns the command and state channel of each output.
    /// @param data_type the data type that the hardware takes for each output.
    [[nodiscard]] std::vector<common::Sink::Output>
    output_channels(const x::telem::DataType &data_type) const {
        std::vector<common::Sink::Output> outs;
        outs.reserve(this->channels.size());
        for (const auto &[_, ch]: this->channels)
            outs.push_back({ch->cmd_ch_key, ch->state_ch, data_type, ch->cmd_ch_name});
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
        if (this->clocked())
            if (const char *probe_warmup = std::getenv("SY_PROBE_WARMUP")) {
                const auto err = dmx->SetRealTimeAttributeUInt32(
                    task_handle,
                    DAQmx_RealTime_NumOfWarmupIters,
                    static_cast<uInt32>(std::atoi(probe_warmup))
                );
                uInt32 got = 12345;
                const auto get_err = dmx->GetRealTimeAttributeUInt32(
                    task_handle,
                    DAQmx_RealTime_NumOfWarmupIters,
                    &got
                );
                LOG(INFO) << "[probe] set warmup " << probe_warmup << ": " << err
                          << " read back " << got << ": " << get_err;
            }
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
    WriteTaskSink(
        WriteTaskConfig cfg,
        MakeHardware make_hw,
        std::shared_ptr<x::thread::rt::Manager> rt_manager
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
        buf(this->cfg.channels.size() + this->cfg.generators.size()),
        written(this->buf.size()),
        active(this->buf.size()),
        staged(this->buf.size()) {}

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
    /// @brief the underlying DAQmx hardware we write data to. Populated on start
    /// and released on stop.
    std::unique_ptr<Hardware> hw_writer;
    /// @brief the latest commanded values. DAQmx reads one value for each channel of
    /// the task, so generators hold unused slots at the end. Guarded by mu in a
    /// clocked sink.
    std::vector<T> buf;
    /// @brief the values of the last write that the hardware accepted. Owned by the
    /// loop thread of a clocked sink while it runs.
    std::vector<T> written;
    /// @brief the values the loop thread writes. Owned by the loop thread.
    std::vector<T> active;
    /// @brief marks each output of buf that a command set after the loop thread
    /// copied buf to active. A failed write keeps these outputs. Guarded by mu.
    std::vector<bool> staged;

    /// @brief guards buf, staged, pending, stopping, held_err, and late.
    std::mutex mu;
    /// @brief wakes the loop thread when values are pending or the sink stops.
    std::condition_variable cv;
    /// @brief whether buf holds values the loop thread has not written.
    bool pending = false;
    /// @brief whether the loop thread should exit once it writes the pending values.
    bool stopping = false;
    /// @brief an error of the loop thread that the next write() returns.
    x::errors::Error held_err = x::errors::NIL;
    /// @brief whether the loop thread missed a tick since the sink started.
    bool late = false;
    /// @brief writes at the ticks of the hardware clock.
    std::thread loop;

    /// @brief implements common::Sink to claim the hardware and start it.
    x::errors::Error start(const std::string &, x::breaker::Breaker &) override {
        // DAQmx rejects a second task with a live task's name.
        this->stop_loop();
        this->hw_writer.reset();
        auto [hw, err] = this->make_hw(this->cfg);
        if (err) return err;
        this->hw_writer = std::move(hw);
        if (const auto start_err = this->hw_writer->start()) {
            this->hw_writer.reset();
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
            this->late = false;
        }
        this->loop = std::thread(&WriteTaskSink::run, this);
        return x::errors::NIL;
    }

    /// @brief implements common::Sink to stop the hardware and release it. A clocked
    /// sink first writes the pending values and waits for the tick that applies them.
    x::errors::Error stop() override {
        if (this->hw_writer == nullptr) return x::errors::NIL;
        this->stop_loop();
        const auto err = this->hw_writer->stop();
        this->hw_writer.reset();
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

    /// @brief implements common::Sink to show an error of the loop thread until the
    /// next write() returns it, then a missed tick until the task restarts.
    [[nodiscard]] common::Warning held_warning() override {
        std::lock_guard lock(this->mu);
        if (this->held_err)
            return {
                .message = "Failed to write commands",
                .description = common::error_sentence(this->held_err),
            };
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
        if (const auto err = this->hw_writer->write(buf)) {
            this->buf = this->written;
            return translate_error(err);
        }
        this->written = this->buf;
        this->set_state();
        return x::errors::NIL;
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
                this->pending = false;
            }
            bool flagged = false;
            static const char *probe_straddle_env = std::getenv("SY_PROBE_STRADDLE");
            static const long long probe_straddle =
                probe_straddle_env ? std::atoll(probe_straddle_env) : 0;
            static const char *probe_double_env = std::getenv("SY_PROBE_DOUBLE");
            static const long long probe_double =
                probe_double_env ? std::atoll(probe_double_env) : 0;
            static const bool probe_retry = std::getenv("SY_PROBE_RETRY") != nullptr;
            static long long probe_pass = 0;
            probe_pass++;
            if (probe_straddle > 0 && after_tick && probe_pass % probe_straddle == 0) {
                const long long offset = -60 + 10 * ((probe_pass / probe_straddle) % 13);
                const long long target = static_cast<long long>(
                                             this->cfg.execution_rate.period()
                                                 .microseconds()
                                         ) +
                                         offset;
                while (hardware::daqmx::probe_since_wait_us() < target) {}
                hardware::daqmx::probe_mark("straddle" + std::to_string(offset));
            }
            auto err = this->hw_writer->write(this->active);
            if (probe_double > 0 && after_tick && !err && probe_pass % probe_double == 0) {
                hardware::daqmx::probe_mark("double");
                err = this->hw_writer->write(this->active);
            }
            if (probe_retry && err.matches(daqmx::MULTIPLE_WRITES_PER_CLOCK)) {
                hardware::daqmx::probe_mark("retry");
                flagged = true;
                auto [retry_late, retry_err] = this->hw_writer->wait(timeout);
                err = retry_err ? retry_err : this->hw_writer->write(this->active);
            }
            if (err.matches(daqmx::WRITE_LATE)) {
                flagged = true;
                err = x::errors::NIL;
            }
            if (!err) {
                std::ranges::copy(this->active, this->written.begin());
                auto [wait_late, wait_err] = this->hw_writer->wait(timeout);
                // A late wait can return before the tick that applies the write, and
                // DAQmx rejects a second write before that tick.
                static const bool probe_extra = std::getenv("SY_PROBE_NO_EXTRA_WAIT") == nullptr;
                if (probe_extra && wait_late && !wait_err)
                    wait_err = this->hw_writer->wait(timeout).second;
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
            if (!err) continue;
            hardware::daqmx::probe_flush(err.type());
            {
                std::lock_guard lock(this->mu);
                this->roll_back_locked();
                this->held_err = translate_error(err);
            }
            this->warning_changed();
        }
        if (late_ticks > 0)
            LOG(WARNING) << "[ni] write task missed " << late_ticks << " clock ticks";
    }
};
}
