// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstddef>
#include <limits>
#include <mutex>
#include <optional>
#include <set>
#include <string>

#include "absl/log/log.h"

#include "client/cpp/task/json.gen.h"

#include "driver/bypass/pipeline/factory.h"
#include "driver/common/common.h"
#include "driver/common/data_types.h"
#include "driver/common/input.h"
#include "driver/common/raw.h"
#include "driver/common/sample_clock.h"
#include "driver/common/scaler.h"
#include "driver/common/status.h"
#include "driver/common/tare.h"
#include "driver/common/units.h"
#include "driver/control/state.h"
#include "driver/errors/errors.h"
#include "driver/pipeline/acquisition.h"
#include "driver/task/task.h"

namespace driver::common {
/// @brief the most samples a read task reads at once, summed across its channels. It
/// bounds the size of the buffers that the task allocates for each read.
constexpr std::size_t MAX_SAMPLES_PER_READ = 100'000'000;

/// @brief the command that tares channels of a read task. Its argument "keys" names
/// the channels, or is empty for all float channels.
constexpr const char *TARE_CMD_TYPE = "tare";

/// @brief the command that removes the tares of channels of a read task, with the
/// argument of TARE_CMD_TYPE.
constexpr const char *CLEAR_TARE_CMD_TYPE = "clear_tare";

/// @brief returns a * b, or std::nullopt when the product does not fit in a size_t.
inline std::optional<std::size_t>
checked_mul(const std::size_t a, const std::size_t b) {
    if (a != 0 && b > std::numeric_limits<std::size_t>::max() / a) return std::nullopt;
    return a * b;
}

/// @brief common read task configuration shared across hardware acquisition tasks.
/// Wraps the schema-generated read config (auto_start, data_saving_disabled,
/// sample_rate, stream_rate) with the Driver-only timing options, so the field set
/// has a single definition in the Oracle schema.
struct BaseReadTaskConfig : ::synnax::task::ReadConfig {
    /// @brief timing configuration options for the task.
    TimingConfig timing;

    explicit BaseReadTaskConfig(
        x::json::Parser &cfg,
        const common::TimingConfig timing_cfg = common::TimingConfig(),
        const bool stream_rate_required = true
    ):
        ::synnax::task::ReadConfig(::synnax::task::ReadConfig::parse(cfg)),
        timing(timing_cfg) {
        if (!stream_rate_required || cfg.field_has_err("sample_rate") ||
            cfg.field_has_err("stream_rate"))
            return;
        if (this->stream_rate <= x::telem::Rate(0))
            cfg.field_err("stream_rate", "must be greater than 0");
        else if (this->stream_rate > this->sample_rate)
            // The Core refuses such a pair on a save, but a task that an older Core
            // stored can still hold one.
            this->validate_save(cfg);
        else if (
            this->sample_rate.hz() / this->stream_rate.hz() >
            static_cast<double>(MAX_SAMPLES_PER_READ)
        )
            cfg.field_err(
                "sample_rate",
                "must be at most " + std::to_string(MAX_SAMPLES_PER_READ) +
                    " times the stream rate"
            );
    }

    /// @brief returns the number of samples that each channel gets in one read, or 0
    /// when the stream rate is not positive or the ratio of the rates is too large.
    [[nodiscard]] std::size_t chan_samples_per_read() const {
        if (this->stream_rate <= x::telem::Rate(0)) return 0;
        const double ratio = this->sample_rate.hz() / this->stream_rate.hz();
        if (!(ratio <= static_cast<double>(MAX_SAMPLES_PER_READ))) return 0;
        return static_cast<std::size_t>(ratio);
    }

