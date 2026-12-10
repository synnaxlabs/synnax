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
#include <cstdlib>
#include <memory>
#include <mutex>
#include <string>
#include <utility>
#include <vector>

#include "x/cpp/telem/time_span.h"

#include "driver/common/read_task.h"
#include "driver/ni/daqmx/sugared.h"

namespace driver::ni::hardware {
struct Hardware {
    virtual ~Hardware() = default;

    /// @brief starts the task.
    [[nodiscard]] virtual x::errors::Error start() = 0;

    /// @brief stops the task.
    [[nodiscard]] virtual x::errors::Error stop() = 0;

    /// @brief ends a read or write that runs on another thread, which then returns an
    /// error. Safe to call from any thread. Call stop() before the next start().
    [[nodiscard]] virtual x::errors::Error abort() = 0;
};

struct ReadResult : common::ReadResult {
    int64 skew = 0;
};

/// @brief a thin shim on top of NI-DAQmx that allows us to use different read
/// interfaces for analog and digital tasks. It also allows us to mock the hardware
/// during testing.
template<typename T>
struct Reader : virtual Hardware {
    /// @brief reads data from the hardware.
    /// @param samples_per_channel the number of samples to read per channel.
    /// @param data the buffer to read data into.
    /// @returns the error and warning of the read, and the skew of its samples.
    [[nodiscard]] virtual ReadResult
    read(size_t samples_per_channel, std::vector<T> &data) = 0;
};

/// @brief Writer interface for hardware that supports writing data.
/// @tparam T The data type to write (uint8_t for digital, double for analog)
template<typename T>
struct Writer : virtual Hardware {
    /// @brief writes data to the hardware.
    /// @param data vector of values to write to the hardware
    /// @return error if the write operation failed
    [[nodiscard]] virtual x::errors::Error write(const std::vector<T> &data) = 0;

    /// @brief waits for the next tick of the task's sample clock, which applies the
    /// values of the last write to the outputs.
    /// @param timeout the longest time to wait.
    /// @returns whether the task missed a tick before this one, and the error of the
    /// wait. A late wait can return before the tick that applies the last write.
    [[nodiscard]] virtual std::pair<bool, x::errors::Error>
    wait(x::telem::TimeSpan timeout) = 0;
};

/// @brief one DAQmx task of a Synnax task that runs as several DAQmx tasks.
template<typename H>
struct Part {
    /// @brief the hardware of the DAQmx task.
    std::unique_ptr<H> hw;
    /// @brief the position in the Synnax task of each channel of the DAQmx task.
    std::vector<std::size_t> positions;
};

/// @brief runs several DAQmx tasks as one. Use it only for tasks that share no
/// hardware clock, since it starts, reads, and writes the parts one after another.
template<typename H>
struct Split : virtual Hardware {
    /// @brief the DAQmx tasks, in start order.
    std::vector<Part<H>> parts;

    x::errors::Error start() override {
        for (const auto &part: this->parts)
            if (const auto err = part.hw->start()) return err;
        return x::errors::NIL;
    }

    x::errors::Error stop() override {
        auto err = x::errors::NIL;
        for (const auto &part: this->parts)
            if (const auto part_err = part.hw->stop(); !err) err = part_err;
        return err;
    }

