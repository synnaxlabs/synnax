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
#include <condition_variable>
#include <deque>
#include <functional>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/common/scan_task.h"
#include "driver/pipeline/testutil/pipeline.h"

namespace driver::common {
/// @brief returns a scan config that scans at rate.
synnax::task::ScanConfig
scan_config(const x::telem::Rate rate, const bool disabled = false) {
    synnax::task::ScanConfig cfg;
    cfg.rate = rate;
    cfg.disabled = disabled;
    return cfg;
}

TEST(MergeDeviceProperties, ScannedOverridesRemote) {
    const x::json::json remote = {{"key1", "remote_value"}, {"key2", "only_remote"}};
    const x::json::json scanned = {{"key1", "scanned_value"}, {"key3", "only_scanned"}};
    const auto result = merge_device_properties(remote, scanned);
    EXPECT_EQ(result["key1"], "scanned_value");
    EXPECT_EQ(result["key2"], "only_remote");
    EXPECT_EQ(result["key3"], "only_scanned");
}

TEST(MergeDeviceProperties, EmptyRemote) {
    const x::json::json scanned = {{"key1", "value1"}};
    const auto result = merge_device_properties(x::json::json::object(), scanned);
    EXPECT_EQ(result["key1"], "value1");
}

TEST(MergeDeviceProperties, EmptyScanned) {
    const x::json::json remote = {{"key1", "value1"}};
    const auto result = merge_device_properties(remote, x::json::json::object());
    EXPECT_EQ(result["key1"], "value1");
}

TEST(MergeDeviceProperties, BothEmpty) {
    const auto result = merge_device_properties(
        x::json::json::object(),
        x::json::json::object()
    );
    EXPECT_TRUE(result.is_object());
    EXPECT_TRUE(result.empty());
}

TEST(MergeDeviceProperties, NullRemoteUsesScanned) {
    const x::json::json scanned = {{"key1", "value1"}};
    const auto result = merge_device_properties(x::json::json(), scanned);
    EXPECT_EQ(result["key1"], "value1");
}

TEST(MergeDeviceProperties, NullScannedPreservesRemote) {
    const x::json::json remote = {{"key1", "value1"}};
    const auto result = merge_device_properties(remote, x::json::json());
    EXPECT_EQ(result["key1"], "value1");
}

TEST(MergeDeviceProperties, BothNullReturnsEmptyObject) {
    const auto result = merge_device_properties(x::json::json(), x::json::json());
    EXPECT_TRUE(result.is_object());
    EXPECT_TRUE(result.empty());
}

TEST(MergeDeviceProperties, NestedObjectsReplacedNotMerged) {
    const x::json::json remote = {{"nested", {{"a", "1"}, {"b", "2"}}}};
    const x::json::json scanned = {{"nested", {{"a", "new"}}}};
    const auto result = merge_device_properties(remote, scanned);
    EXPECT_EQ(result["nested"]["a"], "new");
    EXPECT_FALSE(result["nested"].contains("b"));
}

/// @brief the command that MockScanner answers with its own status.
const std::string ANSWERED_CMD_TYPE = "answered";

class MockScanner final : public Scanner {
public:
    size_t scan_count = 0;
    std::vector<std::vector<synnax::device::Device>> devices;
    std::vector<x::errors::Error> scan_errors;

    size_t start_count = 0;
    std::vector<x::errors::Error> start_errors;

    size_t stop_count = 0;
    std::vector<x::errors::Error> stop_errors;

    /// @brief the status data after each scan.
    std::vector<std::optional<x::json::json::object_t>> data;

    /// @brief the make the scanner reports, which filters device signals.
    std::string make;

    [[nodiscard]] ScannerConfig config() const override {
        return ScannerConfig{.make = this->make, .log_prefix = "[mock] "};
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

    MockScanner(
        const std::vector<std::vector<synnax::device::Device>> &devices_,
        const std::vector<x::errors::Error> &scan_errors_,
        const std::vector<x::errors::Error> &start_errors_,
        const std::vector<x::errors::Error> &stop_errors_
    ):
        devices(devices_),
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

    std::pair<std::vector<synnax::device::Device>, x::errors::Error>
    scan(const ScannerContext &ctx) override {
        std::vector<synnax::device::Device> devs = {};
        auto err = x::errors::NIL;
        if (this->scan_count < this->devices.size())
            devs = this->devices[this->scan_count];
        if (this->scan_count < this->scan_errors.size())
            err = this->scan_errors[this->scan_count];
        this->scan_count++;
        return {devs, err};
    }
};

/// @brief returns the JSON form of each action, for comparison.
x::json::json actions_json(const std::vector<synnax::device::Action> &actions) {
    auto j = x::json::json::array();
    for (const auto &action: actions)
        j.push_back(synnax::device::to_json(action));
    return j;
}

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
};

class MockClusterAPI : public ClusterAPI {
public:
    std::shared_ptr<std::vector<synnax::device::Device>> remote;
    std::shared_ptr<std::vector<synnax::device::Device>> created;
    std::vector<std::vector<synnax::device::Status>> propagated_statuses;
    std::shared_ptr<pipeline::testutil::StreamerFactory> streamer_factory;
    std::vector<synnax::channel::Channel> signal_channels;
    /// @brief the channel names that each retrieve_channels call asked for.
    std::vector<std::vector<std::string>> requested_channels;
    /// @brief the channel keys of each streamer that open_streamer opened.
    std::vector<std::vector<synnax::channel::Key>> streamed_channels;
    /// @brief the errors that successive create_devices calls return.
    std::vector<x::errors::Error> create_errors;
    size_t create_count = 0;
    /// @brief the keys of each retrieve of devices by key.
    std::vector<std::vector<std::string>> retrieved;
    /// @brief the key and actions of each dispatch that succeeded.
    std::vector<std::pair<std::string, std::vector<synnax::device::Action>>> dispatched;
    /// @brief the errors that successive dispatch_device calls return.
    std::vector<x::errors::Error> dispatch_errors;
    size_t dispatch_count = 0;
    /// @brief the number of dispatch_device calls.
    size_t dispatch_attempts = 0;
    /// @brief runs on the next dispatch, which returns its error.
    std::function<x::errors::Error()> on_next_dispatch;
    /// @brief the number of update_statuses calls. Each scan makes one.
    std::atomic<size_t> scans = 0;
    /// @brief the signal stream that open_streamer opens, when set.
    std::shared_ptr<SignalQueue> signals;

    MockClusterAPI(
        const std::shared_ptr<std::vector<synnax::device::Device>> &remote_,
        const std::shared_ptr<std::vector<synnax::device::Device>> &created_
    ):
        remote(remote_), created(created_) {}

    std::pair<std::vector<synnax::device::Device>, x::errors::Error>
    retrieve_devices(const synnax::rack::Key &rack, const std::string &make) override {
        // Filter by make like the real implementation
        std::vector<synnax::device::Device> filtered;
        for (const auto &dev: *remote)
            if (dev.make == make) filtered.push_back(dev);
        return {filtered, x::errors::NIL};
    }

    std::pair<synnax::device::Device, x::errors::Error>
    retrieve_device(const std::string &key) override {
        for (const auto &dev: *remote)
            if (dev.key == key) return {dev, x::errors::NIL};
        return {synnax::device::Device{}, x::errors::Error("device not found")};
    }

    std::pair<std::vector<synnax::device::Device>, x::errors::Error>
    retrieve_devices(const std::vector<std::string> &keys) override {
        this->retrieved.push_back(keys);
        std::vector<synnax::device::Device> found;
        for (const auto &dev: *remote)
            if (std::ranges::find(keys, dev.key) != keys.end()) found.push_back(dev);
        return {found, x::errors::NIL};
    }

    x::errors::Error
    create_devices(std::vector<synnax::device::Device> &devs) override {
        if (this->create_count < this->create_errors.size())
            if (const auto err = this->create_errors[this->create_count++]) return err;
        for (auto &dev: devs)
            created->push_back(dev);
        return x::errors::NIL;
    }

    x::errors::Error dispatch_device(
        const std::string &key,
        const std::vector<synnax::device::Action> &actions
    ) override {
        this->dispatch_attempts++;
        if (this->on_next_dispatch) {
            const auto hook = std::exchange(this->on_next_dispatch, nullptr);
            if (const auto err = hook()) return err;
        }
        if (this->dispatch_count < this->dispatch_errors.size())
            if (const auto err = this->dispatch_errors[this->dispatch_count++])
                return err;
        this->dispatched.emplace_back(key, actions);
        return x::errors::NIL;
    }

    x::errors::Error
    update_statuses(std::vector<synnax::device::Status> statuses) override {
        propagated_statuses.push_back(statuses);
        this->scans++;
        return x::errors::NIL;
    }

    std::pair<std::unique_ptr<pipeline::Streamer>, x::errors::Error>
    open_streamer(synnax::framer::StreamerConfig config) override {
        this->streamed_channels.push_back(config.channels);
        if (this->signals)
            return {std::make_unique<QueueStreamer>(this->signals), x::errors::NIL};
        if (streamer_factory) return streamer_factory->open_streamer(config);
        return {nullptr, x::errors::NIL};
    }

    std::pair<std::vector<synnax::channel::Channel>, x::errors::Error>
    retrieve_channels(const std::vector<std::string> &names) override {
        this->requested_channels.push_back(names);
        return {signal_channels, x::errors::NIL};
    }
};

/// @brief Enhanced mock scanner that supports signal monitoring testing.
class MockScannerWithSignals final : public Scanner {
public:
    ScannerConfig scanner_config;
    std::vector<synnax::task::Command> exec_commands;
    bool exec_return_value = false;
    std::mutex mu;

    size_t scan_count = 0;
    std::vector<std::vector<synnax::device::Device>> devices;
    std::vector<x::errors::Error> scan_errors;

    explicit MockScannerWithSignals(
        ScannerConfig config,
        const std::vector<std::vector<synnax::device::Device>> &devices_ = {},
        const std::vector<x::errors::Error> &scan_errors_ = {}
    ):
        scanner_config(std::move(config)),
        devices(devices_),
        scan_errors(scan_errors_) {}

    [[nodiscard]] ScannerConfig config() const override { return scanner_config; }

    x::errors::Error start() override { return x::errors::NIL; }

    x::errors::Error stop() override { return x::errors::NIL; }

    std::pair<std::vector<synnax::device::Device>, x::errors::Error>
    scan(const ScannerContext &) override {
        std::vector<synnax::device::Device> devs = {};
        auto err = x::errors::NIL;
        if (this->scan_count < this->devices.size())
            devs = this->devices[this->scan_count];
        if (this->scan_count < this->scan_errors.size())
            err = this->scan_errors[this->scan_count];
        this->scan_count++;
        return {devs, err};
    }