    /// @brief adds a field error to cfg when a read of samples_per_chan samples from
    /// each of n_channels channels holds more than MAX_SAMPLES_PER_READ samples.
    static void check_read_size(
        x::json::Parser &cfg,
        const std::size_t samples_per_chan,
        const std::size_t n_channels
    ) {
        const auto total = checked_mul(samples_per_chan, n_channels);
        if (total.has_value() && *total <= MAX_SAMPLES_PER_READ) return;
        cfg.field_err(
            "sample_rate",
            "must be at most " + std::to_string(MAX_SAMPLES_PER_READ) +
                " times the stream rate, divided by the number of channels"
        );
    }
};

/// @brief the warning a source reports when it falls behind the hardware. It holds no
/// sample count, so its text stays the same from read to read.
const Warning SKEW_WARNING{
    .message = "Falling behind hardware",
    .description = "The Driver cannot keep up with the hardware and is falling "
                   "behind. Lower the stream rate for the task.",
};

struct ReadResult {
    x::errors::Error error;
    Warning warning;
    /// @brief a fact that needs no action, which shows in the status of a task with no
    /// warning. Empty when there is none.
    std::string note;
    /// @brief the typed_name of each channel with no scale that dropped the fraction of
    /// a value.
    std::set<std::string> truncated;
};

/// @brief a source that can be used to read data from a hardware device.
struct Source {
    /// @brief the configuration used to open a writer for the source.
    [[nodiscard]] virtual synnax::framer::WriterConfig writer_config() const = 0;

    /// @brief the inputs that the source reads, each once. The source fills the series
    /// of an input in its Input::read_type. The task saves the readings, scales them,
    /// and converts them to the data type of the channel.
    [[nodiscard]] virtual std::vector<Input> inputs() const = 0;

    /// @brief an optional function called to start the source.
    /// @param cmd_key the key of the start command, or driver::task::NO_COMMAND for an
    /// auto-start.
    /// @param cancel stops running when the Driver cancels the start.
    /// @returns an error if the source fails to start, at which point the task
    /// will not proceed with the rest of startup.
    virtual x::errors::Error
    start(const std::string &cmd_key, x::breaker::Breaker &cancel) {
        return x::errors::NIL;
    }

    /// @brief an optional function called to stop the source.
    virtual x::errors::Error stop() { return x::errors::NIL; }

    /// @brief reads the next frame into data. With a temporary error, the task writes
    /// data before it backs off, so clear data unless it holds samples to keep.
    virtual ReadResult read(x::breaker::Breaker &breaker, x::telem::Frame &data) = 0;

    /// @brief unblocks a read when the task stops. Called on the stopping thread after
    /// the breaker stops, and before stop(). It can come before the read blocks, so a
    /// blocking call made after it must also return. A read that an interrupt ends
    /// should return driver::errors::NOMINAL_SHUTDOWN_ERROR. Not called when the
    /// pipeline already stopped itself.
    virtual void interrupt() {}

    virtual ~Source() = default;
};

/// @brief a read task that can pull from both analog and digital channels.
class ReadTask final : public driver::task::Task {
    /// @brief saves the readings of the inputs that have a channel for them.
    RawCopier raw;
    /// @brief scales the readings of the inputs that have a curve.
    Scaler scaler;
    /// @brief orders a start against a stop, so a stop never stops the hardware of a
    /// start that came after it. Never held while the command thread starts or stops
    /// the pipeline, since either can wait for the pipeline thread, which takes it.
    std::mutex run_mu;
    /// @brief handles communicating the task state back to the cluster.
    StatusHandler state;
    /// @brief tares the scaled values. After state, since its thread answers through
    /// it.
    Tare tare;
    /// @brief how long the task retries a Core error before it shows a warning.
    x::telem::TimeSpan core_warning_delay;

    /// @brief a wrapped source that gracefully handles shutdown when a hardware
    /// read fails or the pipeline fails to write to Synnax.
    class InternalSource final : public driver::pipeline::Source {
        /// @brief the parent read task.
        ReadTask &p;
        /// @brief the warning last written to the log. Empty if there is none.
        Warning logged_warning;
        /// @brief whether the writer opened since the task last started.
        bool writer_open = false;
        /// @brief the wait for the Core and the warning it shows.
        CoreWait wait;
        /// @brief whether the status shows the warning of wait.
        bool waiting_warned = false;

    public:
        /// @brief the wrapped, hardware-specific source.
        std::unique_ptr<common::Source> internal;

        InternalSource(ReadTask &p, std::unique_ptr<common::Source> internal):
            p(p), wait(p.core_warning_delay), internal(std::move(internal)) {}

        /// @brief forgets the logged warning, so the next run logs it again.
        void forget_warning() { this->logged_warning = {}; }

        /// @brief prepares the source for a new run of the task.
        void begin_run() {
            this->forget_warning();
            this->writer_open = false;
            this->wait.reset();
            this->waiting_warned = false;
            this->p.state.set_background_warning(common::Background::CoreWait, {});
            this->p.scaler.reset();
            this->show_scaling();
        }

