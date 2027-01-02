// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/errors/errors.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/sync/list.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/common/common.h"
#include "driver/common/testutil.h"
#include "driver/errors/errors.h"
#include "driver/pipeline/control.h"
#include "driver/pipeline/testutil/pipeline.h"

namespace driver::common {
/// @brief it should return StreamOnly when data saving is disabled.
TEST(DataSavingWriterMode, testDataSavingDisabled) {
    const auto mode = data_saving_writer_mode(true);
    EXPECT_EQ(mode, synnax::framer::WriterMode::StreamOnly);
}

/// @brief it should return PersistStream when data saving is enabled.
TEST(DataSavingWriterMode, testDataSavingEnabled) {
    const auto mode = data_saving_writer_mode(false);
    EXPECT_EQ(mode, synnax::framer::WriterMode::PersistStream);
}

struct OneGroupCase {
    std::string name;
    std::vector<synnax::channel::Channel> channels;
    std::vector<synnax::channel::Key> keys;
    std::vector<std::vector<synnax::channel::Key>> groups;
};

class OneGroupWriterConfigTest : public testing::TestWithParam<OneGroupCase> {};

/// @brief it should group the stored channels and open the writer on the channels
/// alone.
TEST_P(OneGroupWriterConfigTest, testGroupsStoredChannels) {
    const auto &c = GetParam();
    const auto cfg = one_group_writer_config(
        c.channels,
        synnax::framer::WriterMode::PersistStream
    );
    EXPECT_EQ(cfg.channels, c.keys);
    EXPECT_EQ(cfg.time_groups, c.groups);
    EXPECT_EQ(cfg.mode, synnax::framer::WriterMode::PersistStream);
}

INSTANTIATE_TEST_SUITE_P(
    Cases,
    OneGroupWriterConfigTest,
    testing::Values(
        OneGroupCase{
            .name = "MixOfVirtualAndStored",
            .channels = {{.key = 1}, {.key = 2, .is_virtual = true}, {.key = 3}},
            .keys = {1, 2, 3},
            .groups = {{1, 3}},
        },
        OneGroupCase{
            .name = "AllStored",
            .channels = {{.key = 1}, {.key = 2}},
            .keys = {1, 2},
            .groups = {{1, 2}},
        },
        OneGroupCase{
            .name = "AllVirtual",
            .channels =
                {{.key = 1, .is_virtual = true}, {.key = 2, .is_virtual = true}},
            .keys = {1, 2},
            .groups = {},
        },
        OneGroupCase{.name = "Empty", .channels = {}, .keys = {}, .groups = {}}
    ),
    [](const testing::TestParamInfo<OneGroupCase> &info) { return info.param.name; }
);

/// @brief it should retry without a limit, at most 5 s apart.
TEST(UnlimitedRetryConfig, testRetriesWithoutLimit) {
    const auto cfg = unlimited_retry_config("task");
    EXPECT_EQ(cfg.name, "task");
    EXPECT_EQ(cfg.max_retries, x::breaker::RETRY_INFINITELY);
    EXPECT_EQ(cfg.max_interval, 5 * x::telem::SECOND);
}

/// @brief it should retry a write without a limit, with several tries before a command
/// gets too old.
TEST(WriteRetryConfig, RetriesSeveralTimesWithinMaxCommandAge) {
    const auto cfg = write_retry_config("task");
    EXPECT_EQ(cfg.name, "task");
    EXPECT_EQ(cfg.max_retries, x::breaker::RETRY_INFINITELY);
    EXPECT_EQ(cfg.interval(100), x::telem::SECOND);
    auto waited = x::telem::TimeSpan::ZERO();
    std::size_t tries = 1;
    for (; waited + cfg.interval(tries) < MAX_COMMAND_AGE; tries++)
        waited = waited + cfg.interval(tries);
    EXPECT_GE(tries, 5);
    EXPECT_EQ(write_retry_config("task", 7).max_retries, 7);
}

/// @brief it should log retries 1, 2, 4, 8, and so on of a write while its device is
/// away, and each retry whose error has another type.
TEST(WriteRetryConfig, LogsFewerRetriesWhileTheDeviceIsAway) {
    const auto &away = errors::TEMPORARY_HARDWARE_ERROR;
    const auto frames = std::make_shared<std::vector<x::telem::Frame>>();
    for (int i = 0; i < 6; i++)
        frames->emplace_back(1, x::telem::Series(1.0));
    const auto sink = std::make_shared<pipeline::testutil::Sink>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::make_shared<std::vector<x::errors::Error>>(
            std::vector{away, away, away, away, away.sub("busy")}
        )
    );
    auto cfg = write_retry_config("task");
    cfg.base_interval = x::telem::TimeSpan::ZERO();
    cfg.max_interval = x::telem::TimeSpan::ZERO();
    pipeline::Control control(
        std::make_shared<pipeline::testutil::StreamerFactory>(std::vector{
            pipeline::testutil::StreamerConfig{frames, nullptr, x::errors::NIL}
        }),
        {.channels = {1}},
        sink,
        cfg
    );
    ErrorSink log;
    ASSERT_TRUE(control.start());
    x::defer::defer stop([&] { control.stop(); });
    // The sixth write starts once the fifth retry is logged.
    ASSERT_EVENTUALLY_GE(sink->writes->size(), 6);
    EXPECT_EQ(log.count("[task] retry "), 4);
    EXPECT_EQ(log.count("[task] retry 3/"), 0);
    EXPECT_EQ(log.count("[task] retry 5/"), 1);
}

