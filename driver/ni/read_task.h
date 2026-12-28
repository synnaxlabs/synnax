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
#include <cmath>
#include <functional>
#include <mutex>
#include <optional>
#include <set>
#include <string>
#include <vector>

#include "absl/log/log.h"

#include "x/cpp/breaker/breaker.h"
#include "x/cpp/json/json.h"

#include "driver/common/input.h"
#include "driver/common/read_task.h"
#include "driver/common/sample_clock.h"
#include "driver/ni/channel/channels.h"
#include "driver/ni/daqmx/nidaqmx.h"
#include "driver/ni/hardware/hardware.h"
#include "driver/ni/ni.h"

namespace driver::ni {
/// @brief the largest difference between the configured and the actual sample rate
/// that a read task accepts, as a fraction of the configured rate.
const double MAX_RATE_ERROR = 1e-3;

/// @returns the shortest span of samples that the input buffer of a continuous DAQmx
/// task at rate keeps. DAQmx sizes the buffer to samples_per_chan or to the default
/// of the rate, whichever is larger.
inline x::telem::TimeSpan
input_buffer(const x::telem::Rate &rate, const std::size_t samples_per_chan) {
    const double hz = rate.hz();
    double samples = 1e6;
    if (hz <= 100)
        samples = 1e3;
    else if (hz <= 1e4)
        samples = 1e4;
    else if (hz <= 1e6)
        samples = 1e5;
    samples = std::max(samples, static_cast<double>(samples_per_chan));
    return x::telem::SECOND * (samples / hz);
}

/// @brief the configuration for a read task.
struct ReadTaskConfig : common::BaseReadTaskConfig {
    /// @brief sets the timing source for the task. If not provided, the task will
    /// use software timing on digital tasks and the sample clock on analog tasks.
    const std::string timing_source;
    /// @brief the number of samples per channel to connect on each call to read.
    const std::size_t samples_per_chan;
    /// @brief whether the task should be software timed. True for digital read
    /// tasks without an explicit timing source and for counter read tasks (which
    /// only support on-demand timing).
    const bool software_timed;
    /// @brief whether the task reads counter channels. DAQmx allows one counter
    /// channel per DAQmx task on most devices.
    const bool counter;
    /// @brief the configurations for each channel in the task.
    std::vector<std::unique_ptr<channel::Input>> channels;
    /// @brief the input of each of channels, by position.
    std::vector<common::Input> inputs;
    /// @brief the amount of sample skew needed to trigger a warning that the Synnax
    /// cannot keep up with the amount of clock skew.
    size_t skew_warn_on_count;

    ReadTaskConfig(ReadTaskConfig &&other) noexcept:
        common::BaseReadTaskConfig(std::move(other)),
        timing_source(other.timing_source),
        samples_per_chan(other.samples_per_chan),
        software_timed(other.software_timed),
        counter(other.counter),
        channels(std::move(other.channels)),
        inputs(std::move(other.inputs)),
        skew_warn_on_count(other.skew_warn_on_count) {}

    ReadTaskConfig(const ReadTaskConfig &) = delete;

    const ReadTaskConfig &operator=(const ReadTaskConfig &) = delete;

