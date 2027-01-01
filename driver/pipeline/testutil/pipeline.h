// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <atomic>
#include <chrono>
#include <condition_variable>
#include <cstdint>
#include <deque>
#include <functional>
#include <future>
#include <memory>
#include <mutex>
#include <optional>
#include <thread>
#include <utility>
#include <vector>

#include "client/cpp/channel/channel.h"
#include "client/cpp/framer/framer.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/sync/list.h"
#include "x/cpp/telem/telem.h"

#include "driver/pipeline/acquisition.h"
#include "driver/pipeline/control.h"

namespace synnax {
class Synnax;
}

namespace driver::pipeline::testutil {
/// @brief the steady clock plus an offset that a spec moves ahead, so that a command
/// gets old when the spec chooses and not when the machine is slow. It is safe for
/// concurrent use.
struct Clock {
    std::shared_ptr<std::atomic<std::int64_t>>
        offset = std::make_shared<std::atomic<std::int64_t>>(0);

    /// @returns a function that reads the clock, which outlives this Clock.
    [[nodiscard]] std::function<std::chrono::steady_clock::time_point()> now() const {
        return [offset = this->offset] {
            return std::chrono::steady_clock::now() +
                   std::chrono::nanoseconds(offset->load());
        };
    }

    /// @brief moves the clock ahead by span.
    void advance(const x::telem::TimeSpan span) const {
        this->offset->fetch_add(span.nanoseconds());
    }

    /// @brief sets the clock back to the steady clock.
    void reset() const { this->offset->store(0); }
};

/// @brief the channels and units of each set_channels() call on a mock Streamer.
class ChannelSets {
    std::mutex mu;
    std::vector<std::vector<synnax::channel::Key>> calls;
    std::vector<synnax::framer::Units> unit_calls;

public:
    void push(
        const std::vector<synnax::channel::Key> &channels,
        const synnax::framer::Units &units
    ) {
        std::lock_guard lock(this->mu);
        this->calls.push_back(channels);
        this->unit_calls.push_back(units);
    }

    std::vector<std::vector<synnax::channel::Key>> snapshot() {
        std::lock_guard lock(this->mu);
        return this->calls;
    }

    std::vector<synnax::framer::Units> units() {
        std::lock_guard lock(this->mu);
        return this->unit_calls;
    }
};

// Configuration for a mock Streamer that allows controlling its behavior in tests.
struct StreamerConfig {
    // A sequence of frames that the Streamer will return on each read() call.
    // When all frames are consumed, the Streamer will block briefly and return
    // empty frames.
    std::shared_ptr<std::vector<x::telem::Frame>> reads;

    // A sequence of errors to return alongside frames during read() calls.
    // If provided, each read will return the corresponding error at the same index.
    // If nullptr or index exceeds size, returns NIL error.
    std::shared_ptr<std::vector<x::errors::Error>> read_errors;

    // Error to return when close() is called on the Streamer.
    x::errors::Error close_err;

    // Records each set_channels() call if not nullptr.
    std::shared_ptr<ChannelSets> channel_sets;

    // Error to return when set_channels() is called on the Streamer.
    x::errors::Error set_channels_err;
};

// Mock implementation of pipeline::Streamer for testing.
class Streamer final : public pipeline::Streamer {
public:
    // Configuration controlling this Streamer's behavior
    StreamerConfig config;

    // Tracks the current position in the reads sequence
    size_t current_read = 0;

    explicit Streamer(StreamerConfig config): config(std::move(config)) {}

    std::pair<x::telem::Frame, x::errors::Error> read() override {
        if (current_read >= config.reads->size()) {
            // block "indefinitely"
            std::this_thread::sleep_for(std::chrono::milliseconds(5));
            std::lock_guard lock(this->read_errors_mu);
            if (this->config.read_errors != nullptr &&
                !this->config.read_errors->empty())
                return {x::telem::Frame{}, this->config.read_errors->at(0)};
            return {x::telem::Frame(0), x::errors::NIL};
        }
        auto fr = std::move(config.reads->at(current_read));
        auto err = x::errors::NIL;
        {
            std::lock_guard lock(this->read_errors_mu);
            if (config.read_errors != nullptr &&
                config.read_errors->size() > current_read)
                err = config.read_errors->at(current_read);
        }
        current_read++;
        return {std::move(fr), err};
    }