/// @brief it should show a license warning at once.
TEST(CoreWarning, ShowsLicenseAtOnce) {
    const auto w = core_warning(
        synnax::errors::LICENSE_MISSING,
        x::telem::TimeSpan::ZERO(),
        x::telem::SECOND
    );
    ASSERT_EQ(w.message, "Waiting for a license");
}

/// @brief it should show a Core warning only once the wait reaches the delay.
TEST(CoreWarning, ShowsOtherErrorsAfterTheDelay) {
    ASSERT_TRUE(
        core_warning(freighter::TRANSPORT, x::telem::MILLISECOND, x::telem::SECOND)
            .empty()
    );
    const auto w = core_warning(
        freighter::TRANSPORT,
        x::telem::SECOND,
        x::telem::SECOND
    );
    ASSERT_EQ(w.message, "Failed to reach the Core");
    ASSERT_EQ(w.description.rfind(error_sentence(freighter::TRANSPORT), 0), 0);
}

/// @brief it should show no warning before the delay, and one once the wait reaches it.
TEST(CoreWait, WarnsOnceTheWaitReachesTheDelay) {
    CoreWait wait(x::telem::SECOND);
    const auto t0 = x::telem::Timestamp(x::telem::SECOND);
    ASSERT_TRUE(wait.failed(freighter::TRANSPORT, t0).empty());
    ASSERT_EQ(
        wait.failed(freighter::TRANSPORT, t0 + x::telem::SECOND).message,
        "Failed to reach the Core"
    );
}

/// @brief it should keep waiting through an open that fails again before the delay.
TEST(CoreWait, KeepsWaitingThroughAShortOpen) {
    CoreWait wait(x::telem::SECOND);
    const auto t0 = x::telem::Timestamp(x::telem::SECOND);
    ASSERT_TRUE(wait.failed(freighter::TRANSPORT, t0).empty());
    wait.opened(t0 + x::telem::MILLISECOND * 500);
    ASSERT_FALSE(wait.recovered(t0 + x::telem::MILLISECOND * 600));
    ASSERT_FALSE(
        wait.failed(freighter::TRANSPORT, t0 + x::telem::MILLISECOND * 1100).empty()
    );
}

/// @brief it should end the wait once an open lasts the delay.
TEST(CoreWait, EndsTheWaitAfterALongOpen) {
    CoreWait wait(x::telem::SECOND);
    const auto t0 = x::telem::Timestamp(x::telem::SECOND);
    ASSERT_TRUE(wait.failed(freighter::TRANSPORT, t0).empty());
    wait.opened(t0 + x::telem::SECOND);
    ASSERT_TRUE(wait.recovered(t0 + x::telem::SECOND * 2));
    ASSERT_TRUE(wait.failed(freighter::TRANSPORT, t0 + x::telem::SECOND * 3).empty());
}

/// @brief it should forget the wait on reset, as a restart does.
TEST(CoreWait, ForgetsTheWaitOnReset) {
    CoreWait wait(x::telem::SECOND);
    const auto t0 = x::telem::Timestamp(x::telem::SECOND);
    ASSERT_TRUE(wait.failed(freighter::TRANSPORT, t0).empty());
    wait.reset();
    ASSERT_TRUE(wait.failed(freighter::TRANSPORT, t0 + x::telem::SECOND * 2).empty());
}

/// @brief it should describe both warnings with the error text as one sentence.
TEST(CoreWarning, DescribesTheErrorTextAsASentence) {
    const auto license = core_warning(
        x::errors::Error(synnax::errors::LICENSE_MISSING, "no license."),
        x::telem::TimeSpan::ZERO(),
        x::telem::SECOND
    );
    ASSERT_EQ(license.description.find('['), std::string::npos);
    ASSERT_EQ(license.description.find(".."), std::string::npos);
    ASSERT_NE(license.description.find("no license."), std::string::npos);
    const auto core = core_warning(
        x::errors::Error(freighter::TRANSPORT, "connection reset"),
        x::telem::SECOND,
        x::telem::SECOND
    );
    ASSERT_EQ(core.description.find('['), std::string::npos);
    ASSERT_EQ(core.description.rfind("connection reset. ", 0), 0);
}

/// @brief it should end a license wait as soon as a request opens.
TEST(CoreWait, EndsALicenseWaitOnOpen) {
    CoreWait wait(x::telem::SECOND * 30);
    const auto t0 = x::telem::Timestamp(x::telem::SECOND);
    ASSERT_FALSE(wait.failed(synnax::errors::LICENSE_MISSING, t0).empty());
    const auto opened = t0 + x::telem::MILLISECOND;
    wait.opened(opened);
    ASSERT_TRUE(wait.recovered(opened));
}
}