    x::errors::Error abort() override {
        auto err = x::errors::NIL;
        for (const auto &part: this->parts)
            if (const auto part_err = part.hw->abort(); !err) err = part_err;
        return err;
    }
};

/// @brief reads from several DAQmx tasks into the channel layout of one.
template<typename T>
class SplitReader final : public Split<Reader<T>>, public Reader<T> {
    std::vector<T> part_buf;

public:
    ReadResult read(const size_t samples_per_channel, std::vector<T> &data) override {
        ReadResult res;
        const auto n = samples_per_channel;
        for (const auto &part: this->parts) {
            this->part_buf.resize(part.positions.size() * n);
            const auto part_res = part.hw->read(n, this->part_buf);
            if (part_res.error) return part_res;
            if (std::abs(part_res.skew) > std::abs(res.skew)) res.skew = part_res.skew;
            for (std::size_t i = 0; i < part.positions.size(); i++)
                std::copy_n(
                    this->part_buf.begin() + static_cast<std::ptrdiff_t>(i * n),
                    n,
                    data.begin() + static_cast<std::ptrdiff_t>(part.positions[i] * n)
                );
        }
        return res;
    }
};

/// @brief writes the values of one write to several DAQmx tasks, in part order.
template<typename T>
class SplitWriter final : public Split<Writer<T>>, public Writer<T> {
    std::vector<T> part_buf;

public:
    x::errors::Error write(const std::vector<T> &data) override {
        for (const auto &part: this->parts) {
            this->part_buf.resize(part.positions.size());
            for (std::size_t i = 0; i < part.positions.size(); i++)
                this->part_buf[i] = data[part.positions[i]];
            if (const auto err = part.hw->write(this->part_buf)) return err;
        }
        return x::errors::NIL;
    }

    /// @brief fails at once. A clocked task runs as one DAQmx task, so it never
    /// splits.
    std::pair<bool, x::errors::Error> wait(x::telem::TimeSpan) override {
        return {
            false,
            x::errors::Error(
                x::errors::INTERNAL,
                "a task that runs as several DAQmx tasks has no sample clock"
            )
        };
    }
};

namespace daqmx {
/// @brief debug probe: records a labeled event in the probe window.
void probe_mark(const std::string &label);
/// @brief debug probe: microseconds since the last wait returned.
long long probe_since_wait_us();
/// @brief debug probe: logs the last calls.
void probe_flush(const std::string &why);
/// @brief Base NI-DAQmx hardware implementation that manages task lifecycle
struct Base : virtual Hardware {
protected:
    /// @brief the handle for the task.
    TaskHandle task_handle;
    /// @brief the NI-DAQmx API.
    std::shared_ptr<ni::daqmx::SugaredAPI> dmx;
    /// @brief a flag to indicate if the task is running.
    std::atomic<bool> running = false;

    Base(TaskHandle task_handle, std::shared_ptr<ni::daqmx::SugaredAPI> dmx);

    /// @brief implements Writer::wait for the writers.
    std::pair<bool, x::errors::Error> wait_for_clock(x::telem::TimeSpan timeout);

public:
    ~Base() override;

    /// @brief implements Hardware to start the NI-DAQmx task.
    x::errors::Error start() override;

    /// @brief implements Hardware to stop the NI-DAQmx task.
    x::errors::Error stop() override;

    /// @brief aborts the NI-DAQmx task. A blocked read returns at once.
    x::errors::Error abort() override;
};

/// @brief Implementation of digital output writing using NI-DAQmx
struct DigitalWriter final : Base, Writer<uint8_t> {
    /// @brief Constructs a new digital writer
    /// @param dmx The NI-DAQmx API interface
    /// @param task_handle Handle to the NI-DAQmx task
    DigitalWriter(
        const std::shared_ptr<ni::daqmx::SugaredAPI> &dmx,
        TaskHandle task_handle
    );
    x::errors::Error write(const std::vector<uint8_t> &data) override;
    std::pair<bool, x::errors::Error> wait(x::telem::TimeSpan timeout) override {
        return this->wait_for_clock(timeout);
    }
};

/// @brief Implementation of analog output writing using NI-DAQmx
struct AnalogWriter final : Base, Writer<double> {
    /// @brief Constructs a new analog writer
    /// @param dmx The NI-DAQmx API interface
    /// @param task_handle Handle to the NI-DAQmx task
    AnalogWriter(
        const std::shared_ptr<ni::daqmx::SugaredAPI> &dmx,
        TaskHandle task_handle
    );
    x::errors::Error write(const std::vector<double> &data) override;
    std::pair<bool, x::errors::Error> wait(x::telem::TimeSpan timeout) override {
        return this->wait_for_clock(timeout);
    }
};

/// @brief a hardware interface for digital tasks.
struct DigitalReader final : Base, Reader<uint8_t> {
    DigitalReader(
        const std::shared_ptr<ni::daqmx::SugaredAPI> &dmx,
        TaskHandle task_handle
    );
    ReadResult
    read(size_t samples_per_channel, std::vector<unsigned char> &data) override;
};

/// @brief Base class for readers that track sample acquisition skew
template<typename T>
struct SkewTrackingReader : Base, Reader<T> {
protected:
    /// @brief the total number of samples requested by calls to read() from
    /// the user.
    size_t total_samples_requested = 0;
    /// @brief the total number of samples actually acquired from the hardware
    /// by NI-DAQmx.
    uInt64 total_samples_acquired = 0;

