// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
#include <chrono>
#include <condition_variable>
#include <deque>
#include <mutex>
#include <stdexcept>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/common/scan_task.h"
#include "driver/outbox/testutil/testutil.h"
#include "driver/pipeline/testutil/pipeline.h"

namespace driver::common {
/// @brief how long a spec waits for the statuses of a scan task.
constexpr auto TIMEOUT = std::chrono::seconds(4);
/// @brief how often a spec checks the statuses of a scan task while it waits.
constexpr auto INTERVAL = std::chrono::milliseconds(1);

/// @brief returns a scan config that scans at rate.
synnax::task::ScanConfig
scan_config(const x::telem::Rate rate, const bool disabled = false) {
    synnax::task::ScanConfig cfg;
    cfg.rate = rate;
    cfg.disabled = disabled;
    return cfg;
}

/// @brief creates a mock task context with no client and an open outbox.
std::shared_ptr<task::MockContext> create_context() {
    return std::make_shared<task::MockContext>(
        nullptr,
        ::driver::outbox::testutil::open({})
    );
}

/// @brief the command that MockScanner answers with its own status.
const std::string ANSWERED_CMD_TYPE = "answered";

class MockScanner final : public Scanner {
public:
    size_t scan_count = 0;
    std::vector<x::errors::Error> scan_errors;
    /// @brief the scan count of the context of each scan.
    std::vector<std::size_t> counts;

    size_t start_count = 0;
    std::vector<x::errors::Error> start_errors;

    size_t stop_count = 0;
    std::vector<x::errors::Error> stop_errors;

    /// @brief the status data after each scan.
    std::vector<std::optional<x::json::json::object_t>> data;

    [[nodiscard]] ScannerConfig config() const override {
        return ScannerConfig{.log_prefix = "[mock] "};
    }

    [[nodiscard]] std::optional<x::json::json::object_t> status_data() const override {
        if (this->scan_count == 0 || this->scan_count > this->data.size())
            return std::nullopt;
        return this->data[this->scan_count - 1];
    }

    /// @brief answers a command of ANSWERED_CMD_TYPE with its own status.
    bool exec(
        synnax::task::Command &cmd,
        const synnax::task::Task &task,
        const std::shared_ptr<task::Context> &ctx
    ) override {
        if (cmd.type != ANSWERED_CMD_TYPE) return false;
        synnax::task::Status status;
        status.owner = synnax::task::resource_id(task.key);
        status.variant = synnax::status::VARIANT_SUCCESS;
        status.message = "Answered";
        status.details.cmd = cmd.key;
        ctx->set_status(status);
        return true;
    }

    explicit MockScanner(
        const std::vector<x::errors::Error> &scan_errors_ = {},
        const std::vector<x::errors::Error> &start_errors_ = {},
        const std::vector<x::errors::Error> &stop_errors_ = {}
    ):
        scan_errors(scan_errors_),
        start_errors(start_errors_),
        stop_errors(stop_errors_) {}

    x::errors::Error start() override {
        if (this->start_count >= start_errors.size()) return x::errors::NIL;
        return start_errors[this->start_count++];
    }

    x::errors::Error stop() override {
        if (this->stop_count >= stop_errors.size()) return x::errors::NIL;
        return stop_errors[this->stop_count++];
    }

    x::errors::Error scan(const ScannerContext &ctx) override {
        auto err = x::errors::NIL;
        if (this->scan_count < this->scan_errors.size())
            err = this->scan_errors[this->scan_count];
        this->counts.push_back(ctx.count);
        this->scan_count++;
        return err;
    }
};

/// @brief a stream of signal frames that a test sends to a scan task.
class SignalQueue {
    std::mutex mu;
    std::condition_variable cv;
    std::deque<x::telem::Frame> frames;
    size_t sent = 0;
    size_t taken = 0;
    size_t handled = 0;
    bool closed = false;

public:
    /// @brief sends the frame, and blocks until the reader handles it.
    void send(x::telem::Frame frame) {
        std::unique_lock lock(this->mu);
        this->frames.push_back(std::move(frame));
        const auto seq = ++this->sent;
        this->cv.notify_all();
        this->cv.wait(lock, [&] { return this->handled >= seq || this->closed; });
    }

