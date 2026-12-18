// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <atomic>
#include <chrono>
#include <condition_variable>
#include <cstdint>
#include <future>
#include <memory>
#include <mutex>
#include <optional>
#include <set>
#include <stdexcept>
#include <vector>

#ifdef _MSC_VER
#include <intrin.h>
#endif

#include "absl/log/globals.h"
#include "gtest/gtest.h"

#include "client/cpp/errors/errors.h"
#include "client/cpp/testutil/pipe.h"
#include "client/cpp/testutil/testutil.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/sync/list.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/errors/errors.h"
#include "driver/pipeline/acquisition.h"
#include "driver/pipeline/testutil/pipeline.h"

namespace driver::pipeline {
class MockSource final : public Source {
public:
    x::telem::Timestamp start_ts;
    x::errors::Error stopped_err = x::errors::NIL;
    x::errors::Error read_err = x::errors::NIL;
    std::atomic<size_t> writer_opens{0};
    std::atomic<size_t> stops{0};

    explicit MockSource(
        const x::telem::Timestamp start_ts,
        const x::errors::Error &read_err = x::errors::NIL
    ):
        start_ts(start_ts), read_err(read_err) {}

    x::errors::Error read(
        x::breaker::Breaker &breaker,
        x::telem::Frame &fr,
        Authorities &authorities
    ) override {
        if (read_err != x::errors::NIL) return read_err;
        std::this_thread::sleep_for(std::chrono::microseconds(100));
        fr.emplace(1, x::telem::Series(start_ts));
        return x::errors::NIL;
    }

    void stopped_with_err(const x::errors::Error &err) override {
        this->stopped_err = err;
        this->stops.fetch_add(1);
    }

    void writer_opened() override { this->writer_opens.fetch_add(1); }

    std::mutex waits_mu;
    std::vector<x::errors::Error> waits;

    void waiting_for_core(const x::errors::Error &err) override {
        std::lock_guard lock(this->waits_mu);
        this->waits.push_back(err);
    }
};

/// @brief a source that fails or returns empty frames per a script, then returns a
/// frame on every read.
class ScriptedSource final : public Source {
    /// @brief the result of each scripted read, in order.
    std::vector<x::errors::Error> script;
    /// @brief the number of reads so far.
    size_t reads = 0;

public:
    /// @brief the error the pipeline stopped with, or nil.
    x::errors::Error stopped_err = x::errors::NIL;

    /// @param script one entry per read, in order. A nil entry reads an empty frame.
    explicit ScriptedSource(std::vector<x::errors::Error> script):
        script(std::move(script)) {}

    x::errors::Error
    read(x::breaker::Breaker &, x::telem::Frame &fr, Authorities &) override {
        if (this->reads < this->script.size()) return this->script[this->reads++];
        fr.emplace(1, x::telem::Series(x::telem::Timestamp::now()));
        return x::errors::NIL;
    }

    void stopped_with_err(const x::errors::Error &err) override {
        this->stopped_err = err;
    }
};

const auto TEMPORARY = x::errors::Error(errors::TEMPORARY_HARDWARE_ERROR);

x::breaker::Config fast_breaker(const int max_retries) {
    return x::breaker::Config{
        .name = "pipeline",
        .base_interval = x::telem::MICROSECOND * 10,
        .max_retries = max_retries,
        .scale = 0,
    };
}

/// @brief returns an address in the caller's stack frame. Calls from the same stack
/// depth return the same address.
std::uintptr_t stack_address() {
#ifdef _MSC_VER
    return reinterpret_cast<std::uintptr_t>(_AddressOfReturnAddress());
#else
    return reinterpret_cast<std::uintptr_t>(__builtin_frame_address(0));
#endif
}

/// @brief a writer factory that fails each open or each close until an outage ends.
class OutageWriterFactory final : public WriterFactory {
    /// @brief whether the outage fails opens instead of closes.
    const bool on_open;
    /// @brief the number of retries left in the outage.
    size_t remaining;

public:
    /// @brief the frames written after the outage.
    const std::shared_ptr<x::sync::List<x::telem::Frame>>
        writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    /// @brief the lowest stack address of an open.
    std::uintptr_t stack_min = UINTPTR_MAX;
    /// @brief the highest stack address of an open.
    std::uintptr_t stack_max = 0;

    /// @param on_open whether the outage fails opens instead of closes.
    /// @param retries the number of retries the outage lasts.
    OutageWriterFactory(const bool on_open, const size_t retries):
        on_open(on_open), remaining(retries) {}

    std::pair<std::unique_ptr<Writer>, x::errors::Error> open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        const auto address = stack_address();
        this->stack_min = std::min(this->stack_min, address);
        this->stack_max = std::max(this->stack_max, address);
        if (this->remaining == 0)
            return {std::make_unique<testutil::Writer>(this->writes), x::errors::NIL};
        this->remaining--;
        if (this->on_open) return {nullptr, freighter::UNREACHABLE};
        return {
            std::make_unique<testutil::Writer>(this->writes, freighter::UNREACHABLE, 0),
            x::errors::NIL
        };
    }
};

/// @brief expects the pipeline to write a frame after an outage, and to open the
/// writer at the same stack depth on each retry.
void expect_writes_after_long_outage(const bool on_open) {
    absl::SetMinLogLevel(absl::LogSeverityAtLeast::kInfinity);
    x::defer::defer restore([] {
        absl::SetMinLogLevel(absl::LogSeverityAtLeast::kInfo);
    });
    const auto factory = std::make_shared<OutageWriterFactory>(on_open, 1'000);
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig(),
        std::make_shared<ScriptedSource>(std::vector<x::errors::Error>{}),
        // Windows can round any nonzero wait up to a timer tick.
        x::breaker::Config{
            .name = "pipeline",
            .base_interval = x::telem::TimeSpan::ZERO(),
            .max_retries = x::breaker::RETRY_INFINITELY,
        }
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        factory->writes->size(),
        1,
        std::chrono::seconds(30),
        std::chrono::milliseconds(1)
    );
    ASSERT_TRUE(pipeline.stop());
    ASSERT_EQ(factory->stack_min, factory->stack_max);
}

/// @brief creates an acquisition pipeline that writes from source through factory with
/// the default writer and breaker configs.
Acquisition create_acquisition(
    const std::shared_ptr<WriterFactory> &factory,
    const std::shared_ptr<Source> &source
) {
    return Acquisition(
        factory,
        synnax::framer::WriterConfig(),
        source,
        x::breaker::Config()
    );
}

/// @brief it should retry opening the writer through a long outage.
TEST(AcquisitionPipeline, RetriesWriterOpenThroughLongOutage) {
    expect_writes_after_long_outage(true);
}

/// @brief it should retry closing the writer through a long outage.
TEST(AcquisitionPipeline, RetriesWriterCloseThroughLongOutage) {
    expect_writes_after_long_outage(false);
}

/// @brief it should correctly retry opening the writer when an unreachable error
/// occurs.
TEST(AcquisitionPipeline, RetriesWriterOpenOnUnreachable) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto mock_factory = std::make_shared<testutil::WriterFactory>(
        writes,
        std::vector{freighter::UNREACHABLE, freighter::UNREACHABLE, x::errors::NIL}
    );
    const auto source = std::make_shared<MockSource>(x::telem::Timestamp::now());
    auto pipeline = Acquisition(
        mock_factory,
        synnax::framer::WriterConfig(),
        source,
        x::breaker::Config{
            .name = "pipeline",
            .base_interval = x::telem::MICROSECOND * 10,
            .max_retries = 3,
            .scale = 0,
        }
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_GE(writes->size(), 1);
    ASSERT_TRUE(pipeline.stop());
}

/// @brief it should not retry when a non-unreachable error occurs.
TEST(AcquisitionPipeline, DoesNotRetryWriterOpenOnUnauthorized) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto mock_factory = std::make_shared<testutil::WriterFactory>(
        writes,
        std::vector{x::errors::Error(x::errors::UNAUTHORIZED), x::errors::NIL}
    );
    const auto source = std::make_shared<MockSource>(x::telem::Timestamp::now());
    auto pipeline = Acquisition(
        mock_factory,
        synnax::framer::WriterConfig(),
        source,
        x::breaker::Config{
            .base_interval = x::telem::MICROSECOND * 10,
            .max_retries = 3,
            .scale = 0,
        }
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_TRUE(!pipeline.running());
    pipeline.stop();
    ASSERT_EQ(writes->size(), 0);
    ASSERT_EQ(source->writer_opens.load(), 0);
}

/// @brief it should retry opening the writer when write returns false and the
/// error is unreachable.
TEST(AcquisitionPipeline, ReopensWriterOnUnreachableWrite) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto mock_factory = std::make_shared<testutil::WriterFactory>(
        writes,
        std::vector<x::errors::Error>{},
        std::vector{freighter::UNREACHABLE},
        std::vector{1}
    );
    const auto source = std::make_shared<MockSource>(x::telem::Timestamp::now());
    auto pipeline = Acquisition(
        mock_factory,
        synnax::framer::WriterConfig(),
        source,
        x::breaker::Config{
            .base_interval = x::telem::MICROSECOND * 10,
            .max_retries = 1,
            .scale = 0,
        }
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_GE(writes->size(), 3);
    ASSERT_TRUE(pipeline.stop());
    ASSERT_EQ(mock_factory->writer_opens.load(std::memory_order_acquire), 2);
}

