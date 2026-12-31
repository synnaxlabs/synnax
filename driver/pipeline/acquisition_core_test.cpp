// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
#include <future>
#include <memory>
#include <string>
#include <thread>
#include <utility>

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/testutil/testutil.h"

#include "core/pkg/transport/grpc/control/control.pb.h"
#include "driver/pipeline/acquisition.h"

namespace driver::pipeline {
/// @brief it should return UNAUTHORIZED from a commit that lacks control of a channel,
/// and NIL from one that has control.
TEST(SynnaxWriter, CommitReportsALackOfControl) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto data = create_stored_channel(*client);
    SynnaxWriterFactory factory(client);
    const auto start = x::telem::Timestamp::now();
    synnax::framer::WriterConfig cfg;
    cfg.channels = {data.key};
    cfg.time_groups = {{data.key}};
    cfg.start = start;
    cfg.err_on_unauthorized = false;
    cfg.authorities = {200};
    cfg.subject = {.name = "high"};
    // ASSERT_NIL_P only records a failure, so the spec stops at a writer that did not
    // open.
    auto high = ASSERT_NIL_P(factory.open_writer(cfg, nullptr));
    ASSERT_NE(high, nullptr);
    cfg.authorities = {100};
    cfg.subject = {.name = "low"};
    auto low = ASSERT_NIL_P(factory.open_writer(cfg, nullptr));
    ASSERT_NE(low, nullptr);
    x::telem::Frame fr(1);
    fr.emplace(data.key, x::telem::Series(1.5f));
    fr.emplace_time(0, x::telem::Series(start));
    ASSERT_NIL(low->write(fr));
    ASSERT_OCCURRED_AS(low->commit(), x::errors::UNAUTHORIZED);
    ASSERT_NIL(high->write(fr));
    ASSERT_NIL(high->commit());
    ASSERT_NIL(low->close());
    ASSERT_NIL(high->close());
}

/// @brief it should run on_commit once the Core answers, also for a writer that lacks
/// control of a channel, and take a commit with no callback.
TEST(SynnaxWriter, StartCommitRunsOnCommitWithAndWithoutControl) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto data = create_stored_channel(*client);
    SynnaxWriterFactory factory(client);
    const auto start = x::telem::Timestamp::now();
    synnax::framer::WriterConfig cfg;
    cfg.channels = {data.key};
    cfg.time_groups = {{data.key}};
    cfg.start = start;
    cfg.err_on_unauthorized = false;
    cfg.authorities = {200};
    cfg.subject = {.name = "high"};
    auto high = ASSERT_NIL_P(factory.open_writer(cfg, nullptr));
    ASSERT_NE(high, nullptr);
    cfg.authorities = {100};
    cfg.subject = {.name = "low"};
    auto low = ASSERT_NIL_P(factory.open_writer(cfg, nullptr));
    ASSERT_NE(low, nullptr);
    x::telem::Frame fr(1);
    fr.emplace(data.key, x::telem::Series(1.5f));
    fr.emplace_time(0, x::telem::Series(start));
    for (auto *writer: {low.get(), high.get()}) {
        std::atomic<int> answers = 0;
        std::thread waiter([writer] { static_cast<void>(writer->wait()); });
        x::defer::defer end([writer, &waiter] {
            writer->cancel();
            waiter.join();
        });
        ASSERT_NIL(writer->write(fr));
        ASSERT_NIL(writer->start_commit([&answers] { answers++; }));
        ASSERT_EVENTUALLY_EQ(answers.load(), 1);
        ASSERT_NIL(writer->start_commit(nullptr));
        ASSERT_NIL(writer->start_commit([&answers] { answers++; }));
        ASSERT_EVENTUALLY_EQ(answers.load(), 2);
        ASSERT_NIL(writer->close());
    }
}

/// @brief it should return the holder that the Core picks when a writer raises its
/// authority to that of the holder: the writer that opened first.
TEST(SynnaxWriter, ConfirmAuthorityGivesTheHolderOfATie) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto data = create_stored_channel(*client);
    SynnaxWriterFactory factory(client);
    synnax::framer::WriterConfig cfg;
    cfg.channels = {data.key};
    cfg.time_groups = {{data.key}};
    cfg.start = x::telem::Timestamp::now();
    cfg.authorities = {100};
    cfg.subject = {.name = "first"};
    auto first = ASSERT_NIL_P(factory.open_writer(cfg, nullptr));
    ASSERT_NE(first, nullptr);
    cfg.authorities = {200};
    cfg.subject = {.name = "second"};
    auto second = ASSERT_NIL_P(factory.open_writer(cfg, nullptr));
    ASSERT_NE(second, nullptr);
    const auto holder = [&](Writer &writer, const x::control::Authority authority) {
        const auto holders = ASSERT_NIL_P(
            writer.confirm_authority({.keys = {data.key}, .authorities = {authority}})
        );
        return holders.size() == 1 ? holders[0].subject.name : "";
    };
    EXPECT_EQ(holder(*first, 150), "second");
    EXPECT_EQ(holder(*first, 200), "first");
    EXPECT_EQ(holder(*second, 200), "first");
    ASSERT_NIL(second->close());
    ASSERT_NIL(first->close());
}

namespace {
/// @brief blocks each read of the control state until its canceler ends it.
class BlockedControl final : public synnax::control::RetrieveClient {
public:
    std::promise<void> reading;

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<grpc::control::RetrieveResponse, x::errors::Error> send_with(
        const std::string &,
        grpc::control::RetrieveRequest &,
        const freighter::SendOptions &opts
    ) override {
        std::promise<void> cancelled;
        const auto hold = opts.canceler->hold([&cancelled] { cancelled.set_value(); });
        this->reading.set_value();
        if (hold.has_value()) cancelled.get_future().wait();
        return {{}, x::errors::CANCELLED};
    }
};
}

/// @brief it should end a read of the holders at a cancel, and return no holder and no
/// error when the read fails.
TEST(SynnaxWriter, CancelEndsAReadOfTheHolders) {
    const auto client = new_test_client();
    const auto data = create_stored_channel(client);
    synnax::framer::WriterConfig cfg;
    cfg.channels = {data.key};
    cfg.time_groups = {{data.key}};
    cfg.authorities = {100};
    cfg.subject = {.name = "writer"};
    const auto control = std::make_shared<BlockedControl>();
    SynnaxWriter writer(
        ASSERT_NIL_P(client.telem.open_writer(cfg)),
        synnax::control::Client(control)
    );
    auto confirmed = std::async(std::launch::async, [&] {
        return writer.confirm_authority({.keys = {data.key}, .authorities = {200}});
    });
    control->reading.get_future().wait();
    writer.cancel();
    const auto holders = ASSERT_NIL_P(confirmed.get());
    ASSERT_TRUE(holders.empty());
}
}