        /// @brief shows the warning of the scaler in the status.
        void show_scaling() {
            this->p.state.set_background_warning(
                common::Background::Scaling,
                this->p.scaler.warning()
            );
        }

        /// @brief turns the readings in fr into the values that the channels store.
        void process(x::telem::Frame &fr) {
            this->p.raw.copy(fr);
            this->p.scaler.scale(fr);
            this->p.tare.transform(fr);
            if (this->p.scaler.convert(fr)) this->show_scaling();
        }

        void writer_opened() override {
            this->writer_open = true;
            this->wait.opened(x::telem::Timestamp::now());
        }

        void waiting_for_core(const x::errors::Error &err) override {
            const auto warning = this->wait.failed(err, x::telem::Timestamp::now());
            this->waiting_warned = !warning.empty();
            this->p.state.set_background_warning(common::Background::CoreWait, warning);
        }

        void interrupt() override { this->internal->interrupt(); }

        void stopped_with_err(const x::errors::Error &err) override {
            // A stop from the pipeline thread never waits for it, so the lock is held
            // through the stop.
            std::lock_guard lock(this->p.run_mu);
            this->p.state.error(
                err,
                this->writer_open ? "Failed to read data" : "Failed to start task"
            );
            this->p.finish_stop(this->p.pipe.stop(), "", true);
        }

        x::errors::Error read(
            x::breaker::Breaker &breaker,
            x::telem::Frame &fr,
            pipeline::Authorities &authorities
        ) override {
            if (this->waiting_warned &&
                this->wait.recovered(x::telem::Timestamp::now())) {
                this->waiting_warned = false;
                this->p.state.set_background_warning(common::Background::CoreWait, {});
            }
            auto [err, warning, note, truncated] = this->internal->read(breaker, fr);
            if (this->p.scaler.add_truncated(truncated)) this->show_scaling();
            // Three cases.
            // 1. We have an error, but it's temporary, so we trigger the breaker
            // by returning the error and  send a warning to start retrying at
            // scaled intervals.
            // 2. We have a critical error, in which case we return it directly.
            // 3. We have a warning, in which case we communicate it and return nil.
            if (err) {
                this->forget_warning();
                if (err.matches(errors::TEMPORARY_HARDWARE_ERROR)) {
                    auto description = err.data();
                    if (const auto retry = breaker.next_retry(); !retry.empty()) {
                        if (!description.empty()) description += ' ';
                        description += "Next " + retry + ".";
                    }
                    LOG(WARNING)
                        << this->p.name() << ": [" << err.type() << "] " << description;
                    this->p.state.send_warning("Failed to read data", description);
                    this->process(fr);
                } else if (!err.matches(errors::NOMINAL_SHUTDOWN_ERROR))
                    LOG(ERROR) << this->p.name() << ": " << err.message();
                return err;
            }
            if (!warning.empty()) {
                if (warning != this->logged_warning)
                    LOG(WARNING) << this->p.name() << ": " << warning.message << ": "
                                 << warning.description;
                this->logged_warning = warning;
                this->p.state.send_warning(warning.message, warning.description);
                this->p.state.set_note(note);
            } else {
                this->forget_warning();
                // The status without the warning shows the note.
                this->p.state.set_note(note);
                this->p.state.clear_warning();
            }
            this->process(fr);
            return x::errors::NIL;
        }

        [[nodiscard]] synnax::framer::WriterConfig writer_config() const {
            auto cfg = this->internal->writer_config();
            const auto inputs = this->internal->inputs();
            const auto channels = channels_of(inputs);
            name_data_types(cfg, channels);
            name_units(cfg, channels);
            add_raw_channels(cfg, inputs);
            state_units(cfg.units, cfg.channels, this->p.state.task);
            cfg.subject.source = control::task_source(this->p.state.task.key);
            if (cfg.subject.name.empty()) cfg.subject.name = this->p.name();
            return cfg;
        }
    };

    std::shared_ptr<InternalSource> source;

    /// @brief the pipeline used to read data from the hardware and pipe it to
    /// Synnax.
    driver::pipeline::Acquisition pipe;

