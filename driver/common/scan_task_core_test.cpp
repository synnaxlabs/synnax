// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
#include <memory>
#include <mutex>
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
#include "driver/task/task.h"

namespace driver::common {
/// @brief counts its scans and records the strings of each signal it gets.
class SignalScanner final : public Scanner {
    std::string channel;

public:
    std::atomic<size_t> scans = 0;
    std::mutex mu;
    std::vector<std::string> received;

    explicit SignalScanner(std::string channel): channel(std::move(channel)) {}

    [[nodiscard]] ScannerConfig config() const override {
        return {.log_prefix = "[test] ", .signals = {this->channel}};
    }

    x::errors::Error scan(const ScannerContext &) override {
        this->scans++;
        return x::errors::NIL;
    }

    void on_signal(
        const synnax::channel::Channel &,
        const x::telem::Series &series
    ) override {
        std::lock_guard lock(this->mu);
        for (const auto &s: series.strings())
            this->received.push_back(s);
    }

    size_t received_count() {
        std::lock_guard lock(this->mu);
        return this->received.size();
    }
};

/// @brief it should stream a channel that the scanner names from the Core to the
/// scanner.
TEST(TestScanTask, testStreamsScannerSignalsFromTheCore) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    synnax::channel::Channel ch{
        .name = make_unique_channel_name("scan_task_signal"),
        .data_type = x::telem::STRING_T,
        .is_virtual = true,
    };
    ASSERT_NIL(client->channels.create(ch));
    auto scanner = std::make_unique<SignalScanner>(ch.name);
    auto *scanner_ptr = scanner.get();
    synnax::task::Task task;
    task.key = x::uuid::create();
    task.name = "Test Scan Task";
    synnax::task::ScanConfig cfg;
    cfg.rate = x::telem::HERTZ * 100;
    ScanTask scan_task(
        std::move(scanner),
        std::make_shared<task::MockContext>(
            client,
            ::driver::outbox::testutil::open(client->statuses)
        ),
        task,
        x::breaker::Config{},
        cfg
    );
    scan_task.start();
    x::defer::defer stop([&] { scan_task.stop(); });
    // The scan task opens its streamer before the first scan.
    ASSERT_EVENTUALLY_GE(scanner_ptr->scans.load(), 1);
    auto writer = ASSERT_NIL_P(client->telem.open_writer(
        {.channels = {ch.key}, .start = x::telem::Timestamp::now()}
    ));
    ASSERT_NIL(
        writer.write(x::telem::Frame(ch.key, x::telem::Series(std::string("a"))))
    );
    ASSERT_NIL(writer.close());
    ASSERT_EVENTUALLY_GE(scanner_ptr->received_count(), 1);
    std::lock_guard lock(scanner_ptr->mu);
    EXPECT_EQ(scanner_ptr->received[0], "a");
}
}