    explicit ReadTaskConfig(
        std::shared_ptr<synnax::Synnax> &client,
        x::json::Parser &cfg,
        const std::string &task_type,
        common::TimingConfig timing_cfg = common::TimingConfig()
    ):
        BaseReadTaskConfig(cfg, timing_cfg),
        timing_source(cfg.field<std::string>("timing_source", "")),
        samples_per_chan(this->chan_samples_per_read()),
        software_timed(
            (this->timing_source.empty() && task_type == "ni_digital_read") ||
            task_type == "ni_counter_read"
        ),
        counter(task_type == "ni_counter_read"),
        channels(cfg.map<std::unique_ptr<channel::Input>>(
            "channels",
            [&task_type, keys = std::set<synnax::channel::Key>()](
                x::json::Parser &ch_cfg
            ) mutable -> std::pair<std::unique_ptr<channel::Input>, bool> {
                auto ch = channel::parse_input(ch_cfg, task_type);
                if (ch == nullptr) return {nullptr, false};
                if (ch->enabled && !keys.insert(ch->synnax_key).second) {
                    ch_cfg.field_err(
                        "channel",
                        "another channel in the task reads into it"
                    );
                    return {nullptr, false};
                }
                return {std::move(ch), ch->enabled};
            }
        )),
        skew_warn_on_count(cfg.field<std::size_t>(
            "skew_warn_on_count",
            // Default to 1 second behind
            static_cast<std::size_t>(this->sample_rate.hz())
        )) {
        if (this->channels.empty()) {
            cfg.field_err("channels", "task must have at least one enabled channel");
            return;
        }
        if (this->sample_rate < this->stream_rate) {
            cfg.field_err(
                "sample_rate",
                "sample rate must be greater than or equal to stream rate"
            );
            return;
        }
        check_read_size(cfg, this->samples_per_chan, this->channels.size());
        if (!cfg.ok()) return;
        std::vector<synnax::channel::Key> channel_keys;
        channel_keys.reserve(this->channels.size());
        for (const auto &ch: this->channels)
            channel_keys.push_back(ch->synnax_key);
        auto [channel_vec, err] = client->channels.retrieve(channel_keys);
        if (err) {
            cfg.field_err(
                "channels",
                "failed to retrieve channels for task: " + err.data()
            );
            return;
        }
        auto remote_channels = map_channel_keys(channel_vec);
        std::vector<std::optional<::synnax::ni::device::Key>> dev_keys;
        dev_keys.reserve(this->channels.size());
        for (const auto &ch: this->channels)
            dev_keys.push_back(ch->dev_key);
        const auto aliases = retrieve_aliases(client, cfg, dev_keys);
        if (aliases.empty()) return;
        this->inputs.reserve(this->channels.size());
        for (std::size_t i = 0; i < this->channels.size(); i++) {
            auto &ch = this->channels[i];
            const auto &remote_ch = remote_channels.at(ch->synnax_key);
            ch->bind_remote_info(remote_ch, aliases[i]);
            this->inputs.push_back(
                {.ch = remote_ch,
                 .scale = ch->scale,
                 .raw = ch->raw,
                 .settings = ch->settings}
            );
        }
        if (const auto scale_err = common::bind_inputs(
                client->channels,
                client->scales,
                this->inputs
            ))
            cfg.field_err("channels", scale_err.data());
    }

    static std::pair<ReadTaskConfig, x::errors::Error> parse(
        std::shared_ptr<synnax::Synnax> &client,
        const synnax::task::Task &task,
        const common::TimingConfig timing_cfg
    ) {
        auto parser = x::json::Parser(task.config);
        return {ReadTaskConfig(client, parser, task.type, timing_cfg), parser.error()};
    }

    /// @brief returns the positions of the channels of each DAQmx task the task runs
    /// as. A hardware-timed task runs as one DAQmx task, so its channels share one
    /// clock. Without a shared clock, the task runs one DAQmx task per counter
    /// channel, or one per device.
    [[nodiscard]] std::vector<std::vector<std::size_t>> daqmx_tasks() const {
        std::vector<std::string> keys;
        keys.reserve(this->channels.size());
        for (std::size_t i = 0; i < this->channels.size(); i++)
            if (this->counter)
                keys.push_back(std::to_string(i));
            else if (this->software_timed)
                keys.push_back(this->channels[i]->dev_loc);
            else
                keys.emplace_back();
        return group_by_key(keys);
    }

    /// @brief applies the channels at positions, and the timing of the task, to the
    /// DAQmx task, then verifies it. A value that DAQmx rejects comes back as a field
    /// error.
    [[nodiscard]] x::errors::Error apply(
        const std::shared_ptr<daqmx::SugaredAPI> &dmx,
        TaskHandle handle,
        const std::vector<std::size_t> &positions
    ) const {
        std::vector<const channel::Input *> applied;
        applied.reserve(positions.size());
        for (const auto i: positions) {
            if (auto err = this->channels[i]->apply(dmx, handle)) return err;
            applied.push_back(this->channels[i].get());
        }
        // After an abort, a read fails at once instead of starting the task again.
        if (const auto err = dmx->SetReadAttributeBool(
                handle,
                DAQmx_Read_AutoStart,
                static_cast<bool32>(false)
            ))
            return err;
        if (const auto err = this->apply_timing(dmx, handle)) return err;
        if (const auto
                err = channel::verify(dmx, handle, applied, channel::READ_TASK_FIELDS))
            return err;
        return this->check_rate(dmx, handle);
    }

    /// @brief returns the configuration of the writer. One sample clock times every
    /// channel, so the stored channels share one time group.
    [[nodiscard]] synnax::framer::WriterConfig writer() const {
        return common::one_group_writer_config(
            common::channels_of(this->inputs),
            common::data_saving_writer_mode(this->data_saving_disabled)
        );
    }