    x::errors::Error close() override { return config.close_err; }

    void close_send() override {
        std::lock_guard lock(this->read_errors_mu);
        if (this->config.read_errors == nullptr)
            this->config
                .read_errors = std::make_shared<std::vector<x::errors::Error>>();
        this->config.read_errors->push_back(freighter::STREAM_CLOSED);
    }

    x::errors::Error set_channels(
        const std::vector<synnax::channel::Key> &channels,
        const synnax::framer::Units &units
    ) override {
        if (this->config.channel_sets != nullptr)
            this->config.channel_sets->push(channels, units);
        return this->config.set_channels_err;
    }

private:
    // Guards config.read_errors, which close_send() changes while read() runs.
    std::mutex read_errors_mu;
};

// Factory for creating mock Streamers with configurable behavior.
class StreamerFactory final : public pipeline::StreamerFactory {
public:
    // Sequence of errors to return when opening new Streamers.
    // Each call to open_streamer consumes the next error.
    std::vector<x::errors::Error> open_errors;

    /// @brief while true, each open after open_errors fails with refusal.
    std::atomic<bool> refusing = false;

    /// @brief the error of a refused open. Set it before the first open.
    x::errors::Error refusal;

    // Sequence of configurations for created Streamers.
    // Each new Streamer takes the next config, or the last config if exhausted.
    std::shared_ptr<std::vector<StreamerConfig>> configs;

    // Stores the most recent streamer configuration passed to open_streamer
    synnax::framer::StreamerConfig config;

    // When valid, open_streamer blocks until it is ready.
    std::shared_future<void> open_gate;

    // Counts calls to open_streamer, including those still waiting on open_gate.
    std::atomic<size_t> open_calls{0};

    // Counts how many times open_streamer has been called.
    // Atomic with release semantics so that readers who observe the incremented
    // value are guaranteed to see the config assignment that precedes it.
    std::atomic<size_t> streamer_opens{0};

    StreamerFactory(
        std::vector<x::errors::Error> open_errors,
        std::shared_ptr<std::vector<StreamerConfig>> configs
    ):
        open_errors(std::move(open_errors)), configs(std::move(configs)) {}

    /// @brief a factory whose streamers take configs in order, and whose opens return
    /// open_errors in order.
    explicit StreamerFactory(
        std::vector<StreamerConfig> configs,
        std::vector<x::errors::Error> open_errors = {}
    ):
        StreamerFactory(
            std::move(open_errors),
            std::make_shared<std::vector<StreamerConfig>>(std::move(configs))
        ) {}

    std::pair<std::unique_ptr<pipeline::Streamer>, x::errors::Error> open_streamer(
        const synnax::framer::StreamerConfig config,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        this->open_calls.fetch_add(1);
        if (this->open_gate.valid()) this->open_gate.wait();
        this->config = config;
        this->streamer_opens.fetch_add(1, std::memory_order_release);
        const auto opens = this->streamer_opens.load(std::memory_order_relaxed);
        x::errors::Error err;
        if (opens <= this->open_errors.size())
            err = this->open_errors.at(opens - 1);
        else if (this->refusing)
            err = this->refusal;
        if (err) return {nullptr, err};
        if (this->configs->empty())
            return {nullptr, x::errors::Error("no streamer configs provided")};
        /// try to grab the next config
        size_t idx = opens - 1;
        if (opens > this->configs->size()) idx = this->configs->size() - 1;
        return {std::make_unique<Streamer>((*this->configs)[idx]), x::errors::NIL};
    }
};

inline std::shared_ptr<StreamerFactory> simple_streamer_factory(
    const std::vector<synnax::channel::Key> &keys,
    const std::shared_ptr<std::vector<x::telem::Frame>> &reads
) {
    return std::make_shared<StreamerFactory>(
        std::vector{StreamerConfig{reads, {}, x::errors::NIL}}
    );
}

enum class OpType { Write, SetAuthority };

/// @brief the stream of a mock writer, which a test can end as the Core would.
struct WriterStream {
    std::mutex mu;
    std::condition_variable cv;
    x::errors::Error err;
    bool closed = false;
};

// Mock implementation of pipeline::Writer for testing.
class Writer final : public pipeline::Writer {
public:
    /// Ended by close, or by WriterFactory::end_stream.
    std::shared_ptr<WriterStream> stream = std::make_shared<WriterStream>();