/// @brief a source that numbers its frames from 0 and sends an authority change with
/// the first one.
class CountingSource final : public Source {
    uint64_t reads = 0;
    Authorities first;

public:
    explicit CountingSource(Authorities first = {.authorities = {42}}):
        first(std::move(first)) {}

    x::errors::Error read(
        x::breaker::Breaker &,
        x::telem::Frame &fr,
        Authorities &authorities
    ) override {
        std::this_thread::sleep_for(std::chrono::microseconds(100));
        if (this->reads == 0) authorities = this->first;
        fr.emplace(1, x::telem::Series(this->reads++));
        return x::errors::NIL;
    }
};

/// @brief it should open a reopened writer with the authorities the pipeline last set,
/// not the ones it started with.
TEST(AcquisitionPipeline, ReopensWriterWithLastSetAuthorities) {
    const auto factory = std::make_shared<testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::vector<x::errors::Error>{},
        std::vector{freighter::UNREACHABLE},
        std::vector{1}
    );
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig{.channels = {1, 2}, .authorities = {100}},
        std::make_shared<CountingSource>(
            Authorities{.keys = {2}, .authorities = {200}}
        ),
        fast_breaker(1)
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_GE(factory->writes->size(), 2);
    ASSERT_TRUE(pipeline.stop());
    ASSERT_EQ(factory->writer_opens.load(std::memory_order_acquire), 2);
    EXPECT_EQ(
        factory->config.authorities,
        (std::vector<x::control::Authority>{100, 200})
    );
}

/// @brief it should open the writer with its configured authorities again after a
/// restart.
TEST(AcquisitionPipeline, RestartOpensWriterWithConfiguredAuthorities) {
    const auto factory = std::make_shared<testutil::WriterFactory>();
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig{.channels = {1}, .authorities = {100}},
        std::make_shared<CountingSource>(),
        fast_breaker(1)
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_GE(factory->writes->size(), 1);
    ASSERT_TRUE(pipeline.stop());
    ASSERT_TRUE(pipeline.start());
    ASSERT_EVENTUALLY_EQ(factory->writer_opens.load(std::memory_order_acquire), 2);
    ASSERT_TRUE(pipeline.stop());
    EXPECT_EQ(factory->config.authorities, std::vector<x::control::Authority>{100});
}

/// @brief it should write a frame whose write failed to the reopened writer, so an
/// outage the pipeline finds on a write loses no data.
TEST(AcquisitionPipeline, WritesFailedFrameToReopenedWriter) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto factory = std::make_shared<testutil::WriterFactory>(
        writes,
        std::vector<x::errors::Error>{},
        std::vector{freighter::UNREACHABLE},
        std::vector{1}
    );
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig(),
        std::make_shared<CountingSource>(),
        fast_breaker(1)
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_GE(writes->size(), 3);
    ASSERT_TRUE(pipeline.stop());
    ASSERT_EQ(factory->writer_opens.load(std::memory_order_acquire), 2);
    const auto written = writes->snapshot();
    for (size_t i = 0; i < 3; i++)
        EXPECT_EQ(written[i].at<uint64_t>(1, 0), i);
}

/// @brief a failed write may hold two independent clocks even when each adjacent
/// frame holds only one. The reopened writer must get each sample and its stamp once.
TEST(AcquisitionPipeline, RetriesBothClocksBetweenSingleClockFrames) {
    using x::telem::Frame;
    using x::telem::Series;
    using x::telem::Timestamp;

    const auto stamp = [](const int ms) {
        return Timestamp(x::telem::MILLISECOND * ms);
    };
    auto reads = std::make_shared<std::vector<Frame>>();
    auto &first = reads->emplace_back(1, Series(10));
    first.emplace(2, Series(stamp(1000)));
    auto &both = reads->emplace_back(1, Series(std::vector{11, 12}));
    both.emplace(2, Series(std::vector{stamp(2000), stamp(3000)}));
    both.emplace(3, Series(std::vector{30, 31, 32}));
    both.emplace(4, Series(std::vector{stamp(5000), stamp(5250), stamp(5500)}));
    auto &last = reads->emplace_back(3, Series(33));
    last.emplace(4, Series(stamp(5750)));

    std::vector<Frame> expected;
    for (const auto &fr: *reads)
        expected.push_back(fr.deep_copy());
    const auto factory = std::make_shared<testutil::WriterFactory>();
    factory->return_false_ok_on = {1};
    factory->close_errors = {freighter::UNREACHABLE};
    const synnax::framer::WriterConfig cfg{.channels = {1, 2, 3, 4}};
    auto pipeline = Acquisition(
        factory,
        cfg,
        testutil::simple_source(reads),
        fast_breaker(1)
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_EQ(factory->writes->size(), 3);
    pipeline.stop();
    ASSERT_EQ(factory->writer_opens.load(), 2);
    ASSERT_EQ(factory->config.channels, cfg.channels);
    const auto written = factory->writes->snapshot();
    ASSERT_EQ(written.size(), 3);

    synnax::framer::Codec codec(
        factory->config.channels,
        {x::telem::INT32_T,
         x::telem::TIMESTAMP_T,
         x::telem::INT32_T,
         x::telem::TIMESTAMP_T}
    );
    std::vector<uint8_t> bytes;
    for (size_t i = 0; i < written.size(); i++) {
        assert_frames_equal(expected[i], written[i]);
        ASSERT_NIL(codec.encode(written[i], bytes));
        assert_frames_equal(expected[i], ASSERT_NIL_P(codec.decode(bytes)));
    }
    EXPECT_DOUBLE_EQ(testutil::measured_rate(*factory->writes, 2), 1);
    EXPECT_DOUBLE_EQ(testutil::measured_rate(*factory->writes, 4), 4);
}

/// @brief a read that fails after filling one channel must go out in its own frame,
/// and leave no series in the next frame, which belongs to another clock.
TEST(AcquisitionPipeline, WritesPartialReadApartFromAnotherClock) {
    using x::telem::Frame;
    using x::telem::Series;

    auto reads = std::make_shared<std::vector<Frame>>();
    const auto expected_partial = reads->emplace_back(1, Series(11)).deep_copy();
    auto &next = reads->emplace_back(3, Series(31));
    next.emplace(4, Series(x::telem::Timestamp(500)));
    const auto expected = next.deep_copy();
    reads->emplace_back();
    const auto results = std::make_shared<std::vector<x::errors::Error>>();
    results->push_back(TEMPORARY);
    results->push_back(x::errors::NIL);
    results->emplace_back(errors::NOMINAL_SHUTDOWN_ERROR);
    const auto source = std::make_shared<testutil::Source>(reads, results);
    const auto factory = std::make_shared<testutil::WriterFactory>();
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig{.channels = {1, 2, 3, 4}},
        source,
        fast_breaker(1)
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_FALSE(pipeline.running());
    pipeline.stop();
    ASSERT_NIL(source->stop_err);
    const auto written = factory->writes->snapshot();
    ASSERT_EQ(written.size(), 2);
    assert_frames_equal(expected_partial, written[0]);
    assert_frames_equal(expected, written[1]);
}

/// @brief it should set authorities whose change failed on the reopened writer.
TEST(AcquisitionPipeline, SetsFailedAuthoritiesOnReopenedWriter) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto factory = std::make_shared<testutil::WriterFactory>(
        writes,
        std::vector<x::errors::Error>{},
        std::vector{freighter::UNREACHABLE},
        std::vector<int>{},
        std::vector{freighter::UNREACHABLE}
    );
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig(),
        std::make_shared<CountingSource>(),
        fast_breaker(1)
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_GE(writes->size(), 1);
    ASSERT_TRUE(pipeline.stop());
    ASSERT_EQ(factory->writer_opens.load(std::memory_order_acquire), 2);
    const auto changes = factory->authority_changes->snapshot();
    ASSERT_EQ(changes.size(), 2);
    EXPECT_EQ(changes[1].authorities, std::vector<x::control::Authority>{42});
    EXPECT_EQ(writes->snapshot()[0].at<uint64_t>(1, 0), 0);
}

/// @brief it should not retry opening the writer when write returns false and the
/// error is not unreachable.
TEST(AcquisitionPipeline, DoesNotReopenWriterOnUnauthorizedWrite) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto mock_factory = std::make_shared<testutil::WriterFactory>(
        writes,
        std::vector<x::errors::Error>{},
        std::vector{x::errors::Error(x::errors::UNAUTHORIZED)},
        std::vector{0}
    );
    const auto source = std::make_shared<MockSource>(x::telem::Timestamp::now());
    auto pipeline = Acquisition(
        mock_factory,
        synnax::framer::WriterConfig(),
        source,
        x::breaker::Config{
            .base_interval = x::telem::MICROSECOND * 10,
            .max_retries = 1,
            .scale = 0,
        }
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_FALSE(pipeline.running());
    ASSERT_FALSE(pipeline.stop());
    ASSERT_EQ(mock_factory->writer_opens.load(std::memory_order_acquire), 1);
    ASSERT_OCCURRED_AS(source->stopped_err, x::errors::UNAUTHORIZED);
}