    /// @brief marks the frames read before as handled, then blocks until the next frame
    /// arrives or the queue closes.
    std::pair<x::telem::Frame, x::errors::Error> read() {
        std::unique_lock lock(this->mu);
        this->handled = this->taken;
        this->cv.notify_all();
        this->cv.wait(lock, [&] { return !this->frames.empty() || this->closed; });
        if (this->closed) return {x::telem::Frame{}, x::errors::Error("closed")};
        auto frame = std::move(this->frames.front());
        this->frames.pop_front();
        this->taken++;
        return {std::move(frame), x::errors::NIL};
    }

    void close() {
        std::lock_guard lock(this->mu);
        this->closed = true;
        this->cv.notify_all();
    }

    /// @brief returns whether the reader closed the queue.
    bool is_closed() {
        std::lock_guard lock(this->mu);
        return this->closed;
    }
};

class QueueStreamer final : public pipeline::Streamer {
    std::shared_ptr<SignalQueue> queue;

public:
    explicit QueueStreamer(std::shared_ptr<SignalQueue> queue):
        queue(std::move(queue)) {}

    std::pair<x::telem::Frame, x::errors::Error> read() override {
        return this->queue->read();
    }

    x::errors::Error close() override { return x::errors::NIL; }

    void close_send() override { this->queue->close(); }

    x::errors::Error set_channels(
        const std::vector<synnax::channel::Key> &,
        const synnax::framer::Units &
    ) override {
        return x::errors::NIL;
    }
};

class MockClusterAPI : public ClusterAPI {
public:
    std::shared_ptr<pipeline::testutil::StreamerFactory> streamer_factory;
    std::vector<synnax::channel::Channel> signal_channels;
    /// @brief the channel names that each retrieve_channels call asked for.
    std::vector<std::vector<std::string>> requested_channels;
    /// @brief the channel keys of each streamer that open_streamer opened.
    std::vector<std::vector<synnax::channel::Key>> streamed_channels;
    /// @brief the signal stream that open_streamer opens, when set.
    std::shared_ptr<SignalQueue> signals;

    std::pair<std::unique_ptr<pipeline::Streamer>, x::errors::Error>
    open_streamer(synnax::framer::StreamerConfig config) override {
        this->streamed_channels.push_back(config.channels);
        if (this->signals)
            return {std::make_unique<QueueStreamer>(this->signals), x::errors::NIL};
        if (streamer_factory) return streamer_factory->open_streamer(config, nullptr);
        return {nullptr, x::errors::NIL};
    }

    std::pair<std::vector<synnax::channel::Channel>, x::errors::Error>
    retrieve_channels(const std::vector<std::string> &names) override {
        this->requested_channels.push_back(names);
        return {signal_channels, x::errors::NIL};
    }
};

/// @brief a scanner that records the commands and the signals it gets.
class RecordingScanner final : public Scanner {
public:
    std::vector<std::string> signals;
    std::atomic<size_t> scans = 0;
    std::mutex mu;
    std::vector<synnax::task::Command> commands;
    std::vector<std::pair<std::string, std::vector<std::string>>> received;
    std::atomic<bool> throws = false;

    explicit RecordingScanner(std::vector<std::string> signals = {}):
        signals(std::move(signals)) {}

    [[nodiscard]] ScannerConfig config() const override {
        return ScannerConfig{.log_prefix = "[test] ", .signals = this->signals};
    }

    x::errors::Error scan(const ScannerContext &) override {
        this->scans++;
        if (this->throws) throw std::runtime_error("scan failed");
        return x::errors::NIL;
    }

    bool exec(
        synnax::task::Command &cmd,
        const synnax::task::Task &,
        const std::shared_ptr<task::Context> &
    ) override {
        std::lock_guard lock(this->mu);
        this->commands.push_back(cmd);
        return true;
    }