    /// Stores all frames written through this writer.
    std::shared_ptr<x::sync::List<x::telem::Frame>> writes;

    /// Stores all authority changes forwarded to this writer.
    std::shared_ptr<x::sync::List<pipeline::Authorities>> authority_changes;

    /// Tracks the order of write() and set_authority() calls.
    std::shared_ptr<x::sync::List<OpType>> ops;

    /// Error to return when close() is called.
    x::errors::Error close_err;

    /// Error to return when set_authority() is called.
    x::errors::Error set_authority_err;

    /// @brief the index of the write that returns x::errors::VALIDATION to simulate
    /// a failure. -1 means no write fails.
    int return_false_ok_on;

    /// @brief when valid, write blocks until it is ready.
    std::shared_future<void> write_gate;

    explicit Writer(
        std::shared_ptr<x::sync::List<x::telem::Frame>> writes,
        const x::errors::Error &close_err = x::errors::NIL,
        const int return_false_ok_on = -1,
        std::shared_ptr<x::sync::List<pipeline::Authorities>> authority_changes =
            std::make_shared<x::sync::List<pipeline::Authorities>>(),
        std::shared_ptr<x::sync::List<OpType>> ops =
            std::make_shared<x::sync::List<OpType>>(),
        const x::errors::Error &set_authority_err = x::errors::NIL
    ):
        writes(std::move(writes)),
        authority_changes(std::move(authority_changes)),
        ops(std::move(ops)),
        close_err(close_err),
        set_authority_err(set_authority_err),
        return_false_ok_on(return_false_ok_on) {}

    x::errors::Error write(const x::telem::Frame &fr) override {
        if (this->write_gate.valid()) this->write_gate.wait();
        this->ops->push_back(OpType::Write);
        if (this->return_false_ok_on != -1 &&
            this->writes->size() == static_cast<size_t>(this->return_false_ok_on))
            return x::errors::VALIDATION;
        this->writes->push_back(fr.deep_copy());
        return x::errors::NIL;
    }

    x::errors::Error set_authority(const pipeline::Authorities &authorities) override {
        this->ops->push_back(OpType::SetAuthority);
        this->authority_changes->push_back(authorities);
        return this->set_authority_err;
    }

    /// Returns the error that ended the stream, if any, like a Core writer.
    x::errors::Error close() override {
        x::errors::Error err;
        {
            std::lock_guard lock(this->stream->mu);
            this->stream->closed = true;
            err = this->stream->err;
        }
        this->stream->cv.notify_all();
        return err ? err : this->close_err;
    }

    bool wait() override {
        std::unique_lock lock(this->stream->mu);
        this->stream->cv.wait(lock, [this] {
            return this->stream->closed || this->stream->err;
        });
        return true;
    }
};

/// @brief opens writers that drop each frame, so a benchmark measures only the code in
/// front of the Core.
class NullWriterFactory final : public pipeline::WriterFactory {
    class Writer final : public pipeline::Writer {
    public:
        x::errors::Error write(const x::telem::Frame &) override {
            return x::errors::NIL;
        }
        x::errors::Error close() override { return x::errors::NIL; }
    };

public:
    std::pair<std::unique_ptr<pipeline::Writer>, x::errors::Error> open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        return {std::make_unique<Writer>(), x::errors::NIL};
    }
};

