// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/args/args.h"
#include "x/cpp/caseconv/caseconv.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/task/task.h"

namespace driver::task {
const std::vector<std::string> DURATIONS = {
    "op_timeout",
    "poll_interval",
    "shutdown_timeout",
};

const std::vector<std::pair<std::string, x::telem::TimeSpan>> FLAG_CASES = {
    {"500ms", 500 * x::telem::MILLISECOND},
    {"12", 12 * x::telem::SECOND},
};

x::telem::TimeSpan get(const ManagerConfig &cfg, const std::string &name) {
    if (name == "op_timeout") return cfg.op_timeout;
    if (name == "poll_interval") return cfg.poll_interval;
    return cfg.shutdown_timeout;
}

/// @brief it should read each duration setting as a duration string.
TEST(ManagerConfigTest, DurationString) {
    for (const auto &name: DURATIONS) {
        ManagerConfig cfg;
        x::json::Parser p(x::json::json{{name, "1m30s"}});
        cfg.override(p);
        ASSERT_FALSE(p.error()) << name;
        ASSERT_EQ(get(cfg, name), 90 * x::telem::SECOND) << name;
    }
}

/// @brief it should read a number in each duration setting as seconds.
TEST(ManagerConfigTest, LegacyNumber) {
    for (const auto &name: DURATIONS) {
        ManagerConfig cfg;
        x::json::Parser p(x::json::json{{name, 2.5}});
        cfg.override(p);
        ASSERT_FALSE(p.error()) << name;
        ASSERT_EQ(get(cfg, name), 2500 * x::telem::MILLISECOND) << name;
    }
}

/// @brief it should read each duration flag as a duration or a number of seconds.
TEST(ManagerConfigTest, Flags) {
    for (const auto &name: DURATIONS) {
        const auto flag = "--" + x::caseconv::snake_to_kebab(name);
        for (const auto &[value, want]: FLAG_CASES) {
            ManagerConfig cfg;
            x::args::Parser p(std::vector<std::string>{"prog", flag, value});
            cfg.override(p);
            ASSERT_FALSE(p.error()) << flag << " " << value;
            ASSERT_EQ(get(cfg, name), want) << flag << " " << value;
        }
    }
}

/// @brief it should refuse a malformed duration with the name of the setting.
TEST(ManagerConfigTest, RefuseBadString) {
    for (const auto &name: DURATIONS) {
        ManagerConfig cfg;
        x::json::Parser p(x::json::json{{name, "10 parsecs"}});
        cfg.override(p);
        ASSERT_TRUE(p.error().matches(x::errors::VALIDATION)) << name;
        ASSERT_NE(p.error().data().find(name), std::string::npos) << name;
        ASSERT_EQ(get(cfg, name), get(ManagerConfig(), name)) << name;
    }
}
}