    void on_signal(
        const synnax::channel::Channel &ch,
        const x::telem::Series &series
    ) override {
        std::lock_guard lock(this->mu);
        this->received.emplace_back(ch.handle, series.strings());
    }
};

/// @brief returns a task record on rack 1.
synnax::task::Task new_rack_task() {
    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "Test Scan Task";
    return task;
}

/// @brief execs the command of type with key on scan_task, which runs task.
void exec(
    ScanTask &scan_task,
    const synnax::task::Task &task,
    const std::string &type,
    const std::string &key
) {
    synnax::task::Command cmd{.task = task.key, .type = type, .key = key};
    x::breaker::Breaker cancel;
    scan_task.exec(cmd, cancel);
}

/// @brief it should delegate unknown commands to scanner exec handler.
TEST(TestScanTask, testCustomCommandDelegation) {
    x::breaker::Breaker cancel;
    auto scanner = std::make_unique<RecordingScanner>();
    auto *scanner_ptr = scanner.get();
    const auto task = new_rack_task();
    ScanTask scan_task(
        std::move(scanner),
        create_context(),
        task,
        x::breaker::Config{},
        scan_config(x::telem::HERTZ * 1),
        std::make_unique<MockClusterAPI>()
    );
    synnax::task::Command cmd{
        .task = task.key,
        .type = "custom_command",
        .key = "test_cmd",
        .args = x::json::json{{"arg", "value"}}
    };
    cancel.start();
    scan_task.exec(cmd, cancel);
    cancel.stop();
    std::lock_guard lock(scanner_ptr->mu);
    ASSERT_EQ(scanner_ptr->commands.size(), 1);
    EXPECT_EQ(scanner_ptr->commands[0].type, "custom_command");
    EXPECT_EQ(scanner_ptr->commands[0].key, "test_cmd");
}

/// @brief builds a scan task over a mock scanner that fails each scan in scan_errors
/// and each start in start_errors.
inline std::unique_ptr<ScanTask> new_test_task(
    const std::shared_ptr<task::MockContext> &ctx,
    const synnax::task::Task &task,
    const std::vector<x::errors::Error> &scan_errors = {},
    const std::vector<x::errors::Error> &start_errors = {},
    const std::vector<std::optional<x::json::json::object_t>> &data = {}
) {
    auto cluster_api = std::make_unique<MockClusterAPI>();
    // The signal thread dereferences the streamer, and the mock hands back a null
    // one unless it has a factory.
    cluster_api
        ->streamer_factory = std::make_shared<pipeline::testutil::StreamerFactory>(
        std::vector<x::errors::Error>{},
        std::make_shared<std::vector<pipeline::testutil::StreamerConfig>>(
            std::vector{pipeline::testutil::StreamerConfig{
                std::make_shared<std::vector<x::telem::Frame>>(),
                nullptr,
                x::errors::NIL
            }}
        )
    );
    auto scanner = std::make_unique<MockScanner>(
        scan_errors,
        start_errors,
        std::vector<x::errors::Error>{}
    );
    scanner->data = data;
    return std::make_unique<ScanTask>(
        std::move(scanner),
        ctx,
        task,
        x::breaker::Config{},
        scan_config(x::telem::HERTZ * 1),
        std::move(cluster_api)
    );
}

/// @brief builds the task record the command tests run against.
inline synnax::task::Task new_test_task_record() {
    synnax::task::Task task;
    task.key = x::uuid::create();
    task.name = "Test Scan Task";
    task.config_hash = "hash-1";
    return task;
}

/// @brief it should report itself as running while the scan loop is live, and as not
/// running once it stops.
TEST(TestScanTask, testRunningTransitions) {
    const auto ctx = create_context();
    const auto task = new_test_task_record();
    const auto scan_task = new_test_task(ctx, task);

    scan_task->start();
    x::defer::defer stop([&] { scan_task->stop(false); });
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 1);
    EXPECT_TRUE(ctx->snapshot()[0].details.running);
    EXPECT_EQ(ctx->snapshot()[0].message, "Started scan task");

    scan_task->stop(false);
    ASSERT_EQ(ctx->snapshot().size(), 2);
    EXPECT_FALSE(ctx->snapshot()[1].details.running);
    EXPECT_EQ(ctx->snapshot()[1].message, "Stopped scan task");
}