    SkewTrackingReader(
        const std::shared_ptr<ni::daqmx::SugaredAPI> &dmx,
        TaskHandle task_handle
    ):
        Base(task_handle, dmx) {}

    /// @brief Updates the skew between requested and acquired samples
    /// @param n_requested Number of samples requested in this read
    /// @return The current skew (acquired - requested)
    int64 update_skew(const size_t &n_requested);

public:
    x::errors::Error start() override;
};

/// @brief a hardware interface for analog tasks.
struct AnalogReader final : SkewTrackingReader<double> {
    AnalogReader(
        const std::shared_ptr<ni::daqmx::SugaredAPI> &dmx,
        TaskHandle task_handle
    );
    ReadResult read(size_t samples_per_channel, std::vector<double> &data) override;
};

/// @brief a hardware interface for counter input tasks.
struct CounterReader final : SkewTrackingReader<double> {
    CounterReader(
        const std::shared_ptr<ni::daqmx::SugaredAPI> &dmx,
        TaskHandle task_handle
    );
    ReadResult read(size_t samples_per_channel, std::vector<double> &data) override;
};
}

namespace mock {
/// @brief Base mock implementation for testing hardware interfaces
struct Base : virtual Hardware {
    /// @brief Errors to return from start() calls in sequence
    std::vector<x::errors::Error> start_errors;
    /// @brief Errors to return from stop() calls in sequence
    std::vector<x::errors::Error> stop_errors;
    /// @brief Number of times start() was called
    size_t start_call_count;
    /// @brief Number of times stop() was called
    size_t stop_call_count;
    /// @brief Number of times abort() was called
    std::atomic<size_t> abort_call_count = 0;

protected:
    explicit Base(
        const std::vector<x::errors::Error> &start_errors = {x::errors::NIL},
        const std::vector<x::errors::Error> &stop_errors = {x::errors::NIL}
    );

    /// @brief waits until abort() is called, or until the timeout.
    void wait_for_abort(std::chrono::nanoseconds timeout);

public:
    x::errors::Error start() override;
    x::errors::Error stop() override;
    x::errors::Error abort() override;

    /// @brief waits until a read waits for abort(), or until the timeout.
    /// @returns true if a read waits for abort().
    bool wait_until_blocked(std::chrono::nanoseconds timeout);

private:
    std::mutex mu;
    std::condition_variable cv;
    bool blocked = false;
};

/// @brief Mock implementation of Reader interface for testing
/// @tparam T The data type to read (uint8_t for digital, double for analog)
template<typename T>
class Reader final : public Base, public hardware::Reader<T> {
public:
    /// @brief Predefined responses for read() calls: {data, error, skew}
    struct ReadResponse {
        std::vector<T> data;
        x::errors::Error error = x::errors::NIL;
        int64 skew = 0;
        /// @brief whether the read waits up to five seconds for abort() before it
        /// returns, as an NI-DAQmx read waits for samples that never arrive.
        bool waits_for_abort = false;
    };

    std::vector<ReadResponse> read_responses;
    /// @brief Number of times read() was called
    size_t read_call_count;

    /// @brief Constructs a new mock reader
    /// @param start_errors Sequence of errors to return from start()
    /// @param stop_errors Sequence of errors to return from stop()
    /// @param read_responses Sequence of data and errors to return from read()
    explicit Reader(
        const std::vector<x::errors::Error> &start_errors = {x::errors::NIL},
        const std::vector<x::errors::Error> &stop_errors = {x::errors::NIL},
        std::vector<ReadResponse> read_responses = {{.data = {0.5}}}
    );

