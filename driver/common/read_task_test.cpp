// Copyright 2027 Synnax Labs, Inc.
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
#include <mutex>
#include <string>
#include <thread>
#include <unordered_map>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/synnax.h"
#include "client/cpp/task/testutil/testutil.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/common/read_task.h"
#include "driver/common/status.h"
#include "driver/common/tare.h"
#include "driver/common/testutil.h"
#include "driver/outbox/testutil/testutil.h"
#include "driver/pipeline/testutil/pipeline.h"

namespace driver::common {
namespace {
/// @brief creates a mock task context with no client and an open outbox.
std::shared_ptr<task::MockContext>
create_context(const std::shared_ptr<synnax::Synnax> &client = nullptr) {
    return std::make_shared<task::MockContext>(
        client,
        ::driver::outbox::testutil::open({})
    );
}

/// @returns the reads of a source that reads one frame of a timestamp on channel 0.
std::shared_ptr<std::vector<x::telem::Frame>> one_frame() {
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    reads->emplace_back(0, x::telem::Series(x::telem::Timestamp::now()));
    return reads;
}

/// @brief expects that status is a status of task that answers the command cmd with
/// variant.
void expect_answer(
    const synnax::task::Status &status,
    const synnax::task::Task &task,
    const std::string &cmd,
    const std::string &variant
) {
    EXPECT_EQ(status.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(status.details.cmd, cmd);
    EXPECT_EQ(status.variant, variant);
}
}

class MockSource final : public Source {
    size_t start_count = 0;
    const std::vector<x::errors::Error> start_errs;
    size_t stop_count = 0;
    const std::vector<x::errors::Error> stop_errs;
    pipeline::testutil::Source wrapped;

    [[nodiscard]] synnax::framer::WriterConfig writer_config() const override {
        return synnax::framer::WriterConfig();
    }

    [[nodiscard]] std::vector<Input> inputs() const override { return {}; }

public:
    /// @brief the command key that the last start() got.
    std::string start_key;
    /// @brief the cancel token that the last start() got.
    const x::breaker::Breaker *start_cancel = nullptr;

    explicit MockSource(
        const std::shared_ptr<std::vector<x::telem::Frame>> &reads,
        const std::shared_ptr<std::vector<x::errors::Error>> &read_errors = nullptr,
        const std::vector<x::errors::Error> &start_err = {},
        const std::vector<x::errors::Error> &stop_err = {}
    ):
        start_errs(start_err), stop_errs(stop_err), wrapped(reads, read_errors) {}

    x::errors::Error
    start(const std::string &cmd_key, x::breaker::Breaker &cancel) override {
        this->start_key = cmd_key;
        this->start_cancel = &cancel;
        if (start_count >= start_errs.size()) return x::errors::NIL;
        return start_errs[start_count++];
    }

    x::errors::Error stop() override {
        if (stop_count >= stop_errs.size()) return x::errors::NIL;
        return stop_errs[stop_count++];
    }

    ReadResult read(x::breaker::Breaker &breaker, x::telem::Frame &data) override {
        ReadResult res;
        pipeline::Authorities authorities;
        res.error = this->wrapped.read(breaker, data, authorities);
        return res;
    }
};

/// @brief a source that reads as inner does, and whose stop waits until released.
class BlockingStopSource final : public Source {
    std::unique_ptr<Source> inner;
    std::shared_future<void> released;

public:
    std::atomic<bool> stopping = false;
    std::atomic<size_t> starts = 0;

    BlockingStopSource(
        std::unique_ptr<Source> inner,
        std::shared_future<void> released
    ):
        inner(std::move(inner)), released(std::move(released)) {}

    [[nodiscard]] synnax::framer::WriterConfig writer_config() const override {
        return this->inner->writer_config();
    }

    [[nodiscard]] std::vector<Input> inputs() const override {
        return this->inner->inputs();
    }

    x::errors::Error
    start(const std::string &cmd_key, x::breaker::Breaker &cancel) override {
        this->starts++;
        return this->inner->start(cmd_key, cancel);
    }

    ReadResult read(x::breaker::Breaker &breaker, x::telem::Frame &data) override {
        return this->inner->read(breaker, data);
    }

    x::errors::Error stop() override {
        this->stopping = true;
        this->released.wait();
        return this->inner->stop();
    }
};

/// @brief a source that returns each result in order, then repeats the last one.
class ScriptedSource final : public Source {
    const std::vector<ReadResult> script;

public:
    std::atomic<size_t> reads = 0;
    std::atomic<size_t> interrupts = 0;

    explicit ScriptedSource(std::vector<ReadResult> script):
        script(std::move(script)) {}

    [[nodiscard]] synnax::framer::WriterConfig writer_config() const override {
        return synnax::framer::WriterConfig();
    }

    [[nodiscard]] std::vector<Input> inputs() const override { return {}; }

    ReadResult read(x::breaker::Breaker &breaker, x::telem::Frame &data) override {
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
        const auto i = std::min(this->reads.load(), this->script.size() - 1);
        this->reads++;
        return this->script[i];
    }

    void interrupt() override { this->interrupts++; }
};

/// @brief a source whose read waits for an interrupt, or for five seconds.
class InterruptibleSource final : public Source {
    std::mutex mu;
    std::condition_variable cv;
    bool interrupted = false;

public:
    std::atomic<bool> reading = false;
    /// @brief whether the interrupt, not the five-second limit, woke the read.
    std::atomic<bool> woken = false;

    [[nodiscard]] synnax::framer::WriterConfig writer_config() const override {
        return synnax::framer::WriterConfig();
    }

    [[nodiscard]] std::vector<Input> inputs() const override { return {}; }

    ReadResult read(x::breaker::Breaker &, x::telem::Frame &) override {
        std::unique_lock lock(this->mu);
        this->reading = true;
        this->woken = this->cv.wait_for(lock, std::chrono::seconds(5), [this] {
            return this->interrupted;
        });
        return {.error = errors::NOMINAL_SHUTDOWN_ERROR};
    }

    void interrupt() override {
        {
            std::lock_guard lock(this->mu);
            this->interrupted = true;
        }
        this->cv.notify_all();
    }
};

const Warning FIRST_WARNING{.message = "Bad read", .description = "first warning"};
const Warning SECOND_WARNING{.message = "Bad read", .description = "second warning"};

/// @brief a read task that runs a scripted source.
struct ScriptedRead {
    std::shared_ptr<task::MockContext> ctx = create_context();
    ScriptedSource *source;
    std::unique_ptr<ReadTask> task;

    explicit ScriptedRead(
        std::vector<ReadResult> script,
        const x::telem::TimeSpan status_window = x::telem::SECOND
    ) {
        auto scripted = std::make_unique<ScriptedSource>(std::move(script));
        this->source = scripted.get();
        auto breaker_config = x::breaker::default_config("cat");
        breaker_config.base_interval = 10 * x::telem::MILLISECOND;
        this->task = std::make_unique<ReadTask>(
            synnax::task::Task{.key = x::uuid::create()},
            this->ctx,
            breaker_config,
            std::move(scripted),
            std::make_shared<pipeline::testutil::WriterFactory>(),
            status_window
        );
    }

