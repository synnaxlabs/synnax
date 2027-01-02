// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <chrono>
#include <functional>
#include <mutex>
#include <optional>

#include "client/cpp/channel/channel.h"
#include "client/cpp/control/control.h"
#include "client/cpp/framer/framer.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/telem/telem.h"

#include "driver/pipeline/base.h"

namespace synnax {
class Synnax;
}

namespace driver::pipeline {
/// @brief a batch of authority changes to apply to a writer.
struct Authorities {
    /// @brief the channel keys to set authority for. If empty, the authority
    /// applies to all channels on the writer.
    std::vector<synnax::channel::Key> keys;
    /// @brief the authority levels corresponding to each key. Must contain
    /// exactly 1 element (broadcast to all keys) or the same number of elements
    /// as keys.
    std::vector<x::control::Authority> authorities;

    [[nodiscard]] bool empty() const { return authorities.empty(); }

    /// @brief returns a validation error if the authorities size is neither 1
    /// nor equal to the keys size.
    [[nodiscard]] x::errors::Error validate() const {
        return synnax::framer::validate_authorities(this->keys, this->authorities);
    }

    /// @brief sets the authorities that config opens a writer with to those the writer
    /// holds after these authorities apply.
    void apply(synnax::framer::WriterConfig &config) const;
};

/// @brief an object that reads data from an acquisition computer or another source,
/// returning data as frames.
class Source {
public:
    /// @brief reads the next result from the source, returning an error if
    /// encountered. The source is in charge of regulating the rate at which frames
    /// are read. It should block using sleep or a similar mechanism. If the source
    /// returns an error matching driver::errors::TEMPORARY_HARDWARE_ERROR, the
    /// acquisition pipeline will trigger a breaker (temporary backoff), and then retry
    /// the read operation. With a temporary error, the pipeline first writes fr and
    /// authorities when they are not empty, so the source must clear what it does not
    /// mean to write. Any other error type will be considered a permanent error
    /// and the pipeline will exit without a write. It's recommended that the caller
    /// return a sub-error of driver::errors::CRITICAL_HARDWARE_ERROR for any error that
    /// is not recoverable, as this improved traceability.
    [[nodiscard]] virtual x::errors::Error read(
        x::breaker::Breaker &breaker,
        x::telem::Frame &fr,
        Authorities &authorities
    ) = 0;

    /// @brief takes a frame that the writer is done with, which can still hold its
    /// old series. Called on the pipeline thread after each write. A source whose
    /// frames come from another thread can send used back to that thread.
    /// @returns the empty frame that the next read fills.
    [[nodiscard]] virtual x::telem::Frame reuse(x::telem::Frame used) {
        used.clear();
        return used;
    }

    /// @brief communicates an error encountered by the acquisition pipeline that
    /// caused it to shut down or occurred during commanded shutdown. It is also called
    /// when the pipeline stops because a call to read() returns an error.
    ///
    /// After this method is called, the pipeline will NOT make any further calls to
    /// the source (read, stopped_with_err) until the pipeline is restarted.
    ///
    /// This method may be called even if stop() was called on the pipeline.
    virtual void stopped_with_err(const x::errors::Error &err) {}

    /// @brief called on the pipeline thread each time the writer opens.
    virtual void writer_opened() {}

    /// @brief called on the pipeline thread before each wait for the Core after err.
    virtual void waiting_for_core(const x::errors::Error &err) {}

    /// @brief unblocks a read when the pipeline stops. Called on the stopping thread
    /// after the breaker stops, and before the pipeline joins its thread. It can come
    /// before the read blocks, so a blocking call made after it must also return. The
    /// read it ends should return driver::errors::NOMINAL_SHUTDOWN_ERROR. Not called
    /// when the pipeline already stopped itself.
    virtual void interrupt() {}

    virtual ~Source() = default;
};

/// @brief an interface that writes acquired data over the network (to Synnax during
/// production, and to mock objects during testing).
class Writer {
public:
    /// @brief writes the given frame of telemetry to the writer. Returns a non-nil
    /// error if the write fails, at which point the acquisition pipeline will
    /// close the writer and conditionally trigger a retry (see the close method).
    [[nodiscard]] virtual x::errors::Error write(const x::telem::Frame &fr) = 0;

    /// @brief writes fr, and leaves in it a frame that the writer is done with. That
    /// frame can still hold its old series, so the caller chooses the thread that
    /// frees them, and must clear fr before it fills it again. A writer that keeps fr
    /// can take it instead of copying it. On error, fr holds only what the writer did
    /// not take, so a rewrite of it on a later writer sends nothing twice.
    [[nodiscard]] virtual x::errors::Error write_and_swap(x::telem::Frame &fr) {
        return this->write(fr);
    }