    ReadResult read(size_t samples_per_channel, std::vector<T> &data) override;
};

/// @brief forwards to a shared mock reader so tests that build hardware on every
/// start keep one scripted mock across runs.
template<typename T>
class SharedReader final : public hardware::Reader<T> {
    std::shared_ptr<hardware::Reader<T>> wrapped;

public:
    explicit SharedReader(std::shared_ptr<hardware::Reader<T>> wrapped):
        wrapped(std::move(wrapped)) {}

    x::errors::Error start() override { return this->wrapped->start(); }
    x::errors::Error stop() override { return this->wrapped->stop(); }
    x::errors::Error abort() override { return this->wrapped->abort(); }
    ReadResult read(size_t samples_per_channel, std::vector<T> &data) override {
        return this->wrapped->read(samples_per_channel, data);
    }
};

/// @brief forwards to a shared mock writer so tests that build hardware on every
/// start keep one scripted mock across runs.
template<typename T>
class SharedWriter final : public hardware::Writer<T> {
    std::shared_ptr<hardware::Writer<T>> wrapped;

public:
    explicit SharedWriter(std::shared_ptr<hardware::Writer<T>> wrapped):
        wrapped(std::move(wrapped)) {}

    x::errors::Error start() override { return this->wrapped->start(); }
    x::errors::Error stop() override { return this->wrapped->stop(); }
    x::errors::Error abort() override { return this->wrapped->abort(); }
    x::errors::Error write(const std::vector<T> &data) override {
        return this->wrapped->write(data);
    }
    std::pair<bool, x::errors::Error> wait(x::telem::TimeSpan timeout) override {
        return this->wrapped->wait(timeout);
    }
};

/// @brief Mock implementation of Writer interface for testing
/// @tparam T The data type to write (uint8_t for digital, double for analog)
template<typename T>
class Writer final : public Base, public hardware::Writer<T> {
public:
    /// @brief a scripted response of a wait() call.
    struct WaitResponse {
        /// @brief whether the wait reports a missed tick.
        bool late = false;
        x::errors::Error error = x::errors::NIL;
        /// @brief whether the wait blocks up to five seconds for tick(), as a wait for
        /// a tick of the sample clock.
        bool blocks = false;
    };

    /// @brief Errors to return from write() calls in sequence
    std::vector<x::errors::Error> write_responses;
    /// @brief Number of times write() was called
    std::atomic<size_t> write_call_count;
    /// @brief Storage for data written through this mock
    std::shared_ptr<std::vector<std::vector<T>>> written_data;
    /// @brief the responses of wait() calls in sequence. The last one repeats.
    std::vector<WaitResponse> wait_responses = {{}};
    /// @brief the number of wait() calls that returned.
    std::atomic<size_t> wait_call_count = 0;

    /// @brief Constructs a new mock writer
    /// @param written_data Shared pointer to store written data
    /// @param start_errors Sequence of errors to return from start()
    /// @param stop_errors Sequence of errors to return from stop()
    /// @param write_responses Sequence of errors to return from write()
    explicit Writer(
        std::shared_ptr<std::vector<std::vector<T>>> written_data =
            std::make_shared<std::vector<std::vector<T>>>(),
        const std::vector<x::errors::Error> &start_errors = {x::errors::NIL},
        const std::vector<x::errors::Error> &stop_errors = {x::errors::NIL},
        std::vector<x::errors::Error> write_responses = {x::errors::NIL}
    );

    x::errors::Error write(const std::vector<T> &data) override;

    std::pair<bool, x::errors::Error> wait(x::telem::TimeSpan timeout) override;

    /// @brief ends the wait() that blocks, as a tick of the sample clock does.
    void tick();

    /// @brief waits until a wait() blocks, or until the timeout.
    /// @returns true if a wait() blocks.
    bool wait_until_waiting(std::chrono::nanoseconds timeout);

    std::shared_ptr<std::vector<std::vector<T>>> get_written_data() const {
        return written_data;
    }

private:
    std::mutex tick_mu;
    std::condition_variable tick_cv;
    std::size_t ticks = 0;
    bool waiting = false;
};
}
}