    /// @brief starts the task, waits for the given number of reads, and stops it.
    void run(const size_t reads) const {
        const auto target = this->source->reads.load() + reads;
        x::breaker::Breaker cancel;
        this->task->start("start_cmd", cancel);
        x::defer::defer stop([this] { this->task->stop("stop_cmd", true); });
        ASSERT_EVENTUALLY_GE(this->source->reads.load(), target);
    }
};

/// @brief it should start and stop the read task with successful status.
TEST(TestCommonReadTask, testBasicOperation) {
    x::breaker::Breaker cancel;
    auto mock_writer_factory = std::make_shared<pipeline::testutil::WriterFactory>();
    synnax::task::Task t;
    t.key = x::uuid::create();
    const auto ctx = create_context();
    auto reads = one_frame();
    auto mock_source = std::make_unique<MockSource>(reads);
    ReadTask read_task(
        t,
        ctx,
        x::breaker::default_config("cat"),
        std::move(mock_source),
        mock_writer_factory
    );
    const std::string start_cmd_key = "start_cmd";
    read_task.start(start_cmd_key, cancel);
    x::defer::defer stop([&] { read_task.stop("", false); });
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 1);
    auto start_state = ctx->snapshot()[0];
    expect_answer(start_state, t, start_cmd_key, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(start_state.message, "Started task");
    ASSERT_EVENTUALLY_EQ(
        mock_writer_factory->writer_opens.load(std::memory_order_acquire),
        1
    );
    read_task.stop("stop_cmd", true);
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 2);
    auto stop_state = ctx->snapshot()[1];
    expect_answer(stop_state, t, "stop_cmd", synnax::status::VARIANT_SUCCESS);
}

/// @brief it should give the source the key and cancel token of the start command.
TEST(TestCommonReadTask, testExecGivesTheSourceTheStartCommand) {
    x::breaker::Breaker cancel;
    auto reads = one_frame();
    auto source = std::make_unique<MockSource>(reads);
    const auto *raw_source = source.get();
    ReadTask read_task(
        synnax::task::Task{.key = x::uuid::create()},
        create_context(),
        x::breaker::default_config("cat"),
        std::move(source),
        std::make_shared<pipeline::testutil::WriterFactory>()
    );
    synnax::task::Command cmd{.type = "start", .key = "start_cmd"};
    read_task.exec(cmd, cancel);
    EXPECT_EQ(raw_source->start_key, "start_cmd");
    EXPECT_EQ(raw_source->start_cancel, &cancel);
    ASSERT_TRUE(read_task.stop("stop_cmd", true));
}

/// @brief it should interrupt a read that blocks when the task stops, and report a
/// successful stop.
TEST(TestCommonReadTask, testStopInterruptsBlockedRead) {
    x::breaker::Breaker cancel;
    synnax::task::Task t;
    t.key = x::uuid::create();
    const auto ctx = create_context();
    auto source = std::make_unique<InterruptibleSource>();
    const auto *interruptible = source.get();
    ReadTask read_task(
        t,
        ctx,
        x::breaker::default_config("cat"),
        std::move(source),
        std::make_shared<pipeline::testutil::WriterFactory>()
    );
    ASSERT_TRUE(read_task.start("start_cmd", cancel));
    x::defer::defer stop([&] { read_task.stop("", false); });
    ASSERT_EVENTUALLY_TRUE(interruptible->reading.load());
    ASSERT_TRUE(read_task.stop("stop_cmd", true));
    EXPECT_TRUE(interruptible->woken.load());
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 2);
    const auto stop_state = ctx->snapshot()[1];
    EXPECT_EQ(stop_state.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(stop_state.message, "Stopped task");
}

/// @brief it should not interrupt the source when a critical read error stops the task.
TEST(TestCommonReadTask, testCriticalReadErrorSkipsInterrupt) {
    x::breaker::Breaker cancel;
    synnax::task::Task t;
    t.key = x::uuid::create();
    const auto ctx = create_context();
    auto source = std::make_unique<ScriptedSource>(
        std::vector<ReadResult>{{.error = errors::CRITICAL_HARDWARE_ERROR}}
    );
    const auto *scripted = source.get();
    ReadTask read_task(
        t,
        ctx,
        x::breaker::default_config("cat"),
        std::move(source),
        std::make_shared<pipeline::testutil::WriterFactory>()
    );
    ASSERT_TRUE(read_task.start("start_cmd", cancel));
    x::defer::defer stop([&] { read_task.stop("", false); });
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 2);
    ASSERT_FALSE(read_task.stop("stop_cmd", true));
    EXPECT_EQ(scripted->interrupts.load(), 0);
}

/// @brief a start during a self stop should wait for the hardware stop, so the stop
/// never stops the hardware of the start.
TEST(TestCommonReadTask, testStartWaitsForSelfStop) {
    x::breaker::Breaker cancel;
    synnax::task::Task t;
    t.key = x::uuid::create();
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    std::promise<void> release;
    auto source = std::make_unique<BlockingStopSource>(
        std::make_unique<ScriptedSource>(
            std::vector<ReadResult>{{.error = errors::CRITICAL_HARDWARE_ERROR}}
        ),
        release.get_future().share()
    );
    const auto *blocking = source.get();
    ReadTask read_task(
        t,
        ctx,
        x::breaker::default_config("cat"),
        std::move(source),
        std::make_shared<pipeline::testutil::WriterFactory>()
    );
    bool released = false;
    std::thread starter;
    ASSERT_TRUE(read_task.start("start_cmd", cancel));
    x::defer::defer stop([&] {
        if (!released) release.set_value();
        if (starter.joinable()) starter.join();
        read_task.stop("", false);
    });
    ASSERT_EVENTUALLY_TRUE(blocking->stopping.load());
    starter = std::thread([&] { read_task.start("restart_cmd", cancel); });
    std::this_thread::sleep_for(std::chrono::milliseconds(100));
    EXPECT_EQ(blocking->starts.load(), 1);
    release.set_value();
    released = true;
    starter.join();
    EXPECT_EQ(blocking->starts.load(), 2);
}

/// @brief a start on a running task should ack the command without reopening
/// the source.
TEST(TestCommonReadTask, testStartWhileRunningAcks) {
    x::breaker::Breaker cancel;
    auto mock_writer_factory = std::make_shared<pipeline::testutil::WriterFactory>();
    synnax::task::Task t;
    t.key = x::uuid::create();
    const auto ctx = create_context();
    auto reads = one_frame();
    auto mock_source = std::make_unique<MockSource>(reads);
    ReadTask read_task(
        t,
        ctx,
        x::breaker::default_config("cat"),
        std::move(mock_source),
        mock_writer_factory
    );
    ASSERT_TRUE(read_task.start("start_cmd", cancel));
    x::defer::defer stop([&] { read_task.stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 1);
    ASSERT_EVENTUALLY_EQ(
        mock_writer_factory->writer_opens.load(std::memory_order_acquire),
        1
    );
    ASSERT_FALSE(read_task.start("start_cmd_2", cancel));
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 2);
    auto ack_state = ctx->snapshot()[1];
    expect_answer(ack_state, t, "start_cmd_2", synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(ack_state.message, "Started task");
    EXPECT_EQ(ack_state.details.running, true);
    // The live source was not closed and reopened.
    EXPECT_EQ(mock_writer_factory->writer_opens.load(std::memory_order_acquire), 1);
}

/// @brief it should report error status when source fails to start.
TEST(TestCommonReadTask, testErrorOnStart) {
    x::breaker::Breaker cancel;
    auto mock_writer_factory = std::make_shared<pipeline::testutil::WriterFactory>();
    synnax::task::Task t;
    t.key = x::uuid::create();
    const auto ctx = create_context();
    auto reads = one_frame();
    auto mock_source = std::make_unique<MockSource>(
        reads,
        nullptr,
        std::vector{x::errors::Error("base", "start error")}
    );
    ReadTask read_task(
        t,
        ctx,
        x::breaker::default_config("cat"),
        std::move(mock_source),
        mock_writer_factory
    );
    const std::string start_cmd_key = "start_cmd";
    ASSERT_FALSE(read_task.start(start_cmd_key, cancel));
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 1);
    auto start_state = ctx->snapshot()[0];
    expect_answer(start_state, t, start_cmd_key, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(start_state.message, "Failed to start task");
    EXPECT_EQ(start_state.description, "start error");
}

namespace {
const auto OPEN_ERR = x::errors::Error(x::errors::UNAUTHORIZED, "no control authority");

/// @brief creates a read task that reads two frames and then empty frames.
std::unique_ptr<ReadTask> create_read_task(
    const std::shared_ptr<task::MockContext> &ctx,
    const std::shared_ptr<pipeline::testutil::WriterFactory> &writer_factory
) {
    auto reads = one_frame();
    reads->emplace_back(0, x::telem::Series(x::telem::Timestamp::now()));
    return std::make_unique<ReadTask>(
        synnax::task::Task{.key = x::uuid::create()},
        ctx,
        x::breaker::Config{.name = "cat", .base_interval = x::telem::MILLISECOND},
        std::make_unique<MockSource>(reads),
        writer_factory
    );
}
}

/// @brief it should report a failed start when the writer fails to open.
TEST(TestCommonReadTask, testWriterOpenErrorFailsStart) {
    x::breaker::Breaker cancel;
    const auto ctx = create_context();
    auto read_task = create_read_task(
        ctx,
        std::make_shared<pipeline::testutil::WriterFactory>(
            std::make_shared<x::sync::List<x::telem::Frame>>(),
            std::vector{OPEN_ERR}
        )
    );
    ASSERT_TRUE(read_task->start("start_cmd", cancel));
    x::defer::defer stop([&] { read_task->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    const auto status = ctx->snapshot()[1];
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to start task");
    EXPECT_EQ(status.description, "no control authority");
}

/// @brief it should report a failed start when the writer fails to open on a restart
/// after it opened on an earlier start.
TEST(TestCommonReadTask, testWriterOpenErrorOnRestartFailsStart) {
    x::breaker::Breaker cancel;
    const auto ctx = create_context();
    const auto writer_factory = std::make_shared<pipeline::testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::vector{x::errors::NIL, OPEN_ERR}
    );
    auto read_task = create_read_task(ctx, writer_factory);
    ASSERT_TRUE(read_task->start("start_cmd", cancel));
    x::defer::defer stop([&] { read_task->stop("", false); });
    ASSERT_EVENTUALLY_GE(writer_factory->writes->size(), 1);
    ASSERT_TRUE(read_task->stop("stop_cmd", true));
    ASSERT_TRUE(read_task->start("start_cmd_2", cancel));
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 4);
    const auto status = ctx->snapshot()[3];
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to start task");
    read_task->stop("stop_cmd_2", true);
}

/// @brief it should report a failed read when the writer fails to reopen after it
/// opened.
TEST(TestCommonReadTask, testWriterReopenErrorFailsRead) {
    x::breaker::Breaker cancel;
    const auto ctx = create_context();
    // The second write fails, the writer closes as unreachable, and the reopen fails.
    auto read_task = create_read_task(
        ctx,
        std::make_shared<pipeline::testutil::WriterFactory>(
            std::make_shared<x::sync::List<x::telem::Frame>>(),
            std::vector{x::errors::NIL, OPEN_ERR},
            std::vector{freighter::UNREACHABLE},
            std::vector{1}
        )
    );
    ASSERT_TRUE(read_task->start("start_cmd", cancel));
    x::defer::defer stop([&] { read_task->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    const auto status = ctx->snapshot()[1];
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to read data");
    EXPECT_EQ(status.description, "no control authority");
}

/// @brief it should report error status when source fails to stop.
TEST(TestCommonReadTask, testErrorOnStop) {
    x::breaker::Breaker cancel;
    auto mock_writer_factory = std::make_shared<pipeline::testutil::WriterFactory>();
    synnax::task::Task t;
    t.key = x::uuid::create();
    const auto ctx = create_context();
    auto reads = one_frame();
    auto mock_source = std::make_unique<MockSource>(
        reads,
        nullptr,
        std::vector<x::errors::Error>{},
        std::vector{x::errors::Error("base", "stop error")}
    );
    ReadTask read_task(
        t,
        ctx,
        x::breaker::default_config("cat"),
        std::move(mock_source),
        mock_writer_factory
    );
    const std::string start_cmd_key = "start_cmd";
    ASSERT_TRUE(read_task.start(start_cmd_key, cancel));
    x::defer::defer stop([&] { read_task.stop("", false); });
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 1);
    auto start_state = ctx->snapshot()[0];
    expect_answer(start_state, t, start_cmd_key, synnax::status::VARIANT_SUCCESS);

    const std::string stop_cmd_key = "stop_cmd";
    ASSERT_TRUE(read_task.stop(stop_cmd_key, true));
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 2);
    auto stop_state = ctx->snapshot()[1];
    expect_answer(stop_state, t, stop_cmd_key, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(stop_state.message, "Failed to stop task");
    EXPECT_EQ(stop_state.description, "stop error");
}

/// @brief it should support multiple start-stop cycles.
TEST(TestCommonReadTask, testMultiStartStop) {
    x::breaker::Breaker cancel;
    auto mock_writer_factory = std::make_shared<pipeline::testutil::WriterFactory>();
    synnax::task::Task t;
    t.key = x::uuid::create();
    const auto ctx = create_context();
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();

    auto s = x::telem::Series(x::telem::Timestamp::now());
    for (int i = 0; i < 30; i++)
        reads->emplace_back(i, s.deep_copy());

    auto mock_source = std::make_unique<MockSource>(reads);
    ReadTask read_task(
        t,
        ctx,
        x::breaker::default_config("cat"),
        std::move(mock_source),
        mock_writer_factory
    );

    // First start-stop cycle
    const std::string start_cmd_key1 = "start_cmd1";
    ASSERT_TRUE(read_task.start(start_cmd_key1, cancel));
    x::defer::defer stop([&] { read_task.stop("", false); });
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 1);
    auto start_state1 = ctx->snapshot()[0];
    expect_answer(start_state1, t, start_cmd_key1, synnax::status::VARIANT_SUCCESS);

    ASSERT_EVENTUALLY_EQ(
        mock_writer_factory->writer_opens.load(std::memory_order_acquire),
        1
    );

    const std::string stop_cmd_key1 = "stop_cmd1";
    ASSERT_TRUE(read_task.stop(stop_cmd_key1, true));
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 2);
    auto stop_state1 = ctx->snapshot()[1];
    expect_answer(stop_state1, t, stop_cmd_key1, synnax::status::VARIANT_SUCCESS);

    // Second start-stop cycle
    const std::string start_cmd_key2 = "start_cmd2";
    ASSERT_TRUE(read_task.start(start_cmd_key2, cancel));
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 3);
    auto start_state2 = ctx->snapshot()[2];
    expect_answer(start_state2, t, start_cmd_key2, synnax::status::VARIANT_SUCCESS);

    ASSERT_EVENTUALLY_EQ(
        mock_writer_factory->writer_opens.load(std::memory_order_acquire),
        2
    );

    const std::string stop_cmd_key2 = "stop_cmd2";
    ASSERT_TRUE(read_task.stop(stop_cmd_key2, true));
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 4);
    auto stop_state2 = ctx->snapshot()[3];
    expect_answer(stop_state2, t, stop_cmd_key2, synnax::status::VARIANT_SUCCESS);
}