    /// @brief writes a frame whose write failed on an earlier writer of the same
    /// pipeline. A writer that delivers frames somewhere besides the Core already
    /// delivered this one there, so it sends it to the Core only. Leaves in fr what
    /// write_and_swap does.
    [[nodiscard]] virtual x::errors::Error rewrite(x::telem::Frame &fr) {
        return this->write(fr);
    }

    /// @brief sets the authority for channels on this writer. If
    /// authorities.keys is empty, the authority applies to all channels.
    [[nodiscard]] virtual x::errors::Error
    set_authority(const Authorities &authorities) {
        return x::errors::NIL;
    }

    /// @brief sets authorities as set_authority does, and returns once the Core applied
    /// them.
    /// @returns the holder of each channel of authorities after that. A channel is
    /// absent when its holder is not known. The error is that of set_authority.
    [[nodiscard]] virtual std::
        pair<std::vector<x::control::State<synnax::channel::Key>>, x::errors::Error>
        confirm_authority(const Authorities &authorities) {
        return {{}, this->set_authority(authorities)};
    }

    /// @brief returns once the Core confirms that it stored every frame written so far.
    /// A writer that does not write to the Core has nothing to confirm.
    /// @returns x::errors::UNAUTHORIZED when the writer lacked control of a channel, so
    /// the Core may have dropped frames. The writer stays open.
    [[nodiscard]] virtual x::errors::Error commit() { return x::errors::NIL; }

    /// @brief starts a commit as commit does, and can return before the Core confirms
    /// it, so the caller can go on with writes.
    /// @param on_commit can be empty. It runs once the Core confirms every frame
    /// written before this call, also when the writer lacked control of a channel. It
    /// runs on the thread of wait(), or before a call to the writer returns, and must
    /// not call the writer. It never runs when the commit fails or the stream ends
    /// first. unsaved() does not cover this commit, so a caller that needs it uses
    /// commit.
    [[nodiscard]] virtual x::errors::Error
    start_commit(const std::function<void()> &on_commit) {
        if (auto err = this->commit(); err && !err.matches(x::errors::UNAUTHORIZED))
            return err;
        if (on_commit) on_commit();
        return x::errors::NIL;
    }

    /// @returns true when the Core streamed a frame that the last commit covers and did
    /// not store it, because its disk is full. The writer stays open.
    [[nodiscard]] virtual bool unsaved() const { return false; }

    /// @brief closes the writer, returning any error that occurred during normal
    /// operation. After a transient error (synnax::errors::classify), the acquisition
    /// pipeline backs off and retries with no retry limit, unless a read error of the
    /// source stopped it. Any other error is permanent, and the pipeline exits.
    [[nodiscard]] virtual x::errors::Error close() = 0;

    /// @brief ends a write or close that blocks on the Core, so it returns an error.
    /// Safe to call from any thread, concurrently with any other call. A writer that
    /// never blocks has nothing to end.
    virtual void cancel() {}

    /// @brief blocks until the writer's stream ends. It may run on a second thread
    /// while write, set_authority, and close run. close returns why the stream ended.
    /// @returns true once the stream ends, or false at once for a writer that cannot
    /// watch its stream.
    [[nodiscard]] virtual bool wait() { return false; }

    /// @brief ends a write that waits for room in a local queue. The write keeps its
    /// frame. Safe to call from any thread. A stop of the pipeline calls it.
    virtual void interrupt() {}

    virtual ~Writer() = default;
};

/// @brief the default time that a writer reopens while the Core refuses it because
/// another writer holds its control subject. The Core holds the subject of a writer
/// whose connection broke until it drops that connection.
inline constexpr x::telem::TimeSpan SUBJECT_WAIT = x::telem::MINUTE;

/// @brief a streak of writer opens that the Core refuses because another writer holds
/// the control subject (x::errors::SUBJECT_TAKEN). Not safe for concurrent use.
class SubjectRefusals {
    std::optional<std::chrono::steady_clock::time_point> since;

public:
    /// @brief records the result of an open. Any other result ends the streak.
    /// @returns true when err starts a new streak.
    bool record(const x::errors::Error &err) {
        if (!err.matches(x::errors::SUBJECT_TAKEN)) {
            this->since.reset();
            return false;
        }
        if (this->since) return false;
        this->since = std::chrono::steady_clock::now();
        return true;
    }

