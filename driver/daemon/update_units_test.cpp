// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>

#include "gtest/gtest.h"

#include "driver/daemon/handoff.h"
#include "driver/daemon/update_units.h"

namespace driver::daemon {
/// @brief it should start the job on the file that the Driver writes.
TEST(UpdateUnitsTest, WatchesTheTrigger) {
    EXPECT_TRUE(UPDATE_PATH_UNIT.contains(
        "\nPathExists=" + RUNTIME_DIR + "/" + handoff::TRIGGER_FILE + "\n"
    ));
}

/// @brief it should keep the answer in a directory that systemd makes for the job.
TEST(UpdateUnitsTest, OwnsTheAnswer) {
    const std::string prefix = "/run/";
    ASSERT_TRUE(UPDATE_RUNTIME_DIR.starts_with(prefix));
    EXPECT_TRUE(UPDATE_SERVICE_UNIT.contains(
        "\nRuntimeDirectory=" + UPDATE_RUNTIME_DIR.substr(prefix.size()) + "\n"
    ));
}

/// @brief it should end the job before the Driver stops waiting for its answer.
TEST(UpdateUnitsTest, EndsBeforeTheDriverGivesUp) {
    EXPECT_TRUE(UPDATE_SERVICE_UNIT.contains("\nTimeoutStartSec=60\n"));
    EXPECT_GT(handoff::Timeouts{}.answer, std::chrono::seconds(60));
}
}