/// @brief a source of one channel whose type a spec changes after the task configures.
class TypedSource final : public Source {
    std::shared_ptr<x::telem::DataType> data_type;
    pipeline::testutil::Source wrapped;

public:
    TypedSource(
        std::shared_ptr<x::telem::DataType> data_type,
        const std::shared_ptr<std::vector<x::telem::Frame>> &reads
    ):
        data_type(std::move(data_type)), wrapped(reads) {}

    [[nodiscard]] synnax::framer::WriterConfig writer_config() const override {
        return {.channels = {1}};
    }

    [[nodiscard]] std::vector<Input> inputs() const override {
        return {{.ch = {.key = 1, .data_type = *this->data_type}}};
    }

    ReadResult read(x::breaker::Breaker &breaker, x::telem::Frame &data) override {
        ReadResult res;
        pipeline::Authorities authorities;
        res.error = this->wrapped.read(breaker, data, authorities);
        return res;
    }
};

/// @brief it should name the types of the source's channels at configure on every
/// open of its writer, after a channel edit and a stop and start.
TEST(TestCommonReadTask, testNamesTheConfiguredTypesOnEachOpen) {
    x::breaker::Breaker cancel;
    auto factory = std::make_shared<pipeline::testutil::WriterFactory>();
    synnax::task::Task t;
    t.key = x::uuid::create();
    const auto ctx = create_context();
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    for (int i = 0; i < 30; i++)
        reads->emplace_back(1, x::telem::Series(1.5f));
    auto data_type = std::make_shared<x::telem::DataType>(x::telem::FLOAT32_T);
    ReadTask read_task(
        t,
        ctx,
        x::breaker::default_config("types"),
        std::make_unique<TypedSource>(data_type, reads),
        factory
    );
    using Types = std::unordered_map<synnax::channel::Key, x::telem::DataType>;
    ASSERT_TRUE(read_task.start("start_1", cancel));
    x::defer::defer stop([&] { read_task.stop("", false); });
    ASSERT_EVENTUALLY_EQ(factory->writer_opens.load(std::memory_order_acquire), 1);
    ASSERT_EQ(factory->last_config().data_types, (Types{{1, x::telem::FLOAT32_T}}));
    ASSERT_TRUE(read_task.stop("stop_1", true));
    *data_type = x::telem::FLOAT64_T;
    ASSERT_TRUE(read_task.start("start_2", cancel));
    ASSERT_EVENTUALLY_EQ(factory->writer_opens.load(std::memory_order_acquire), 2);
    ASSERT_EQ(factory->last_config().data_types, (Types{{1, x::telem::FLOAT32_T}}));
}

/// @brief it should report error status when read fails during operation.
TEST(TestCommonReadTask, testReadError) {
    x::breaker::Breaker cancel;
    auto mock_writer_factory = std::make_shared<pipeline::testutil::WriterFactory>();
    synnax::task::Task t;
    t.key = x::uuid::create();
    const auto ctx = create_context();
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    auto s = x::telem::Series(x::telem::Timestamp::now());
    reads->emplace_back(0, s.deep_copy());
    reads->emplace_back(1, s.deep_copy());
    auto mock_source = std::make_unique<MockSource>(
        reads,
        std::make_shared<std::vector<x::errors::Error>>(
            std::vector{x::errors::NIL, x::errors::Error("base", "read error")}
        )
    );

    ReadTask read_task(
        t,
        ctx,
        x::breaker::default_config("cat"),
        std::move(mock_source),
        mock_writer_factory
    );

    const std::string start_cmd_key = "start_cmd";
    ASSERT_TRUE(read_task.start(start_cmd_key, cancel));
    x::defer::defer stop([&] { read_task.stop("", false); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    auto start_state = ctx->snapshot()[0];
    expect_answer(start_state, t, start_cmd_key, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(start_state.message, "Started task");

    ASSERT_EVENTUALLY_GE(
        mock_writer_factory->writer_opens.load(std::memory_order_acquire),
        1
    );
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 2);
    auto run_err = ctx->snapshot()[1];
    ASSERT_EQ(run_err.owner, synnax::task::resource_id(t.key));
    ASSERT_EQ(run_err.variant, synnax::status::VARIANT_ERROR);
    ASSERT_EQ(run_err.message, "Failed to read data");
    ASSERT_EQ(run_err.description, "read error");

    ASSERT_FALSE(read_task.stop("stop_cmd", true));
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 3);
    auto stop_state = ctx->snapshot()[2];
    expect_answer(stop_state, t, "stop_cmd", synnax::status::VARIANT_ERROR);
    EXPECT_EQ(stop_state.message, "Failed to read data");
    EXPECT_EQ(stop_state.description, "read error");
}

/// @brief it should recover on second start after first start failure.
TEST(TestCommonReadTask, testErrorOnFirstStartupNominalSecondStartup) {
    x::breaker::Breaker cancel;
    auto mock_writer_factory = std::make_shared<pipeline::testutil::WriterFactory>();
    synnax::task::Task t;
    t.key = x::uuid::create();
    const auto ctx = create_context();
    auto reads = one_frame();

    // Create a source that fails on first start but succeeds on second start
    auto mock_source = std::make_unique<MockSource>(
        reads,
        nullptr,
        std::vector{x::errors::Error("base", "first start error"), x::errors::NIL}
    );

    ReadTask read_task(
        t,
        ctx,
        x::breaker::default_config("cat"),
        std::move(mock_source),
        mock_writer_factory
    );

    // First start attempt - should fail
    const std::string start_cmd_key1 = "start_cmd1";
    ASSERT_FALSE(read_task.start(start_cmd_key1, cancel));
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 1);
    auto start_state1 = ctx->snapshot()[0];
    expect_answer(start_state1, t, start_cmd_key1, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(start_state1.message, "Failed to start task");
    EXPECT_EQ(start_state1.description, "first start error");

    // Second start attempt - should succeed
    const std::string start_cmd_key2 = "start_cmd2";
    ASSERT_TRUE(read_task.start(start_cmd_key2, cancel));
    x::defer::defer stop([&] { read_task.stop("", false); });
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 2);
    auto start_state2 = ctx->snapshot()[1];
    expect_answer(start_state2, t, start_cmd_key2, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(start_state2.message, "Started task");

    ASSERT_EVENTUALLY_EQ(
        mock_writer_factory->writer_opens.load(std::memory_order_acquire),
        1
    );

    const std::string stop_cmd_key = "stop_cmd";
    ASSERT_TRUE(read_task.stop(stop_cmd_key, true));
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 3);
    auto stop_state = ctx->snapshot()[2];
    expect_answer(stop_state, t, stop_cmd_key, synnax::status::VARIANT_SUCCESS);
}

