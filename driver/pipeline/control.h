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
#include <chrono>
#include <functional>
#include <memory>
#include <mutex>
#include <optional>
#include <utility>
#include <vector>

#include "client/cpp/channel/channel.h"
#include "client/cpp/framer/framer.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/breaker/breaker.h"

#include "driver/pipeline/base.h"

namespace synnax {
class Synnax;
}

namespace driver::pipeline {
/// @brief when the age of each command of one frame started: at the event that caused
/// it, or when it reached the Driver if that event is unknown.
struct ArrivalTimes {
    /// @brief the time of each channel that by_channel does not name.
    std::chrono::steady_clock::time_point at;
    /// @brief the time of each channel, when the commands of the frame can differ.
    std::vector<std::pair<synnax::channel::Key, std::chrono::steady_clock::time_point>>
        by_channel;

    /// @returns when the age of the command of channel started.
    [[nodiscard]] std::chrono::steady_clock::time_point
    of(const synnax::channel::Key channel) const {
        for (const auto &[key, time]: this->by_channel)
            if (key == channel) return time;
        return this->at;
    }

    /// @returns when the first age started.
    [[nodiscard]] std::chrono::steady_clock::time_point oldest() const {
        auto oldest = this->at;
        for (const auto &[_, time]: this->by_channel)
            oldest = std::min(oldest, time);
        return oldest;
    }
};

/// @brief a command that got older than the max command age before a write took it.
struct Drop {
    synnax::channel::Key channel = 0;
    /// @brief true if the command was too old when it reached the Driver.
    bool late = false;
};

/// @brief an object that writes data to a controller or other resource.
class Sink {
public:
    /// @brief called on the pipeline thread before each write() with the start of the
    /// age of its commands. A sink that holds commands after write() ages them from it.
    virtual void arrived(const ArrivalTimes &times) {}

    /// @brief writes the given frame to the sink, returning an error if one occurs. On
    /// an error that matches driver::errors::TEMPORARY_HARDWARE_ERROR, the pipeline
    /// backs off, until the breaker runs out of retries. With a max command age, it
    /// then writes one frame that holds the newest series of each channel, failed ones
    /// included. Without one, it goes on with the next frame and does not write the
    /// failed frame again. Any other error, or a temporary error once the breaker runs
    /// out, stops the pipeline.
    virtual x::errors::Error write(x::telem::Frame &frame) = 0;

    /// @brief called on the pipeline thread with the newest command of each channel
    /// that got older than the max command age before a write took it. The pipeline
    /// never writes these commands. When an earlier command of the channel could still
    /// act, the call comes after the write that took the earlier one.
    virtual void dropped(const std::vector<Drop> &drops) {}

    /// @brief called on the pipeline thread after a write that took the newest command
    /// of channels, whose earlier commands with another value waited with it. The
    /// pipeline never writes the earlier ones.
    virtual void skipped(const std::vector<synnax::channel::Key> &channels) {}

    /// @brief communicates an error encountered by the control pipeline that occurred
    /// during shut down or occurred during a commanded shutdown.
    ///
    /// After this method is called, the pipeline will NOT make any further calls to the
    /// source (read, stopped_with_err) until the pipeline is restarted.
    ///
    /// This method may be called even if stop() was called on the pipeline.
    virtual void stopped_with_err(const x::errors::Error &_) {}

    /// @brief called on the pipeline thread each time the streamer opens. Frames
    /// written to the Core after it is called reach write(), unless the streamer opens
    /// before its Core half, as the bypass streamer does after a transient Core error.
    virtual void opened() {}

    /// @brief called before each wait for the Core after err. A streamer that reopens
    /// its Core half on its own calls it from another thread.
    virtual void waiting_for_core(const x::errors::Error &err) {}

    /// @brief called from another thread each time a streamer that reopens its Core
    /// half on its own opens that half again.
    virtual void core_reopened() {}

    /// @brief called when the Core dropped commands because the pipeline fell behind.
    /// The dropped commands never reach write(). It can run on a thread other than the
    /// pipeline thread, so it must be thread safe.
    virtual void missed() {}