    bool exec(
        synnax::task::Command &cmd,
        const synnax::task::Task &,
        const std::shared_ptr<task::Context> &
    ) override {
        std::lock_guard lock(mu);
        exec_commands.push_back(cmd);
        return exec_return_value;
    }

    std::atomic<size_t> device_sets = 0;
    std::atomic<size_t> signals = 0;

    void on_device_set(const synnax::device::Device &) override { this->device_sets++; }

    void
    on_signal(const synnax::channel::Channel &, const x::telem::Series &) override {
        this->signals++;
    }

    [[nodiscard]] size_t device_set_count() const { return this->device_sets.load(); }

    [[nodiscard]] size_t signal_count() const { return this->signals.load(); }
};

/// @brief it should scan and create new devices in the cluster.
TEST(TestScanTask, testSingleScan) {
    synnax::device::Device dev1;
    dev1.key = "device1";
    dev1.name = "Device 1";

    synnax::device::Device dev2;
    dev2.key = "device2";
    dev2.name = "Device 2";

    std::vector<std::vector<synnax::device::Device>> devices = {{dev1, dev2}};
    auto scanner = std::make_unique<MockScanner>(
        devices,
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{}
    );

    auto remote_devices = std::make_shared<std::vector<synnax::device::Device>>();
    auto created_devices = std::make_shared<std::vector<synnax::device::Device>>();
    auto cluster_api = std::make_unique<MockClusterAPI>(
        remote_devices,
        created_devices
    );

    auto ctx = std::make_shared<task::MockContext>(nullptr);

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.name = "Test Scan Task";

    x::breaker::Config breaker_config;
    const auto scan_cfg = scan_config(x::telem::HERTZ * 1);

    ScanTask scan_task(
        std::move(scanner),
        ctx,
        task,
        breaker_config,
        scan_cfg,
        std::move(cluster_api)
    );

    ASSERT_NIL(scan_task.scan().err);

    EXPECT_EQ(created_devices->size(), 2);
    if (created_devices->size() >= 2) {
        EXPECT_EQ((*created_devices)[0].key, "device1");
        EXPECT_EQ((*created_devices)[1].key, "device2");
    }
}

/// @brief it should not recreate devices that already exist on remote.
TEST(TestScanTask, TestNoRecreateOnExistingRemote) {
    synnax::device::Device dev1;
    dev1.key = "device1";
    dev1.name = "Device 1";

    synnax::device::Device dev2;
    dev2.key = "device2";
    dev2.name = "Device 2";

    std::vector<std::vector<synnax::device::Device>> devices = {{dev1, dev2}};
    auto scanner = std::make_unique<MockScanner>(
        devices,
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{}
    );

    auto remote_devices = std::make_shared<std::vector<synnax::device::Device>>();
    remote_devices->push_back(dev1);

    auto created_devices = std::make_shared<std::vector<synnax::device::Device>>();
    auto cluster_api = std::make_unique<MockClusterAPI>(
        remote_devices,
        created_devices
    );

    auto ctx = std::make_shared<task::MockContext>(nullptr);

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.name = "Test Scan Task";

    x::breaker::Config breaker_config;
    const auto scan_cfg = scan_config(x::telem::HERTZ * 1);

    ScanTask scan_task(
        std::move(scanner),
        ctx,
        task,
        breaker_config,
        scan_cfg,
        std::move(cluster_api)
    );

    ASSERT_NIL(scan_task.init());
    ASSERT_NIL(scan_task.scan().err);

    EXPECT_EQ(created_devices->size(), 1);
    if (!created_devices->empty()) { EXPECT_EQ((*created_devices)[0].key, "device2"); }
}

/// @brief it should move a device to the rack of a scan that takes it over, and keep
/// its other fields.
TEST(TestScanTask, TestTakeOverWhenRackChanges) {
    const x::json::json user_props = {{"user_key", "user_value"}};

    synnax::device::Device dev1;
    dev1.key = "device1";
    dev1.name = "Device 1";
    dev1.rack = 1;
    dev1.properties = user_props;
    dev1.configured = true;

    synnax::device::Device dev1_moved = dev1;
    dev1_moved.rack = 2;
    dev1_moved.name = "cat";
    dev1_moved.properties = x::json::json::object();
    dev1_moved.configured = false;

    synnax::device::Device dev1_moved_2 = dev1;
    dev1_moved_2.rack = 3;
    dev1_moved_2.name = "dog";
    dev1_moved_2.properties = x::json::json::object();
    dev1_moved_2.configured = false;

    std::vector<std::vector<synnax::device::Device>> devices = {
        {dev1_moved},
        {dev1_moved_2}
    };
    auto scanner = std::make_unique<MockScanner>(
        devices,
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{}
    );

    auto remote_devices = std::make_shared<std::vector<synnax::device::Device>>();
    remote_devices->push_back(dev1);

    auto created_devices = std::make_shared<std::vector<synnax::device::Device>>();
    auto cluster_api = std::make_unique<MockClusterAPI>(
        remote_devices,
        created_devices
    );
    const auto *cluster_api_ptr = cluster_api.get();

    auto ctx = std::make_shared<task::MockContext>(nullptr);

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.name = "Test Scan Task";

    x::breaker::Config breaker_config;
    const auto scan_cfg = scan_config(x::telem::HERTZ * 1);

    ScanTask scan_task(
        std::move(scanner),
        ctx,
        task,
        breaker_config,
        scan_cfg,
        std::move(cluster_api)
    );

    ASSERT_NIL(scan_task.init());
    ASSERT_NIL(scan_task.scan().err);
    EXPECT_TRUE(created_devices->empty());
    ASSERT_EQ(cluster_api_ptr->dispatched.size(), 1);
    EXPECT_EQ(cluster_api_ptr->dispatched[0].first, "device1");
    EXPECT_EQ(
        actions_json(cluster_api_ptr->dispatched[0].second),
        actions_json({synnax::device::set_rack({.rack = 2})})
    );

    ASSERT_NIL(scan_task.scan().err);
    EXPECT_EQ(cluster_api_ptr->dispatched.size(), 1);
}

/// @brief it should set only the location of a device when a scan finds it at another
/// location.
TEST(TestScanTask, TestUpdateWhenLocationChanges) {
    const x::json::json user_props = {{"user_key", "user_value"}};

    synnax::device::Device dev1;
    dev1.key = "device1";
    dev1.name = "Device 1";
    dev1.rack = 1;
    dev1.location = "old_location";
    dev1.properties = user_props;
    dev1.configured = true;

    synnax::device::Device dev1_renamed = dev1;
    dev1_renamed.location = "new_location";
    dev1_renamed.name = "scanner_name";
    dev1_renamed.properties = x::json::json::object();
    dev1_renamed.configured = false;

    std::vector<std::vector<synnax::device::Device>> devices = {{dev1_renamed}};
    auto scanner = std::make_unique<MockScanner>(
        devices,
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{}
    );

    auto remote_devices = std::make_shared<std::vector<synnax::device::Device>>();
    remote_devices->push_back(dev1);

    auto created_devices = std::make_shared<std::vector<synnax::device::Device>>();
    auto cluster_api = std::make_unique<MockClusterAPI>(
        remote_devices,
        created_devices
    );
    const auto *cluster_api_ptr = cluster_api.get();

    auto ctx = std::make_shared<task::MockContext>(nullptr);

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.name = "Test Scan Task";

    x::breaker::Config breaker_config;
    const auto scan_cfg = scan_config(x::telem::HERTZ * 1);

    ScanTask scan_task(
        std::move(scanner),
        ctx,
        task,
        breaker_config,
        scan_cfg,
        std::move(cluster_api)
    );

    ASSERT_NIL(scan_task.init());
    ASSERT_NIL(scan_task.scan().err);

    EXPECT_TRUE(created_devices->empty());
    ASSERT_EQ(cluster_api_ptr->dispatched.size(), 1);
    EXPECT_EQ(cluster_api_ptr->dispatched[0].first, "device1");
    EXPECT_EQ(
        actions_json(cluster_api_ptr->dispatched[0].second),
        actions_json(
            {synnax::device::set({.path = {"location"}, .value = "new_location"})}
        )
    );
}

/// @brief it should set only the model of a device when a scan finds a different model.
TEST(TestScanTask, TestUpdateWhenModelChanges) {
    const x::json::json user_props = {{"user_key", "user_value"}};

    synnax::device::Device dev1;
    dev1.key = "device1";
    dev1.name = "Device 1";
    dev1.rack = 1;
    dev1.location = "usb";
    dev1.model = "Unknown device type";
    dev1.properties = user_props;
    dev1.configured = true;

    synnax::device::Device dev1_scanned = dev1;
    dev1_scanned.model = "LJM_dtT8";
    dev1_scanned.name = "scanner_name";
    dev1_scanned.properties = x::json::json::object();
    dev1_scanned.configured = false;

    std::vector<std::vector<synnax::device::Device>> devices = {{dev1_scanned}};
    auto scanner = std::make_unique<MockScanner>(
        devices,
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{}
    );

    auto remote_devices = std::make_shared<std::vector<synnax::device::Device>>();
    remote_devices->push_back(dev1);

    auto created_devices = std::make_shared<std::vector<synnax::device::Device>>();
    auto cluster_api = std::make_unique<MockClusterAPI>(
        remote_devices,
        created_devices
    );
    const auto *cluster_api_ptr = cluster_api.get();

    auto ctx = std::make_shared<task::MockContext>(nullptr);

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.name = "Test Scan Task";

    ScanTask scan_task(
        std::move(scanner),
        ctx,
        task,
        x::breaker::Config{},
        scan_config(x::telem::HERTZ * 1),
        std::move(cluster_api)
    );

    ASSERT_NIL(scan_task.init());
    ASSERT_NIL(scan_task.scan().err);

    EXPECT_TRUE(created_devices->empty());
    ASSERT_EQ(cluster_api_ptr->dispatched.size(), 1);
    EXPECT_EQ(
        actions_json(cluster_api_ptr->dispatched[0].second),
        actions_json({synnax::device::set({.path = {"model"}, .value = "LJM_dtT8"})})
    );
}

/// @brief it should send the changes of a device again on the next scan when the update
/// fails.
TEST(TestScanTask, TestRetryFailedUpdate) {
    synnax::device::Device dev1;
    dev1.key = "device1";
    dev1.name = "Device 1";
    dev1.rack = 1;
    dev1.location = "old_location";
    dev1.configured = true;

    synnax::device::Device dev1_moved = dev1;
    dev1_moved.location = "new_location";

    std::vector<std::vector<synnax::device::Device>> devices = {
        {dev1_moved},
        {dev1_moved},
        {dev1_moved},
    };
    auto scanner = std::make_unique<MockScanner>(
        devices,
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{}
    );

    auto remote_devices = std::make_shared<std::vector<synnax::device::Device>>();
    remote_devices->push_back(dev1);

    auto created_devices = std::make_shared<std::vector<synnax::device::Device>>();
    auto cluster_api = std::make_unique<MockClusterAPI>(
        remote_devices,
        created_devices
    );
    const auto *cluster_api_ptr = cluster_api.get();
    const x::errors::Error unreachable("unreachable", "Core unreachable");
    cluster_api->dispatch_errors = {unreachable};

    auto ctx = std::make_shared<task::MockContext>(nullptr);

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.name = "Test Scan Task";

    ScanTask scan_task(
        std::move(scanner),
        ctx,
        task,
        x::breaker::Config{},
        scan_config(x::telem::HERTZ * 1),
        std::move(cluster_api)
    );

    ASSERT_NIL(scan_task.init());
    ASSERT_OCCURRED_AS(scan_task.scan().err, unreachable);
    EXPECT_TRUE(cluster_api_ptr->dispatched.empty());
    ASSERT_NIL(scan_task.scan().err);
    ASSERT_EQ(cluster_api_ptr->dispatched.size(), 1);
    EXPECT_EQ(
        actions_json(cluster_api_ptr->dispatched[0].second),
        actions_json(
            {synnax::device::set({.path = {"location"}, .value = "new_location"})}
        )
    );
    ASSERT_NIL(scan_task.scan().err);
    EXPECT_EQ(cluster_api_ptr->dispatched.size(), 1);
    EXPECT_TRUE(created_devices->empty());
}

/// @brief it should create a new device again on the next scan when the create fails.
TEST(TestScanTask, TestRetryFailedCreate) {
    synnax::device::Device dev;
    dev.key = "device1";
    dev.name = "Device 1";
    const auto created = std::make_shared<std::vector<synnax::device::Device>>();
    auto cluster_api = std::make_unique<MockClusterAPI>(
        std::make_shared<std::vector<synnax::device::Device>>(),
        created
    );
    const auto *cluster_api_ptr = cluster_api.get();
    const x::errors::Error unreachable("unreachable", "Core unreachable");
    cluster_api->create_errors = {unreachable};
    synnax::task::Task task;
    task.key = x::uuid::create();
    task.name = "Test Scan Task";
    ScanTask scan_task(
        std::make_unique<MockScanner>(
            std::vector<std::vector<synnax::device::Device>>{{dev}, {dev}, {dev}},
            std::vector<x::errors::Error>{},
            std::vector<x::errors::Error>{},
            std::vector<x::errors::Error>{}
        ),
        std::make_shared<task::MockContext>(nullptr),
        task,
        x::breaker::Config{},
        scan_config(x::telem::HERTZ * 1),
        std::move(cluster_api)
    );

    ASSERT_OCCURRED_AS(scan_task.scan().err, unreachable);
    EXPECT_TRUE(created->empty());
    ASSERT_NIL(scan_task.scan().err);
    ASSERT_EQ(created->size(), 1);
    EXPECT_EQ(created->at(0).key, "device1");
    ASSERT_NIL(scan_task.scan().err);
    EXPECT_EQ(created->size(), 1);
    EXPECT_TRUE(cluster_api_ptr->dispatched.empty());
}

/// @brief it should send no status for a device whose create failed, and send it once
/// the create works.
TEST(TestScanTask, TestNoStatusForAFailedCreate) {
    synnax::device::Device dev;
    dev.key = "device1";
    dev.name = "Device 1";
    dev.status = synnax::device::Status{
        .name = dev.name,
        .owner = synnax::device::resource_id(dev.key),
    };
    auto cluster_api = std::make_unique<MockClusterAPI>(
        std::make_shared<std::vector<synnax::device::Device>>(),
        std::make_shared<std::vector<synnax::device::Device>>()
    );
    const auto *cluster_api_ptr = cluster_api.get();
    const x::errors::Error unreachable("unreachable", "Core unreachable");
    cluster_api->create_errors = {unreachable};
    synnax::task::Task task;
    task.key = x::uuid::create();
    task.name = "Test Scan Task";
    ScanTask scan_task(
        std::make_unique<MockScanner>(
            std::vector<std::vector<synnax::device::Device>>{{dev}, {dev}},
            std::vector<x::errors::Error>{},
            std::vector<x::errors::Error>{},
            std::vector<x::errors::Error>{}
        ),
        std::make_shared<task::MockContext>(nullptr),
        task,
        x::breaker::Config{},
        scan_config(x::telem::HERTZ * 1),
        std::move(cluster_api)
    );

    ASSERT_OCCURRED_AS(scan_task.scan().err, unreachable);
    EXPECT_TRUE(cluster_api_ptr->propagated_statuses.back().empty());
    ASSERT_NIL(scan_task.scan().err);
    ASSERT_EQ(cluster_api_ptr->propagated_statuses.back().size(), 1);
    EXPECT_EQ(cluster_api_ptr->propagated_statuses.back()[0].name, "Device 1");
}

/// @brief it should take over a scanned device that another rack holds, keep the fields
/// that a user set, and create no device.
TEST(TestScanTask, TestTakeOverDeviceOnOtherRack) {
    synnax::device::Device stored;
    stored.key = "device1";
    stored.name = "User Name";
    stored.rack = 7;
    stored.location = "usb";
    stored.configured = true;
    stored.properties = {{"user_key", "user_value"}};

    synnax::device::Device scanned = stored;
    scanned.rack = 1;
    scanned.name = "scanner_name";
    scanned.configured = false;
    scanned.properties = {{"serial", "123"}};

    const auto created = std::make_shared<std::vector<synnax::device::Device>>();
    auto cluster_api = std::make_unique<MockClusterAPI>(
        std::make_shared<std::vector<synnax::device::Device>>(std::vector{stored}),
        created
    );
    const auto *cluster_api_ptr = cluster_api.get();
    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "Test Scan Task";
    ScanTask scan_task(
        std::make_unique<MockScanner>(
            std::vector<std::vector<synnax::device::Device>>{{scanned}, {scanned}},
            std::vector<x::errors::Error>{},
            std::vector<x::errors::Error>{},
            std::vector<x::errors::Error>{}
        ),
        std::make_shared<task::MockContext>(nullptr),
        task,
        x::breaker::Config{},
        scan_config(x::telem::HERTZ * 1),
        std::move(cluster_api)
    );

    ASSERT_NIL(scan_task.scan().err);
    EXPECT_TRUE(created->empty());
    EXPECT_EQ(
        cluster_api_ptr->retrieved,
        std::vector<std::vector<std::string>>{{"device1"}}
    );
    ASSERT_EQ(cluster_api_ptr->dispatched.size(), 1);
    EXPECT_EQ(cluster_api_ptr->dispatched[0].first, "device1");
    const x::json::json merged = {{"user_key", "user_value"}, {"serial", "123"}};
    EXPECT_EQ(
        actions_json(cluster_api_ptr->dispatched[0].second),
        actions_json({
            synnax::device::set_rack({.rack = 1}),
            synnax::device::set({.path = {"properties"}, .value = merged}),
        })
    );

    ASSERT_NIL(scan_task.scan().err);
    EXPECT_EQ(cluster_api_ptr->retrieved.size(), 1);
    EXPECT_EQ(cluster_api_ptr->dispatched.size(), 1);
}

/// @brief it should look a device up again and retry the takeover when the takeover
/// fails.
TEST(TestScanTask, TestRetryFailedTakeOver) {
    synnax::device::Device stored;
    stored.key = "device1";
    stored.rack = 7;
    synnax::device::Device scanned = stored;
    scanned.rack = 1;
    const auto created = std::make_shared<std::vector<synnax::device::Device>>();
    auto cluster_api = std::make_unique<MockClusterAPI>(
        std::make_shared<std::vector<synnax::device::Device>>(std::vector{stored}),
        created
    );
    const auto *cluster_api_ptr = cluster_api.get();
    const x::errors::Error unreachable("unreachable", "Core unreachable");
    cluster_api->dispatch_errors = {unreachable};
    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "Test Scan Task";
    ScanTask scan_task(
        std::make_unique<MockScanner>(
            std::vector<std::vector<synnax::device::Device>>{{scanned}, {scanned}},
            std::vector<x::errors::Error>{},
            std::vector<x::errors::Error>{},
            std::vector<x::errors::Error>{}
        ),
        std::make_shared<task::MockContext>(nullptr),
        task,
        x::breaker::Config{},
        scan_config(x::telem::HERTZ * 1),
        std::move(cluster_api)
    );

    ASSERT_OCCURRED_AS(scan_task.scan().err, unreachable);
    ASSERT_NIL(scan_task.scan().err);
    EXPECT_EQ(
        cluster_api_ptr->retrieved,
        (std::vector<std::vector<std::string>>{{"device1"}, {"device1"}})
    );
    ASSERT_EQ(cluster_api_ptr->dispatched.size(), 1);
    EXPECT_EQ(
        actions_json(cluster_api_ptr->dispatched[0].second),
        actions_json({synnax::device::set_rack({.rack = 1})})
    );
    EXPECT_TRUE(created->empty());
}

/// @brief it should create a device again when the Core no longer holds it.
TEST(TestScanTask, TestRecreateDeviceMissingFromCore) {
    synnax::device::Device stored;
    stored.key = "device1";
    stored.rack = 1;
    stored.location = "old_location";
    synnax::device::Device scanned = stored;
    scanned.location = "new_location";
    const auto remote = std::make_shared<std::vector<synnax::device::Device>>(
        std::vector{stored}
    );
    const auto created = std::make_shared<std::vector<synnax::device::Device>>();
    auto cluster_api = std::make_unique<MockClusterAPI>(remote, created);
    const auto *cluster_api_ptr = cluster_api.get();
    cluster_api->dispatch_errors = {x::errors::NOT_FOUND};
    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "Test Scan Task";
    ScanTask scan_task(
        std::make_unique<MockScanner>(
            std::vector<std::vector<synnax::device::Device>>{
                {scanned},
                {scanned},
                {scanned}
            },
            std::vector<x::errors::Error>{},
            std::vector<x::errors::Error>{},
            std::vector<x::errors::Error>{}
        ),
        std::make_shared<task::MockContext>(nullptr),
        task,
        x::breaker::Config{},
        scan_config(x::telem::HERTZ * 1),
        std::move(cluster_api)
    );

    ASSERT_NIL(scan_task.init());
    remote->clear();
    ASSERT_OCCURRED_AS(scan_task.scan().err, x::errors::NOT_FOUND);
    ASSERT_NIL(scan_task.scan().err);
    EXPECT_EQ(
        cluster_api_ptr->retrieved,
        std::vector<std::vector<std::string>>{{"device1"}}
    );
    ASSERT_EQ(created->size(), 1);
    EXPECT_EQ(created->at(0).location, "new_location");
    ASSERT_NIL(scan_task.scan().err);
    EXPECT_EQ(created->size(), 1);
    EXPECT_EQ(cluster_api_ptr->dispatch_attempts, 1);
}

/// @brief it should compute the changes again from the newer device when a user edits
/// the device while an update fails.
TEST(TestScanTask, TestUserEditDuringFailedUpdate) {
    synnax::channel::Channel set_ch;
    set_ch.key = 100;
    set_ch.name = synnax::device::SET_CHANNEL;
    synnax::channel::Channel delete_ch;
    delete_ch.key = 101;
    delete_ch.name = synnax::device::DELETE_CHANNEL;

    synnax::device::Device stored;
    stored.key = "device1";
    stored.rack = 1;
    stored.name = "Device 1";
    stored.make = "test_make";
    stored.model = "test_model";
    stored.location = "old_location";
    stored.properties = {{"user", "a"}};
    synnax::device::Device scanned = stored;
    scanned.location = "new_location";
    scanned.properties = {{"serial", "1"}};

    const auto remote = std::make_shared<std::vector<synnax::device::Device>>(
        std::vector{stored}
    );
    const auto created = std::make_shared<std::vector<synnax::device::Device>>();
    auto cluster_api = std::make_unique<MockClusterAPI>(remote, created);
    auto *cluster_api_ptr = cluster_api.get();
    cluster_api->signal_channels = {set_ch, delete_ch};
    cluster_api->signals = std::make_shared<SignalQueue>();
    const x::errors::Error unreachable("unreachable", "Core unreachable");
    cluster_api->on_next_dispatch = [&] {
        remote->at(0).properties = {{"user", "b"}, {"serial", "1"}};
        x::telem::Frame frame(1);
        frame.emplace(set_ch.key, x::telem::Series(remote->at(0).to_json().dump()));
        cluster_api_ptr->signals->send(std::move(frame));
        return unreachable;
    };
    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "Test Scan Task";
    auto scanner = std::make_unique<MockScanner>(
        std::vector<std::vector<synnax::device::Device>>{
            {scanned},
            {scanned},
            {scanned}
        },
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{}
    );
    scanner->make = stored.make;
    ScanTask scan_task(
        std::move(scanner),
        std::make_shared<task::MockContext>(nullptr),
        task,
        x::breaker::Config{},
        scan_config(x::telem::HERTZ * 50),
        std::move(cluster_api)
    );

    scan_task.start();
    x::defer::defer stop([&] { scan_task.stop(); });
    ASSERT_EVENTUALLY_GE(cluster_api_ptr->scans.load(), 4);
    scan_task.stop();
    EXPECT_EQ(cluster_api_ptr->dispatch_attempts, 2);
    ASSERT_EQ(cluster_api_ptr->dispatched.size(), 1);
    EXPECT_EQ(
        actions_json(cluster_api_ptr->dispatched[0].second),
        actions_json(
            {synnax::device::set({.path = {"location"}, .value = "new_location"})}
        )
    );
    EXPECT_TRUE(created->empty());
}

/// @brief it should create a device again, and not update it, when a user deletes the
/// device while an update fails.
TEST(TestScanTask, TestDeleteDuringFailedUpdate) {
    synnax::channel::Channel set_ch;
    set_ch.key = 100;
    set_ch.name = synnax::device::SET_CHANNEL;
    synnax::channel::Channel delete_ch;
    delete_ch.key = 101;
    delete_ch.name = synnax::device::DELETE_CHANNEL;

    synnax::device::Device stored;
    stored.key = "device1";
    stored.rack = 1;
    stored.location = "old_location";
    synnax::device::Device scanned = stored;
    scanned.location = "new_location";

    const auto remote = std::make_shared<std::vector<synnax::device::Device>>(
        std::vector{stored}
    );
    const auto created = std::make_shared<std::vector<synnax::device::Device>>();
    auto cluster_api = std::make_unique<MockClusterAPI>(remote, created);
    auto *cluster_api_ptr = cluster_api.get();
    cluster_api->signal_channels = {set_ch, delete_ch};
    cluster_api->signals = std::make_shared<SignalQueue>();
    const x::errors::Error unreachable("unreachable", "Core unreachable");
    cluster_api->on_next_dispatch = [&] {
        remote->clear();
        x::telem::Frame frame(1);
        frame.emplace(delete_ch.key, x::telem::Series(stored.key));
        cluster_api_ptr->signals->send(std::move(frame));
        return unreachable;
    };
    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "Test Scan Task";
    ScanTask scan_task(
        std::make_unique<MockScanner>(
            std::vector<std::vector<synnax::device::Device>>{
                {scanned},
                {scanned},
                {scanned}
            },
            std::vector<x::errors::Error>{},
            std::vector<x::errors::Error>{},
            std::vector<x::errors::Error>{}
        ),
        std::make_shared<task::MockContext>(nullptr),
        task,
        x::breaker::Config{},
        scan_config(x::telem::HERTZ * 50),
        std::move(cluster_api)
    );

    scan_task.start();
    x::defer::defer stop([&] { scan_task.stop(); });
    ASSERT_EVENTUALLY_GE(cluster_api_ptr->scans.load(), 4);
    scan_task.stop();
    EXPECT_EQ(cluster_api_ptr->dispatch_attempts, 1);
    EXPECT_TRUE(cluster_api_ptr->dispatched.empty());
    ASSERT_EQ(created->size(), 1);
    EXPECT_EQ(created->at(0).location, "new_location");
}

TEST(TestScanTask, TestNoUpdateWhenLocationSame) {
    const x::json::json user_props = {{"user_key", "user_value"}};

    synnax::device::Device dev1;
    dev1.key = "device1";
    dev1.name = "Device 1";
    dev1.rack = 1;
    dev1.location = "same_location";
    dev1.properties = user_props;
    dev1.configured = true;

    synnax::device::Device dev1_scanned = dev1;
    dev1_scanned.name = "scanner_name";
    dev1_scanned.properties = x::json::json::object();
    dev1_scanned.configured = false;

    std::vector<std::vector<synnax::device::Device>> devices = {{dev1_scanned}};
    auto scanner = std::make_unique<MockScanner>(
        devices,
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{}
    );

    auto remote_devices = std::make_shared<std::vector<synnax::device::Device>>();
    remote_devices->push_back(dev1);

    auto created_devices = std::make_shared<std::vector<synnax::device::Device>>();
    auto cluster_api = std::make_unique<MockClusterAPI>(
        remote_devices,
        created_devices
    );
    const auto *cluster_api_ptr = cluster_api.get();

    auto ctx = std::make_shared<task::MockContext>(nullptr);

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.name = "Test Scan Task";

    x::breaker::Config breaker_config;
    const auto scan_cfg = scan_config(x::telem::HERTZ * 1);

    ScanTask scan_task(
        std::move(scanner),
        ctx,
        task,
        breaker_config,
        scan_cfg,
        std::move(cluster_api)
    );

    ASSERT_NIL(scan_task.init());
    ASSERT_NIL(scan_task.scan().err);

    EXPECT_EQ(created_devices->size(), 0);
    EXPECT_TRUE(cluster_api_ptr->dispatched.empty());
    EXPECT_TRUE(cluster_api_ptr->retrieved.empty());
}

/// @brief it should deduplicate devices keeping the last occurrence (new slot last).
TEST(TestScanTask, TestDeduplicateKeepsLastNewSlot) {
    synnax::device::Device dev1_old;
    dev1_old.key = "device1";
    dev1_old.name = "Device 1";
    dev1_old.rack = 1;
    dev1_old.location = "old_slot";

    synnax::device::Device dev1_new = dev1_old;
    dev1_new.location = "new_slot";

    // Old slot first, new slot last -> new_slot should win
    std::vector<std::vector<synnax::device::Device>> devices = {{dev1_old, dev1_new}};
    auto scanner = std::make_unique<MockScanner>(
        devices,
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{}
    );

    auto remote_devices = std::make_shared<std::vector<synnax::device::Device>>();
    auto created_devices = std::make_shared<std::vector<synnax::device::Device>>();
    auto cluster_api = std::make_unique<MockClusterAPI>(
        remote_devices,
        created_devices
    );

    auto ctx = std::make_shared<task::MockContext>(nullptr);

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.name = "Test Scan Task";

    x::breaker::Config breaker_config;
    const auto scan_cfg = scan_config(x::telem::HERTZ * 1);

    ScanTask scan_task(
        std::move(scanner),
        ctx,
        task,
        breaker_config,
        scan_cfg,
        std::move(cluster_api)
    );

    ASSERT_NIL(scan_task.init());
    ASSERT_NIL(scan_task.scan().err);

    ASSERT_EQ(created_devices->size(), 1);
    EXPECT_EQ(created_devices->at(0).key, "device1");
    EXPECT_EQ(created_devices->at(0).location, "new_slot");
}

/// @brief it should deduplicate devices keeping the last occurrence (old slot last).
TEST(TestScanTask, TestDeduplicateKeepsLastOldSlot) {
    synnax::device::Device dev1_old;
    dev1_old.key = "device1";
    dev1_old.name = "Device 1";
    dev1_old.rack = 1;
    dev1_old.location = "old_slot";

    synnax::device::Device dev1_new = dev1_old;
    dev1_new.location = "new_slot";

    // New slot first, old slot last -> old_slot should win
    std::vector<std::vector<synnax::device::Device>> devices = {{dev1_new, dev1_old}};
    auto scanner = std::make_unique<MockScanner>(
        devices,
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{}
    );

    auto remote_devices = std::make_shared<std::vector<synnax::device::Device>>();
    auto created_devices = std::make_shared<std::vector<synnax::device::Device>>();
    auto cluster_api = std::make_unique<MockClusterAPI>(
        remote_devices,
        created_devices
    );

    auto ctx = std::make_shared<task::MockContext>(nullptr);

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.name = "Test Scan Task";

    x::breaker::Config breaker_config;
    const auto scan_cfg = scan_config(x::telem::HERTZ * 1);

    ScanTask scan_task(
        std::move(scanner),
        ctx,
        task,
        breaker_config,
        scan_cfg,
        std::move(cluster_api)
    );

    ASSERT_NIL(scan_task.init());
    ASSERT_NIL(scan_task.scan().err);

    ASSERT_EQ(created_devices->size(), 1);
    EXPECT_EQ(created_devices->at(0).key, "device1");
    EXPECT_EQ(created_devices->at(0).location, "old_slot");
}

/// @brief it should set the location of the last duplicate when a scan reports an
/// existing device twice.
TEST(TestScanTask, TestDeduplicateOnUpdate) {
    const x::json::json user_props = {{"user_key", "user_value"}};

    synnax::device::Device existing_dev;
    existing_dev.key = "device1";
    existing_dev.name = "Device 1";
    existing_dev.rack = 1;
    existing_dev.location = "original_slot";
    existing_dev.properties = user_props;
    existing_dev.configured = true;

    synnax::device::Device dev1_old;
    dev1_old.key = "device1";
    dev1_old.name = "Scanner Name";
    dev1_old.rack = 1;
    dev1_old.location = "intermediate_slot";

    synnax::device::Device dev1_new = dev1_old;
    dev1_new.location = "final_slot";

    std::vector<std::vector<synnax::device::Device>> devices = {{dev1_old, dev1_new}};
    auto scanner = std::make_unique<MockScanner>(
        devices,
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{}
    );

    auto remote_devices = std::make_shared<std::vector<synnax::device::Device>>();
    remote_devices->push_back(existing_dev);

    auto created_devices = std::make_shared<std::vector<synnax::device::Device>>();
    auto cluster_api = std::make_unique<MockClusterAPI>(
        remote_devices,
        created_devices
    );
    const auto *cluster_api_ptr = cluster_api.get();

    auto ctx = std::make_shared<task::MockContext>(nullptr);

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.name = "Test Scan Task";

    x::breaker::Config breaker_config;
    const auto scan_cfg = scan_config(x::telem::HERTZ * 1);

    ScanTask scan_task(
        std::move(scanner),
        ctx,
        task,
        breaker_config,
        scan_cfg,
        std::move(cluster_api)
    );

    ASSERT_NIL(scan_task.init());
    ASSERT_NIL(scan_task.scan().err);

    EXPECT_TRUE(created_devices->empty());
    ASSERT_EQ(cluster_api_ptr->dispatched.size(), 1);
    EXPECT_EQ(
        actions_json(cluster_api_ptr->dispatched[0].second),
        actions_json(
            {synnax::device::set({.path = {"location"}, .value = "final_slot"})}
        )
    );
}

/// @brief it should propagate device status to cluster.
TEST(TestScanTask, TestStatePropagation) {
    synnax::device::Device dev1;
    dev1.key = "device1";
    dev1.name = "Device 1";
    dev1.rack = 1;
    dev1.status = synnax::device::Status{};
    dev1.status->owner = synnax::device::resource_id(dev1.key);
    dev1.status->variant = synnax::status::VARIANT_SUCCESS;
    dev1.status->details.rack = 1;

    synnax::device::Device dev2;
    dev2.key = "device2";
    dev2.name = "Device 2";
    dev2.rack = 2;
    dev2.status = synnax::device::Status{};
    dev2.status->owner = synnax::device::resource_id(dev2.key);
    dev2.status->variant = synnax::status::VARIANT_WARNING;
    dev2.status->description = "Sync manager watchdog";
    dev2.status->details.rack = 2;
    dev2.status->details.connected = true;

    // First scan will find both devices, second scan only dev1
    std::vector<std::vector<synnax::device::Device>> devices = {{dev1, dev2}, {dev1}};
    auto scanner = std::make_unique<MockScanner>(
        devices,
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{}
    );

    auto remote_devices = std::make_shared<std::vector<synnax::device::Device>>();
    auto created_devices = std::make_shared<std::vector<synnax::device::Device>>();
    auto cluster_api = std::make_unique<MockClusterAPI>(
        remote_devices,
        created_devices
    );
    auto *cluster_api_ptr = cluster_api.get();

    auto ctx = std::make_shared<task::MockContext>(nullptr);

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.name = "Test Scan Task";

    x::breaker::Config breaker_config;
    const auto scan_cfg = scan_config(x::telem::HERTZ * 1);

    ScanTask scan_task(
        std::move(scanner),
        ctx,
        task,
        breaker_config,
        scan_cfg,
        std::move(cluster_api)
    );

    // First scan - both devices should be available
    ASSERT_NIL(scan_task.scan().err);
    ASSERT_EQ(cluster_api_ptr->propagated_statuses.size(), 1);

    auto &first_states = cluster_api_ptr->propagated_statuses[0];
    ASSERT_EQ(first_states.size(), 2);

    for (const auto &status: first_states) {
        if (status.owner == synnax::device::resource_id(dev1.key)) {
            ASSERT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
            ASSERT_EQ(status.details.rack, 1);
        } else if (status.owner == synnax::device::resource_id(dev2.key)) {
            ASSERT_EQ(status.variant, synnax::status::VARIANT_WARNING);
            ASSERT_EQ(status.details.rack, 2);
        } else
            FAIL() << "Unexpected device status: " << status.name;
    }

    ASSERT_NIL(scan_task.scan().err);
    ASSERT_EQ(cluster_api_ptr->propagated_statuses.size(), 2);
    auto &second_states = cluster_api_ptr->propagated_statuses[1];
    ASSERT_EQ(second_states.size(), 2);

    for (const auto &status: second_states) {
        if (status.owner == synnax::device::resource_id(dev1.key)) {
            ASSERT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
            ASSERT_EQ(status.details.rack, 1);
        } else if (status.owner == synnax::device::resource_id(dev2.key)) {
            ASSERT_EQ(status.variant, synnax::status::VARIANT_WARNING);
            ASSERT_EQ(status.details.rack, 2);
            ASSERT_EQ(status.message, "Device disconnected");
            ASSERT_FALSE(status.details.connected);
            ASSERT_EQ(status.description, "");
        } else
            FAIL() << "Unexpected device status: " << status.name;
    }
}

/// @brief it should name the disconnect status of a device that had none and set its
/// owner.
TEST(TestScanTask, DisconnectedDeviceWithoutStatus) {
    synnax::device::Device dev;
    dev.key = "device1";
    dev.name = "Device 1";
    auto remote_devices = std::make_shared<std::vector<synnax::device::Device>>(
        std::vector{dev}
    );
    auto cluster_api = std::make_unique<MockClusterAPI>(
        remote_devices,
        std::make_shared<std::vector<synnax::device::Device>>()
    );
    const auto *cluster_api_ptr = cluster_api.get();
    ScanTask scan_task(
        std::make_unique<MockScanner>(
            std::vector<std::vector<synnax::device::Device>>{},
            std::vector<x::errors::Error>{},
            std::vector<x::errors::Error>{},
            std::vector<x::errors::Error>{}
        ),
        std::make_shared<task::MockContext>(nullptr),
        synnax::task::Task{},
        x::breaker::Config{},
        scan_config(x::telem::HERTZ * 1),
        std::move(cluster_api)
    );

    ASSERT_NIL(scan_task.init());
    ASSERT_NIL(scan_task.scan().err);
    ASSERT_EQ(cluster_api_ptr->propagated_statuses.size(), 1);
    ASSERT_EQ(cluster_api_ptr->propagated_statuses[0].size(), 1);
    const auto &status = cluster_api_ptr->propagated_statuses[0][0];
    EXPECT_EQ(status.owner, synnax::device::resource_id(dev.key));
    EXPECT_EQ(status.name, "Device 1");
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Device disconnected");
    EXPECT_FALSE(status.details.connected);
    EXPECT_EQ(status.description, "");
}

/// @brief it should delegate unknown commands to scanner exec handler.
TEST(TestScanTask, testCustomCommandDelegation) {
    x::breaker::Breaker cancel;
    ScannerConfig cfg{.make = "test", .log_prefix = "[test] "};
    auto scanner = std::make_unique<MockScannerWithSignals>(cfg);
    auto *scanner_ptr = scanner.get();
    scanner_ptr->exec_return_value = true;

    auto remote_devices = std::make_shared<std::vector<synnax::device::Device>>();
    auto created_devices = std::make_shared<std::vector<synnax::device::Device>>();
    auto cluster_api = std::make_unique<MockClusterAPI>(
        remote_devices,
        created_devices
    );

    auto ctx = std::make_shared<task::MockContext>(nullptr);

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.name = "Test Scan Task";

    x::breaker::Config breaker_config;
    const auto scan_cfg = scan_config(x::telem::HERTZ * 1);

    ScanTask scan_task(
        std::move(scanner),
        ctx,
        task,
        breaker_config,
        scan_cfg,
        std::move(cluster_api)
    );

    // Execute a custom command that should be delegated to the scanner
    synnax::task::Command cmd{
        .task = task.key,
        .type = "custom_command",
        .key = "test_cmd",
        .args = x::json::json{{"arg", "value"}}
    };
    cancel.start();
    scan_task.exec(cmd, cancel);
    cancel.stop();

    // Verify the scanner received the command
    ASSERT_EQ(scanner_ptr->exec_commands.size(), 1);
    EXPECT_EQ(scanner_ptr->exec_commands[0].type, "custom_command");
    EXPECT_EQ(scanner_ptr->exec_commands[0].key, "test_cmd");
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
    auto cluster_api = std::make_unique<MockClusterAPI>(
        std::make_shared<std::vector<synnax::device::Device>>(),
        std::make_shared<std::vector<synnax::device::Device>>()
    );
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
        std::vector<std::vector<synnax::device::Device>>{},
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
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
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

/// @brief it should refuse a start while disabled, and answer it with a status that
/// names the state.
TEST(TestScanTask, testDisabledRefusesStart) {
    x::breaker::Breaker cancel;
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    const auto task = new_test_task_record();
    ScanTask scan_task(
        std::make_unique<MockScanner>(
            std::vector<std::vector<synnax::device::Device>>{},
            std::vector<x::errors::Error>{},
            std::vector<x::errors::Error>{},
            std::vector<x::errors::Error>{}
        ),
        ctx,
        task,
        x::breaker::Config{},
        scan_config(x::telem::HERTZ * 1, true),
        std::make_unique<MockClusterAPI>(
            std::make_shared<std::vector<synnax::device::Device>>(),
            std::make_shared<std::vector<synnax::device::Device>>()
        )
    );
    synnax::task::Command cmd{
        .task = task.key,
        .type = synnax::task::START_CMD_TYPE,
        .key = "start_1",
    };
    scan_task.exec(cmd, cancel);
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
    x::breaker::Breaker cancel;
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    const auto task = new_test_task_record();
    auto scanner = std::make_unique<MockScanner>(
        std::vector<std::vector<synnax::device::Device>>{},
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
        std::make_unique<MockClusterAPI>(
            std::make_shared<std::vector<synnax::device::Device>>(),
            std::make_shared<std::vector<synnax::device::Device>>()
        )
    );
    synnax::task::Command scan{
        .task = task.key,
        .type = SCAN_CMD_TYPE,
        .key = "scan_1",
    };
    scan_task.exec(scan, cancel);
    synnax::task::Command stop{
        .task = task.key,
        .type = synnax::task::STOP_CMD_TYPE,
        .key = "stop_1",
    };
    scan_task.exec(stop, cancel);
    synnax::task::Command start{
        .task = task.key,
        .type = synnax::task::START_CMD_TYPE,
        .key = "start_1",
    };
    scan_task.exec(start, cancel);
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
    x::breaker::Breaker cancel;
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    const auto task = new_test_task_record();
    const auto start_err = x::errors::Error(x::errors::INTERNAL, "scanner unavailable");
    const auto scan_task = new_test_task(ctx, task, {}, {start_err});

    synnax::task::Command cmd{
        .task = task.key,
        .type = synnax::task::START_CMD_TYPE,
        .key = "start_1",
    };
    cancel.start();
    scan_task->exec(cmd, cancel);
    x::defer::defer stop([&] { scan_task->stop(false); });
    cancel.stop();
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 1);
    EXPECT_EQ(ctx->snapshot()[0].variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(ctx->snapshot()[0].message, "Failed to start scan task");
    EXPECT_EQ(ctx->snapshot()[0].description, "scanner unavailable");
    EXPECT_FALSE(ctx->snapshot()[0].details.running);
    // The thread is over once run() returns, so the pipeline must report stopped.
    ASSERT_EVENTUALLY_FALSE(scan_task->running());

    synnax::task::Command retry{
        .task = task.key,
        .type = synnax::task::START_CMD_TYPE,
        .key = "start_2",
    };
    cancel.start();
    scan_task->exec(retry, cancel);
    cancel.stop();
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 2);
    EXPECT_EQ(ctx->snapshot()[1].variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(ctx->snapshot()[1].message, "Started scan task");
    EXPECT_TRUE(ctx->snapshot()[1].details.running);
    EXPECT_EQ(ctx->snapshot()[1].details.cmd, "start_2");
}

/// @brief it should answer a start on an already-running task with its current
/// status, since nothing else writes one.
TEST(TestScanTask, testStartOnRunningTaskAcknowledges) {
    x::breaker::Breaker cancel;
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    const auto task = new_test_task_record();
    const auto scan_task = new_test_task(ctx, task);
    scan_task->start();
    x::defer::defer stop([&] { scan_task->stop(false); });
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 1);

    synnax::task::Command cmd{
        .task = task.key,
        .type = synnax::task::START_CMD_TYPE,
        .key = "start_again",
    };
    const auto before = x::telem::TimeStamp::now();
    cancel.start();
    scan_task->exec(cmd, cancel);
    cancel.stop();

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
    x::breaker::Breaker cancel;
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    const auto task = new_test_task_record();
    const auto scan_task = new_test_task(ctx, task);

    synnax::task::Command cmd{
        .task = task.key,
        .type = synnax::task::STOP_CMD_TYPE,
        .key = "stop_1",
    };
    cancel.start();
    scan_task->exec(cmd, cancel);
    cancel.stop();

    ASSERT_EQ(ctx->snapshot().size(), 1);
    const auto ack = ctx->snapshot()[0];
    EXPECT_EQ(ack.details.cmd, "stop_1");
    EXPECT_FALSE(ack.details.running);
    EXPECT_EQ(ack.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(ack.details.config_hash, "hash-1");
}

/// @brief it should answer a command type nothing handles with an error.
TEST(TestScanTask, testUnknownCommandAnswersWithError) {
    x::breaker::Breaker cancel;
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    const auto task = new_test_task_record();
    const auto scan_task = new_test_task(ctx, task);

    synnax::task::Command cmd{
        .task = task.key,
        .type = "not_a_command",
        .key = "unknown_1",
    };
    cancel.start();
    scan_task->exec(cmd, cancel);
    cancel.stop();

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
    x::breaker::Breaker cancel;
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    const auto task = new_test_task_record();
    const auto scan_task = new_test_task(ctx, task, {x::errors::Error("scan failed")});

    synnax::task::Command cmd{
        .task = task.key,
        .type = synnax::task::START_CMD_TYPE,
        .key = "start_cmd",
    };
    cancel.start();
    scan_task->exec(cmd, cancel);
    x::defer::defer stop([&] { scan_task->stop(false); });
    cancel.stop();

    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    EXPECT_EQ(ctx->snapshot()[0].details.cmd, "start_cmd");
    const auto warning = ctx->snapshot()[1];
    EXPECT_EQ(warning.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(warning.details.cmd, driver::task::NO_COMMAND);
    EXPECT_TRUE(warning.details.running);
}

/// @brief it should move a device under its new parent when the parent changes.
TEST(TestScanTask, TestUpdateWhenParentDeviceChanges) {
    synnax::device::Device dev1;
    dev1.key = "device1";
    dev1.name = "Device 1";
    dev1.rack = 1;
    dev1.location = "slot-1";

    synnax::device::Device dev1_with_parent = dev1;
    dev1_with_parent.parent = "chassis-1";

    // Scanner returns the device with a parent
    std::vector<std::vector<synnax::device::Device>> devices = {{dev1_with_parent}};
    auto scanner = std::make_unique<MockScanner>(
        devices,
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{}
    );

    auto remote_devices = std::make_shared<std::vector<synnax::device::Device>>();
    remote_devices->push_back(dev1);

    auto created_devices = std::make_shared<std::vector<synnax::device::Device>>();
    auto cluster_api = std::make_unique<MockClusterAPI>(
        remote_devices,
        created_devices
    );
    auto *cluster_api_ptr = cluster_api.get();

    auto ctx = std::make_shared<task::MockContext>(nullptr);

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.name = "Test Scan Task";

    x::breaker::Config breaker_config;
    const auto scan_cfg = scan_config(x::telem::HERTZ * 1);

    ScanTask scan_task(
        std::move(scanner),
        ctx,
        task,
        breaker_config,
        scan_cfg,
        std::move(cluster_api)
    );

    ASSERT_NIL(scan_task.init());
    ASSERT_NIL(scan_task.scan().err);

    EXPECT_TRUE(created_devices->empty());
    ASSERT_EQ(cluster_api_ptr->dispatched.size(), 1);
    EXPECT_EQ(
        actions_json(cluster_api_ptr->dispatched[0].second),
        actions_json({synnax::device::set_rack({.rack = 1, .parent = "chassis-1"})})
    );
}

/// @brief it should not update when parent stays the same.
TEST(TestScanTask, TestNoUpdateWhenParentDeviceSame) {
    synnax::device::Device dev1;
    dev1.key = "device1";
    dev1.name = "Device 1";
    dev1.rack = 1;
    dev1.location = "slot-1";

    synnax::device::Device dev1_scanned = dev1;
    dev1_scanned.name = "scanner_name";
    dev1_scanned.properties = x::json::json::object();
    dev1_scanned.configured = false;

    dev1_scanned.parent = "chassis-1";

    // Two scans: first establishes parent state, second should see no change
    std::vector<std::vector<synnax::device::Device>> devices = {
        {dev1_scanned},
        {dev1_scanned}
    };
    auto scanner = std::make_unique<MockScanner>(
        devices,
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{}
    );

    auto remote_devices = std::make_shared<std::vector<synnax::device::Device>>();
    remote_devices->push_back(dev1);

    auto created_devices = std::make_shared<std::vector<synnax::device::Device>>();
    auto cluster_api = std::make_unique<MockClusterAPI>(
        remote_devices,
        created_devices
    );
    const auto *cluster_api_ptr = cluster_api.get();

    auto ctx = std::make_shared<task::MockContext>(nullptr);

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.name = "Test Scan Task";

    x::breaker::Config breaker_config;
    const auto scan_cfg = scan_config(x::telem::HERTZ * 1);

    ScanTask scan_task(
        std::move(scanner),
        ctx,
        task,
        breaker_config,
        scan_cfg,
        std::move(cluster_api)
    );

    ASSERT_NIL(scan_task.init());
    ASSERT_NIL(scan_task.scan().err);
    EXPECT_EQ(cluster_api_ptr->dispatched.size(), 1);
    ASSERT_NIL(scan_task.scan().err);
    EXPECT_EQ(cluster_api_ptr->dispatched.size(), 1);
    EXPECT_TRUE(created_devices->empty());
}

/// @brief it should not update a device when the scanner reports no parent.
TEST(TestScanTask, TestNoUpdateWhenScannerOmitsParent) {
    synnax::device::Device scanned;
    scanned.key = "device1";
    scanned.name = "Device 1";
    scanned.rack = 1;
    scanned.location = "slot-1";

    synnax::device::Device remote = scanned;
    remote.parent = "chassis-1";

    auto scanner = std::make_unique<MockScanner>(
        std::vector<std::vector<synnax::device::Device>>{{scanned}},
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{}
    );

    auto remote_devices = std::make_shared<std::vector<synnax::device::Device>>();
    remote_devices->push_back(remote);

    auto created_devices = std::make_shared<std::vector<synnax::device::Device>>();
    auto cluster_api = std::make_unique<MockClusterAPI>(
        remote_devices,
        created_devices
    );
    const auto *cluster_api_ptr = cluster_api.get();

    auto ctx = std::make_shared<task::MockContext>(nullptr);

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.name = "Test Scan Task";

    ScanTask scan_task(
        std::move(scanner),
        ctx,
        task,
        x::breaker::Config{},
        scan_config(x::telem::HERTZ * 1),
        std::move(cluster_api)
    );

    ASSERT_NIL(scan_task.init());
    ASSERT_NIL(scan_task.scan().err);
    EXPECT_TRUE(created_devices->empty());
    EXPECT_TRUE(cluster_api_ptr->dispatched.empty());
}

/// @brief it should leave the stored parent of a device scanned with none when it
/// updates the device.
TEST(TestScanTask, TestUpdateKeepsStoredParent) {
    synnax::device::Device remote;
    remote.key = "device1";
    remote.name = "Device 1";
    remote.rack = 1;
    remote.location = "slot-1";
    remote.parent = "chassis-1";

    synnax::device::Device scanned = remote;
    scanned.parent = std::nullopt;
    scanned.location = "slot-2";

    auto scanner = std::make_unique<MockScanner>(
        std::vector<std::vector<synnax::device::Device>>{{scanned}},
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{}
    );

    auto remote_devices = std::make_shared<std::vector<synnax::device::Device>>();
    remote_devices->push_back(remote);

    auto created_devices = std::make_shared<std::vector<synnax::device::Device>>();
    auto cluster_api = std::make_unique<MockClusterAPI>(
        remote_devices,
        created_devices
    );
    auto *cluster_api_ptr = cluster_api.get();

    auto ctx = std::make_shared<task::MockContext>(nullptr);

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.name = "Test Scan Task";

    ScanTask scan_task(
        std::move(scanner),
        ctx,
        task,
        x::breaker::Config{},
        scan_config(x::telem::HERTZ * 1),
        std::move(cluster_api)
    );

    ASSERT_NIL(scan_task.init());
    ASSERT_NIL(scan_task.scan().err);
    EXPECT_TRUE(created_devices->empty());
    ASSERT_EQ(cluster_api_ptr->dispatched.size(), 1);
    EXPECT_EQ(
        actions_json(cluster_api_ptr->dispatched[0].second),
        actions_json({synnax::device::set({.path = {"location"}, .value = "slot-2"})})
    );
}

/// @brief it should return expected config values from scanner.
TEST(TestScanTask, testScannerConfigReturnsExpectedValues) {
    ScannerConfig cfg{.make = "test_make"};
    MockScannerWithSignals scanner(cfg);

    auto returned_cfg = scanner.config();
    EXPECT_EQ(returned_cfg.make, "test_make");
}

/// @brief Mock scanner that captures ctx.devices for verification.
class DeviceCapturingScanner final : public Scanner {
public:
    ScannerConfig scanner_config;
    mutable std::mutex mu;
    std::vector<std::unordered_map<std::string, synnax::device::Device>>
        captured_devices;

    explicit DeviceCapturingScanner(ScannerConfig config):
        scanner_config(std::move(config)) {}

    ScannerConfig config() const override { return scanner_config; }

    std::pair<std::vector<synnax::device::Device>, x::errors::Error>
    scan(const ScannerContext &ctx) override {
        std::lock_guard lock(mu);
        if (ctx.devices != nullptr)
            captured_devices.push_back(*ctx.devices);
        else
            captured_devices.emplace_back();
        // Return devices from context (like OPC scanner does)
        std::vector<synnax::device::Device> result;
        if (ctx.devices != nullptr)
            for (const auto &[key, dev]: *ctx.devices)
                result.push_back(dev);
        return {result, x::errors::NIL};
    }

    size_t device_count() {
        std::lock_guard lock(mu);
        if (captured_devices.empty()) return 0;
        return captured_devices.back().size();
    }

    bool has_device(const std::string &key) {
        std::lock_guard lock(mu);
        if (captured_devices.empty()) return false;
        return captured_devices.back().contains(key);
    }
};

/// @brief it should add devices to context when device set signal arrives.
TEST(TestScanTask, testSignalMonitoringAddsDevicesToContext) {
    synnax::channel::Channel device_set_ch;
    device_set_ch.key = 100;
    device_set_ch.name = synnax::device::SET_CHANNEL;

    synnax::channel::Channel device_delete_ch;
    device_delete_ch.key = 101;
    device_delete_ch.name = synnax::device::DELETE_CHANNEL;

    // Create a device that will be "signaled" and retrieved
    synnax::device::Device signaled_dev;
    signaled_dev.key = "signaled-device";
    signaled_dev.name = "Signaled Device";
    signaled_dev.make = "test_make";
    signaled_dev.rack = 1;

    // Create the frame with device JSON on the device_set channel
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    x::telem::Frame signal_frame(1);
    x::json::json dev_json = {{"key", signaled_dev.key}};
    signal_frame.emplace(device_set_ch.key, x::telem::Series(dev_json.dump()));
    reads->push_back(std::move(signal_frame));

    auto streamer_factory = std::make_shared<pipeline::testutil::StreamerFactory>(
        std::vector<x::errors::Error>{},
        std::make_shared<std::vector<pipeline::testutil::StreamerConfig>>(std::vector{
            pipeline::testutil::StreamerConfig{reads, nullptr, x::errors::NIL}
        })
    );

    auto remote_devices = std::make_shared<std::vector<synnax::device::Device>>();
    remote_devices->push_back(signaled_dev);

    auto created_devices = std::make_shared<std::vector<synnax::device::Device>>();
    auto cluster_api = std::make_unique<MockClusterAPI>(
        remote_devices,
        created_devices
    );
    cluster_api->streamer_factory = streamer_factory;
    cluster_api->signal_channels = {device_set_ch, device_delete_ch};

    ScannerConfig cfg{.make = "test_make", .log_prefix = "[test] "};
    auto scanner = std::make_unique<DeviceCapturingScanner>(cfg);
    auto *scanner_ptr = scanner.get();

    auto ctx = std::make_shared<task::MockContext>(nullptr);

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "Test Scan Task";

    ScanTask scan_task(
        std::move(scanner),
        ctx,
        task,
        x::breaker::Config{},
        scan_config(x::telem::HERTZ * 1),
        std::move(cluster_api)
    );

    scan_task.start();
    x::defer::defer stop([&] { scan_task.stop(); });

    // Wait for signal thread to process and device to appear in ctx.devices
    ASSERT_EVENTUALLY_GE(scanner_ptr->device_count(), 1);
    EXPECT_TRUE(scanner_ptr->has_device("signaled-device"));
}

/// @brief it should remove devices from context when device delete signal arrives.
TEST(TestScanTask, testSignalMonitoringRemovesDevicesFromContext) {
    synnax::channel::Channel device_set_ch;
    device_set_ch.key = 100;
    device_set_ch.name = synnax::device::SET_CHANNEL;

    synnax::channel::Channel device_delete_ch;
    device_delete_ch.key = 101;
    device_delete_ch.name = synnax::device::DELETE_CHANNEL;

    // Pre-populate remote devices so init() loads them into dev_states
    synnax::device::Device existing_dev;
    existing_dev.key = "device-to-delete";
    existing_dev.name = "Device to Delete";
    existing_dev.make = "test_make";
    existing_dev.rack = 1;

    auto remote_devices = std::make_shared<std::vector<synnax::device::Device>>();
    remote_devices->push_back(existing_dev);

    auto created_devices = std::make_shared<std::vector<synnax::device::Device>>();
    auto cluster_api = std::make_unique<MockClusterAPI>(
        remote_devices,
        created_devices
    );
    auto *cluster_api_ptr = cluster_api.get();
    cluster_api->signals = std::make_shared<SignalQueue>();
    cluster_api->signal_channels = {device_set_ch, device_delete_ch};

    ScannerConfig cfg{.make = "test_make", .log_prefix = "[test] "};
    auto scanner = std::make_unique<DeviceCapturingScanner>(cfg);
    auto *scanner_ptr = scanner.get();

    auto ctx = std::make_shared<task::MockContext>(nullptr);

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "Test Scan Task";

    ScanTask scan_task(
        std::move(scanner),
        ctx,
        task,
        x::breaker::Config{},
        scan_config(x::telem::HERTZ * 50),
        std::move(cluster_api)
    );

    scan_task.start();
    x::defer::defer stop([&] { scan_task.stop(); });
    ASSERT_EVENTUALLY_TRUE(scanner_ptr->has_device("device-to-delete"));
    x::telem::Frame signal_frame(1);
    signal_frame.emplace(
        device_delete_ch.key,
        x::telem::Series(std::string("device-to-delete"))
    );
    cluster_api_ptr->signals->send(std::move(signal_frame));
    // A scan in progress during the delete can still hold the device, so check the
    // second scan after it.
    const auto scans = cluster_api_ptr->scans.load();
    ASSERT_EVENTUALLY_GE(cluster_api_ptr->scans.load(), scans + 2);
    EXPECT_FALSE(scanner_ptr->has_device("device-to-delete"));
}

/// @brief it should filter devices by make and not add mismatched devices.
TEST(TestScanTask, testSignalMonitoringFiltersByMake) {
    synnax::channel::Channel device_set_ch;
    device_set_ch.key = 100;
    device_set_ch.name = synnax::device::SET_CHANNEL;

    synnax::channel::Channel device_delete_ch;
    device_delete_ch.key = 101;
    device_delete_ch.name = synnax::device::DELETE_CHANNEL;

    // Create a device with DIFFERENT make than the scanner
    synnax::device::Device wrong_make_dev;
    wrong_make_dev.key = "wrong-make-device";
    wrong_make_dev.name = "Wrong Make Device";
    wrong_make_dev.make = "other_make";
    wrong_make_dev.rack = 1;

    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    x::telem::Frame signal_frame(1);
    x::json::json dev_json = {{"key", wrong_make_dev.key}};
    signal_frame.emplace(device_set_ch.key, x::telem::Series(dev_json.dump()));
    reads->push_back(std::move(signal_frame));

    auto streamer_factory = std::make_shared<pipeline::testutil::StreamerFactory>(
        std::vector<x::errors::Error>{},
        std::make_shared<std::vector<pipeline::testutil::StreamerConfig>>(std::vector{
            pipeline::testutil::StreamerConfig{reads, nullptr, x::errors::NIL}
        })
    );

    auto remote_devices = std::make_shared<std::vector<synnax::device::Device>>();
    remote_devices->push_back(wrong_make_dev);

    auto created_devices = std::make_shared<std::vector<synnax::device::Device>>();
    auto cluster_api = std::make_unique<MockClusterAPI>(
        remote_devices,
        created_devices
    );
    cluster_api->streamer_factory = streamer_factory;
    cluster_api->signal_channels = {device_set_ch, device_delete_ch};

    // Scanner expects "test_make" but device has "other_make"
    ScannerConfig cfg{.make = "test_make", .log_prefix = "[test] "};
    auto scanner = std::make_unique<DeviceCapturingScanner>(cfg);
    auto *scanner_ptr = scanner.get();

    auto ctx = std::make_shared<task::MockContext>(nullptr);

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "Test Scan Task";

    ScanTask scan_task(
        std::move(scanner),
        ctx,
        task,
        x::breaker::Config{},
        scan_config(x::telem::HERTZ * 1),
        std::move(cluster_api)
    );

    scan_task.start();

    // Give time for signal to be processed
    std::this_thread::sleep_for(std::chrono::milliseconds(100));

    // Device should NOT have been added due to make mismatch
    EXPECT_FALSE(scanner_ptr->has_device("wrong-make-device"));

    scan_task.stop();
}

/// @brief it should create the devices of a partial scan and return its error.
TEST(TestScanTask, PartialScanKeepsDevices) {
    synnax::device::Device dev;
    dev.key = "device1";
    dev.name = "Device 1";
    const auto partial = x::errors::Error(PARTIAL_SCAN_ERROR, "eth1: cannot open");
    const auto created = std::make_shared<std::vector<synnax::device::Device>>();
    ScanTask scan_task(
        std::make_unique<MockScanner>(
            std::vector<std::vector<synnax::device::Device>>{{dev}},
            std::vector{partial},
            std::vector<x::errors::Error>{},
            std::vector<x::errors::Error>{}
        ),
        std::make_shared<task::MockContext>(nullptr),
        new_test_task_record(),
        x::breaker::Config{},
        scan_config(x::telem::HERTZ * 1),
        std::make_unique<MockClusterAPI>(
            std::make_shared<std::vector<synnax::device::Device>>(),
            created
        )
    );
    const auto err = scan_task.scan().err;
    ASSERT_OCCURRED_AS(err, PARTIAL_SCAN_ERROR);
    EXPECT_EQ(err.data(), "eth1: cannot open");
    ASSERT_EQ(created->size(), 1);
    EXPECT_EQ(created->at(0).key, "device1");
}

/// @brief it should warn once while scans fail the same way, and report success once
/// they recover.
TEST(TestScanTask, ScanWarningIsSentOnceAndClears) {
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    const auto partial = x::errors::Error(PARTIAL_SCAN_ERROR, "eth1: cannot open");
    const auto scan_task = new_test_task(
        ctx,
        new_test_task_record(),
        {partial, partial}
    );
    scan_task->start();
    x::defer::defer stop([&] { scan_task->stop(false); });
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        ctx->snapshot().size(),
        3,
        std::chrono::seconds(4),
        std::chrono::milliseconds(1)
    );
    scan_task->stop(false);
    EXPECT_EQ(ctx->snapshot()[1].variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(ctx->snapshot()[1].message, "Failed to scan for devices");
    EXPECT_EQ(ctx->snapshot()[1].description, "eth1: cannot open");
    EXPECT_EQ(ctx->snapshot()[2].variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(ctx->snapshot()[2].message, "Scan task running");
}

/// @brief it should send the data of the scanner with a scan warning, and warn again
/// when only the data changes.
TEST(TestScanTask, ScanWarningCarriesTheDataOfTheScanner) {
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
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
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        ctx->snapshot().size(),
        3,
        std::chrono::seconds(4),
        std::chrono::milliseconds(1)
    );
    scan_task->stop(false);
    EXPECT_EQ(ctx->snapshot()[1].variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(ctx->snapshot()[1].details.data, first);
    EXPECT_EQ(ctx->snapshot()[2].variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(ctx->snapshot()[2].details.data, second);
}

/// @brief it should send the scan warning again after the scanner answers a command
/// with its own status.
TEST(TestScanTask, ScanWarningFollowsAnAnswerOfTheScanner) {
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    const auto task = new_test_task_record();
    const auto partial = x::errors::Error(PARTIAL_SCAN_ERROR, "eth1: cannot open");
    const auto scan_task = new_test_task(ctx, task, {partial, partial, partial});
    scan_task->start();
    x::defer::defer stop([&] { scan_task->stop(false); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    synnax::task::Command cmd{
        .task = task.key,
        .type = ANSWERED_CMD_TYPE,
        .key = "answered_cmd",
    };
    x::breaker::Breaker cancel;
    scan_task->exec(cmd, cancel);
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        ctx->snapshot().size(),
        4,
        std::chrono::seconds(4),
        std::chrono::milliseconds(1)
    );
    scan_task->stop(false);
    EXPECT_EQ(ctx->snapshot()[2].message, "Answered");
    EXPECT_EQ(ctx->snapshot()[3].variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(ctx->snapshot()[3].description, "eth1: cannot open");
}
/// @brief it should send the running status again after the scanner answers a command
/// with its own status.
TEST(TestScanTask, RunningStatusFollowsAnAnswerOfTheScanner) {
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    const auto task = new_test_task_record();
    const auto scan_task = new_test_task(ctx, task);
    scan_task->start();
    x::defer::defer stop([&] { scan_task->stop(false); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    synnax::task::Command cmd{
        .task = task.key,
        .type = ANSWERED_CMD_TYPE,
        .key = "answered_cmd",
    };
    x::breaker::Breaker cancel;
    scan_task->exec(cmd, cancel);
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        ctx->snapshot().size(),
        3,
        std::chrono::seconds(4),
        std::chrono::milliseconds(1)
    );
    scan_task->stop(false);
    EXPECT_EQ(ctx->snapshot()[1].message, "Answered");
    EXPECT_EQ(ctx->snapshot()[2].variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(ctx->snapshot()[2].message, "Scan task running");
}

/// @brief a scanner that keeps its own resources and records the signals it gets.
class SignalRecordingScanner final : public Scanner {
public:
    std::mutex mu;
    std::vector<std::pair<std::string, std::vector<std::string>>> received;

    [[nodiscard]] ScannerConfig config() const override {
        return ScannerConfig{.log_prefix = "[test] ", .signals = {"sy_thing_set"}};
    }

    std::pair<std::vector<synnax::device::Device>, x::errors::Error>
    scan(const ScannerContext &) override {
        return {{}, x::errors::NIL};
    }

    void on_signal(
        const synnax::channel::Channel &ch,
        const x::telem::Series &series
    ) override {
        std::lock_guard lock(this->mu);
        this->received.emplace_back(ch.name, series.strings());
    }
};

/// @brief it should pass the frames of a channel that the scanner names to on_signal,
/// and keep no devices for a scanner without a make.
TEST(TestScanTask, PassesScannerSignalsToScanner) {
    synnax::channel::Channel thing_set;
    thing_set.key = 100;
    thing_set.name = "sy_thing_set";
    synnax::device::Device stored;
    stored.key = "device1";
    stored.rack = 1;
    const auto remote = std::make_shared<std::vector<synnax::device::Device>>(
        std::vector{stored}
    );
    auto cluster_api = std::make_unique<MockClusterAPI>(
        remote,
        std::make_shared<std::vector<synnax::device::Device>>()
    );
    auto *cluster_api_ptr = cluster_api.get();
    cluster_api->signal_channels = {thing_set};
    cluster_api->signals = std::make_shared<SignalQueue>();
    auto scanner = std::make_unique<SignalRecordingScanner>();
    auto *scanner_ptr = scanner.get();
    auto ctx = std::make_shared<task::MockContext>(nullptr);
    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "Test Scan Task";
    ScanTask scan_task(
        std::move(scanner),
        ctx,
        task,
        x::breaker::Config{},
        scan_config(x::telem::HERTZ * 50),
        std::move(cluster_api)
    );
    scan_task.start();
    x::defer::defer stop([&] { scan_task.stop(); });
    x::telem::Frame frame(1);
    frame.emplace(thing_set.key, x::telem::Series(std::string(R"({"key":"a"})")));
    cluster_api_ptr->signals->send(std::move(frame));
    ASSERT_EVENTUALLY_GE(cluster_api_ptr->scans.load(), 2);
    scan_task.stop();
    std::lock_guard lock(scanner_ptr->mu);
    ASSERT_EQ(scanner_ptr->received.size(), 1);
    EXPECT_EQ(scanner_ptr->received[0].first, "sy_thing_set");
    EXPECT_EQ(
        scanner_ptr->received[0].second,
        std::vector<std::string>{R"({"key":"a"})"}
    );
    for (const auto &statuses: cluster_api_ptr->propagated_statuses)
        EXPECT_TRUE(statuses.empty());
    ASSERT_EQ(cluster_api_ptr->requested_channels.size(), 1);
    EXPECT_EQ(
        cluster_api_ptr->requested_channels[0],
        std::vector<std::string>{"sy_thing_set"}
    );
    ASSERT_EQ(cluster_api_ptr->streamed_channels.size(), 1);
    EXPECT_EQ(
        cluster_api_ptr->streamed_channels[0],
        std::vector<synnax::channel::Key>{thing_set.key}
    );
}

/// @brief a scanner that keeps its own resources and names no signals.
class SilentScanner final : public Scanner {
public:
    [[nodiscard]] ScannerConfig config() const override {
        return ScannerConfig{.log_prefix = "[test] "};
    }

    std::pair<std::vector<synnax::device::Device>, x::errors::Error>
    scan(const ScannerContext &) override {
        return {{}, x::errors::NIL};
    }
};

/// @brief it should open no signal stream for a scanner without a make or signals.
TEST(TestScanTask, OpensNoStreamWithoutSignals) {
    auto cluster_api = std::make_unique<MockClusterAPI>(
        std::make_shared<std::vector<synnax::device::Device>>(),
        std::make_shared<std::vector<synnax::device::Device>>()
    );
    auto *cluster_api_ptr = cluster_api.get();
    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "Test Scan Task";
    ScanTask scan_task(
        std::make_unique<SilentScanner>(),
        std::make_shared<task::MockContext>(nullptr),
        task,
        x::breaker::Config{},
        scan_config(x::telem::HERTZ * 50),
        std::move(cluster_api)
    );
    scan_task.start();
    x::defer::defer stop([&] { scan_task.stop(); });
    ASSERT_EVENTUALLY_GE(cluster_api_ptr->scans.load(), 2);
    scan_task.stop();
    EXPECT_TRUE(cluster_api_ptr->requested_channels.empty());
    EXPECT_TRUE(cluster_api_ptr->streamed_channels.empty());
}

/// @brief it should pass legacy device signals to the device table and scanner
/// signals to on_signal for a scanner with a make and signals.
TEST(TestScanTask, RoutesLegacyAndScannerSignals) {
    synnax::channel::Channel set_ch;
    set_ch.key = 100;
    set_ch.name = synnax::device::SET_CHANNEL;
    synnax::channel::Channel thing_set;
    thing_set.key = 102;
    thing_set.name = "sy_thing_set";
    synnax::device::Device signaled;
    signaled.key = "device1";
    signaled.rack = 1;
    signaled.make = "test_make";
    signaled.name = "Device 1";
    signaled.model = "test_model";
    signaled.location = "dev1";
    auto cluster_api = std::make_unique<MockClusterAPI>(
        std::make_shared<std::vector<synnax::device::Device>>(std::vector{signaled}),
        std::make_shared<std::vector<synnax::device::Device>>()
    );
    auto *cluster_api_ptr = cluster_api.get();
    cluster_api->signal_channels = {set_ch, thing_set};
    cluster_api->signals = std::make_shared<SignalQueue>();
    ScannerConfig cfg{
        .make = "test_make",
        .log_prefix = "[test] ",
        .signals = {"sy_thing_set"},
    };
    auto scanner = std::make_unique<MockScannerWithSignals>(cfg);
    auto *scanner_ptr = scanner.get();
    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "Test Scan Task";
    ScanTask scan_task(
        std::move(scanner),
        std::make_shared<task::MockContext>(nullptr),
        task,
        x::breaker::Config{},
        scan_config(x::telem::HERTZ * 50),
        std::move(cluster_api)
    );
    scan_task.start();
    x::telem::Frame frame(2);
    frame.emplace(set_ch.key, x::telem::Series(signaled.to_json().dump()));
    frame.emplace(thing_set.key, x::telem::Series(std::string(R"({"key":"a"})")));
    cluster_api_ptr->signals->send(std::move(frame));
    scan_task.stop();
    EXPECT_EQ(scanner_ptr->device_set_count(), 1);
    EXPECT_EQ(scanner_ptr->signal_count(), 1);
}
}