/// @brief it should send no status on a stop before a reconfigure, as the task can be
/// deleted, and a later status would bring back the status of a deleted task.
TEST(TestScanTask, testStopBeforeReconfigureSendsNoStatus) {
    const auto ctx = create_context();
    const auto task = new_test_task_record();
    const auto scan_task = new_test_task(ctx, task);

    scan_task->start();
    x::defer::defer stop([&] { scan_task->stop(true); });
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 1);
    EXPECT_EQ(ctx->snapshot()[0].message, "Started scan task");

    scan_task->stop(true);
    ASSERT_EQ(ctx->snapshot().size(), 1);
}

/// @brief it should refuse a start while disabled, and answer it with a status that
/// names the state.
TEST(TestScanTask, testDisabledRefusesStart) {
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    const auto task = new_test_task_record();
    ScanTask scan_task(
        std::make_unique<MockScanner>(),
        ctx,
        task,
        x::breaker::Config{},
        scan_config(x::telem::HERTZ * 1, true),
        std::make_unique<MockClusterAPI>()
    );
    exec(scan_task, task, synnax::task::START_CMD_TYPE, "start_1");
    EXPECT_FALSE(scan_task.running());
    ASSERT_EQ(ctx->snapshot().size(), 1);
    const auto s = ctx->snapshot()[0];
    EXPECT_EQ(s.variant, synnax::status::VARIANT_DISABLED);
    EXPECT_EQ(s.message, "Scanner disabled");
    EXPECT_EQ(s.description, "Enable the scanner to scan for devices.");
    EXPECT_FALSE(s.details.running);
    EXPECT_EQ(s.details.cmd, "start_1");
}

/// @brief it should answer a stop and a refused start with the disabled status after a
/// manual scan sent a status of its own.
TEST(TestScanTask, testDisabledAnswersWithItsStateAfterAScan) {
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    const auto task = new_test_task_record();
    auto scanner = std::make_unique<MockScanner>(
        std::vector{x::errors::Error(PARTIAL_SCAN_ERROR, "eth1: cannot open")},
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{}
    );
    scanner->data = {x::json::json::object_t{{"filtered", x::json::json::array()}}};
    ScanTask scan_task(
        std::move(scanner),
        ctx,
        task,
        x::breaker::Config{},
        scan_config(x::telem::HERTZ * 1, true),
        std::make_unique<MockClusterAPI>()
    );
    exec(scan_task, task, SCAN_CMD_TYPE, "scan_1");
    exec(scan_task, task, synnax::task::STOP_CMD_TYPE, "stop_1");
    exec(scan_task, task, synnax::task::START_CMD_TYPE, "start_1");
    EXPECT_FALSE(scan_task.running());
    const auto statuses = ctx->snapshot();
    ASSERT_EQ(statuses.size(), 3);
    EXPECT_EQ(statuses[0].variant, synnax::status::VARIANT_WARNING);
    EXPECT_TRUE(statuses[0].details.data.has_value());
    for (std::size_t i = 1; i < statuses.size(); i++) {
        const auto &s = statuses[i];
        EXPECT_EQ(s.variant, synnax::status::VARIANT_DISABLED);
        EXPECT_EQ(s.message, "Scanner disabled");
        EXPECT_EQ(s.description, "Enable the scanner to scan for devices.");
        EXPECT_FALSE(s.details.data.has_value());
        EXPECT_FALSE(s.details.running);
    }
    EXPECT_EQ(statuses[1].details.cmd, "stop_1");
    EXPECT_EQ(statuses[2].details.cmd, "start_1");
}

/// @brief it should come up on a second start after the first one failed. run() exits
/// early on a scanner start failure, and the pipeline it leaves behind must not block
/// the retry.
TEST(TestScanTask, testStartRecoversAfterFailedStart) {
    const auto ctx = create_context();
    const auto task = new_test_task_record();
    const auto start_err = x::errors::Error(x::errors::INTERNAL, "scanner unavailable");
    const auto scan_task = new_test_task(ctx, task, {}, {start_err});

    exec(*scan_task, task, synnax::task::START_CMD_TYPE, "start_1");
    x::defer::defer stop([&] { scan_task->stop(false); });
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 1);
    EXPECT_EQ(ctx->snapshot()[0].variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(ctx->snapshot()[0].message, "Failed to start scan task");
    EXPECT_EQ(ctx->snapshot()[0].description, "scanner unavailable");
    EXPECT_FALSE(ctx->snapshot()[0].details.running);
    // The thread is over once run() returns, so the pipeline must report stopped.
    ASSERT_EVENTUALLY_FALSE(scan_task->running());

    exec(*scan_task, task, synnax::task::START_CMD_TYPE, "start_2");
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 2);
    EXPECT_EQ(ctx->snapshot()[1].variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(ctx->snapshot()[1].message, "Started scan task");
    EXPECT_TRUE(ctx->snapshot()[1].details.running);
    EXPECT_EQ(ctx->snapshot()[1].details.cmd, "start_2");
}