    [[nodiscard]] std::unique_ptr<common::SampleClock> sample_clock() const {
        if (this->software_timed)
            return std::make_unique<common::SoftwareTimedSampleClock>(
                this->stream_rate
            );
        auto cfg = common::HardwareTimedSampleClockConfig::create_simple(
            sample_rate,
            stream_rate,
            this->timing.correct_skew
        );
        cfg.buffer = input_buffer(sample_rate, this->samples_per_chan);
        return std::make_unique<common::HardwareTimedSampleClock>(cfg);
    }

private:
    [[nodiscard]] x::errors::Error apply_timing(
        const std::shared_ptr<daqmx::SugaredAPI> &dmx,
        TaskHandle handle
    ) const {
        if (this->software_timed) return x::errors::NIL;
        return channel::at_task(
            dmx->CfgSampClkTiming(
                handle,
                this->timing_source.empty() ? nullptr : this->timing_source.c_str(),
                this->sample_rate.hz(),
                DAQmx_Val_Rising,
                DAQmx_Val_ContSamps,
                this->samples_per_chan
            ),
            channel::READ_TASK_FIELDS
        );
    }

    /// @brief fails when DAQmx moved the sample rate by more than one step of the
    /// sample clock timebase, or by more than MAX_RATE_ERROR. The sample clock stamps
    /// samples from the configured rate, so a moved rate gives wrong timestamps. A
    /// device that cannot report the rate skips the check, and one that cannot report
    /// the timebase gets MAX_RATE_ERROR alone.
    [[nodiscard]] x::errors::Error
    check_rate(const std::shared_ptr<daqmx::SugaredAPI> &dmx, TaskHandle handle) const {
        if (this->software_timed) return x::errors::NIL;
        float64 actual = 0;
        if (const auto err = dmx->GetTimingAttributeDouble(
                handle,
                DAQmx_SampClk_Rate,
                &actual
            )) {
            LOG(WARNING) << "[ni] failed to read back the sample rate: " << err;
            return x::errors::NIL;
        }
        const auto configured = this->sample_rate.hz();
        if (actual == configured) return x::errors::NIL;
        auto tolerance = MAX_RATE_ERROR * configured;
        float64 timebase = 0;
        if (const auto err = dmx->GetTimingAttributeDouble(
                handle,
                DAQmx_SampClk_Timebase_Rate,
                &timebase
            ))
            LOG(WARNING) << "[ni] failed to read the sample clock timebase: " << err;
        else
            tolerance = std::min(tolerance, configured * configured / timebase);
        if (std::abs(actual - configured) <= tolerance) return x::errors::NIL;
        const auto rate = channel::format_number(actual);
        return channel::field_err("sample_rate", "Device would run at " + rate + " Hz");
    }
};

/// @brief an internal source that we pass to the acquisition pipeline that manages
/// the lifecycle of this task.
template<typename T>
class ReadTaskSource final : public common::Source {
public:
    /// @brief the hardware interface this source reads from.
    using Hardware = hardware::Reader<T>;
    /// @brief the hardware of a task that runs as several DAQmx tasks.
    using Split = hardware::SplitReader<T>;
    /// @brief builds the hardware for a run. Called on every start so each run
    /// claims a fresh DAQmx task instead of reusing a handle from a prior run.
    using MakeHardware = std::function<
        std::pair<std::unique_ptr<Hardware>, x::errors::Error>(const ReadTaskConfig &)>;

    /// @brief constructs a source that reads with the hardware that make_hw creates.
    explicit ReadTaskSource(ReadTaskConfig cfg, MakeHardware make_hw):
        cfg(std::move(cfg)),
        buf(this->cfg.samples_per_chan * this->cfg.channels.size()),
        groups(this->cfg.writer().time_groups.size()),
        make_hw(std::move(make_hw)),
        sample_clock(this->cfg.sample_clock()) {}

private:
    /// @brief the parsed configuration for the task.
    const ReadTaskConfig cfg;
    /// @brief the buffer used to read data from the hardware. This vector is
    /// pre-allocated and reused.
    std::vector<T> buf;
    /// @brief the number of time groups of the writer: 1, or 0 when every channel is
    /// virtual.
    const size_t groups;
    /// @brief builds the hardware for each run.
    MakeHardware make_hw;
    /// @brief guards hw_reader against interrupt(), which runs on the stopping thread.
    std::mutex hw_mu;
    /// @brief interface used to read data from the hardware. Populated on start
    /// and released on stop.
    std::unique_ptr<Hardware> hw_reader;
    /// @brief paces the reads, and gives the start and end time of each read, which
    /// set the timestamps of its samples.
    std::unique_ptr<common::SampleClock> sample_clock;
    /// @brief the error accumulated from the latest read. Primarily used to
    /// determine whether we've just recovered from an error state.
    x::errors::Error curr_read_err = x::errors::NIL;