    virtual ~Sink() = default;
};

/// @brief a frame and when it reached the Driver.
struct Arrival {
    x::telem::Frame frame;
    std::chrono::steady_clock::time_point at;
};

/// @brief an interface that receives data (from Synnax during production, and from mock
/// objects during testing).
class Streamer {
public:
    /// @brief returns the next frame that already waits in the streamer, or nothing.
    /// Never blocks. A streamer with several sources can give a frame before one that
    /// arrived earlier. A streamer that cannot tell returns nothing, and read() then
    /// gives its frames.
    virtual std::optional<Arrival> poll() { return std::nullopt; }

    /// @brief blocks until the next frame of telemetry is available. An error ends
    /// the read loop, and the pipeline closes the streamer. The error of close() then
    /// sets whether the pipeline tries again, unless an error of the sink stopped it.
    virtual std::pair<x::telem::Frame, x::errors::Error> read() = 0;

    /// @brief closes the streamer, returning any error that occurred during normal
    /// operation. After a transient or interrupted error (synnax::errors::classify),
    /// the control pipeline backs off and retries with no retry limit, unless an error
    /// of the sink stopped it. Any other error is permanent, and the pipeline exits.
    virtual x::errors::Error close() = 0;

    /// @brief signals the streamer that the caller is done sending requests, and that
    /// it should begin the streamer shutdown process. This mechanism should be thread
    /// safe when concurrently used with read(). When close_send() is called, read()
    /// should return as soon as possible.
    virtual void close_send() = 0;

    /// @brief replaces the channels that the streamer streams. Safe to call while
    /// read() runs, but not with close(), close_send(), or itself. A streamer that
    /// fails to set them returns the error, and its next read() fails too.
    virtual x::errors::Error
    set_channels(const std::vector<synnax::channel::Key> &channels) = 0;

    /// @brief sets the callback of a streamer that reopens its Core half on its own.
    /// The streamer calls it from its own thread with each error it waits on, and with
    /// nil each time the Core half opens again.
    virtual void
    watch_core(const std::function<void(const x::errors::Error &)> &on_change) {}

    virtual ~Streamer() = default;
};

/// @brief an interface for a factory that can be used to open streamers. In production,
/// this is typically backed by a Synnax client.
class StreamerFactory {
public:
    /// @brief opens a streamer with the given configuration, returning the streamer and
    /// an error if one occurs. After a transient or interrupted error
    /// (synnax::errors::classify), the control pipeline backs off and retries with no
    /// retry limit. Any other error is permanent, and the pipeline exits.
    /// @param canceler ends an open that waits on the Core, which then returns
    /// x::errors::CANCELLED. Null leaves the open to synnax::Config::canceler.
    virtual std::pair<std::unique_ptr<Streamer>, x::errors::Error> open_streamer(
        synnax::framer::StreamerConfig config,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) = 0;

    virtual ~StreamerFactory() = default;
};

/// @brief an implementation of the pipeline::Streamer interface that is backed by a
/// Synnax streamer that receives data from a Core.
class SynnaxStreamer final : public Streamer {
    /// @brief the wrapped Synnax streamer.
    synnax::framer::Streamer internal;

public:
    /// @brief constructs a new Synnax streamer that wraps the given internal streamer.
    explicit SynnaxStreamer(synnax::framer::Streamer internal);

    /// @brief implements pipeline::Streamer to read the next frame from the streamer.
    std::pair<x::telem::Frame, x::errors::Error> read() override;

    /// @brief implements pipeline::Streamer to close the streamer.
    x::errors::Error close() override;

    /// @brief implements pipeline::Streamer to stop sending requests to the streamer.
    void close_send() override;

    /// @brief implements pipeline::Streamer to set the channels of the streamer.
    x::errors::Error
    set_channels(const std::vector<synnax::channel::Key> &channels) override;
};

/// @brief an implementation of the pipeline::StreamerFactory interface that is backed
/// by an actual Synnax client connected to a Core.
class SynnaxStreamerFactory final : public StreamerFactory {
    /// @brief the Synnax client to use for opening streamers.
    const std::shared_ptr<synnax::Synnax> client;

public:
    /// @brief constructs a new Synnax streamer factory that uses the given Synnax
    /// client.
    explicit SynnaxStreamerFactory(const std::shared_ptr<synnax::Synnax> &client);

