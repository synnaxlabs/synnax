// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <filesystem>
#include <fstream>
#include <string>
#include <vector>

#include "gmock/gmock.h"
#include "gtest/gtest.h"

#include "x/cpp/env/env.h"
#include "x/cpp/process/process.h"
#include "x/cpp/testutil/testutil.h"

namespace driver::cmd {
namespace {
/// @brief runs the Driver itself, because FIPS mode changes a whole process and its
/// setup runs the Driver again. The Driver has no login, so it stops after it chose its
/// cryptography.
class FIPSModeTest : public testing::Test {
protected:
    std::filesystem::path dir;

    void SetUp() override {
        const auto *info = testing::UnitTest::GetInstance()->current_test_info();
        this->dir = std::filesystem::path(testing::TempDir()) / "fips_mode" /
                    info->name();
        std::filesystem::remove_all(this->dir);
        std::filesystem::create_directories(this->dir);
    }

    [[nodiscard]] x::process::Result
    start(const std::vector<std::string> &options, const std::string &env = "") const {
        std::vector<std::string> args = {
            "start",
            "--standalone",
            "--disable-stdin-stop",
            "--no-color",
            "--state-file",
            (this->dir / "state.json").string(),
        };
        args.insert(args.end(), options.begin(), options.end());
        const auto program = std::filesystem::absolute(
            x::env::load<std::string>("DRIVER_PROGRAM", "")
        );
        x::process::Config cfg{.program = program, .args = args};
        if (!env.empty()) cfg.env["SYNNAX_DRIVER_FIPS"] = env;
        auto [result, err] = x::process::run(cfg);
        EXPECT_NIL(err);
        return result;
    }

    /// @returns the fipsmodule.cnf of the module that the Driver set up, or an empty
    /// path.
    [[nodiscard]] std::filesystem::path module_config() const {
        for (const auto &entry:
             std::filesystem::recursive_directory_iterator(this->dir))
            if (entry.path().filename() == "fipsmodule.cnf") return entry.path();
        return {};
    }
};

const std::string ON = "FIPS mode is on, set by ";
const std::string NO_LOGIN = "No credentials were given";
}

/// @brief it should set up and load the module in the state directory, and then go on.
TEST_F(FIPSModeTest, Flag) {
    const auto result = this->start({"--fips"});
    EXPECT_THAT(result.output, testing::HasSubstr(ON + "--fips"));
    EXPECT_THAT(result.output, testing::HasSubstr("OpenSSL FIPS Provider 3.5.9"));
    EXPECT_THAT(result.output, testing::HasSubstr(NO_LOGIN));
    EXPECT_FALSE(this->module_config().empty());
}

/// @brief it should read the mode from the environment, which --fips overrides.
TEST_F(FIPSModeTest, Environment) {
    EXPECT_THAT(
        this->start({}, "true").output,
        testing::HasSubstr(ON + "SYNNAX_DRIVER_FIPS")
    );
    EXPECT_THAT(
        this->start({"--fips=false"}, "true").output,
        testing::Not(testing::HasSubstr(ON))
    );
}

/// @brief it should run in the normal mode and unpack no module without the option.
TEST_F(FIPSModeTest, NormalMode) {
    const auto result = this->start({});
    EXPECT_THAT(result.output, testing::Not(testing::HasSubstr(ON)));
    EXPECT_THAT(result.output, testing::HasSubstr(NO_LOGIN));
    EXPECT_TRUE(this->module_config().empty());
}

/// @brief it should refuse to start, and say why, when the module fails its self-test.
TEST_F(FIPSModeTest, RefusesFailedSelfTest) {
    static_cast<void>(this->start({"--fips"}));
    std::ofstream(this->module_config(), std::ios::app)
        << "\n[fips_sect]\nmodule-mac = 00:11\n";
    const auto result = this->start({"--fips"});
    EXPECT_EQ(result.code, 1);
    EXPECT_THAT(
        result.output,
        testing::HasSubstr("cannot run in FIPS mode, which --fips turned on")
    );
    EXPECT_THAT(result.output, testing::Not(testing::HasSubstr(NO_LOGIN)));
}

/// @brief it should refuse to start on a value that is not a boolean.
TEST_F(FIPSModeTest, RefusesInvalidValue) {
    for (const auto &result:
         {this->start({"--fips=maybe"}), this->start({}, "maybe")}) {
        EXPECT_EQ(result.code, 1);
        EXPECT_THAT(result.output, testing::Not(testing::HasSubstr(NO_LOGIN)));
    }
}
}