    [[nodiscard]] std::vector<common::Input> inputs() const override {
        return this->cfg.inputs;
    }

    void set_hw(std::unique_ptr<Hardware> hw) {
        std::lock_guard lock(this->hw_mu);
        this->hw_reader = std::move(hw);
    }

    x::errors::Error start_hw() {
        // DAQmx rejects a second task with a live task's name.
        this->set_hw(nullptr);
        auto [hw, err] = this->make_hw(this->cfg);
        if (err) return err;
        this->set_hw(std::move(hw));
        if (const auto start_err = this->hw_reader->start()) {
            this->set_hw(nullptr);
            return start_err;
        }
        (*this->sample_clock).reset();
        return x::errors::NIL;
    }

    x::errors::Error start(const std::string &, x::breaker::Breaker &) override {
        return this->start_hw();
    }

    x::errors::Error stop() override {
        if (this->hw_reader == nullptr) return x::errors::NIL;
        const auto err = this->hw_reader->stop();
        this->set_hw(nullptr);
        return err;
    }

    void interrupt() override {
        std::lock_guard lock(this->hw_mu);
        if (this->hw_reader == nullptr) return;
        if (const auto err = this->hw_reader->abort())
            LOG(WARNING) << "[ni] failed to abort the read: " << err;
    }

    [[nodiscard]] synnax::framer::WriterConfig writer_config() const override {
        return this->cfg.writer();
    }

    common::ReadResult
    read(x::breaker::Breaker &breaker, x::telem::Frame &fr) override {
        common::ReadResult res;
        // A read error that needs a restart releases the hardware, so claim it again
        // before reading. The pipeline retries temporary errors, giving recovery a
        // chance on every attempt.
        if (this->hw_reader == nullptr) {
            res.error = translate_error(this->start_hw());
            this->curr_read_err = res.error;
            if (res.error) return res;
            // A stop that came while this read built its hardware aborted nothing.
            if (!breaker.running())
                return {.error = driver::errors::NOMINAL_SHUTDOWN_ERROR};
        }
        const auto n_channels = this->cfg.channels.size();
        const auto n_samples = this->cfg.samples_per_chan;
        common::initialize_frame(fr, this->cfg.inputs, this->groups, n_samples);

        auto start = this->sample_clock->wait(breaker);
        const auto hw_res = this->hw_reader->read(n_samples, this->buf);
        if (hw_res.error && !breaker.running())
            return {.error = driver::errors::NOMINAL_SHUTDOWN_ERROR};
        // A non-zero skew means that our application cannot keep up with the
        // hardware acquisition rate. Skew tracking is only meaningful for
        // hardware-timed tasks.
        if (!this->cfg.software_timed &&
            static_cast<size_t>(std::abs(hw_res.skew)) > this->cfg.skew_warn_on_count)
            res.warning = common::SKEW_WARNING;

        auto prev_read_err = this->curr_read_err;
        this->curr_read_err = translate_error(hw_res.error);
        res.error = this->curr_read_err;
        if (res.error) fr.clear();

        if (this->curr_read_err.matches(daqmx::REQUIRES_RESTART)) {
            // Rebuild on the read after the breaker wait, so the hardware does not
            // acquire samples that nobody reads while the pipeline waits.
            if (const auto err = this->stop()) {
                res.error = translate_error(err);
                this->curr_read_err = res.error;
            }
            return res;
        }

        if (res.error) return res;
        // The clock restarts after an error, so the samples of this read have no
        // reliable times.
        if (prev_read_err) {
            (*this->sample_clock).reset();
            fr.clear();
            return res;
        }

        const auto end = this->sample_clock->end();
        common::transfer_buf(this->buf, fr, n_channels, n_samples);
        if (this->groups > 0) common::emplace_group_time(fr, 0, start, end, n_samples);
        return res;
    }
};
}