/// @brief it should not restart the pipeline if it has already been started.
TEST(AcquisitionPipeline, DoesNotRestartStartedPipeline) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto mock_factory = std::make_shared<testutil::WriterFactory>(writes);
    const auto source = std::make_shared<MockSource>(x::telem::Timestamp::now());
    auto pipeline = create_acquisition(mock_factory, source);
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_FALSE(pipeline.start());
    ASSERT_EVENTUALLY_GE(writes->size(), 5);
    ASSERT_TRUE(pipeline.stop());
}

/// @brief it should not stop the pipeline if it has already been stopped.
TEST(AcquisitionPipeline, DoesNotStopStoppedPipeline) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto mock_factory = std::make_shared<testutil::WriterFactory>(writes);
    const auto source = std::make_shared<MockSource>(x::telem::Timestamp::now());
    auto pipeline = create_acquisition(mock_factory, source);
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_GE(writes->size(), 1);
    ASSERT_TRUE(pipeline.stop());
    ASSERT_FALSE(pipeline.stop());
}

/// @brief it should stop the pipeline when the source returns an error on read,
/// and communicate the error back to the source.
TEST(AcquisitionPipeline, StopsAndReportsCriticalReadError) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto mock_factory = std::make_shared<testutil::WriterFactory>(writes);
    auto critical_error = x::errors::Error(errors::CRITICAL_HARDWARE_ERROR);
    const auto source = std::make_shared<MockSource>(
        x::telem::Timestamp::now(),
        critical_error
    );
    auto pipeline = create_acquisition(mock_factory, source);

    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_FALSE(pipeline.running());
    ASSERT_FALSE(pipeline.stop());
    ASSERT_OCCURRED_AS(source->stopped_err, critical_error);
    ASSERT_EQ(writes->size(), 0);
}

/// @brief it should stop with a critical read error when the close of the writer
/// fails with a transient error.
TEST(AcquisitionPipeline, StopsOnCriticalReadErrorWhenCloseFails) {
    const auto factory = std::make_shared<testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::vector<x::errors::Error>{},
        std::vector{freighter::UNREACHABLE}
    );
    const auto critical = x::errors::Error(errors::CRITICAL_HARDWARE_ERROR);
    const auto source = std::make_shared<ScriptedSource>(std::vector{critical});
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig(),
        source,
        fast_breaker(1)
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_FALSE(pipeline.running());
    pipeline.stop();
    ASSERT_MATCHES(source->stopped_err, errors::CRITICAL_HARDWARE_ERROR);
    ASSERT_EQ(factory->writer_opens.load(), 1);
}

/// @brief it should open the writer again when its close fails with a transient
/// error after a temporary read error that the breaker retried.
TEST(AcquisitionPipeline, ReopensAfterRetriedReadErrorWhenCloseFails) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto factory = std::make_shared<testutil::WriterFactory>(
        writes,
        std::vector<x::errors::Error>{},
        std::vector{freighter::UNREACHABLE},
        std::vector{0}
    );
    const auto source = std::make_shared<ScriptedSource>(std::vector{TEMPORARY});
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig(),
        source,
        fast_breaker(1)
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_EQ(factory->writer_opens.load(std::memory_order_acquire), 2);
    ASSERT_EVENTUALLY_GE(writes->size(), 1);
    ASSERT_TRUE(pipeline.stop());
    ASSERT_NIL(source->stopped_err);
}

/// @brief it should back off on a temporary read error and resume reading when the
/// source recovers.
TEST(AcquisitionPipeline, ResumesAfterTemporaryReadError) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto mock_factory = std::make_shared<testutil::WriterFactory>(writes);
    const auto source = std::make_shared<ScriptedSource>(
        std::vector{TEMPORARY, TEMPORARY}
    );
    auto pipeline = Acquisition(
        mock_factory,
        synnax::framer::WriterConfig(),
        source,
        fast_breaker(3)
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_GE(writes->size(), 1);
    ASSERT_TRUE(pipeline.stop());
    ASSERT_NIL(source->stopped_err);
}

/// @brief a successful read with an empty frame should reset the retry count, so
/// separate outages do not add up to the retry limit.
TEST(AcquisitionPipeline, EmptyReadResetsRetries) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto mock_factory = std::make_shared<testutil::WriterFactory>(writes);
    const auto source = std::make_shared<ScriptedSource>(
        std::vector{TEMPORARY, x::errors::NIL, TEMPORARY, x::errors::NIL}
    );
    auto pipeline = Acquisition(
        mock_factory,
        synnax::framer::WriterConfig(),
        source,
        fast_breaker(1)
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_GE(writes->size(), 1);
    ASSERT_TRUE(pipeline.stop());
    ASSERT_NIL(source->stopped_err);
}

/// @brief a source that returns a frame with each read, together with the error of the
/// read in a script.
class ErrorFrameSource final : public Source {
    /// @brief the error of each scripted read, in order.
    std::vector<x::errors::Error> script;
    /// @brief the error of each read after the script.
    x::errors::Error after;
    /// @brief the authorities the first read returns.
    Authorities auth;
    /// @brief the number of reads so far.
    size_t reads = 0;

public:
    /// @brief the error the pipeline stopped with, or nil.
    x::errors::Error stopped_err = x::errors::NIL;

    ErrorFrameSource(
        std::vector<x::errors::Error> script,
        const x::errors::Error &after,
        Authorities auth = {}
    ):
        script(std::move(script)), after(after), auth(std::move(auth)) {}

    x::errors::Error read(
        x::breaker::Breaker &,
        x::telem::Frame &fr,
        Authorities &authorities
    ) override {
        fr.emplace(1, x::telem::Series(x::telem::Timestamp::now()));
        if (this->reads == 0) authorities = this->auth;
        const auto i = this->reads++;
        return i < this->script.size() ? this->script[i] : this->after;
    }

    void stopped_with_err(const x::errors::Error &err) override {
        this->stopped_err = err;
    }
};

/// @brief it should write a frame that comes with a temporary read error, and back off
/// without a reset of the retry count.
TEST(AcquisitionPipeline, WritesFrameOfTemporaryReadErrorThenBacksOff) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto factory = std::make_shared<testutil::WriterFactory>(writes);
    const auto source = std::make_shared<ErrorFrameSource>(
        std::vector<x::errors::Error>{},
        TEMPORARY
    );
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig(),
        source,
        fast_breaker(2)
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_FALSE(pipeline.running());
    ASSERT_MATCHES(source->stopped_err, errors::TEMPORARY_HARDWARE_ERROR);
    ASSERT_EQ(writes->size(), 3);
}

/// @brief it should back off after it writes a frame that came with a temporary read
/// error on a reopened writer, without a reset of the retry count.
TEST(AcquisitionPipeline, BacksOffAfterRewriteOfTemporaryReadErrorFrame) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto factory = std::make_shared<testutil::WriterFactory>(
        writes,
        std::vector<x::errors::Error>{},
        std::vector{freighter::UNREACHABLE},
        std::vector{1}
    );
    const auto source = std::make_shared<ErrorFrameSource>(
        std::vector<x::errors::Error>{},
        TEMPORARY
    );
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig(),
        source,
        fast_breaker(2)
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_FALSE(pipeline.running());
    ASSERT_MATCHES(source->stopped_err, errors::TEMPORARY_HARDWARE_ERROR);
    ASSERT_EQ(factory->writer_opens.load(std::memory_order_acquire), 2);
    ASSERT_EQ(writes->size(), 3);
}

/// @brief it should set the authorities that come with a temporary read error before
/// it writes the frame.
TEST(AcquisitionPipeline, SetsAuthoritiesOfTemporaryReadError) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto factory = std::make_shared<testutil::WriterFactory>(writes);
    const auto source = std::make_shared<ErrorFrameSource>(
        std::vector{TEMPORARY},
        x::errors::NIL,
        Authorities{.keys = {1}, .authorities = {100}}
    );
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig(),
        source,
        fast_breaker(1)
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_GE(writes->size(), 2);
    ASSERT_TRUE(pipeline.stop());
    ASSERT_EQ(factory->authority_changes->size(), 1);
    ASSERT_EQ(factory->ops->at(0), testutil::OpType::SetAuthority);
    ASSERT_EQ(factory->ops->at(1), testutil::OpType::Write);
    ASSERT_NIL(source->stopped_err);
}

/// @brief it should write nothing when a frame comes with a critical read error.
TEST(AcquisitionPipeline, DropsFrameOfCriticalReadError) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto factory = std::make_shared<testutil::WriterFactory>(writes);
    const auto critical = x::errors::Error(errors::CRITICAL_HARDWARE_ERROR);
    const auto source = std::make_shared<ErrorFrameSource>(
        std::vector<x::errors::Error>{},
        critical
    );
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig(),
        source,
        fast_breaker(2)
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_FALSE(pipeline.running());
    ASSERT_MATCHES(source->stopped_err, errors::CRITICAL_HARDWARE_ERROR);
    ASSERT_EQ(writes->size(), 0);
}