class WriterFactory final : public pipeline::WriterFactory {
    mutable std::mutex mu;
    std::shared_ptr<WriterStream> last_stream;
    synnax::framer::WriterConfig config;

public:
    /// Stores all frames written through this factory's writers.
    std::shared_ptr<x::sync::List<x::telem::Frame>> writes;

    /// Stores all authority changes forwarded through this factory's writers.
    std::shared_ptr<x::sync::List<pipeline::Authorities>> authority_changes;

    /// Tracks the order of write() and set_authority() calls across all writers.
    std::shared_ptr<x::sync::List<OpType>> ops;

    /// A queue of errors to return when opening writers.
    std::vector<x::errors::Error> open_errors;

    /// @brief while true, each open after open_errors fails with refusal.
    std::atomic<bool> refusing = false;

    /// @brief the error of a refused open. Set it before the first open.
    x::errors::Error refusal;

    /// A queue of errors for writers to return when closed.
    std::vector<x::errors::Error> close_errors;

    /// A queue of errors for writers to return when set_authority() is called.
    std::vector<x::errors::Error> set_authority_errors;

    /// A queue of indices at which writers should return false for write operations.
    std::vector<int> return_false_ok_on;

    /// When valid, open_writer blocks until it is ready.
    std::shared_future<void> open_gate;

    /// @brief when valid, each write blocks until it is ready.
    std::shared_future<void> write_gate;

    /// Counts how many times open_writer has been called.
    /// Once a reader sees a count, last_config returns the config of that open or of a
    /// later one.
    std::atomic<size_t> writer_opens;

    /// @brief the frames of synnax::framer::PersistOnly writers, which a Core stores
    /// and does not stream. Such a writer takes no entry of the queues above, and
    /// writer_opens, last_config and end_stream leave it out.
    std::shared_ptr<x::sync::List<x::telem::Frame>>
        persisted = std::make_shared<x::sync::List<x::telem::Frame>>();

    /// @brief the configs of the synnax::framer::PersistOnly writers that opened.
    x::sync::List<synnax::framer::WriterConfig> persist_only_configs;

    explicit WriterFactory(
        std::shared_ptr<x::sync::List<x::telem::Frame>> writes =
            std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::vector<x::errors::Error> open_errors = {},
        std::vector<x::errors::Error> close_errors = {},
        std::vector<int> return_false_ok_on = {},
        std::vector<x::errors::Error> set_authority_errors = {}
    ):
        writes(std::move(writes)),
        authority_changes(std::make_shared<x::sync::List<pipeline::Authorities>>()),
        ops(std::make_shared<x::sync::List<OpType>>()),
        open_errors(std::move(open_errors)),
        close_errors(std::move(close_errors)),
        set_authority_errors(std::move(set_authority_errors)),
        return_false_ok_on(std::move(return_false_ok_on)),
        writer_opens(0) {}

    std::pair<std::unique_ptr<pipeline::Writer>, x::errors::Error> open_writer(
        const synnax::framer::WriterConfig &config,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        if (this->open_gate.valid()) this->open_gate.wait();
        // The forwarders of two writers can open at once.
        std::lock_guard lock(this->mu);
        if (config.mode == synnax::framer::PersistOnly) {
            this->persist_only_configs.push_back(config);
            return {std::make_unique<Writer>(this->persisted), x::errors::NIL};
        }
        this->config = config;
        this->writer_opens.fetch_add(1, std::memory_order_release);
        x::errors::Error err;
        if (!this->open_errors.empty()) {
            err = this->open_errors.front();
            this->open_errors.erase(this->open_errors.begin());
        } else if (this->refusing)
            err = this->refusal;
        auto close_err = this->close_errors.empty() ? x::errors::NIL
                                                    : this->close_errors.front();
        if (!this->close_errors.empty())
            this->close_errors.erase(this->close_errors.begin());
        auto return_false_ok_on = this->return_false_ok_on.empty()
                                    ? -1
                                    : this->return_false_ok_on.front();
        if (!this->return_false_ok_on.empty())
            this->return_false_ok_on.erase(this->return_false_ok_on.begin());
        auto set_auth_err = this->set_authority_errors.empty()
                              ? x::errors::NIL
                              : this->set_authority_errors.front();
        if (!this->set_authority_errors.empty())
            this->set_authority_errors.erase(this->set_authority_errors.begin());
        auto writer = std::make_unique<Writer>(
            this->writes,
            close_err,
            return_false_ok_on,
            this->authority_changes,
            this->ops,
            set_auth_err
        );
        writer->write_gate = this->write_gate;
        if (!err) this->last_stream = writer->stream;
        return {std::move(writer), err};
    }