    /// @brief stops the hardware of a pipeline that stopped, and answers cmd_key.
    /// Requires run_mu.
    bool finish_stop(
        const bool stopped,
        const std::string &cmd_key,
        const bool propagate_state
    ) {
        this->tare.end_run();
        if (stopped)
            this->state.error(this->source->internal->stop(), "Failed to stop task");
        if (propagate_state) this->state.send_stop(cmd_key);
        return stopped;
    }

public:
    /// @brief base constructor that takes in a pipeline writer factory to allow the
    /// caller to stub cluster communication during tests. status_window is the shortest
    /// time between two statuses that answer no command.
    explicit ReadTask(
        const synnax::task::Task &task,
        const std::shared_ptr<task::Context> &ctx,
        const x::breaker::Config &breaker_cfg,
        std::unique_ptr<Source> source,
        const std::shared_ptr<driver::pipeline::WriterFactory> &factory,
        const x::telem::TimeSpan status_window = x::telem::SECOND
    ):
        raw(source->inputs()),
        scaler(source->inputs()),
        state(ctx, task, status_window),
        tare(ctx, source->inputs(), state),
        core_warning_delay(ctx->core_warning_delay()),
        source(std::make_shared<InternalSource>(*this, std::move(source))),
        pipe(
            factory,
            this->source->writer_config(),
            this->source,
            breaker_cfg,
            task.name
        ) {}

    /// @brief primary constructor that uses the task context's Synnax client in
    /// order to communicate with the cluster.
    explicit ReadTask(
        const synnax::task::Task &task,
        const std::shared_ptr<task::Context> &ctx,
        const x::breaker::Config &breaker_cfg,
        std::unique_ptr<Source> source
    ):
        ReadTask(
            task,
            ctx,
            breaker_cfg,
            std::move(source),
            bypass::pipeline::create_writer_factory(
                ctx,
                task.key,
                [this](const std::string &message, const std::string &description) {
                    this->state.set_background_warning(
                        common::Background::Forwarder,
                        {message, description}
                    );
                }
            )
        ) {}

    /// @brief executes the given command on the task.
    void exec(synnax::task::Command &cmd, x::breaker::Breaker &cancel) override {
        if (cmd.type == synnax::task::START_CMD_TYPE)
            this->start(cmd.key, cancel);
        else if (cmd.type == synnax::task::STOP_CMD_TYPE)
            this->stop(cmd.key, true);
        else if (cmd.type == TARE_CMD_TYPE)
            this->tare.tare(cmd.key, cmd.args);
        else if (cmd.type == CLEAR_TARE_CMD_TYPE)
            this->tare.clear(cmd.key, cmd.args);
    }

    /// @brief implements driver::task::Task.
    void installed(const bool replaced) override { this->tare.installed(replaced); }

    /// @brief stops the task.
    void stop(const bool will_reconfigure) override {
        if (will_reconfigure) {
            // A closed state sends no answers.
            this->tare.end_run();
            this->state.close();
        }
        this->stop("", !will_reconfigure);
    }

    /// @brief stops the task, using the given command key as reference for
    /// communicating success state.
    bool stop(const std::string &cmd_key, const bool propagate_state) {
        const auto stopped = this->pipe.stop();
        std::lock_guard lock(this->run_mu);
        return this->finish_stop(stopped, cmd_key, propagate_state);
    }

    /// @brief starts the task, using the given command key as a reference for
    /// communicating task state. A task that is already running is not restarted:
    /// the command is answered with the current status.
    bool start(const std::string &cmd_key, x::breaker::Breaker &cancel) {
        bool start_ok = false;
        {
            std::lock_guard lock(this->run_mu);
            if (this->pipe.running()) {
                this->state.ack(cmd_key, true);
                return false;
            }
            this->state.reset();
            this->source->begin_run();
            start_ok = !this->state.error(
                this->source->internal->start(cmd_key, cancel),
                "Failed to start task"
            );
            // The pipeline thread writes the status, so the start status goes out
            // first.
            this->state.send_start(cmd_key);
        }
        if (!start_ok) return false;
        this->tare.begin_run();
        this->pipe.start();
        return true;
    }

    /// @brief implements driver::task::Task.
    std::string name() const override { return this->state.task.name; }
};

template<typename T>
void transfer_buf(
    const std::vector<T> &buf,
    const x::telem::Frame &fr,
    const size_t n_channels,
    const size_t n_samples_per_channel
) {
    for (size_t i = 0; i < n_channels; ++i) {
        auto &s = fr.series->at(i);
        s.clear();
        s.write_casted(buf.data() + i * n_samples_per_channel, n_samples_per_channel);
    }
}
}