/// @brief a frame with no read error should reset the retry count after a frame that
/// came with a temporary read error.
TEST(AcquisitionPipeline, FrameWithoutErrorResetsRetries) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto factory = std::make_shared<testutil::WriterFactory>(writes);
    const auto source = std::make_shared<ErrorFrameSource>(
        std::vector{TEMPORARY, x::errors::NIL, TEMPORARY, x::errors::NIL, TEMPORARY},
        x::errors::NIL
    );
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig(),
        source,
        fast_breaker(1)
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_GE(writes->size(), 6);
    ASSERT_TRUE(pipeline.stop());
    ASSERT_NIL(source->stopped_err);
}

/// @brief it should not stop the pipeline if it was never started.
TEST(AcquisitionPipeline, DoesNotStopUnstartedPipeline) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto mock_factory = std::make_shared<testutil::WriterFactory>(writes);
    const auto source = std::make_shared<MockSource>(x::telem::Timestamp::now());
    auto pipeline = create_acquisition(mock_factory, source);
    ASSERT_FALSE(pipeline.stop());
}

/// @brief a source that returns NOMINAL_SHUTDOWN_ERROR on the first read, used to
/// test that nominal shutdowns don't trigger stopped_with_err.
class NominalShutdownSource final : public Source {
public:
    std::atomic<bool> read_called{false};
    x::errors::Error stopped_err = x::errors::NIL;

    x::errors::Error read(
        x::breaker::Breaker &breaker,
        x::telem::Frame &fr,
        Authorities &authorities
    ) override {
        read_called.store(true);
        return errors::NOMINAL_SHUTDOWN_ERROR;
    }

    void stopped_with_err(const x::errors::Error &err) override {
        this->stopped_err = err;
    }
};

/// @brief stopped_with_err should not be called when the source returns
/// NOMINAL_SHUTDOWN_ERROR, as this represents a clean shutdown, not a failure.
TEST(AcquisitionPipeline, NominalShutdownDoesNotReportError) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto mock_factory = std::make_shared<testutil::WriterFactory>(writes);
    const auto source = std::make_shared<NominalShutdownSource>();
    auto pipeline = create_acquisition(mock_factory, source);
    pipeline.start();
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_TRUE(source->read_called.load());
    pipeline.stop();
    ASSERT_NIL(source->stopped_err);
}

/// @brief a source whose read waits for an interrupt, or for five seconds.
class InterruptibleSource final : public Source {
    std::mutex mu;
    std::condition_variable cv;
    bool interrupted = false;

public:
    std::atomic<bool> reading{false};
    /// @brief whether the breaker still ran when the read woke.
    std::atomic<bool> running_on_wake{true};
    /// @brief whether the interrupt, not the five-second limit, woke the read.
    std::atomic<bool> woken{false};
    x::errors::Error stopped_err = x::errors::NIL;

    x::errors::Error
    read(x::breaker::Breaker &breaker, x::telem::Frame &, Authorities &) override {
        std::unique_lock lock(this->mu);
        this->reading = true;
        this->woken = this->cv.wait_for(lock, std::chrono::seconds(5), [this] {
            return this->interrupted;
        });
        this->running_on_wake = breaker.running();
        return errors::NOMINAL_SHUTDOWN_ERROR;
    }

    void interrupt() override {
        {
            std::lock_guard lock(this->mu);
            this->interrupted = true;
        }
        this->cv.notify_all();
    }

    void stopped_with_err(const x::errors::Error &err) override {
        this->stopped_err = err;
    }
};

/// @brief it should interrupt a read that blocks after the breaker stops, so stop
/// returns without waiting for the read.
TEST(AcquisitionPipeline, StopInterruptsBlockedRead) {
    const auto source = std::make_shared<InterruptibleSource>();
    auto pipeline = create_acquisition(
        std::make_shared<testutil::WriterFactory>(),
        source
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_TRUE(source->reading.load());
    ASSERT_TRUE(pipeline.stop());
    EXPECT_TRUE(source->woken.load());
    EXPECT_FALSE(source->running_on_wake.load());
    ASSERT_NIL(source->stopped_err);
}

/// @brief a source whose read fails with a critical error.
class FailingSource final : public Source {
public:
    std::atomic<int> interrupts{0};

    x::errors::Error
    read(x::breaker::Breaker &, x::telem::Frame &, Authorities &) override {
        return x::errors::Error(errors::CRITICAL_HARDWARE_ERROR);
    }

    void interrupt() override { this->interrupts++; }
};

/// @brief it should not interrupt the source when the pipeline already stopped itself.
TEST(AcquisitionPipeline, StopSkipsInterruptAfterPipelineStopsItself) {
    const auto source = std::make_shared<FailingSource>();
    auto pipeline = create_acquisition(
        std::make_shared<testutil::WriterFactory>(),
        source
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_FALSE(pipeline.running());
    ASSERT_FALSE(pipeline.stop());
    EXPECT_EQ(source->interrupts.load(), 0);
}

/// @brief a source whose first read throws.
class ThrowingSource final : public Source {
public:
    std::atomic<int> reads{0};

    x::errors::Error
    read(x::breaker::Breaker &breaker, x::telem::Frame &, Authorities &) override {
        if (this->reads++ == 0) throw std::runtime_error("read failed");
        breaker.wait();
        return x::errors::Error(errors::NOMINAL_SHUTDOWN_ERROR);
    }

    void stopped_with_err(const x::errors::Error &) override {}
};

/// @brief opens a writer that records an interrupt after its destruction, then
/// opens that wait until a stop cancels them.
class DanglingFactory final : public WriterFactory {
    std::mutex mu;
    std::condition_variable cv;
    std::set<const void *> live;

    class Writer final : public pipeline::Writer {
        DanglingFactory &factory;

    public:
        explicit Writer(DanglingFactory &factory): factory(factory) {
            std::lock_guard lock(this->factory.mu);
            this->factory.live.insert(this);
        }

        ~Writer() override {
            std::lock_guard lock(this->factory.mu);
            this->factory.live.erase(this);
        }

        x::errors::Error write(const x::telem::Frame &) override {
            return x::errors::NIL;
        }

        void interrupt() override {
            std::lock_guard lock(this->factory.mu);
            if (!this->factory.live.contains(this)) this->factory.dangling++;
        }

        x::errors::Error close() override { return x::errors::NIL; }
    };

public:
    std::atomic<int> opens{0};
    /// @brief the interrupts of a writer after its destruction.
    std::atomic<int> dangling{0};

    std::pair<std::unique_ptr<pipeline::Writer>, x::errors::Error> open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        if (this->opens++ == 0)
            return {std::make_unique<Writer>(*this), x::errors::NIL};
        auto ended = std::make_shared<std::atomic<bool>>(false);
        const auto hold = canceler->hold([this, ended] {
            *ended = true;
            { std::lock_guard lock(this->mu); }
            this->cv.notify_all();
        });
        if (!hold) return {nullptr, x::errors::CANCELLED};
        std::unique_lock lock(this->mu);
        this->cv.wait(lock, [&ended] { return ended->load(); });
        return {nullptr, x::errors::CANCELLED};
    }
};

/// @brief it should not reach a writer that an exception freed, when a stop comes
/// during the next open.
TEST(AcquisitionPipeline, ForgetsAWriterThatAnExceptionFreed) {
    const auto factory = std::make_shared<DanglingFactory>();
    const auto source = std::make_shared<ThrowingSource>();
    auto pipeline = create_acquisition(factory, source);
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_FALSE(pipeline.running());
    ASSERT_TRUE(pipeline.start());
    ASSERT_EVENTUALLY_EQ(factory->opens.load(), 2);
    ASSERT_TRUE(pipeline.stop());
    EXPECT_EQ(factory->dangling.load(), 0);
}

class AuthoritySource final : public Source {
    x::telem::Timestamp start_ts;
    Authorities auth;
    bool sent_auth = false;

public:
    explicit AuthoritySource(const x::telem::Timestamp start_ts, Authorities auth):
        start_ts(start_ts), auth(std::move(auth)) {}

    x::errors::Error read(
        x::breaker::Breaker &breaker,
        x::telem::Frame &fr,
        Authorities &authorities
    ) override {
        std::this_thread::sleep_for(std::chrono::microseconds(100));
        fr.emplace(1, x::telem::Series(this->start_ts));
        if (!this->sent_auth) {
            authorities = this->auth;
            this->sent_auth = true;
        }
        return x::errors::NIL;
    }

    void stopped_with_err(const x::errors::Error &err) override {}
};

/// @brief it should forward authority changes from Source to Writer
TEST(AcquisitionPipeline, ForwardsAuthorityChanges) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto mock_factory = std::make_shared<testutil::WriterFactory>(writes);

    Authorities auth{
        .keys = {1, 2},
        .authorities = {100, 200},
    };
    const auto source = std::make_shared<AuthoritySource>(
        x::telem::Timestamp::now(),
        auth
    );

    auto pipe = create_acquisition(mock_factory, source);

    ASSERT_TRUE(pipe.start());
    x::defer::defer stop([&] { pipe.stop(); });
    ASSERT_EVENTUALLY_GE(mock_factory->authority_changes->size(), 1);
    ASSERT_TRUE(pipe.stop());

    const auto &change = mock_factory->authority_changes->at(0);
    ASSERT_EQ(change.keys.size(), 2);
    EXPECT_EQ(change.keys[0], 1);
    EXPECT_EQ(change.keys[1], 2);
    ASSERT_EQ(change.authorities.size(), 2);
    EXPECT_EQ(change.authorities[0], 100);
    EXPECT_EQ(change.authorities[1], 200);
}