    /// @returns true while a streak is shorter than limit.
    [[nodiscard]] bool within(const x::telem::TimeSpan &limit) const {
        return this->since &&
               std::chrono::steady_clock::now() - *this->since < limit.chrono();
    }
};

/// @brief an interface for a factory that can be used to open writers. In
/// production, this is typically backed by the Synnax client.
class WriterFactory {
public:
    /// @brief opens the writer with the given configuration. If the writer cannot be
    /// opened, the method should return an error. After a transient error
    /// (synnax::errors::classify), the acquisition pipeline backs off and retries with
    /// no retry limit. If the Core refuses the writer because another writer holds its
    /// control subject (x::errors::SUBJECT_TAKEN), it retries until the pipeline's
    /// subject wait has passed since the first refusal. Any other error is permanent,
    /// and the pipeline exits.
    /// @param canceler ends an open that waits on the Core, which then returns
    /// x::errors::CANCELLED. Null leaves the open to synnax::Config::canceler.
    virtual std::pair<std::unique_ptr<Writer>, x::errors::Error> open_writer(
        const synnax::framer::WriterConfig &config,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) = 0;

    virtual ~WriterFactory() = default;
};

/// @brief an implementation of the pipeline::Writer interface that is backed
/// by a Synnax writer that writes data to a cluster.
class SynnaxWriter final : public pipeline::Writer {
    /// @brief the internal Synnax writer that this writer wraps.
    synnax::framer::Writer internal;
    synnax::control::Client control;
    /// @brief ends a read of the holders at cancel.
    std::shared_ptr<freighter::Canceler>
        canceler = std::make_shared<freighter::Canceler>();
    /// @brief CommitResult::unsaved of the last commit.
    bool last_unsaved = false;

public:
    SynnaxWriter(synnax::framer::Writer internal, synnax::control::Client control);

    /// @brief implements pipeline::Writer to write the frame to Synnax.
    [[nodiscard]] x::errors::Error write(const x::telem::Frame &fr) override;

    /// @brief implements pipeline::Writer to set authority.
    [[nodiscard]] x::errors::Error
    set_authority(const Authorities &authorities) override;

    /// @brief implements pipeline::Writer to set authority and read the holders.
    [[nodiscard]] std::
        pair<std::vector<x::control::State<synnax::channel::Key>>, x::errors::Error>
        confirm_authority(const Authorities &authorities) override;

    /// @brief implements pipeline::Writer to commit the writes to Synnax.
    [[nodiscard]] x::errors::Error commit() override;

    /// @brief implements pipeline::Writer to start a commit of the writes to Synnax.
    [[nodiscard]] x::errors::Error
    start_commit(const std::function<void()> &on_commit) override;

    /// @brief implements pipeline::Writer to report a full disk.
    [[nodiscard]] bool unsaved() const override { return this->last_unsaved; }

    /// @brief implements pipeline::Writer to close the writer.
    [[nodiscard]] x::errors::Error close() override;

    /// @brief implements pipeline::Writer to end the writer's stream.
    void cancel() override;

    /// @brief implements pipeline::Writer to wait for the end of the writer's stream.
    [[nodiscard]] bool wait() override;
};

/// @brief an implementation of the pipeline::WriterFactory interface that is
/// backed by an actual synnax client connected to a cluster.
class SynnaxWriterFactory final : public WriterFactory {
    /// @brief the Synnax client to use for opening writers.
    std::shared_ptr<synnax::Synnax> client;

public:
    explicit SynnaxWriterFactory(std::shared_ptr<synnax::Synnax> client);

    /// @brief implements pipeline::WriterFactory to open a Synnax writer.
    [[nodiscard]] std::pair<std::unique_ptr<pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &config,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override;
};

/// @brief A pipeline that reads from a source and writes it's data to Synnax. The
/// pipeline should be used as a utility for implementing a broader acquisition
/// task. It implements retry handling on connection loss and temporary hardware
/// errors. The pipeline forks a thread to repeatedly read from the source and write
/// to Synnax.
class Acquisition final : public Base {
    /// @brief a factory used to instantiate Synnax writers to write acquired data
    /// to. This is typically backed by a synnax client, but can be mocked.
    const std::shared_ptr<WriterFactory> factory;
    /// @brief the source that the acquisition pipeline reads from to push new frames
    /// to synnax.
    const std::shared_ptr<Source> source;
    /// @brief the configuration for the Synnax writer.
    synnax::framer::WriterConfig writer_config;
    /// @brief whether the writer fails to open when another writer controls one of
    /// its channels. Defaults to true, which is correct for hardware
    /// acquisition tasks where two tasks should never write to the same channels.
    /// Set to false for control-oriented tasks (e.g. Arc) where multiple writers
    /// may compete for the same channels at different authority levels and need
    /// to remain open to accept authority handoff.
    bool err_on_unauthorized;
    /// @brief how long the pipeline reopens a writer that the Core refuses because
    /// another writer holds its control subject. The Core holds the subject of a writer
    /// whose connection broke until it drops that connection.
    x::telem::TimeSpan subject_wait;
    /// @brief guards writer, so that a stop interrupts a write in progress.
    std::mutex writer_mu;
    /// @brief the open writer, or null while none is open.
    Writer *writer = nullptr;