    /// @brief returns the config of the writer that opened last. Thread-safe.
    [[nodiscard]] synnax::framer::WriterConfig last_config() const {
        std::lock_guard lock(this->mu);
        return this->config;
    }

    /// @brief ends the stream of the writer that opened last with err, as the Core does
    /// when its connection drops.
    void end_stream(const x::errors::Error &err) {
        std::shared_ptr<WriterStream> stream;
        {
            std::lock_guard lock(this->mu);
            stream = this->last_stream;
        }
        {
            std::lock_guard lock(stream->mu);
            stream->err = err;
        }
        stream->cv.notify_all();
    }
};

/// @brief opens writers on a live Core and counts the ones that open.
class CoreWriterFactory final : public pipeline::WriterFactory {
    pipeline::SynnaxWriterFactory internal;

public:
    /// @brief the number of writers that opened without an error.
    std::atomic<size_t> writers_open = 0;

    explicit CoreWriterFactory(std::shared_ptr<synnax::Synnax> client):
        internal(std::move(client)) {}

    std::pair<std::unique_ptr<pipeline::Writer>, x::errors::Error> open_writer(
        const synnax::framer::WriterConfig &config,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        auto res = this->internal.open_writer(config, canceler);
        if (!res.second) this->writers_open.fetch_add(1, std::memory_order_release);
        return res;
    }
};

/// @brief Returns the sample rate the captured frames' own index timestamps imply,
/// the way the integration suite derives a running task's rate. Returns 0 when fewer
/// than two samples were written.
inline double measured_rate(
    const x::sync::List<x::telem::Frame> &writes,
    const synnax::channel::Key index_key
) {
    std::vector<x::telem::Timestamp> stamps;
    for (const auto &fr: writes.snapshot())
        for (const auto &[key, series]: fr) {
            if (key != index_key) continue;
            for (size_t i = 0; i < series.size(); i++)
                stamps.push_back(series.at<x::telem::Timestamp>(static_cast<int>(i)));
        }
    if (stamps.size() < 2) return 0;
    const auto span = x::telem::TimeSpan(stamps.back() - stamps.front());
    return static_cast<double>(stamps.size() - 1) / span.seconds();
}

/// @returns the sample rate, in Hz, of the time that writes hold for the time group at
/// the given position, or 0 when they hold fewer than two stamps.
inline double measured_group_rate(
    const x::sync::List<x::telem::Frame> &writes,
    const std::uint32_t group
) {
    std::vector<x::telem::Timestamp> stamps;
    for (const auto &fr: writes.snapshot()) {
        if (fr.times == nullptr) continue;
        for (const auto &t: *fr.times) {
            if (t.group != group) continue;
            for (size_t i = 0; i < t.series.size(); i++)
                stamps.push_back(t.series.at<x::telem::Timestamp>(static_cast<int>(i)));
        }
    }
    if (stamps.size() < 2) return 0;
    const auto span = x::telem::TimeSpan(stamps.back() - stamps.front());
    return static_cast<double>(stamps.size() - 1) / span.seconds();
}