class InvalidAuthoritySource final : public Source {
public:
    x::errors::Error stopped_err = x::errors::NIL;

    x::errors::Error read(
        x::breaker::Breaker &,
        x::telem::Frame &fr,
        Authorities &authorities
    ) override {
        std::this_thread::sleep_for(std::chrono::microseconds(100));
        fr.emplace(1, x::telem::Series(x::telem::Timestamp::now()));
        authorities = Authorities{.keys = {1, 2}, .authorities = {1, 2, 3}};
        return x::errors::NIL;
    }

    void stopped_with_err(const x::errors::Error &err) override {
        this->stopped_err = err;
    }
};

/// @brief it should report invalid authorities from the source as the error that
/// stopped the pipeline.
TEST(AcquisitionPipeline, ReportsInvalidAuthorities) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto factory = std::make_shared<testutil::WriterFactory>(writes);
    const auto source = std::make_shared<InvalidAuthoritySource>();
    auto pipe = create_acquisition(factory, source);
    ASSERT_TRUE(pipe.start());
    x::defer::defer stop([&] { pipe.stop(); });
    ASSERT_EVENTUALLY_FALSE(pipe.running());
    pipe.stop();
    ASSERT_OCCURRED_AS(source->stopped_err, x::errors::VALIDATION);
}

class MultiAuthoritySource final : public Source {
    x::telem::Timestamp start_ts;
    std::vector<Authorities> pending;
    std::atomic<size_t> read_count{0};

public:
    explicit MultiAuthoritySource(
        const x::telem::Timestamp start_ts,
        std::vector<Authorities> pending
    ):
        start_ts(start_ts), pending(std::move(pending)) {}

    x::errors::Error read(
        x::breaker::Breaker &breaker,
        x::telem::Frame &fr,
        Authorities &authorities
    ) override {
        std::this_thread::sleep_for(std::chrono::microseconds(100));
        fr.emplace(1, x::telem::Series(this->start_ts));
        const auto idx = this->read_count.fetch_add(1);
        if (idx < this->pending.size()) authorities = this->pending[idx];
        return x::errors::NIL;
    }

    void stopped_with_err(const x::errors::Error &err) override {}
};

/// @brief it should forward multiple sequential authority changes across reads.
TEST(AcquisitionPipeline, ForwardsSequentialAuthorityChanges) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto mock_factory = std::make_shared<testutil::WriterFactory>(writes);

    std::vector<Authorities> changes = {
        {.keys = {1}, .authorities = {100}},
        {.keys = {2}, .authorities = {200}},
        {.keys = {3}, .authorities = {50}},
    };
    const auto source = std::make_shared<MultiAuthoritySource>(
        x::telem::Timestamp::now(),
        changes
    );

    auto pipe = create_acquisition(mock_factory, source);

    ASSERT_TRUE(pipe.start());
    x::defer::defer stop([&] { pipe.stop(); });
    ASSERT_EVENTUALLY_GE(mock_factory->authority_changes->size(), 3);
    ASSERT_TRUE(pipe.stop());

    EXPECT_EQ(mock_factory->authority_changes->at(0).keys[0], 1);
    EXPECT_EQ(mock_factory->authority_changes->at(0).authorities[0], 100);
    EXPECT_EQ(mock_factory->authority_changes->at(1).keys[0], 2);
    EXPECT_EQ(mock_factory->authority_changes->at(1).authorities[0], 200);
    EXPECT_EQ(mock_factory->authority_changes->at(2).keys[0], 3);
    EXPECT_EQ(mock_factory->authority_changes->at(2).authorities[0], 50);
}

/// @brief it should forward global authority changes (empty keys) correctly.
TEST(AcquisitionPipeline, ForwardsGlobalAuthorityChanges) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto mock_factory = std::make_shared<testutil::WriterFactory>(writes);

    Authorities auth{
        .keys = {},
        .authorities = {150},
    };
    const auto source = std::make_shared<AuthoritySource>(
        x::telem::Timestamp::now(),
        auth
    );

    auto pipe = create_acquisition(mock_factory, source);

    ASSERT_TRUE(pipe.start());
    x::defer::defer stop([&] { pipe.stop(); });
    ASSERT_EVENTUALLY_GE(mock_factory->authority_changes->size(), 1);
    ASSERT_TRUE(pipe.stop());

    const auto &change = mock_factory->authority_changes->at(0);
    EXPECT_TRUE(change.keys.empty());
    ASSERT_EQ(change.authorities.size(), 1);
    EXPECT_EQ(change.authorities[0], 150);
}

class EmptyFrameAuthoritySource final : public Source {
    x::telem::Timestamp start_ts;
    Authorities auth;
    std::atomic<size_t> read_count{0};

public:
    explicit EmptyFrameAuthoritySource(
        const x::telem::Timestamp start_ts,
        Authorities auth
    ):
        start_ts(start_ts), auth(std::move(auth)) {}

    x::errors::Error read(
        x::breaker::Breaker &breaker,
        x::telem::Frame &fr,
        Authorities &authorities
    ) override {
        std::this_thread::sleep_for(std::chrono::microseconds(100));
        auto idx = this->read_count.fetch_add(1);
        if (idx == 0) {
            fr.emplace(1, x::telem::Series(this->start_ts));
            return x::errors::NIL;
        }
        if (idx == 1) authorities = this->auth;
        return x::errors::NIL;
    }

    void stopped_with_err(const x::errors::Error &err) override {}
};

/// @brief it should forward authority changes even when the frame is empty.
TEST(AcquisitionPipeline, ForwardsAuthorityWithEmptyFrame) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto mock_factory = std::make_shared<testutil::WriterFactory>(writes);

    Authorities auth{
        .keys = {10},
        .authorities = {200},
    };
    const auto source = std::make_shared<EmptyFrameAuthoritySource>(
        x::telem::Timestamp::now(),
        auth
    );

    auto pipe = create_acquisition(mock_factory, source);

    ASSERT_TRUE(pipe.start());
    x::defer::defer stop([&] { pipe.stop(); });
    ASSERT_EVENTUALLY_GE(mock_factory->authority_changes->size(), 1);
    ASSERT_TRUE(pipe.stop());

    const auto &change = mock_factory->authority_changes->at(0);
    ASSERT_EQ(change.keys.size(), 1);
    EXPECT_EQ(change.keys[0], 10);
    EXPECT_EQ(change.authorities[0], 200);
}

/// @brief a source that reads authority changes, one per read, before it reads any
/// frame.
class AuthorityBeforeDataSource final : public Source {
    x::telem::Timestamp start_ts;
    std::vector<Authorities> leading_auths;
    std::atomic<size_t> read_count{0};

public:
    explicit AuthorityBeforeDataSource(
        const x::telem::Timestamp start_ts,
        std::vector<Authorities> leading_auths
    ):
        start_ts(start_ts), leading_auths(std::move(leading_auths)) {}

    x::errors::Error read(
        x::breaker::Breaker &breaker,
        x::telem::Frame &fr,
        Authorities &authorities
    ) override {
        std::this_thread::sleep_for(std::chrono::microseconds(100));
        auto idx = this->read_count.fetch_add(1);
        if (idx < this->leading_auths.size()) {
            authorities = this->leading_auths[idx];
            return x::errors::NIL;
        }
        fr.emplace(1, x::telem::Series(this->start_ts));
        return x::errors::NIL;
    }

    void stopped_with_err(const x::errors::Error &err) override {}
};

/// @brief it should forward each authority change that arrives before the first
/// frame, in order.
TEST(AcquisitionPipeline, ForwardsAuthorityBeforeFirstFrame) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto mock_factory = std::make_shared<testutil::WriterFactory>(writes);
    const auto source = std::make_shared<AuthorityBeforeDataSource>(
        x::telem::Timestamp::now(),
        std::vector<Authorities>{
            {.keys = {1, 2}, .authorities = {100, 200}},
            {.keys = {1}, .authorities = {50}},
        }
    );
    auto pipe = create_acquisition(mock_factory, source);
    ASSERT_TRUE(pipe.start());
    x::defer::defer stop([&] { pipe.stop(); });
    ASSERT_EVENTUALLY_GE(writes->size(), 1);
    ASSERT_TRUE(pipe.stop());
    ASSERT_EQ(mock_factory->authority_changes->size(), 2);
    const auto &first = mock_factory->authority_changes->at(0);
    EXPECT_EQ(first.keys, (std::vector<synnax::channel::Key>{1, 2}));
    EXPECT_EQ(first.authorities, (std::vector<x::control::Authority>{100, 200}));
    const auto &second = mock_factory->authority_changes->at(1);
    EXPECT_EQ(second.keys, (std::vector<synnax::channel::Key>{1}));
    EXPECT_EQ(second.authorities, (std::vector<x::control::Authority>{50}));
}