    void run() override;

    void stopped_with_err(const x::errors::Error &err) override;

    void interrupt() override {
        this->source->interrupt();
        std::lock_guard lock(this->writer_mu);
        if (this->writer != nullptr) this->writer->interrupt();
    }

    /// @brief sets the writer that interrupt reaches.
    void set_writer(Writer *w) {
        std::lock_guard lock(this->writer_mu);
        this->writer = w;
    }

    /// @brief the state one run of the pipeline hands to the next when the Core was
    /// temporarily unavailable.
    struct Run {
        /// @brief the writer configuration, with the authorities last set.
        synnax::framer::WriterConfig config;
        /// @brief the frame read but not yet written.
        x::telem::Frame fr{0};
        /// @brief the authority changes read but not yet set.
        Authorities authorities;
        /// @brief true when a write of fr already failed.
        bool rewrite = false;
        /// @brief the temporary read error that came with fr. The run waits on the
        /// breaker after it writes fr, even when the write comes on a later writer.
        x::errors::Error read_err;
        /// @brief the refusals of the writer for its control subject since the last
        /// other open result.
        SubjectRefusals refusals;
    };

    /// @brief backs off after an open of the writer fails with err.
    /// @returns true if the pipeline should open the writer again.
    bool wait_to_reopen(Run &run, const x::errors::Error &err);

    /// @brief runs the pipeline until it stops. A run writes what run holds before
    /// it reads the source again, and leaves it in place when its write fails.
    /// @returns true when the Core was temporarily unavailable and the breaker allows
    /// another run.
    bool run_once(Run &run);

protected:
    void waiting(const x::errors::Error &err) override;

public:
    /// @brief construct an acquisition pipeline that opens writers on a Synnax
    /// database cluster.
    /// @param client the Synnax client to use for writing data.
    /// @param writer_config the configuration for the Synnax writer, which the pipeline
    /// opens when it starts.
    /// @param source the source to read data from. See the Source interface for
    /// more details on how to correctly implement a source.
    /// @param breaker_config the configuration for the breaker used to manage the
    /// acquisition thread lifecycle and retry requests on connection loss or
    /// temporary hardware errors.
    /// @param thread_name optional name for the pipeline thread (visible in debuggers).
    /// @param err_on_unauthorized whether the writer fails to open when another writer
    /// controls one of its channels. Defaults to true.
    /// @param subject_wait how long to reopen a writer that the Core refuses because
    /// another writer holds its control subject, from the first refusal. Past it, the
    /// pipeline stops with the refusal.
    Acquisition(
        std::shared_ptr<synnax::Synnax> client,
        synnax::framer::WriterConfig writer_config,
        std::shared_ptr<Source> source,
        const x::breaker::Config &breaker_config,
        std::string thread_name = "",
        bool err_on_unauthorized = true,
        x::telem::TimeSpan subject_wait = SUBJECT_WAIT
    );

    /// @brief construct an acquisition pipeline that opens writers using a writer
    /// factory.
    /// @param factory the writer factory to use for opening writers.
    /// @param writer_config the configuration for the Synnax writer, which the pipeline
    /// opens when it starts.
    /// @param source the source to read data from. See the Source interface for
    /// more details on how to correctly implement a source.
    /// @param breaker_config the configuration for the breaker used to manage the
    /// acquisition thread lifecycle and retry requests on connection loss or
    /// temporary hardware errors.
    /// @param thread_name optional name for the pipeline thread (visible in debuggers).
    /// @param err_on_unauthorized whether the writer fails to open when another writer
    /// controls one of its channels. Defaults to true.
    /// @param subject_wait how long to reopen a writer that the Core refuses because
    /// another writer holds its control subject, from the first refusal. Past it, the
    /// pipeline stops with the refusal.
    Acquisition(
        std::shared_ptr<WriterFactory> factory,
        synnax::framer::WriterConfig writer_config,
        std::shared_ptr<Source> source,
        const x::breaker::Config &breaker_config,
        std::string thread_name = "",
        bool err_on_unauthorized = true,
        x::telem::TimeSpan subject_wait = SUBJECT_WAIT
    );
};
}