/// @brief commands that a spec queues while the pipeline runs.
struct Backlog {
    std::mutex mu;
    std::deque<Arrival> queue;
    bool closed = false;

    /// @brief queues one frame with a value for each channel, as if it arrived age ago.
    void push(
        const std::vector<std::pair<synnax::channel::Key, double>> &values,
        const x::telem::TimeSpan age = x::telem::TimeSpan::ZERO()
    ) {
        auto fr = x::telem::Frame(values.size());
        for (const auto &[key, value]: values)
            fr.emplace(key, x::telem::Series(value));
        std::lock_guard lock(this->mu);
        this->queue.push_back(
            {std::move(fr), std::chrono::steady_clock::now() - age.chrono()}
        );
    }

    std::optional<Arrival> pop() {
        std::lock_guard lock(this->mu);
        if (this->queue.empty()) return std::nullopt;
        auto next = std::move(this->queue.front());
        this->queue.pop_front();
        return next;
    }

    bool is_closed() {
        std::lock_guard lock(this->mu);
        return this->closed;
    }

    void close() {
        std::lock_guard lock(this->mu);
        this->closed = true;
    }
};

/// @brief a streamer that holds its frames with their arrival times, as the bypass
/// streamer does.
class BacklogStreamer final : public pipeline::Streamer {
    std::shared_ptr<Backlog> backlog;

public:
    explicit BacklogStreamer(std::shared_ptr<Backlog> backlog):
        backlog(std::move(backlog)) {}

    std::optional<Arrival> poll() override { return this->backlog->pop(); }

    std::pair<x::telem::Frame, x::errors::Error> read() override {
        while (!this->backlog->is_closed()) {
            if (auto next = this->backlog->pop())
                return {std::move(next->frame), x::errors::NIL};
            std::this_thread::sleep_for(std::chrono::milliseconds(1));
        }
        return {x::telem::Frame(), freighter::STREAM_CLOSED};
    }

    x::errors::Error close() override { return x::errors::NIL; }

    void close_send() override { this->backlog->close(); }

    x::errors::Error set_channels(
        const std::vector<synnax::channel::Key> &,
        const synnax::framer::Units &
    ) override {
        return x::errors::NIL;
    }
};

class BacklogStreamerFactory final : public pipeline::StreamerFactory {
    std::shared_ptr<Backlog> backlog;

public:
    explicit BacklogStreamerFactory(std::shared_ptr<Backlog> backlog):
        backlog(std::move(backlog)) {}

    std::pair<std::unique_ptr<pipeline::Streamer>, x::errors::Error> open_streamer(
        synnax::framer::StreamerConfig,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        return {std::make_unique<BacklogStreamer>(this->backlog), x::errors::NIL};
    }
};

// Mock implementation of pipeline::Sink for testing.
class Sink : public pipeline::Sink {
public:
    // Stores all frames written through this sink
    std::shared_ptr<x::sync::List<x::telem::Frame>> writes;

    // Sequence of errors to return for write operations
    // Each write consumes the next error in the sequence
    std::shared_ptr<std::vector<x::errors::Error>> write_errors;

    // Stores the error passed to stopped_with_err
    x::errors::Error stop_err;

    // Counts how many times the pipeline reported an open streamer.
    std::atomic<int> opens{0};

    // Counts how many times the pipeline reported missed commands.
    std::atomic<int> misses{0};

    // Stores the channels of each drop that the pipeline reported.
    x::sync::List<std::vector<synnax::channel::Key>> drops;

    // Stores the channels of each skip that the pipeline reported.
    x::sync::List<std::vector<synnax::channel::Key>> skips;

    // Stores the arrival times that the pipeline gave before each write.
    x::sync::List<ArrivalTimes> arrivals;

    // Counts how many times the pipeline reported a wait for the Core.
    std::atomic<int> core_waits{0};

    // Counts how many times the pipeline reported a reopened Core half.
    std::atomic<int> core_reopens{0};