/// @brief when a source returns both a frame and authority changes in the same
/// read, set_authority must be called BEFORE write so the frame is sent at the
/// new authority level.
TEST(AcquisitionPipeline, SetsAuthorityBeforeWrite) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto mock_factory = std::make_shared<testutil::WriterFactory>(writes);

    Authorities auth{
        .keys = {1},
        .authorities = {250},
    };
    const auto source = std::make_shared<AuthoritySource>(
        x::telem::Timestamp::now(),
        auth
    );

    auto pipe = create_acquisition(mock_factory, source);

    ASSERT_TRUE(pipe.start());
    x::defer::defer stop([&] { pipe.stop(); });
    ASSERT_EVENTUALLY_GE(mock_factory->authority_changes->size(), 1);
    ASSERT_EVENTUALLY_GE(writes->size(), 1);
    ASSERT_TRUE(pipe.stop());

    // Find the first SetAuthority and first Write in the ops log.
    // SetAuthority must come before Write.
    size_t first_set_auth = SIZE_MAX;
    size_t first_write = SIZE_MAX;
    for (size_t i = 0; i < mock_factory->ops->size(); i++) {
        if (mock_factory->ops->at(i) == testutil::OpType::SetAuthority &&
            first_set_auth == SIZE_MAX)
            first_set_auth = i;
        if (mock_factory->ops->at(i) == testutil::OpType::Write &&
            first_write == SIZE_MAX)
            first_write = i;
    }
    ASSERT_NE(first_set_auth, SIZE_MAX);
    ASSERT_NE(first_write, SIZE_MAX);
    EXPECT_LT(first_set_auth, first_write)
        << "set_authority (index " << first_set_auth
        << ") must be called before write (index " << first_write << ")";
}

/// @brief err_on_unauthorized should default to true on the writer config when no
/// explicit value is provided (the default for hardware acquisition tasks).
TEST(AcquisitionPipeline, ErrOnUnauthorizedDefaultsToTrue) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto mock_factory = std::make_shared<testutil::WriterFactory>(writes);
    const auto source = std::make_shared<MockSource>(x::telem::Timestamp::now());
    auto pipe = create_acquisition(mock_factory, source);
    ASSERT_TRUE(pipe.start());
    x::defer::defer stop([&] { pipe.stop(); });
    ASSERT_EVENTUALLY_GE(writes->size(), 1);
    ASSERT_TRUE(pipe.stop());
    ASSERT_TRUE(mock_factory->config.err_on_unauthorized);
}

/// @brief err_on_unauthorized should be set to false on the writer config when the
/// pipeline is constructed with err_on_unauthorized = false (e.g. for Arc tasks that
/// need authority handoff).
TEST(AcquisitionPipeline, ErrOnUnauthorizedCanBeDisabled) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto mock_factory = std::make_shared<testutil::WriterFactory>(writes);
    const auto source = std::make_shared<MockSource>(x::telem::Timestamp::now());
    auto pipe = Acquisition(
        mock_factory,
        synnax::framer::WriterConfig(),
        source,
        x::breaker::Config(),
        "",
        false
    );
    ASSERT_TRUE(pipe.start());
    x::defer::defer stop([&] { pipe.stop(); });
    ASSERT_EVENTUALLY_GE(writes->size(), 1);
    ASSERT_TRUE(pipe.stop());
    ASSERT_FALSE(mock_factory->config.err_on_unauthorized);
}

class NeverProducesSource final : public Source {
    std::atomic<size_t> read_count{0};

public:
    std::atomic<size_t> &reads() { return this->read_count; }

    x::errors::Error read(
        x::breaker::Breaker &breaker,
        x::telem::Frame &fr,
        Authorities &authorities
    ) override {
        this->read_count.fetch_add(1);
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
        return x::errors::NIL;
    }

    void stopped_with_err(const x::errors::Error &err) override {}
};

/// @brief it should open the writer when the pipeline starts, before the source reads
/// a frame, and leave the start of the writer to the Core.
TEST(AcquisitionPipeline, OpensWriterBeforeFirstFrame) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto mock_factory = std::make_shared<testutil::WriterFactory>(writes);
    const auto source = std::make_shared<NeverProducesSource>();
    auto pipe = create_acquisition(mock_factory, source);
    ASSERT_TRUE(pipe.start());
    x::defer::defer stop([&] { pipe.stop(); });
    ASSERT_EVENTUALLY_GE(source->reads().load(), 3);
    ASSERT_TRUE(pipe.stop());
    ASSERT_EQ(mock_factory->writer_opens.load(std::memory_order_acquire), 1);
    ASSERT_EQ(mock_factory->config.start, x::telem::Timestamp(0));
    ASSERT_EQ(writes->size(), 0);
}

/// @brief it should open a new writer each time the pipeline restarts.
TEST(AcquisitionPipeline, ReopensWriterOnRestart) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto mock_factory = std::make_shared<testutil::WriterFactory>(writes);
    const auto source = std::make_shared<MockSource>(x::telem::Timestamp::now());
    auto pipe = create_acquisition(mock_factory, source);
    ASSERT_TRUE(pipe.start());
    x::defer::defer stop([&] { pipe.stop(); });
    ASSERT_EVENTUALLY_GE(writes->size(), 3);
    ASSERT_TRUE(pipe.stop());
    ASSERT_TRUE(pipe.start());
    ASSERT_EVENTUALLY_GE(writes->size(), 6);
    ASSERT_TRUE(pipe.stop());
    ASSERT_EQ(mock_factory->writer_opens.load(std::memory_order_acquire), 2);
    ASSERT_EQ(source->writer_opens.load(), 2);
}

/// @brief it should stop the pipeline when the source returns invalid authorities.
TEST(AcquisitionPipeline, InvalidAuthoritiesStopPipeline) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto mock_factory = std::make_shared<testutil::WriterFactory>(writes);

    Authorities invalid_auth{
        .keys = {1, 2, 3},
        .authorities = {100, 200},
    };
    const auto source = std::make_shared<AuthoritySource>(
        x::telem::Timestamp::now(),
        invalid_auth
    );

    auto pipe = create_acquisition(mock_factory, source);

    ASSERT_TRUE(pipe.start());
    x::defer::defer stop([&] { pipe.stop(); });
    ASSERT_EVENTUALLY_TRUE(!pipe.running());
    pipe.stop();
    EXPECT_TRUE(mock_factory->authority_changes->empty());
}

/// @brief validate should return nil for empty authorities.
TEST(AuthoritiesValidation, AcceptsEmptyAuthorities) {
    Authorities auth;
    ASSERT_NIL(auth.validate());
}

/// @brief validate should return nil for a single authority (broadcast).
TEST(AuthoritiesValidation, AcceptsSingleAuthorityBroadcast) {
    Authorities auth{.keys = {1, 2, 3}, .authorities = {200}};
    ASSERT_NIL(auth.validate());
}

/// @brief validate should return nil when keys and authorities have matching sizes.
TEST(AuthoritiesValidation, AcceptsMatchingSizes) {
    Authorities auth{.keys = {1, 2, 3}, .authorities = {100, 200, 255}};
    ASSERT_NIL(auth.validate());
}

/// @brief validate should return nil for a single authority with no keys.
TEST(AuthoritiesValidation, AcceptsSingleAuthorityWithoutKeys) {
    Authorities auth{.authorities = {200}};
    ASSERT_NIL(auth.validate());
}

/// @brief validate should return a validation error when sizes mismatch.
TEST(AuthoritiesValidation, RejectsMismatchedSizes) {
    Authorities auth{.keys = {1, 2, 3}, .authorities = {100, 200}};
    ASSERT_OCCURRED_AS(auth.validate(), x::errors::VALIDATION);
}

/// @brief validate should return a validation error for many authorities with no keys.
TEST(AuthoritiesValidation, RejectsManyAuthoritiesWithoutKeys) {
    Authorities auth{.authorities = {100, 200}};
    ASSERT_OCCURRED_AS(auth.validate(), x::errors::VALIDATION);
}

namespace {
/// @brief answers each open with the next scripted error.
class ScriptedWriterFactory final : public WriterFactory {
    std::vector<x::errors::Error> errors;

public:
    std::atomic<size_t> opens{0};

    explicit ScriptedWriterFactory(std::vector<x::errors::Error> errors):
        errors(std::move(errors)) {}

    std::pair<std::unique_ptr<Writer>, x::errors::Error> open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        return {nullptr, this->errors.at(this->opens.fetch_add(1))};
    }
};
}

/// @brief it should open the writer again while the Core is unreachable, past the
/// retry limit of the breaker, and stop on another error.
TEST(AcquisitionPipeline, RetriesOpenWhileCoreUnreachable) {
    const auto factory = std::make_shared<ScriptedWriterFactory>(std::vector{
        freighter::UNREACHABLE,
        freighter::UNREACHABLE,
        freighter::UNREACHABLE,
        x::errors::UNKNOWN,
    });
    const auto source = std::make_shared<MockSource>(x::telem::Timestamp::now());
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig(),
        source,
        x::breaker::Config{
            .base_interval = x::telem::MICROSECOND * 10,
            .max_retries = 1,
        }
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_EQ(factory->opens.load(), 4);
    pipeline.stop();
    ASSERT_MATCHES(source->stopped_err, x::errors::UNKNOWN);
}