/// @brief it should answer a start on an already-running task with its current
/// status, since nothing else writes one.
TEST(TestScanTask, testStartOnRunningTaskAcknowledges) {
    const auto ctx = create_context();
    const auto task = new_test_task_record();
    const auto scan_task = new_test_task(ctx, task);
    scan_task->start();
    x::defer::defer stop([&] { scan_task->stop(false); });
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 1);

    const auto before = x::telem::Timestamp::now();
    exec(*scan_task, task, synnax::task::START_CMD_TYPE, "start_again");

    ASSERT_EQ(ctx->snapshot().size(), 2);
    const auto ack = ctx->snapshot()[1];
    EXPECT_EQ(ack.details.cmd, "start_again");
    EXPECT_TRUE(ack.details.running);
    EXPECT_EQ(ack.details.config_hash, "hash-1");
    // The status object outlives every write, so its timestamp has to be refreshed
    // rather than kept from construction.
    EXPECT_GE(ack.time, before);
}

/// @brief it should answer a stop on a task that never started, using the variant
/// seeded at construction.
TEST(TestScanTask, testStopOnStoppedTaskAcknowledges) {
    const auto ctx = create_context();
    const auto task = new_test_task_record();
    const auto scan_task = new_test_task(ctx, task);

    exec(*scan_task, task, synnax::task::STOP_CMD_TYPE, "stop_1");

    ASSERT_EQ(ctx->snapshot().size(), 1);
    const auto ack = ctx->snapshot()[0];
    EXPECT_EQ(ack.details.cmd, "stop_1");
    EXPECT_FALSE(ack.details.running);
    EXPECT_EQ(ack.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(ack.details.config_hash, "hash-1");
}

/// @brief it should answer a command type nothing handles with an error.
TEST(TestScanTask, testUnknownCommandAnswersWithError) {
    const auto ctx = create_context();
    const auto task = new_test_task_record();
    const auto scan_task = new_test_task(ctx, task);

    exec(*scan_task, task, "not_a_command", "unknown_1");

    ASSERT_EQ(ctx->snapshot().size(), 1);
    const auto ack = ctx->snapshot()[0];
    EXPECT_EQ(ack.details.cmd, "unknown_1");
    EXPECT_EQ(ack.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(ack.message, "Failed to execute command");
    EXPECT_EQ(ack.description, "Unknown command type 'not_a_command'.");
}

/// @brief it should not let a scan warning claim the key of the start that
/// preceded it.
TEST(TestScanTask, testScanWarningDoesNotClaimCommand) {
    const auto ctx = create_context();
    const auto task = new_test_task_record();
    const auto scan_task = new_test_task(ctx, task, {x::errors::Error("scan failed")});

    exec(*scan_task, task, synnax::task::START_CMD_TYPE, "start_cmd");
    x::defer::defer stop([&] { scan_task->stop(false); });

    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    EXPECT_EQ(ctx->snapshot()[0].details.cmd, "start_cmd");
    const auto warning = ctx->snapshot()[1];
    EXPECT_EQ(warning.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(warning.details.cmd, driver::task::NO_COMMAND);
    EXPECT_TRUE(warning.details.running);
}

/// @brief it should return the error and the data of a partial scan, and count the
/// scan.
TEST(TestScanTask, PartialScanReturnsItsError) {
    const auto partial = x::errors::Error(PARTIAL_SCAN_ERROR, "eth1: cannot open");
    const x::json::json::object_t data{{"filtered", x::json::json::array({"eth1"})}};
    auto scanner = std::make_unique<MockScanner>(std::vector{partial});
    scanner->data = {data};
    auto *scanner_ptr = scanner.get();
    ScanTask scan_task(
        std::move(scanner),
        create_context(),
        new_test_task_record(),
        x::breaker::Config{},
        scan_config(x::telem::HERTZ * 1),
        std::make_unique<MockClusterAPI>()
    );
    const auto res = scan_task.scan();
    ASSERT_OCCURRED_AS(res.err, PARTIAL_SCAN_ERROR);
    EXPECT_EQ(res.err.data(), "eth1: cannot open");
    EXPECT_EQ(res.data, data);
    ASSERT_NIL(scan_task.scan().err);
    EXPECT_EQ(scanner_ptr->counts, (std::vector<std::size_t>{0, 1}));
}

/// @brief it should return the error of a failed scan, and not count the scan.
TEST(TestScanTask, FailedScanIsNotCounted) {
    const auto failed = x::errors::Error(x::errors::INTERNAL, "scan failed");
    auto scanner = std::make_unique<MockScanner>(std::vector{failed});
    auto *scanner_ptr = scanner.get();
    ScanTask scan_task(
        std::move(scanner),
        create_context(),
        new_test_task_record(),
        x::breaker::Config{},
        scan_config(x::telem::HERTZ * 1),
        std::make_unique<MockClusterAPI>()
    );
    ASSERT_OCCURRED_AS(scan_task.scan().err, failed);
    ASSERT_NIL(scan_task.scan().err);
    ASSERT_NIL(scan_task.scan().err);
    EXPECT_EQ(scanner_ptr->counts, (std::vector<std::size_t>{0, 0, 1}));
}

/// @brief it should warn once while scans fail the same way, and report success once
/// they recover.
TEST(TestScanTask, ScanWarningIsSentOnceAndClears) {
    const auto ctx = create_context();
    const auto partial = x::errors::Error(PARTIAL_SCAN_ERROR, "eth1: cannot open");
    const auto scan_task = new_test_task(
        ctx,
        new_test_task_record(),
        {partial, partial}
    );
    scan_task->start();
    x::defer::defer stop([&] { scan_task->stop(false); });
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(ctx->snapshot().size(), 3, TIMEOUT, INTERVAL);
    scan_task->stop(false);
    EXPECT_EQ(ctx->snapshot()[1].variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(ctx->snapshot()[1].message, "Failed to scan for devices");
    EXPECT_EQ(ctx->snapshot()[1].description, "eth1: cannot open");
    EXPECT_EQ(ctx->snapshot()[2].variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(ctx->snapshot()[2].message, "Scan task running");
}

/// @brief it should not warn about a scan that the stop of the Driver cut.
TEST(TestScanTask, CancelledScanSendsNoWarning) {
    const auto ctx = create_context();
    const auto partial = x::errors::Error(PARTIAL_SCAN_ERROR, "eth1: cannot open");
    const auto scan_task = new_test_task(
        ctx,
        new_test_task_record(),
        {x::errors::CANCELLED, partial}
    );
    scan_task->start();
    x::defer::defer stop([&] { scan_task->stop(false); });
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(ctx->snapshot().size(), 2, TIMEOUT, INTERVAL);
    EXPECT_EQ(ctx->snapshot()[1].variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(ctx->snapshot()[1].description, "eth1: cannot open");
}

/// @brief it should send the data of the scanner with a scan warning, and warn again
/// when only the data changes.
TEST(TestScanTask, ScanWarningCarriesTheDataOfTheScanner) {
    const auto ctx = create_context();
    const auto partial = x::errors::Error(PARTIAL_SCAN_ERROR, "eth1: cannot open");
    const x::json::json::object_t first{{"filtered", x::json::json::array({"eth1"})}};
    const x::json::json::object_t second{{"filtered", x::json::json::array()}};
    const auto scan_task = new_test_task(
        ctx,
        new_test_task_record(),
        {partial, partial, partial},
        {},
        {first, first, second}
    );
    scan_task->start();
    x::defer::defer stop([&] { scan_task->stop(false); });
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(ctx->snapshot().size(), 3, TIMEOUT, INTERVAL);
    scan_task->stop(false);
    EXPECT_EQ(ctx->snapshot()[1].variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(ctx->snapshot()[1].details.data, first);
    EXPECT_EQ(ctx->snapshot()[2].variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(ctx->snapshot()[2].details.data, second);
}

/// @brief it should send the scan warning again after the scanner answers a command
/// with its own status.
TEST(TestScanTask, ScanWarningFollowsAnAnswerOfTheScanner) {
    const auto ctx = create_context();
    const auto task = new_test_task_record();
    const auto partial = x::errors::Error(PARTIAL_SCAN_ERROR, "eth1: cannot open");
    const auto scan_task = new_test_task(ctx, task, {partial, partial, partial});
    scan_task->start();
    x::defer::defer stop([&] { scan_task->stop(false); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    exec(*scan_task, task, ANSWERED_CMD_TYPE, "answered_cmd");
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(ctx->snapshot().size(), 4, TIMEOUT, INTERVAL);
    scan_task->stop(false);
    EXPECT_EQ(ctx->snapshot()[2].message, "Answered");
    EXPECT_EQ(ctx->snapshot()[3].variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(ctx->snapshot()[3].description, "eth1: cannot open");
}
/// @brief it should send the running status again after the scanner answers a command
/// with its own status.
TEST(TestScanTask, RunningStatusFollowsAnAnswerOfTheScanner) {
    const auto ctx = create_context();
    const auto task = new_test_task_record();
    const auto scan_task = new_test_task(ctx, task);
    scan_task->start();
    x::defer::defer stop([&] { scan_task->stop(false); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    exec(*scan_task, task, ANSWERED_CMD_TYPE, "answered_cmd");
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(ctx->snapshot().size(), 3, TIMEOUT, INTERVAL);
    scan_task->stop(false);
    EXPECT_EQ(ctx->snapshot()[1].message, "Answered");
    EXPECT_EQ(ctx->snapshot()[2].variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(ctx->snapshot()[2].message, "Scan task running");
}

/// @brief SignalScan is a scan task at 50 Hz whose scanner records the signals of the
/// channels it streams.
struct SignalScan {
    MockClusterAPI *cluster_api;
    RecordingScanner *scanner;
    std::unique_ptr<ScanTask> task;

    /// @param channels the signal channels. With none, the task opens no signal stream.
    explicit SignalScan(const std::vector<synnax::channel::Channel> &channels) {
        auto api = std::make_unique<MockClusterAPI>();
        this->cluster_api = api.get();
        std::vector<std::string> names;
        names.reserve(channels.size());
        for (const auto &ch: channels)
            names.push_back(ch.handle);
        if (!channels.empty()) {
            api->signal_channels = channels;
            api->signals = std::make_shared<SignalQueue>();
        }
        auto scanner = std::make_unique<RecordingScanner>(names);
        this->scanner = scanner.get();
        this->task = std::make_unique<ScanTask>(
            std::move(scanner),
            std::make_shared<task::MockContext>(nullptr),
            new_rack_task(),
            x::breaker::Config{},
            scan_config(x::telem::HERTZ * 50),
            std::move(api)
        );
    }
};

const synnax::channel::Channel THING_SET{
    .key = 100,
    .handle = "sy_thing_set",
    .data_type = x::telem::STRING_T
};

/// @brief it should pass the frames of a channel that the scanner names to on_signal.
TEST(TestScanTask, PassesScannerSignalsToScanner) {
    SignalScan scan({THING_SET});
    scan.task->start();
    x::defer::defer stop([&] { scan.task->stop(); });
    x::telem::Frame frame(1);
    frame.emplace(THING_SET.key, x::telem::Series(std::string(R"({"key":"a"})")));
    scan.cluster_api->signals->send(std::move(frame));
    scan.task->stop();
    std::lock_guard lock(scan.scanner->mu);
    ASSERT_EQ(scan.scanner->received.size(), 1);
    EXPECT_EQ(scan.scanner->received[0].first, "sy_thing_set");
    EXPECT_EQ(
        scan.scanner->received[0].second,
        std::vector<std::string>{R"({"key":"a"})"}
    );
    ASSERT_EQ(scan.cluster_api->requested_channels.size(), 1);
    EXPECT_EQ(
        scan.cluster_api->requested_channels[0],
        std::vector<std::string>{"sy_thing_set"}
    );
    ASSERT_EQ(scan.cluster_api->streamed_channels.size(), 1);
    EXPECT_EQ(
        scan.cluster_api->streamed_channels[0],
        std::vector<synnax::channel::Key>{THING_SET.key}
    );
}

/// @brief it should open no signal stream for a scanner without signals.
TEST(TestScanTask, OpensNoStreamWithoutSignals) {
    SignalScan scan({});
    scan.task->start();
    x::defer::defer stop([&] { scan.task->stop(); });
    ASSERT_EVENTUALLY_GE(scan.scanner->scans.load(), 2);
    scan.task->stop();
    EXPECT_TRUE(scan.cluster_api->requested_channels.empty());
    EXPECT_TRUE(scan.cluster_api->streamed_channels.empty());
}

/// @brief it should pass each series of a frame to the scanner with the channel that
/// carries it.
TEST(TestScanTask, RoutesEachSignalByChannel) {
    const synnax::channel::Channel thing_delete{
        .key = 101,
        .handle = "sy_thing_delete",
        .data_type = x::telem::STRING_T
    };
    SignalScan scan({THING_SET, thing_delete});
    scan.task->start();
    x::defer::defer stop([&] { scan.task->stop(); });
    x::telem::Frame frame(2);
    frame.emplace(thing_delete.key, x::telem::Series(std::string("b")));
    frame.emplace(THING_SET.key, x::telem::Series(std::string("a")));
    scan.cluster_api->signals->send(std::move(frame));
    scan.task->stop();
    std::lock_guard lock(scan.scanner->mu);
    ASSERT_EQ(scan.scanner->received.size(), 2);
    EXPECT_EQ(scan.scanner->received[0].first, "sy_thing_delete");
    EXPECT_EQ(scan.scanner->received[0].second, std::vector<std::string>{"b"});
    EXPECT_EQ(scan.scanner->received[1].first, "sy_thing_set");
    EXPECT_EQ(scan.scanner->received[1].second, std::vector<std::string>{"a"});
}

/// @brief it should skip a series that does not hold the data type of its signal
/// channel, and pass the next one.
TEST(TestScanTask, SkipsSignalOfAnotherDataType) {
    SignalScan scan({THING_SET});
    scan.task->start();
    x::defer::defer stop([&] { scan.task->stop(); });
    scan.cluster_api->signals->send(
        x::telem::Frame(THING_SET.key, x::telem::Series(1.0))
    );
    scan.cluster_api->signals->send(
        x::telem::Frame(THING_SET.key, x::telem::Series(std::string("a")))
    );
    scan.task->stop();
    std::lock_guard lock(scan.scanner->mu);
    ASSERT_EQ(scan.scanner->received.size(), 1);
    EXPECT_EQ(scan.scanner->received[0].second, std::vector<std::string>{"a"});
}

/// @brief it should stop the signal stream when a scan throws, so that the task can
/// start again.
TEST(TestScanTask, StopsSignalsWhenAScanThrows) {
    SignalScan scan({THING_SET});
    scan.scanner->throws = true;
    ASSERT_TRUE(scan.task->start());
    x::defer::defer stop([&] { scan.task->stop(); });
    ASSERT_EVENTUALLY_FALSE(scan.task->running());
    ASSERT_TRUE(scan.cluster_api->signals->is_closed());
    scan.scanner->throws = false;
    scan.cluster_api->signals = std::make_shared<SignalQueue>();
    ASSERT_TRUE(scan.task->start());
    ASSERT_EVENTUALLY_GE(scan.scanner->scans.load(), 3);
}

/// @brief it should refuse to configure a scan task that is not on a rack, and build no
/// scanner.
TEST(TestScanTask, ConfigureRefusesTaskWithoutRack) {
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    bool built = false;
    auto [res, err] = configure_scan<ScanTaskConfig>(
        ctx,
        new_test_task_record(),
        [&](const auto &) {
            built = true;
            return std::make_unique<MockScanner>();
        }
    );
    ASSERT_MATCHES(err, NO_RACK);
    EXPECT_EQ(res.task, nullptr);
    EXPECT_FALSE(built);
}
}