    /// @brief the clock of the pipeline, which each failed write moves ahead by
    /// failure_time.
    Clock clock;

    /// @brief how far each failed write moves clock, so that a spec makes a command
    /// old with no wait. Set it before the command whose write fails.
    x::telem::TimeSpan failure_time = x::telem::TimeSpan::ZERO();

    Sink():
        writes(std::make_shared<x::sync::List<x::telem::Frame>>()),
        write_errors(std::make_shared<std::vector<x::errors::Error>>()) {}

    Sink(
        const std::shared_ptr<x::sync::List<x::telem::Frame>> &writes,
        const std::shared_ptr<std::vector<x::errors::Error>> &write_errors
    ):
        writes(writes), write_errors(write_errors) {}

    void arrived(const ArrivalTimes &times) override {
        this->arrivals.push_back(times);
    }

    void missed() override { ++this->misses; }

    void dropped(const std::vector<synnax::channel::Key> &channels) override {
        this->drops.push_back(channels);
    }

    void skipped(const std::vector<synnax::channel::Key> &channels) override {
        this->skips.push_back(channels);
    }

    x::errors::Error write(x::telem::Frame &frame) override {
        if (frame.empty()) return x::errors::NIL;
        this->writes->push_back(frame.deep_copy());
        // try to grab and remove the first error. if not, freighter nil
        if (this->write_errors->empty()) return x::errors::NIL;
        auto err = this->write_errors->front();
        this->write_errors->erase(this->write_errors->begin());
        if (err) this->clock.advance(this->failure_time);
        return err;
    }

    void stopped_with_err(const x::errors::Error &err) override {
        this->stop_err = err;
    }

    void opened() override { this->opens.fetch_add(1); }

    void waiting_for_core(const x::errors::Error &err) override {
        this->core_waits.fetch_add(1);
    }

    void core_reopened() override { this->core_reopens.fetch_add(1); }
};

// Mock implementation of pipeline::Source for testing.
class Source : public pipeline::Source {
public:
    // A sequence of frames that the Source will return on each read() call.
    // When all frames are consumed, the Source will block briefly and return empty
    // frames.
    std::shared_ptr<std::vector<x::telem::Frame>> reads;

    // A sequence of errors to return alongside frames during read() calls.
    // If provided, each read will return the corresponding error at the same index.
    // If nullptr or index exceeds size, returns NIL error.
    std::shared_ptr<std::vector<x::errors::Error>> read_errors;

    // Stores the error passed to stopped_with_err
    x::errors::Error stop_err;

    // Tracks the current position in the reads sequence
    size_t current_read = 0;

    // Tracks how many times read() has been called
    size_t read_count = 0;

    explicit Source(
        std::shared_ptr<std::vector<x::telem::Frame>> reads =
            std::make_shared<std::vector<x::telem::Frame>>(),
        std::shared_ptr<std::vector<x::errors::Error>> read_errors = nullptr
    ):
        reads(std::move(reads)), read_errors(std::move(read_errors)) {}

    x::errors::Error read(
        x::breaker::Breaker &breaker,
        x::telem::Frame &fr,
        Authorities &authorities
    ) override {
        read_count++;
        std::this_thread::sleep_for(std::chrono::milliseconds(1));

        if (current_read >= reads->size()) {
            std::this_thread::sleep_for(std::chrono::milliseconds(5));
            return x::errors::NIL;
        }

        const auto &curr_read = reads->at(current_read);
        for (auto [k, s]: curr_read)
            fr.emplace(k, std::move(s));
        auto err = x::errors::NIL;
        if (read_errors != nullptr && read_errors->size() > current_read)
            err = read_errors->at(current_read);
        current_read++;
        return err;
    }

    void stopped_with_err(const x::errors::Error &err) override {
        this->stop_err = err;
    }
};

inline std::shared_ptr<Source>
simple_source(const std::shared_ptr<std::vector<x::telem::Frame>> &reads) {
    return std::make_shared<Source>(reads);
}
}