    /// @brief implements pipeline::StreamerFactory to open a Synnax streamer.
    std::pair<std::unique_ptr<Streamer>, x::errors::Error> open_streamer(
        synnax::framer::StreamerConfig config,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override;
};

/// @brief A pipeline that reads incoming data over the network and writes to a sink.
/// The pipeline should be used as a utility for implementing a broader control task. It
/// implements retry handling on connection loss and handles temporary hardware errors.
/// The pipeline forks a thread to repeatedly read from the streamer and write to the
/// sink.
class Control final : public Base {
    /// @brief opens the streamers that read commands.
    std::shared_ptr<StreamerFactory> factory;
    /// @brief the configuration for the Synnax streamer.
    synnax::framer::StreamerConfig config;
    /// @brief the sink that the control pipeline will write frames to.
    std::shared_ptr<Sink> sink;
    /// @brief protects streamer, canceler, and config.channels, which a stop or
    /// set_channels reads from another thread.
    std::mutex streamer_mu;
    /// @brief the current open streamer reading data from the network.
    std::unique_ptr<Streamer> streamer = nullptr;
    /// @brief ends the open streamer, or the open in progress. Guarded by streamer_mu.
    std::shared_ptr<freighter::Canceler> canceler;
    /// @brief the longest time that a command waits for the sink, or zero for no limit.
    x::telem::TimeSpan max_command_age;
    /// @brief the clock that the ages of commands use.
    std::function<std::chrono::steady_clock::time_point()> now;

    /// @brief runs the pipeline until it stops.
    /// @returns true when the Core was temporarily unavailable and the breaker allows
    /// another run.
    bool run_once();

    /// @brief ends the open streamer, with no wait for the Core.
    void interrupt() override;

public:
    /// @brief constructs a new control pipeline that opens streamers on a Synnax Core.
    /// @param client the Synnax client to use for opening streamers.
    /// @param streamer_config the configuration for the Synnax streamer.
    /// @param sink the sink that receives the frames.
    /// @param breaker_config the configuration for the breaker used to manage the
    /// control thread lifecycle and retry requests on connection loss or temporary
    /// hardware errors.
    /// @param thread_name optional name for the pipeline thread (visible in debuggers).
    /// @param max_command_age the longest time from the arrival of a command to its
    /// write. The pipeline drops an older one and reports it to Sink::dropped(). Zero
    /// sets no limit, so that the sink gets each frame in order, however late.
    /// @param now the clock that measures the age of each command from its arrival.
    Control(
        const std::shared_ptr<synnax::Synnax> &client,
        const synnax::framer::StreamerConfig &streamer_config,
        const std::shared_ptr<Sink> &sink,
        const x::breaker::Config &breaker_config,
        std::string thread_name = "",
        x::telem::TimeSpan max_command_age = x::telem::TimeSpan::ZERO(),
        std::function<std::chrono::steady_clock::time_point()> now =
            std::chrono::steady_clock::now
    );

    /// @brief constructs a new control pipeline that opens streamers using the given
    /// streamer factory.
    /// @param streamer_factory the streamer factory to use for opening streamers.
    /// @param streamer_config the configuration for opening the streamer.
    /// @param sink the sink that receives the frames.
    /// @param breaker_config the configuration for the breaker used to manage the
    /// control thread lifecycle and retry requests on connection loss or temporary
    /// hardware errors.
    /// @param thread_name optional name for the pipeline thread (visible in debuggers).
    /// @param max_command_age the longest time from the arrival of a command to its
    /// write. The pipeline drops an older one and reports it to Sink::dropped(). Zero
    /// sets no limit, so that the sink gets each frame in order, however late.
    /// @param now the clock that measures the age of each command from its arrival.
    Control(
        std::shared_ptr<StreamerFactory> streamer_factory,
        synnax::framer::StreamerConfig streamer_config,
        std::shared_ptr<Sink> sink,
        const x::breaker::Config &breaker_config,
        std::string thread_name = "",
        x::telem::TimeSpan max_command_age = x::telem::TimeSpan::ZERO(),
        std::function<std::chrono::steady_clock::time_point()> now =
            std::chrono::steady_clock::now
    );

    /// @brief sets the channels that the streamer streams, on the open streamer and
    /// on each later open. Safe to call from any thread.
    /// @returns the error of an open streamer that rejects the channels. The pipeline
    /// then keeps the channels it had.
    [[nodiscard]] x::errors::Error
    set_channels(const std::vector<synnax::channel::Key> &channels);

    void run() override;

    void stopped_with_err(const x::errors::Error &err) override;

protected:
    void waiting(const x::errors::Error &err) override;
};
}