/// @brief it should recover on second stop after first stop failure.
TEST(TestCommonReadTask, testErrorOnFirstStopNominalSecondStop) {
    x::breaker::Breaker cancel;
    auto mock_writer_factory = std::make_shared<pipeline::testutil::WriterFactory>();
    synnax::task::Task t;
    t.key = x::uuid::create();
    const auto ctx = create_context();
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    auto s = x::telem::Series(x::telem::Timestamp::now());
    // Give the pipeline essentially infinite reads.
    for (int i = 0; i < 30; i++)
        reads->emplace_back(0, s.deep_copy());

    // Create a source that fails on first stop but succeeds on second stop
    auto mock_source = std::make_unique<MockSource>(
        reads,
        nullptr,
        std::vector<x::errors::Error>{}, // No start errors
        std::vector{x::errors::Error("base", "first stop error"), x::errors::NIL}
        // First stop fails, second succeeds
    );

    ReadTask read_task(
        t,
        ctx,
        x::breaker::default_config("cat"),
        std::move(mock_source),
        mock_writer_factory
    );

    const std::string start_cmd_key = "start_cmd";
    ASSERT_TRUE(read_task.start(start_cmd_key, cancel));
    x::defer::defer stop([&] { read_task.stop("", false); });
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 1);
    auto start_state = ctx->snapshot()[0];
    expect_answer(start_state, t, start_cmd_key, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(start_state.message, "Started task");

    ASSERT_EVENTUALLY_EQ(
        mock_writer_factory->writer_opens.load(std::memory_order_acquire),
        1
    );

    // First stop attempt - should report error but return true
    const std::string stop_cmd_key1 = "stop_cmd1";
    ASSERT_TRUE(read_task.stop(stop_cmd_key1, true));
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 2);
    auto stop_state1 = ctx->snapshot()[1];
    expect_answer(stop_state1, t, stop_cmd_key1, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(stop_state1.message, "Failed to stop task");
    EXPECT_EQ(stop_state1.description, "first stop error");

    const std::string start_cmd_key2 = "start_cmd2";
    ASSERT_TRUE(read_task.start(start_cmd_key2, cancel));
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 3);
    auto start_state2 = ctx->snapshot()[2];
    expect_answer(start_state2, t, start_cmd_key2, synnax::status::VARIANT_SUCCESS);

    ASSERT_EVENTUALLY_EQ(
        mock_writer_factory->writer_opens.load(std::memory_order_acquire),
        2
    );

    // Second stop attempt - should succeed
    const std::string stop_cmd_key2 = "stop_cmd2";
    ASSERT_TRUE(read_task.stop(stop_cmd_key2, true));
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 4);
    auto stop_state2 = ctx->snapshot()[3];
    expect_answer(stop_state2, t, stop_cmd_key2, synnax::status::VARIANT_SUCCESS);
}

/// @brief it should report warning status on temporary hardware error and recover.
/// Neither the warning nor the recovery answers the start, so neither claims its key.
TEST(TestCommonReadTask, testTemporaryErrorWarning) {
    x::breaker::Breaker cancel;
    const auto
        mock_writer_factory = std::make_shared<pipeline::testutil::WriterFactory>();
    synnax::task::Task t;
    t.key = x::uuid::create();
    const auto ctx = create_context();
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    const auto s = x::telem::Series(x::telem::Timestamp::now());
    for (int i = 0; i < 30; i++)
        reads->emplace_back(i, s.deep_copy());
    auto mock_source = std::make_unique<MockSource>(
        reads,
        std::make_shared<std::vector<x::errors::Error>>(std::vector{
            x::errors::NIL,
            errors::TEMPORARY_HARDWARE_ERROR,
            x::errors::NIL
        }),
        std::vector{x::errors::NIL}
    );
    auto breaker_config = x::breaker::default_config("cat");
    breaker_config.base_interval = 10 * x::telem::MILLISECOND;
    ReadTask
        read_task(t, ctx, breaker_config, std::move(mock_source), mock_writer_factory);
    read_task.start("start_cmd", cancel);
    x::defer::defer stop([&] { read_task.stop("", false); });
    // The warning can follow the start before the first check.
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    auto start_state = ctx->snapshot()[0];
    expect_answer(start_state, t, "start_cmd", synnax::status::VARIANT_SUCCESS);

    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    auto warning_state = ctx->snapshot()[1];
    expect_answer(
        warning_state,
        t,
        driver::task::NO_COMMAND,
        synnax::status::VARIANT_WARNING
    );
    EXPECT_EQ(warning_state.message, "Failed to read data");
    EXPECT_EQ(warning_state.description, "Next retry 1/50 in 0.0 s.");

    // The recovery comes inside the status window, so it waits for the window to end.
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        ctx->snapshot().size(),
        3,
        std::chrono::seconds(3),
        std::chrono::milliseconds(10)
    );
    auto recovered_state = ctx->snapshot()[2];
    expect_answer(
        recovered_state,
        t,
        driver::task::NO_COMMAND,
        synnax::status::VARIANT_SUCCESS
    );
    EXPECT_EQ(recovered_state.message, "Task running");

    read_task.stop("stop_cmd", true);

    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 4);
    auto stop_state = ctx->snapshot()[3];
    expect_answer(stop_state, t, "stop_cmd", synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(stop_state.message, "Stopped task");
}