/// @brief it should open the writer again after a stream reset, past the retry limit
/// of the breaker.
TEST(AcquisitionPipeline, RetriesOpenAfterTransportError) {
    const auto factory = std::make_shared<ScriptedWriterFactory>(std::vector{
        freighter::TRANSPORT,
        freighter::TRANSPORT,
        x::errors::UNKNOWN,
    });
    const auto source = std::make_shared<MockSource>(x::telem::Timestamp::now());
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig(),
        source,
        fast_breaker(1)
    );
    ASSERT_TRUE(pipeline.start());
    ASSERT_EVENTUALLY_EQ(factory->opens.load(), 3);
    pipeline.stop();
    ASSERT_MATCHES(source->stopped_err, x::errors::UNKNOWN);
}

/// @brief it should retry a hardware error right after the Core comes back from an
/// outage longer than the retry limit of the breaker.
TEST(AcquisitionPipeline, RetriesHardwareErrorAfterCoreOutage) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto factory = std::make_shared<testutil::WriterFactory>(
        writes,
        std::vector{
            freighter::UNREACHABLE,
            freighter::UNREACHABLE,
            freighter::UNREACHABLE,
            x::errors::NIL,
        }
    );
    const auto source = std::make_shared<ScriptedSource>(std::vector{TEMPORARY});
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig(),
        source,
        fast_breaker(1)
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_GE(writes->size(), 1);
    ASSERT_TRUE(pipeline.stop());
    ASSERT_NIL(source->stopped_err);
}

/// @brief it should wait for an unlicensed Core past the retry limit of the breaker,
/// and stop on the first error that is not transient.
TEST(AcquisitionPipeline, WaitsForLicensePastLimit) {
    const auto factory = std::make_shared<ScriptedWriterFactory>(std::vector{
        synnax::errors::LICENSE_MISSING,
        synnax::errors::LICENSE_MISSING,
        x::errors::UNKNOWN,
    });
    const auto source = std::make_shared<MockSource>(x::telem::Timestamp::now());
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig(),
        source,
        fast_breaker(1)
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_FALSE(pipeline.running());
    pipeline.stop();
    ASSERT_EQ(factory->opens.load(), 3);
    ASSERT_MATCHES(source->stopped_err, x::errors::UNKNOWN);
}

/// @brief it should stop on an interrupted error, since a write is unsafe to resend.
TEST(AcquisitionPipeline, StopsOnInterruptedError) {
    const auto factory = std::make_shared<ScriptedWriterFactory>(std::vector{
        synnax::errors::INTERRUPTED,
    });
    const auto source = std::make_shared<MockSource>(x::telem::Timestamp::now());
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig(),
        source,
        fast_breaker(1)
    );
    ASSERT_TRUE(pipeline.start());
    ASSERT_EVENTUALLY_FALSE(pipeline.running());
    pipeline.stop();
    ASSERT_EQ(factory->opens.load(), 1);
    ASSERT_MATCHES(source->stopped_err, synnax::errors::INTERRUPTED);
}

namespace {
/// @brief opens writers through another factory, and records when each open ended and
/// with what error.
class TimedWriterFactory final : public WriterFactory {
    const std::shared_ptr<WriterFactory> internal;
    mutable std::mutex mu;
    std::vector<std::pair<std::chrono::steady_clock::time_point, x::errors::Error>>
        opens;

public:
    explicit TimedWriterFactory(std::shared_ptr<WriterFactory> internal):
        internal(std::move(internal)) {}

    std::pair<std::unique_ptr<Writer>, x::errors::Error> open_writer(
        const synnax::framer::WriterConfig &config,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        auto res = this->internal->open_writer(config, canceler);
        std::lock_guard lock(this->mu);
        this->opens.emplace_back(std::chrono::steady_clock::now(), res.second);
        return res;
    }

    /// @brief the number of opens so far.
    [[nodiscard]] size_t count() const {
        std::lock_guard lock(this->mu);
        return this->opens.size();
    }

    /// @brief the time from the first open refused for its control subject to the last
    /// one.
    [[nodiscard]] std::chrono::steady_clock::duration refusal_span() const {
        std::lock_guard lock(this->mu);
        std::optional<std::chrono::steady_clock::time_point> first;
        std::chrono::steady_clock::time_point last;
        for (const auto &[at, err]: this->opens) {
            if (!err.matches(x::errors::SUBJECT_TAKEN)) continue;
            if (!first) first = at;
            last = at;
        }
        if (!first) return {};
        return last - *first;
    }

    /// @brief the time from the first open refused for its control subject to the open
    /// after it.
    [[nodiscard]] std::chrono::steady_clock::duration first_refusal_wait() const {
        std::lock_guard lock(this->mu);
        for (size_t i = 0; i + 1 < this->opens.size(); i++)
            if (this->opens[i].second.matches(x::errors::SUBJECT_TAKEN))
                return this->opens[i + 1].first - this->opens[i].first;
        return {};
    }
};

/// @brief a breaker that waits the same interval before each retry.
x::breaker::Config steady_breaker(const x::telem::TimeSpan interval) {
    return x::breaker::Config{
        .name = "pipeline",
        .base_interval = interval,
        .max_retries = x::breaker::RETRY_INFINITELY,
        .scale = 1,
    };
}
}

/// @brief it should open the writer again while the Core refuses it for its control
/// subject, and write once the Core opens it.
TEST(AcquisitionPipeline, RetriesOpenWhileSubjectTaken) {
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto factory = std::make_shared<testutil::WriterFactory>(
        writes,
        std::vector{x::errors::SUBJECT_TAKEN, x::errors::SUBJECT_TAKEN}
    );
    const auto source = std::make_shared<MockSource>(x::telem::Timestamp::now());
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig(),
        source,
        fast_breaker(1)
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_GE(writes->size(), 1);
    ASSERT_TRUE(pipeline.stop());
    ASSERT_EQ(factory->writer_opens.load(std::memory_order_acquire), 3);
    ASSERT_EQ(source->writer_opens.load(), 1);
    ASSERT_EQ(source->stops.load(), 0);
}

/// @brief it should stop with the refusal once the Core has refused the writer for its
/// control subject for longer than the subject wait, and not before.
TEST(AcquisitionPipeline, StopsWhenSubjectStaysTaken) {
    const auto subject_wait = x::telem::MILLISECOND * 300;
    const auto factory = std::make_shared<TimedWriterFactory>(
        std::make_shared<testutil::WriterFactory>(
            std::make_shared<x::sync::List<x::telem::Frame>>(),
            std::vector(10'000, x::errors::SUBJECT_TAKEN)
        )
    );
    const auto source = std::make_shared<MockSource>(x::telem::Timestamp::now());
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig(),
        source,
        steady_breaker(x::telem::MILLISECOND * 10),
        "",
        true,
        subject_wait
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_FALSE_WITH_TIMEOUT(
        pipeline.running(),
        std::chrono::seconds(10),
        std::chrono::milliseconds(5)
    );
    pipeline.stop();
    ASSERT_GT(factory->count(), 1);
    ASSERT_GE(factory->refusal_span(), subject_wait.chrono());
    ASSERT_MATCHES(source->stopped_err, x::errors::SUBJECT_TAKEN);
    ASSERT_EQ(source->stops.load(), 1);
    ASSERT_EQ(source->writer_opens.load(), 0);
}

/// @brief it should end the pipeline at once when it stops while it waits to open a
/// writer that the Core refused for its control subject.
TEST(AcquisitionPipeline, StopEndsSubjectWait) {
    const auto factory = std::make_shared<testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::vector(10, x::errors::SUBJECT_TAKEN)
    );
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig(),
        std::make_shared<MockSource>(x::telem::Timestamp::now()),
        steady_breaker(x::telem::MINUTE)
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_EQ(factory->writer_opens.load(std::memory_order_acquire), 1);
    const auto start = std::chrono::steady_clock::now();
    ASSERT_TRUE(pipeline.stop());
    ASSERT_LT(std::chrono::steady_clock::now() - start, std::chrono::seconds(5));
    ASSERT_EQ(factory->writer_opens.load(std::memory_order_acquire), 1);
}

/// @brief expects the subject wait to start again after each open that the Core does
/// not refuse for its control subject: three streaks of refusals that each stay within
/// the subject wait, and together last longer than it, keep the pipeline running.
/// @param through_write whether each streak ends with an open writer whose write fails,
/// instead of an unreachable Core.
void expect_refusal_streaks_clear(const bool through_write) {
    const auto subject_wait = x::telem::MILLISECOND * 400;
    std::vector<x::errors::Error> open_errors;
    std::vector<x::errors::Error> close_errors;
    std::vector<int> fail_writes;
    for (int streak = 0; streak < 3; streak++) {
        for (int i = 0; i < 4; i++) {
            open_errors.push_back(x::errors::SUBJECT_TAKEN);
            close_errors.push_back(x::errors::NIL);
            fail_writes.push_back(-1);
        }
        if (streak == 2) break;
        open_errors.push_back(through_write ? x::errors::NIL : freighter::UNREACHABLE);
        close_errors.push_back(freighter::UNREACHABLE);
        fail_writes.push_back(streak + 1);
    }
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto factory = std::make_shared<TimedWriterFactory>(
        std::make_shared<testutil::WriterFactory>(
            writes,
            open_errors,
            close_errors,
            fail_writes
        )
    );
    const auto source = std::make_shared<MockSource>(x::telem::Timestamp::now());
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig(),
        source,
        steady_breaker(x::telem::MILLISECOND * 50),
        "",
        true,
        subject_wait
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        factory->count(),
        open_errors.size() + 1,
        std::chrono::seconds(10),
        std::chrono::milliseconds(5)
    );
    ASSERT_EVENTUALLY_GE(writes->size(), through_write ? 3 : 1);
    ASSERT_TRUE(pipeline.stop());
    ASSERT_GT(factory->refusal_span(), subject_wait.chrono());
    ASSERT_EQ(source->stops.load(), 0);
}