/// @brief it should show the retry count and the backoff interval in the warning for a
/// temporary error, then send only the latest state once the status window ends.
TEST(TestCommonReadTask, testTemporaryErrorWarningShowsRetry) {
    x::breaker::Breaker cancel;
    const auto
        mock_writer_factory = std::make_shared<pipeline::testutil::WriterFactory>();
    synnax::task::Task t;
    t.key = x::uuid::create();
    const auto ctx = create_context();
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    const auto s = x::telem::Series(x::telem::Timestamp::now());
    for (int i = 0; i < 30; i++)
        reads->emplace_back(i, s.deep_copy());
    auto mock_source = std::make_unique<MockSource>(
        reads,
        std::make_shared<std::vector<x::errors::Error>>(std::vector{
            errors::TEMPORARY_HARDWARE_ERROR,
            errors::TEMPORARY_HARDWARE_ERROR,
            x::errors::NIL
        })
    );
    auto breaker_config = x::breaker::default_config("cat");
    breaker_config.base_interval = 100 * x::telem::MILLISECOND;
    breaker_config.max_retries = 3;
    breaker_config.scale = 2;
    ReadTask
        read_task(t, ctx, breaker_config, std::move(mock_source), mock_writer_factory);
    read_task.start("start_cmd", cancel);
    x::defer::defer stop([&] { read_task.stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        ctx->snapshot().size(),
        3,
        std::chrono::seconds(3),
        std::chrono::milliseconds(10)
    );
    const auto statuses = ctx->snapshot();
    EXPECT_EQ(statuses[1].variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(statuses[1].description, "Next retry 1/3 in 0.1 s.");
    EXPECT_EQ(statuses[2].variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(statuses[2].message, "Task running");
}

/// @brief a source that returns one float64 reading for each of its inputs with each
/// read, and the error of the read in a script.
class ReadingSource final : public Source {
    std::vector<Input> bound;
    std::vector<std::pair<double, x::errors::Error>> script;
    std::shared_ptr<std::atomic<bool>> held;
    size_t reads = 0;

    [[nodiscard]] synnax::framer::WriterConfig writer_config() const override {
        return one_group_writer_config(
            channels_of(this->bound),
            synnax::framer::WriterMode::PersistStream
        );
    }

    [[nodiscard]] std::vector<Input> inputs() const override { return this->bound; }

public:
    /// @param held while true, a read gives no reading. Null never holds one.
    ReadingSource(
        std::vector<Input> bound,
        std::vector<std::pair<double, x::errors::Error>> script,
        std::shared_ptr<std::atomic<bool>> held = nullptr
    ):
        bound(std::move(bound)), script(std::move(script)), held(std::move(held)) {}

    ReadResult read(x::breaker::Breaker &, x::telem::Frame &fr) override {
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
        if (this->held != nullptr && this->held->load()) return {};
        if (this->reads >= this->script.size()) return {};
        const auto &[value, err] = this->script[this->reads++];
        for (const auto &in: this->bound)
            fr.emplace(in.ch.key, x::telem::Series(value));
        return {.error = err};
    }
};

/// @brief a context whose client reaches a Core that holds one task.
struct TaredTask {
    synnax::task::Task task;
    std::shared_ptr<synnax::task::testutil::Store> store;
    std::shared_ptr<task::MockContext> ctx;

    /// @param tares the tares that the Core holds for the task.
    explicit TaredTask(std::vector<synnax::task::Tare> tares = {}):
        task{.key = x::uuid::create(), .tares = std::move(tares)},
        store(std::make_shared<synnax::task::testutil::Store>(this->task)) {
        const auto client = std::make_shared<synnax::Synnax>(new_test_client());
        client->tasks = synnax::task::testutil::client(this->store);
        this->ctx = create_context(client);
    }

    /// @returns the variant of the answer to a command, or an empty string before it.
    [[nodiscard]] std::string answered(const std::string &cmd) const {
        for (const auto &status: this->ctx->snapshot())
            if (status.details.cmd == cmd) return status.variant;
        return "";
    }
};

/// @brief sends a command to read_task.
void send(ReadTask &read_task, const std::string &type, const std::string &key) {
    x::breaker::Breaker cancel;
    synnax::task::Command cmd{.type = type, .key = key};
    read_task.exec(cmd, cancel);
}

/// @brief it should apply a stored tare from the first frame, to a frame that comes
/// with a temporary read error too.
TEST(TestCommonReadTask, testTaresFrameOfTemporaryError) {
    x::breaker::Breaker cancel;
    const auto factory = std::make_shared<pipeline::testutil::WriterFactory>();
    const Input in{.ch = {.key = 1, .data_type = x::telem::FLOAT64_T}};
    const TaredTask tared({{.channel = 1, .offset = 5, .input = hash(in)}});
    auto breaker_config = x::breaker::default_config("tare");
    breaker_config.base_interval = x::telem::MILLISECOND;
    ReadTask read_task(
        tared.task,
        tared.ctx,
        breaker_config,
        std::make_unique<ReadingSource>(
            std::vector{in},
            std::vector<std::pair<double, x::errors::Error>>{
                {5.0, errors::TEMPORARY_HARDWARE_ERROR},
                {7.0, x::errors::NIL},
            }
        ),
        factory
    );
    read_task.start("start_cmd", cancel);
    x::defer::defer stop([&] { read_task.stop("", false); });
    ASSERT_EVENTUALLY_GE(factory->writes->size(), 2);
    read_task.stop("stop_cmd", true);
    EXPECT_EQ(factory->writes->at(0).at<double>(1, 0), 0.0);
    EXPECT_EQ(factory->writes->at(1).at<double>(1, 0), 2.0);
}

/// @brief it should scale a reading, then tare it, then convert it to the type of the
/// channel, for a frame with a temporary read error too.
TEST(TestCommonReadTask, testScalesThenTaresThenConverts) {
    x::breaker::Breaker cancel;
    const auto factory = std::make_shared<pipeline::testutil::WriterFactory>();
    const Input in{
        .ch = {.key = 1, .name = "PT-1", .data_type = x::telem::INT16_T},
        .curve = x::curve::LinearCurve{.slope = 10, .offset = 1},
    };
    const TaredTask tared({{.channel = 1, .offset = 1.5, .input = hash(in)}});
    auto breaker_config = x::breaker::default_config("scale");
    breaker_config.base_interval = x::telem::MILLISECOND;
    ReadTask read_task(
        tared.task,
        tared.ctx,
        breaker_config,
        std::make_unique<ReadingSource>(
            std::vector{in},
            std::vector<std::pair<double, x::errors::Error>>{
                {0.05, errors::TEMPORARY_HARDWARE_ERROR},
                {0.5, x::errors::NIL},
                {0.24, x::errors::NIL},
            }
        ),
        factory
    );
    read_task.start("start_cmd", cancel);
    x::defer::defer stop([&] { read_task.stop("", false); });
    ASSERT_EVENTUALLY_GE(factory->writes->size(), 3);
    read_task.stop("stop_cmd", true);
    const auto &writes = *factory->writes;
    ASSERT_EQ(writes.at(0).series->at(0).data_type(), x::telem::INT16_T);
    // The tare is 1.5, so the values before the conversion are 0, 4.5, and 1.9.
    EXPECT_EQ(writes.at(0).at<std::int16_t>(1, 0), 0);
    EXPECT_EQ(writes.at(1).at<std::int16_t>(1, 0), 4);
    EXPECT_EQ(writes.at(2).at<std::int16_t>(1, 0), 1);
}

/// @brief it should write each channel in the unit that the task states for it, also
/// when the channel does not have that unit yet, and the others in the unit they have.
TEST(TestCommonReadTask, WritesInTheStatedUnits) {
    x::breaker::Breaker cancel;
    const auto factory = std::make_shared<pipeline::testutil::WriterFactory>();
    const auto input = [](const synnax::channel::Key key) {
        return Input{
            .ch = {
                .key = key,
                .data_type = x::telem::FLOAT64_T,
                .unit = "psi",
                .unit_key = 3,
            },
        };
    };
    ReadTask read_task(
        synnax::task::Task{
            .key = x::uuid::create(),
            .channel_slots =
                std::vector<synnax::task::ChannelSlot>{
                    {.channel = 1, .unit = "bar"},
                    {.channel = 2},
                },
        },
        create_context(),
        x::breaker::default_config("units"),
        std::make_unique<ReadingSource>(
            std::vector{input(1), input(2)},
            std::vector<std::pair<double, x::errors::Error>>{{0.5, x::errors::NIL}}
        ),
        factory
    );
    ASSERT_TRUE(read_task.start("start_cmd", cancel));
    x::defer::defer stop([&] { read_task.stop("", false); });
    ASSERT_EVENTUALLY_GE(factory->writes->size(), 1);
    ASSERT_TRUE(read_task.stop("stop_cmd", true));
    EXPECT_EQ(
        factory->last_config().units,
        (synnax::framer::Units{
            {1, {.key = x::unit::NAMED_KEY, .text = "bar"}},
            {2, {.key = 3, .text = "psi"}},
        })
    );
}

/// @brief it should save a reading before the scale and the tare, in the time group of
/// the channel, for a frame with a temporary read error too.
TEST(TestCommonReadTask, testSavesReadingsBeforeTheScaleAndTheTare) {
    x::breaker::Breaker cancel;
    const auto factory = std::make_shared<pipeline::testutil::WriterFactory>();
    const Input in{
        .ch =
            {
                .key = 1,
                .name = "PT-1",
                .data_type = x::telem::FLOAT32_T,
                .unit = "psi",
                .unit_key = 3,
            },
        .curve = x::curve::LinearCurve{.slope = 10, .offset = 1},
        .raw_ch = synnax::channel::Channel{
            .key = 2,
            .name = "PT-1_raw",
            .data_type = x::telem::FLOAT64_T,
            .unit = "V",
        },
    };
    const TaredTask tared({{.channel = 1, .offset = 6, .input = hash(in)}});
    auto breaker_config = x::breaker::default_config("raw");
    breaker_config.base_interval = x::telem::MILLISECOND;
    ReadTask read_task(
        tared.task,
        tared.ctx,
        breaker_config,
        std::make_unique<ReadingSource>(
            std::vector{in},
            std::vector<std::pair<double, x::errors::Error>>{
                {0.5, errors::TEMPORARY_HARDWARE_ERROR},
                {0.75, x::errors::NIL},
            }
        ),
        factory
    );
    read_task.start("start_cmd", cancel);
    x::defer::defer stop([&] { read_task.stop("", false); });
    ASSERT_EVENTUALLY_GE(factory->writes->size(), 2);
    read_task.stop("stop_cmd", true);
    using Keys = std::vector<synnax::channel::Key>;
    EXPECT_EQ(factory->last_config().channels, (Keys{1, 2}));
    EXPECT_EQ(factory->last_config().time_groups, (std::vector<Keys>{{1, 2}}));
    EXPECT_EQ(factory->last_config().data_types.at(2), x::telem::FLOAT64_T);
    EXPECT_EQ(
        factory->last_config().units,
        (synnax::framer::Units{
            {1, {.key = 3, .text = "psi"}},
            {2, {.key = 0, .text = "V"}},
        })
    );
    const auto &writes = *factory->writes;
    EXPECT_EQ(writes.at(0).at<float>(1, 0), 0);
    EXPECT_EQ(writes.at(0).at<double>(2, 0), 0.5);
    EXPECT_EQ(writes.at(1).at<float>(1, 0), 2.5F);
    EXPECT_EQ(writes.at(1).at<double>(2, 0), 0.75);
}

/// @brief it should tare the first frame of a task that starts when the Driver boots,
/// and warn that another channel lost its tare.
TEST(TestCommonReadTask, testAutoStartsWithItsTares) {
    x::breaker::Breaker cancel;
    const auto factory = std::make_shared<pipeline::testutil::WriterFactory>();
    const Input in{.ch = {.key = 1, .name = "PT-1", .data_type = x::telem::FLOAT64_T}};
    const Input changed{
        .ch = {.key = 2, .name = "PT-2", .data_type = x::telem::FLOAT64_T},
        .settings = {{"port", 1}},
    };
    const TaredTask tared({
        {.channel = 1, .offset = 5, .input = hash(in)},
        {.channel = 2, .offset = 6, .input = "old"},
    });
    auto res = handle_config_err(
        tared.ctx,
        tared.task,
        {
            ConfigureResult{
                .task = std::make_unique<ReadTask>(
                    tared.task,
                    tared.ctx,
                    x::breaker::default_config("tare"),
                    std::make_unique<ReadingSource>(
                        std::vector{in, changed},
                        std::vector<std::pair<double, x::errors::Error>>(
                            5000,
                            {7, x::errors::NIL}
                        )
                    ),
                    factory
                ),
                .auto_start = true,
            },
            x::errors::NIL,
        },
        task::NO_COMMAND,
        cancel
    );
    x::defer::defer stop([&] { res.first->stop(false); });
    ASSERT_EVENTUALLY_GE(factory->writes->size(), 1);
    EXPECT_EQ(factory->writes->at(0).at<double>(1, 0), 2.0);
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        tared.ctx->last_status().message,
        "Tare cleared",
        std::chrono::seconds(5),
        std::chrono::milliseconds(1)
    );
}

/// @brief it should tare while it runs, then clear the tare once it stopped.
TEST(TestCommonReadTask, testTaresAndClearsByCommand) {
    x::breaker::Breaker cancel;
    const TaredTask tared;
    ReadTask read_task(
        tared.task,
        tared.ctx,
        x::breaker::default_config("tare"),
        std::make_unique<ReadingSource>(
            std::vector{Input{.ch = {.key = 1, .data_type = x::telem::FLOAT64_T}}},
            std::vector<std::pair<double, x::errors::Error>>(5000, {5, x::errors::NIL})
        ),
        std::make_shared<pipeline::testutil::WriterFactory>()
    );
    ASSERT_TRUE(read_task.start("start_cmd", cancel));
    x::defer::defer stop([&] { read_task.stop("", false); });
    send(read_task, TARE_CMD_TYPE, "tare_cmd");
    ASSERT_EVENTUALLY_EQ(tared.answered("tare_cmd"), synnax::status::VARIANT_SUCCESS);
    ASSERT_EQ(tared.store->tares().size(), 1);
    EXPECT_EQ(tared.store->tares()[0].offset, 5);
    read_task.stop("stop_cmd", true);
    send(read_task, CLEAR_TARE_CMD_TYPE, "clear_cmd");
    ASSERT_EVENTUALLY_EQ(tared.answered("clear_cmd"), synnax::status::VARIANT_SUCCESS);
    EXPECT_TRUE(tared.store->tares().empty());
}

/// @brief it should answer a tare that waits for a value when the task stops, before
/// the answer to the stop, and refuse a tare from then on.
TEST(TestCommonReadTask, testAnswersATareOnStop) {
    x::breaker::Breaker cancel;
    const TaredTask tared;
    ReadTask read_task(
        tared.task,
        tared.ctx,
        x::breaker::default_config("tare"),
        std::make_unique<ReadingSource>(
            std::vector{Input{.ch = {.key = 1, .data_type = x::telem::FLOAT64_T}}},
            std::vector<std::pair<double, x::errors::Error>>{}
        ),
        std::make_shared<pipeline::testutil::WriterFactory>()
    );
    ASSERT_TRUE(read_task.start("start_cmd", cancel));
    send(read_task, TARE_CMD_TYPE, "tare_cmd");
    read_task.stop("stop_cmd", true);
    // The answer to the stop can still wait for the write of another status.
    ASSERT_EVENTUALLY_EQ(tared.answered("stop_cmd"), synnax::status::VARIANT_SUCCESS);
    std::vector<std::string> answers;
    for (const auto &status: tared.ctx->snapshot())
        if (!status.details.cmd.empty()) answers.push_back(status.details.cmd);
    EXPECT_EQ(answers, (std::vector<std::string>{"start_cmd", "tare_cmd", "stop_cmd"}));
    EXPECT_EQ(tared.answered("tare_cmd"), synnax::status::VARIANT_ERROR);
    send(read_task, TARE_CMD_TYPE, "late_cmd");
    ASSERT_EVENTUALLY_EQ(tared.answered("late_cmd"), synnax::status::VARIANT_ERROR);
    EXPECT_FALSE(tared.ctx->last_status().details.running);
}

/// @brief it should warn while the task runs that an integer channel drops the fraction
/// of its scaled values, then that a value does not fit.
TEST(TestCommonReadTask, testWarnsOfScaledValuesTheChannelDoesNotHold) {
    x::breaker::Breaker cancel;
    const auto factory = std::make_shared<pipeline::testutil::WriterFactory>();
    synnax::task::Task t;
    t.key = x::uuid::create();
    const auto ctx = create_context();
    const auto held = std::make_shared<std::atomic<bool>>(true);
    ReadTask read_task(
        t,
        ctx,
        x::breaker::default_config("scale"),
        std::make_unique<ReadingSource>(
            std::vector{Input{
                .ch = {.key = 1, .name = "PT-1", .data_type = x::telem::UINT8_T},
                .curve = x::curve::LinearCurve{.slope = 1000, .offset = 0},
            }},
            std::vector<std::pair<double, x::errors::Error>>{{2.5, x::errors::NIL}},
            held
        ),
        factory
    );
    ASSERT_TRUE(read_task.start("start_cmd", cancel));
    x::defer::defer stop([&] { read_task.stop("", false); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    EXPECT_EQ(ctx->snapshot()[1].variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(ctx->snapshot()[1].message, "Scaled values lose their fraction");
    held->store(false);
    // The status changes at most once per second.
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        ctx->snapshot().back().message,
        std::string("Scaled values do not fit"),
        std::chrono::seconds(5),
        std::chrono::milliseconds(1)
    );
    read_task.stop("stop_cmd", true);
    ASSERT_EQ(factory->writes->size(), 1);
    EXPECT_EQ(factory->writes->at(0).at<std::uint8_t>(1, 0), 255);
}

/// @brief it should warn of the channels with no scale that the source truncated.
TEST(TestCommonReadTask, testWarnsOfTruncatedChannels) {
    x::breaker::Breaker cancel;
    const auto ctx = create_context();
    ReadTask read_task(
        synnax::task::Task{.key = x::uuid::create()},
        ctx,
        x::breaker::default_config("truncated"),
        std::make_unique<ScriptedSource>(
            std::vector<ReadResult>{{.truncated = {"PT-1 (int32)"}}}
        ),
        std::make_shared<pipeline::testutil::WriterFactory>()
    );
    ASSERT_TRUE(read_task.start("start_cmd", cancel));
    x::defer::defer stop([&] { read_task.stop("", false); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    EXPECT_EQ(ctx->snapshot()[1].variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(ctx->snapshot()[1].message, "Values lose their fraction");
}

/// @brief it should send no queued status while the stop of a removed task waits on
/// hardware.
TEST(TestCommonReadTask, testRemovalSendsNoQueuedStatus) {
    x::breaker::Breaker cancel;
    const auto
        mock_writer_factory = std::make_shared<pipeline::testutil::WriterFactory>();
    synnax::task::Task t;
    t.key = x::uuid::create();
    const auto ctx = create_context();
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    const auto s = x::telem::Series(x::telem::Timestamp::now());
    for (int i = 0; i < 30; i++)
        reads->emplace_back(i, s.deep_copy());
    std::promise<void> release;
    auto source = std::make_unique<BlockingStopSource>(
        std::make_unique<MockSource>(
            reads,
            std::make_shared<std::vector<x::errors::Error>>(std::vector{
                x::errors::NIL,
                errors::TEMPORARY_HARDWARE_ERROR,
                x::errors::NIL
            })
        ),
        release.get_future().share()
    );
    const auto *blocking = source.get();
    auto breaker_config = x::breaker::default_config("cat");
    breaker_config.base_interval = 10 * x::telem::MILLISECOND;
    ReadTask read_task(t, ctx, breaker_config, std::move(source), mock_writer_factory);
    std::thread stopper;
    read_task.start("start_cmd", cancel);
    x::defer::defer stop([&] {
        release.set_value();
        if (stopper.joinable()) stopper.join();
        read_task.stop("", false);
    });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    // The recovery read follows the warning inside the window, so its status waits.
    std::this_thread::sleep_for(std::chrono::milliseconds(100));
    stopper = std::thread([&] { read_task.stop(true); });
    ASSERT_EVENTUALLY_TRUE(blocking->stopping.load());
    std::this_thread::sleep_for(std::chrono::milliseconds(1500));
    EXPECT_EQ(ctx->snapshot().size(), 2);
}

/// @brief it should log a warning that repeats only once.
TEST(TestCommonReadTask, testRepeatedWarningLogsOnce) {
    WarningSink sink;
    ScriptedRead({{.warning = FIRST_WARNING}}).run(5);
    EXPECT_EQ(sink.count(FIRST_WARNING.description), 1);
}

/// @brief it should log a warning again when its description changes.
TEST(TestCommonReadTask, testChangedWarningLogs) {
    WarningSink sink;
    ScriptedRead(
        {{.warning = FIRST_WARNING},
         {.warning = SECOND_WARNING},
         {.warning = FIRST_WARNING}}
    ).run(5);
    EXPECT_EQ(sink.count(FIRST_WARNING.description), 2);
    EXPECT_EQ(sink.count(SECOND_WARNING.description), 1);
}

/// @brief it should log a warning again when only its message changes.
TEST(TestCommonReadTask, testChangedWarningMessageLogs) {
    WarningSink sink;
    const Warning changed{
        .message = "Slow read",
        .description = FIRST_WARNING.description,
    };
    ScriptedRead({{.warning = FIRST_WARNING}, {.warning = changed}}).run(5);
    EXPECT_EQ(sink.count(FIRST_WARNING.message), 1);
    EXPECT_EQ(sink.count(changed.message), 1);
}

/// @brief it should log a warning that has no description only once.
TEST(TestCommonReadTask, testWarningWithoutDescriptionLogsOnce) {
    WarningSink sink;
    ScriptedRead({{.warning = {.message = FIRST_WARNING.message}}}).run(5);
    EXPECT_EQ(sink.count(FIRST_WARNING.message), 1);
}

/// @brief it should log a warning again when it returns after a clean read.
TEST(TestCommonReadTask, testWarningLogsAfterRecovery) {
    WarningSink sink;
    ScriptedRead({{.warning = FIRST_WARNING}, {}, {.warning = FIRST_WARNING}}).run(5);
    EXPECT_EQ(sink.count(FIRST_WARNING.description), 2);
}

/// @brief it should log a warning again when it returns after a temporary error.
TEST(TestCommonReadTask, testWarningLogsAfterTemporaryError) {
    WarningSink sink;
    ScriptedRead(
        {{.warning = FIRST_WARNING},
         {.error = errors::TEMPORARY_HARDWARE_ERROR},
         {.warning = FIRST_WARNING}}
    ).run(5);
    EXPECT_EQ(sink.count(FIRST_WARNING.description), 2);
}

/// @brief it should not log a read that ends because the task stopped as an error.
TEST(TestCommonReadTask, testNominalShutdownLogsNoError) {
    ErrorSink sink;
    ScriptedRead({{.error = errors::NOMINAL_SHUTDOWN_ERROR}}).run(1);
    EXPECT_EQ(sink.count(errors::NOMINAL_SHUTDOWN_ERROR.type()), 0);
}

/// @brief it should log a warning once in each run.
TEST(TestCommonReadTask, testWarningLogsOnceEachRun) {
    WarningSink sink;
    const ScriptedRead read({{.warning = FIRST_WARNING}});
    read.run(3);
    EXPECT_EQ(sink.count(FIRST_WARNING.description), 1);
    read.run(3);
    EXPECT_EQ(sink.count(FIRST_WARNING.description), 2);
}

/// @brief it should show the note of a read in the status with no warning, and log
/// none.
TEST(TestCommonReadTask, testShowsNoteOfRead) {
    WarningSink sink;
    const ScriptedRead read({{.note = "No value yet"}});
    x::breaker::Breaker cancel;
    read.task->start("start_cmd", cancel);
    x::defer::defer stop([&] { read.task->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_EQ(read.ctx->last_status().description, "No value yet");
    EXPECT_EQ(read.ctx->last_status().variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(sink.count("No value yet"), 0);
}

/// @brief it should show the warning of lost fractions over the note of the same read.
TEST(TestCommonReadTask, testWarnsOfTruncatedChannelsOverNote) {
    const ScriptedRead read(
        {{.note = "No value yet", .truncated = {"PT-1 (int32)"}}},
        x::telem::TimeSpan(0)
    );
    x::breaker::Breaker cancel;
    read.task->start("start_cmd", cancel);
    x::defer::defer stop([&] { read.task->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(read.source->reads.load(), 2);
    ASSERT_EVENTUALLY_EQ(read.ctx->last_status().message, "Values lose their fraction");
    const auto status = read.ctx->last_status();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(
        status.description,
        "The Driver drops the fraction of each value in channel PT-1 (int32). To keep "
        "it, use a float channel."
    );
}

/// @brief it should never show the note of an earlier read when a warning clears.
TEST(TestCommonReadTask, testClearsWarningWithNewNote) {
    // With no status window, each change of the status goes out at once.
    const ScriptedRead read(
        {{.note = "old"}, {.error = errors::TEMPORARY_HARDWARE_ERROR}, {.note = "new"}},
        x::telem::TimeSpan(0)
    );
    x::breaker::Breaker cancel;
    read.task->start("start_cmd", cancel);
    x::defer::defer stop([&] { read.task->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_EQ(read.ctx->last_status().description, "new");
    const auto statuses = read.ctx->snapshot();
    const auto warned = std::ranges::find(
        statuses,
        std::string("Failed to read data"),
        &synnax::task::Status::message
    );
    EXPECT_EQ(
        std::ranges::find(
            warned,
            statuses.end(),
            std::string("old"),
            &synnax::task::Status::description
        ),
        statuses.end()
    );
}

/// @brief it should parse valid base read task configuration.
TEST(BaseReadTaskConfigTest, testValidConfig) {
    const x::json::json j{
        {"data_saving_disabled", true},
        {"sample_rate", 100.0},
        {"stream_rate", 50.0}
    };

    auto p = x::json::Parser(j);
    const auto cfg = BaseReadTaskConfig(p);
    ASSERT_NIL(p.error());
    EXPECT_TRUE(cfg.data_saving_disabled);
    EXPECT_EQ(cfg.sample_rate, x::telem::Rate(100.0));
    EXPECT_EQ(cfg.stream_rate, x::telem::Rate(50.0));
}

/// @brief it should default data_saving_disabled to false when not specified.
TEST(BaseReadTaskConfigTest, testDefaultDataSaving) {
    const x::json::json j{{"sample_rate", 100.0}, {"stream_rate", 50.0}};

    auto p = x::json::Parser(j);
    const auto cfg = BaseReadTaskConfig(p);
    ASSERT_NIL(p.error());
    EXPECT_FALSE(cfg.data_saving_disabled);
    EXPECT_EQ(cfg.sample_rate, x::telem::Rate(100.0));
    EXPECT_EQ(cfg.stream_rate, x::telem::Rate(50.0));
}

/// @brief it should accept equal sample and stream rates.
TEST(BaseReadTaskConfigTest, testEqualRates) {
    const x::json::json j{{"sample_rate", 100.0}, {"stream_rate", 100.0}};

    auto p = x::json::Parser(j);
    const auto cfg = BaseReadTaskConfig(p);
    ASSERT_NIL(p.error());
    EXPECT_EQ(cfg.sample_rate, x::telem::Rate(100.0));
    EXPECT_EQ(cfg.stream_rate, x::telem::Rate(100.0));
}

/// @brief it should fall back to the schema default when sample_rate is missing.
TEST(BaseReadTaskConfigTest, testMissingSampleRate) {
    const x::json::json j{{"stream_rate", 5.0}};

    auto p = x::json::Parser(j);
    const auto cfg = BaseReadTaskConfig(p);
    ASSERT_NIL(p.error());
    EXPECT_EQ(cfg.sample_rate, x::telem::Rate(10));
    EXPECT_EQ(cfg.stream_rate, x::telem::Rate(5));
}

/// @brief it should fall back to the schema default when stream_rate is missing.
TEST(BaseReadTaskConfigTest, testMissingStreamRate) {
    const x::json::json j{{"sample_rate", 100.0}};

    auto p = x::json::Parser(j);
    const auto cfg = BaseReadTaskConfig(p);
    ASSERT_NIL(p.error());
    EXPECT_EQ(cfg.sample_rate, x::telem::Rate(100));
    EXPECT_EQ(cfg.stream_rate, x::telem::Rate(5));
}

/// @brief it should return validation error for negative sample_rate.
TEST(BaseReadTaskConfigTest, testNegativeSampleRate) {
    const x::json::json j{{"sample_rate", -100.0}, {"stream_rate", 50.0}};

    auto p = x::json::Parser(j);
    [[maybe_unused]] auto _ = BaseReadTaskConfig(p);
    ASSERT_MATCHES(p.error(), x::errors::VALIDATION);
}

/// @brief it should return validation error for negative stream_rate.
TEST(BaseReadTaskConfigTest, testNegativeStreamRate) {
    const x::json::json j{{"sample_rate", 100.0}, {"stream_rate", -50.0}};

    auto p = x::json::Parser(j);
    [[maybe_unused]] auto _ = BaseReadTaskConfig(p);
    ASSERT_MATCHES(p.error(), x::errors::VALIDATION);
}

/// @brief it should reject a stream rate above the sample rate on the stream rate.
TEST(BaseReadTaskConfigTest, testSampleRateLessThanStreamRate) {
    const x::json::json j{{"sample_rate", 25.0}, {"stream_rate", 50.0}};

    auto p = x::json::Parser(j);
    const auto cfg = BaseReadTaskConfig(p);
    ASSERT_MATCHES(p.error(), x::errors::VALIDATION);
    EXPECT_TRUE(p.field_has_err("stream_rate"));
    EXPECT_FALSE(p.field_has_err("sample_rate"));
    EXPECT_EQ(cfg.sample_rate, x::telem::Rate(25));
    EXPECT_EQ(cfg.stream_rate, x::telem::Rate(50));
}

/// @brief it should move only the default of a rate that is absent.
TEST(BaseReadTaskConfigTest, testFitsAbsentRate) {
    struct Case {
        x::json::json config;
        double sample_rate, stream_rate;
    };
    const std::vector<Case> cases{
        {x::json::json::object(), 10, 5},
        {{{"sample_rate", 2.0}}, 2, 2},
        {{{"sample_rate", 100.0}}, 100, 5},
        {{{"stream_rate", 50.0}}, 50, 50},
        {{{"sample_rate", 2.0}, {"stream_rate", 2.0}}, 2, 2},
    };
    for (const auto &[config, sample_rate, stream_rate]: cases) {
        SCOPED_TRACE(config.dump());
        auto p = x::json::Parser(config);
        const auto cfg = BaseReadTaskConfig(p);
        ASSERT_NIL(p.error());
        EXPECT_EQ(cfg.sample_rate, x::telem::Rate(sample_rate));
        EXPECT_EQ(cfg.stream_rate, x::telem::Rate(stream_rate));
    }
}

/// @brief it should refuse a sample rate too many times the stream rate.
TEST(BaseReadTaskConfigTest, testRateRatioTooLarge) {
    const x::json::json j{{"sample_rate", 1e17}, {"stream_rate", 1.0}};
    auto p = x::json::Parser(j);
    const auto cfg = BaseReadTaskConfig(p);
    ASSERT_MATCHES(p.error(), x::errors::VALIDATION);
    EXPECT_TRUE(p.field_has_err("sample_rate"));
    EXPECT_EQ(cfg.chan_samples_per_read(), 0);
}

/// @brief it should accept a sample rate at the largest allowed multiple of the stream
/// rate.
TEST(BaseReadTaskConfigTest, testRateRatioAtBound) {
    const x::json::json j{
        {"sample_rate", static_cast<double>(MAX_SAMPLES_PER_READ)},
        {"stream_rate", 1.0}
    };
    auto p = x::json::Parser(j);
    const auto cfg = BaseReadTaskConfig(p);
    ASSERT_NIL(p.error());
    EXPECT_EQ(cfg.chan_samples_per_read(), MAX_SAMPLES_PER_READ);
}

/// @brief it should refuse a read that holds too many samples across its channels.
TEST(BaseReadTaskConfigTest, testReadSizeTooLarge) {
    x::json::Parser p(x::json::json::object());
    BaseReadTaskConfig::check_read_size(p, MAX_SAMPLES_PER_READ / 10, 11);
    ASSERT_MATCHES(p.error(), x::errors::VALIDATION);
    EXPECT_TRUE(p.field_has_err("sample_rate"));
}

/// @brief it should refuse a read size whose product does not fit in a size_t.
TEST(BaseReadTaskConfigTest, testReadSizeOverflows) {
    x::json::Parser p(x::json::json::object());
    BaseReadTaskConfig::check_read_size(
        p,
        std::numeric_limits<std::size_t>::max() / 2 + 1,
        2
    );
    ASSERT_MATCHES(p.error(), x::errors::VALIDATION);
}

/// @brief it should accept a read size at the bound.
TEST(BaseReadTaskConfigTest, testReadSizeAtBound) {
    x::json::Parser p(x::json::json::object());
    BaseReadTaskConfig::check_read_size(p, MAX_SAMPLES_PER_READ / 10, 10);
    ASSERT_NIL(p.error());
}

/// @brief it should accept missing stream_rate when marked as optional.
TEST(BaseReadTaskConfigTest, testStreamRateOptional) {
    const x::json::json j{
        {"sample_rate", 100.0},
        {"data_saving_disabled", true}
        // No stream_rate provided
    };

    auto p = x::json::Parser(j);
    const auto cfg = BaseReadTaskConfig(p, TimingConfig(), false);
    ASSERT_NIL(p.error());
    EXPECT_EQ(cfg.sample_rate, x::telem::Rate(100.0));
    EXPECT_TRUE(cfg.data_saving_disabled);
}

/// @brief it should transfer buffer data to frame for single channel.
TEST(TestCommonReadTask, testTransferBufSingleChannel) {
    const std::vector buf = {1.0, 2.0, 3.0};
    x::telem::Frame fr;
    fr.reserve(1);
    fr.emplace(1, x::telem::Series(x::telem::FLOAT64_T, 3));

    transfer_buf(buf, fr, 1, 3);

    EXPECT_EQ(fr.series->at(0).size(), 3);
    EXPECT_EQ(fr.series->at(0).at<double>(0), 1.0);
    EXPECT_EQ(fr.series->at(0).at<double>(1), 2.0);
    EXPECT_EQ(fr.series->at(0).at<double>(2), 3.0);
}

/// @brief it should transfer buffer data to frame for multiple channels.
TEST(TestCommonReadTask, testTransferBufMultipleChannels) {
    const std::vector buf =
        {1.0, 2.0, 3.0, 4.0, 5.0, 6.0}; // 2 channels, 3 samples each
    x::telem::Frame fr;
    fr.reserve(2);
    fr.emplace(1, x::telem::Series(x::telem::FLOAT64_T, 3));
    fr.emplace(2, x::telem::Series(x::telem::FLOAT64_T, 3));

    transfer_buf(buf, fr, 2, 3);

    EXPECT_EQ(fr.series->at(0).size(), 3);
    EXPECT_EQ(fr.series->at(0).at<double>(0), 1.0);
    EXPECT_EQ(fr.series->at(0).at<double>(1), 2.0);
    EXPECT_EQ(fr.series->at(0).at<double>(2), 3.0);

    EXPECT_EQ(fr.series->at(1).size(), 3);
    EXPECT_EQ(fr.series->at(1).at<double>(0), 4.0);
    EXPECT_EQ(fr.series->at(1).at<double>(1), 5.0);
    EXPECT_EQ(fr.series->at(1).at<double>(2), 6.0);
}

/// @brief it should transfer buffer data to frame for integer type channels.
TEST(TestCommonReadTask, testTransferBufIntegerType) {
    const std::vector buf = {1, 2, 3, 4}; // 2 channels, 2 samples each
    x::telem::Frame fr;
    fr.reserve(2);
    fr.emplace(1, x::telem::Series(x::telem::INT32_T, 2));
    fr.emplace(2, x::telem::Series(x::telem::INT32_T, 2));

    transfer_buf(buf, fr, 2, 2);

    EXPECT_EQ(fr.series->at(0).size(), 2);
    EXPECT_EQ(fr.series->at(0).at<int32_t>(0), 1);
    EXPECT_EQ(fr.series->at(0).at<int32_t>(1), 2);

    EXPECT_EQ(fr.series->at(1).size(), 2);
    EXPECT_EQ(fr.series->at(1).at<int32_t>(0), 3);
    EXPECT_EQ(fr.series->at(1).at<int32_t>(1), 4);
}

/// @brief it should show a license warning while its writer waits for a license, and
/// clear it once the writer has stayed open for the warning delay.
TEST(TestCommonReadTask, WarnsWhileWaitingForALicense) {
    x::breaker::Breaker cancel;
    const auto factory = std::make_shared<pipeline::testutil::WriterFactory>();
    factory->refusal = synnax::errors::LICENSE_MISSING;
    factory->refusing = true;
    synnax::task::Task t;
    t.key = x::uuid::create();
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    ctx->warning_delay = x::telem::MILLISECOND * 50;
    auto reads = one_frame();
    ReadTask read_task(
        t,
        ctx,
        x::breaker::Config{
            .name = "license",
            .base_interval = x::telem::MILLISECOND,
            .max_retries = x::breaker::RETRY_INFINITELY,
            .scale = 1,
        },
        std::make_unique<MockSource>(reads),
        factory
    );
    read_task.start("start_cmd", cancel);
    x::defer::defer stop([&] { read_task.stop("stop_cmd", true); });
    const auto shows = [&](const std::string &message) {
        const auto statuses = ctx->snapshot();
        return !statuses.empty() && statuses.back().message == message;
    };
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        std::ranges::any_of(
            ctx->snapshot(),
            [](const auto &s) { return s.message == "Waiting for a license"; }
        ),
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
    factory->refusing = false;
    // A status that answers no command goes out at most once per second.
    ASSERT_EVENTUALLY_FALSE_WITH_TIMEOUT(
        shows("Waiting for a license"),
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
}

/// @brief it should show "Failed to reach the Core" once its writer has failed to
/// open for the warning delay.
TEST(TestCommonReadTask, WarnsAfterTheDelayWhileTheCoreFails) {
    x::breaker::Breaker cancel;
    const auto factory = std::make_shared<pipeline::testutil::WriterFactory>();
    factory->refusal = freighter::TRANSPORT;
    factory->refusing = true;
    synnax::task::Task t;
    t.key = x::uuid::create();
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    ctx->warning_delay = x::telem::MILLISECOND * 20;
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    ReadTask read_task(
        t,
        ctx,
        x::breaker::Config{
            .name = "transport",
            .base_interval = x::telem::MILLISECOND,
            .max_retries = x::breaker::RETRY_INFINITELY,
            .scale = 1,
        },
        std::make_unique<MockSource>(reads),
        factory
    );
    read_task.start("start_cmd", cancel);
    x::defer::defer stop([&] { read_task.stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        std::ranges::any_of(
            ctx->snapshot(),
            [](const auto &s) { return s.message == "Failed to reach the Core"; }
        ),
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
}
}