/// @brief it should start the subject wait again after a writer opens.
TEST(AcquisitionPipeline, OpenClearsSubjectWait) {
    expect_refusal_streaks_clear(true);
}

/// @brief it should start the subject wait again after an open finds the Core
/// unreachable.
TEST(AcquisitionPipeline, UnreachableClearsSubjectWait) {
    expect_refusal_streaks_clear(false);
}

/// @brief it should wait the base interval after the first refusal for the control
/// subject, even after an outage that grew the wait for an unreachable Core past the
/// subject wait.
TEST(AcquisitionPipeline, SubjectWaitStartsAtBaseInterval) {
    const auto subject_wait = x::telem::SECOND;
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto factory = std::make_shared<TimedWriterFactory>(
        std::make_shared<testutil::WriterFactory>(
            writes,
            std::vector{
                freighter::UNREACHABLE,
                freighter::UNREACHABLE,
                x::errors::SUBJECT_TAKEN,
            }
        )
    );
    const auto source = std::make_shared<MockSource>(x::telem::Timestamp::now());
    // The waits for the unreachable Core are 10 ms and 200 ms. Without a reset, the
    // next one is 4 s.
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig(),
        source,
        x::breaker::Config{
            .name = "pipeline",
            .base_interval = x::telem::MILLISECOND * 10,
            .max_retries = x::breaker::RETRY_INFINITELY,
            .scale = 20,
        },
        "",
        true,
        subject_wait
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_GE(writes->size(), 1);
    ASSERT_TRUE(pipeline.stop());
    ASSERT_LT(factory->first_refusal_wait(), subject_wait.chrono());
    ASSERT_EQ(source->stops.load(), 0);
}

namespace {
/// @brief opens writers through a frame client, as SynnaxWriterFactory does.
class ClientWriterFactory final : public WriterFactory {
    synnax::framer::Client client;

public:
    explicit ClientWriterFactory(synnax::framer::Client client):
        client(std::move(client)) {}

    std::pair<std::unique_ptr<Writer>, x::errors::Error> open_writer(
        const synnax::framer::WriterConfig &config,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        auto [writer, err] = this->client.open_writer(config, canceler);
        if (err) return {nullptr, err};
        return {std::make_unique<SynnaxWriter>(std::move(writer)), x::errors::NIL};
    }
};

/// @brief opens mock writers and keeps the canceler of the last open.
class CancelerWriterFactory final : public WriterFactory {
    std::mutex mu;
    std::shared_ptr<freighter::Canceler> last;

public:
    testutil::WriterFactory mock;

    explicit CancelerWriterFactory(std::vector<x::errors::Error> close_errors = {}):
        mock(
            std::make_shared<x::sync::List<x::telem::Frame>>(),
            {},
            std::move(close_errors)
        ) {}

    std::pair<std::unique_ptr<Writer>, x::errors::Error> open_writer(
        const synnax::framer::WriterConfig &config,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        {
            std::lock_guard lock(this->mu);
            this->last = canceler;
        }
        return this->mock.open_writer(config, canceler);
    }

    std::shared_ptr<freighter::Canceler> canceler() {
        std::lock_guard lock(this->mu);
        return this->last;
    }
};
}

/// @brief it should stop with no error while its writer open waits on a Core that does
/// not answer.
TEST(AcquisitionPipeline, StopsDuringOpenToSilentCore) {
    CorePipe pipe(test_client_config().port);
    pipe.hold();
    const auto source = std::make_shared<MockSource>(x::telem::Timestamp::now());
    auto pipeline = Acquisition(
        std::make_shared<ClientWriterFactory>(unauthenticated_framer_client(pipe.port)),
        synnax::framer::WriterConfig(),
        source,
        fast_breaker(1)
    );
    ASSERT_TRUE(pipeline.start());
    ASSERT_EVENTUALLY_TRUE(pipe.held() > 0);
    pipeline.stop();
    ASSERT_NIL(source->stopped_err);
    ASSERT_EQ(source->writer_opens.load(), 0);
}

/// @brief it should not cancel a writer that is open when the pipeline stops.
TEST(AcquisitionPipeline, KeepsOpenWriterOnStop) {
    const auto factory = std::make_shared<CancelerWriterFactory>();
    const auto source = std::make_shared<MockSource>(x::telem::Timestamp::now());
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig(),
        source,
        fast_breaker(1)
    );
    ASSERT_TRUE(pipeline.start());
    ASSERT_EVENTUALLY_GE(source->writer_opens.load(), 1);
    pipeline.stop();
    ASSERT_NIL(source->stopped_err);
    ASSERT_FALSE(factory->canceler()->is_cancelled());
}

/// @brief it should stop with no error when the stop comes as the writer opens, which
/// also cancels the writer.
TEST(AcquisitionPipeline, StopsWhenStopComesAsWriterOpens) {
    std::promise<void> release;
    const auto factory = std::make_shared<CancelerWriterFactory>(
        std::vector{x::errors::CANCELLED}
    );
    factory->mock.open_gate = release.get_future().share();
    const auto source = std::make_shared<MockSource>(x::telem::Timestamp::now());
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig(),
        source,
        fast_breaker(1)
    );
    ASSERT_TRUE(pipeline.start());
    ASSERT_EVENTUALLY_TRUE(factory->canceler() != nullptr);
    auto stopped = std::async(std::launch::async, [&pipeline] { pipeline.stop(); });
    ASSERT_EVENTUALLY_TRUE(factory->canceler()->is_cancelled());
    release.set_value();
    stopped.get();
    ASSERT_NIL(source->stopped_err);
}

/// @brief it should tell the source about each wait for the Core.
TEST(AcquisitionPipeline, ReportsEachWaitForTheCore) {
    const auto factory = std::make_shared<ScriptedWriterFactory>(std::vector{
        freighter::UNREACHABLE,
        freighter::UNREACHABLE,
        x::errors::UNKNOWN,
    });
    const auto source = std::make_shared<MockSource>(x::telem::Timestamp::now());
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig(),
        source,
        fast_breaker(1)
    );
    ASSERT_TRUE(pipeline.start());
    ASSERT_EVENTUALLY_FALSE(pipeline.running());
    pipeline.stop();
    std::lock_guard lock(source->waits_mu);
    ASSERT_EQ(source->waits.size(), 2);
    for (const auto &err: source->waits)
        ASSERT_MATCHES(err, freighter::UNREACHABLE);
}

namespace {
/// @brief opens writers whose writes wait until interrupted, as a write to a full
/// local queue does.
class WaitingWriterFactory final : public WriterFactory {
    class Writer final : public pipeline::Writer {
        WaitingWriterFactory &factory;

    public:
        explicit Writer(WaitingWriterFactory &factory): factory(factory) {}

        x::errors::Error write(const x::telem::Frame &) override {
            std::unique_lock lock(this->factory.mu);
            this->factory.waiting = true;
            this->factory.cv.wait(lock, [this] { return this->factory.interrupted; });
            this->factory.written++;
            return x::errors::NIL;
        }

        void interrupt() override {
            {
                std::lock_guard lock(this->factory.mu);
                this->factory.interrupted = true;
            }
            this->factory.cv.notify_all();
        }

        x::errors::Error close() override { return x::errors::NIL; }
    };

public:
    std::mutex mu;
    std::condition_variable cv;
    std::atomic<bool> waiting = false;
    bool interrupted = false;
    size_t written = 0;

    std::pair<std::unique_ptr<pipeline::Writer>, x::errors::Error> open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        return {std::make_unique<Writer>(*this), x::errors::NIL};
    }
};
}

/// @brief it should interrupt a write that waits when it stops, and keep its frame.
TEST(AcquisitionPipeline, StopInterruptsAWaitingWrite) {
    const auto factory = std::make_shared<WaitingWriterFactory>();
    const auto source = std::make_shared<MockSource>(x::telem::Timestamp::now());
    auto pipeline = Acquisition(
        factory,
        synnax::framer::WriterConfig(),
        source,
        fast_breaker(1)
    );
    ASSERT_TRUE(pipeline.start());
    ASSERT_EVENTUALLY_TRUE(factory->waiting.load());
    ASSERT_TRUE(pipeline.stop());
    std::lock_guard lock(factory->mu);
    ASSERT_EQ(factory->written, 1);
    ASSERT_NIL(source->stopped_err);
}
}
