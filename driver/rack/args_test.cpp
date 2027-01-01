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
#include "x/cpp/env/env.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/rack/rack.h"

namespace driver::rack {
namespace {
const std::vector<std::string> DEFAULTS = {"http", "file", "opc"};

Config load(const std::vector<std::string> &flags, x::errors::Error &err) {
    std::vector<std::string> argv = {"program"};
    argv.insert(argv.end(), flags.begin(), flags.end());
    x::args::Parser args(argv);
    Config cfg;
    cfg.integrations = DEFAULTS;
    err = cfg.load_args(args);
    return cfg;
}
}

/// @brief it should keep the starting integrations when no integration flag is given.
TEST(ArgsTest, KeepIntegrationsWithoutFlags) {
    x::errors::Error err;
    const auto cfg = load({}, err);
    ASSERT_NIL(err);
    EXPECT_EQ(cfg.integrations, DEFAULTS);
}

/// @brief it should run only the integrations that --enable-integrations names.
TEST(ArgsTest, EnableIntegrationsRunsOnlyThose) {
    x::errors::Error err;
    const auto cfg = load({"--enable-integrations", "http,serial"}, err);
    ASSERT_NIL(err);
    EXPECT_EQ(cfg.integrations, (std::vector<std::string>{"http", "serial"}));
}

/// @brief it should reject an option that the Driver does not have, or that has one
/// dash.
TEST(ArgsTest, RejectUnknownOptions) {
    const std::vector<std::pair<std::vector<std::string>, std::string>> cases = {
        {{"-port", "9091"}, "-port: unknown option, use --port"},
        {{"-port=9091"}, "-port: unknown option, use --port"},
        {{"--prot=9091"}, "--prot: unknown option"},
    };
    for (const auto &[flags, expected]: cases) {
        x::errors::Error err;
        load(flags, err);
        ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
        EXPECT_EQ(err.data(), expected);
    }
}

/// @brief it should run each integration once when --enable-integrations repeats it.
TEST(ArgsTest, EnableIntegrationsDropsRepeats) {
    x::errors::Error err;
    const auto cfg = load({"--enable-integrations", "http,serial,http"}, err);
    ASSERT_NIL(err);
    EXPECT_EQ(cfg.integrations, (std::vector<std::string>{"http", "serial"}));
}

/// @brief it should remove the integrations that --disable-integrations names.
TEST(ArgsTest, DisableIntegrationsRemovesThose) {
    x::errors::Error err;
    const auto cfg = load({"--disable-integrations", "file,serial"}, err);
    ASSERT_NIL(err);
    EXPECT_EQ(cfg.integrations, (std::vector<std::string>{"http", "opc"}));
}

/// @brief it should fail when both integration flags are given.
TEST(ArgsTest, RejectBothIntegrationFlags) {
    x::errors::Error err;
    load({"--enable-integrations", "http", "--disable-integrations", "serial"}, err);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_NE(
        err.data().find("cannot be used with --disable-integrations"),
        std::string::npos
    );
}

/// @brief it should fail on a value of --enable-integrations that is no integration.
TEST(ArgsTest, RejectUnknownEnabledIntegration) {
    x::errors::Error err;
    load({"--enable-integrations", "http,nope"}, err);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_NE(err.data().find("\"nope\" is not an integration"), std::string::npos);
}

/// @brief it should fail on a value of --disable-integrations that is no integration.
TEST(ArgsTest, RejectUnknownDisabledIntegration) {
    x::errors::Error err;
    load({"--disable-integrations", "nope"}, err);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_NE(err.data().find("\"nope\" is not an integration"), std::string::npos);
}

/// @brief it should fail on a value of --enable-integrations that this build does
/// not run.
TEST(ArgsTest, RejectUnbuiltEnabledIntegration) {
    x::errors::Error err;
    load({"--enable-integrations", "http,kafka"}, err);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_NE(
        err.data().find("this Driver does not support the \"kafka\" integration"),
        std::string::npos
    );
    EXPECT_NE(err.data().find("Supported: opc, arc,"), std::string::npos);
}

/// @brief it should fail on a value of --disable-integrations that this build does
/// not run.
TEST(ArgsTest, RejectUnbuiltDisabledIntegration) {
    x::errors::Error err;
    load({"--disable-integrations", "kafka"}, err);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_NE(
        err.data().find("this Driver does not support the \"kafka\" integration"),
        std::string::npos
    );
}

/// @brief it should wait for the Core for three hours before its first run by default.
TEST(ArgsTest, StartupTimeoutDefault) {
    EXPECT_EQ(Config{}.retry.startup_timeout, 3 * x::telem::HOUR);
}

/// @brief it should read the startup timeout in seconds from --startup-timeout.
TEST(ArgsTest, StartupTimeoutFlag) {
    x::errors::Error err;
    const auto cfg = load({"--startup-timeout", "90"}, err);
    ASSERT_NIL(err);
    EXPECT_EQ(cfg.retry.startup_timeout, 90 * x::telem::SECOND);
}

/// @brief it should reject a negative startup timeout.
TEST(ArgsTest, RejectNegativeStartupTimeout) {
    x::errors::Error err;
    load({"--startup-timeout", "-1"}, err);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
}

/// @brief it should reject a startup timeout that is not a number.
TEST(ArgsTest, RejectNaNStartupTimeout) {
    x::errors::Error err;
    load({"--startup-timeout", "nan"}, err);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
}

/// @brief it should reject a startup timeout too long to hold in nanoseconds.
TEST(ArgsTest, RejectOverflowingStartupTimeout) {
    x::errors::Error err;
    load({"--startup-timeout", "1e10"}, err);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
}

/// @brief it should reject a negative or NaN Arc calculation reload delay.
TEST(ArgsTest, RejectInvalidCalculationReloadDelay) {
    for (const auto &delay: {"-1", "nan", "1e10"}) {
        x::errors::Error err;
        load({"--calculation-reload-delay", delay}, err);
        ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    }
}

/// @brief it should read the Arc calculation reload delay from its flag.
TEST(ArgsTest, CalculationReloadDelay) {
    x::errors::Error err;
    const auto cfg = load({"--calculation-reload-delay", "0.25"}, err);
    ASSERT_NIL(err);
    EXPECT_EQ(cfg.arc.calculation_reload_delay, 250 * x::telem::MILLISECOND);
}

/// @brief it should read a zero startup timeout from SYNNAX_DRIVER_STARTUP_TIMEOUT.
TEST(ArgsTest, StartupTimeoutEnv) {
    x::env::set("SYNNAX_DRIVER_STARTUP_TIMEOUT", "0");
    Config cfg;
    const auto err = cfg.load_env();
    x::env::unset("SYNNAX_DRIVER_STARTUP_TIMEOUT");
    ASSERT_NIL(err);
    EXPECT_EQ(cfg.retry.startup_timeout, x::telem::TimeSpan::ZERO());
}

/// @brief it should read duration settings with units from the environment.
TEST(ArgsTest, DurationsWithUnitsEnv) {
    x::env::set("SYNNAX_DRIVER_STARTUP_TIMEOUT", "3h");
    x::env::set("SYNNAX_DRIVER_CORE_WARNING_DELAY", "1m");
    x::env::set("SYNNAX_DRIVER_CALCULATION_RELOAD_DELAY", "250ms");
    Config cfg;
    const auto err = cfg.load_env();
    x::env::unset("SYNNAX_DRIVER_STARTUP_TIMEOUT");
    x::env::unset("SYNNAX_DRIVER_CORE_WARNING_DELAY");
    x::env::unset("SYNNAX_DRIVER_CALCULATION_RELOAD_DELAY");
    ASSERT_NIL(err);
    EXPECT_EQ(cfg.retry.startup_timeout, 3 * x::telem::HOUR);
    EXPECT_EQ(cfg.manager.core_warning_delay, x::telem::MINUTE);
    EXPECT_EQ(cfg.arc.calculation_reload_delay, 250 * x::telem::MILLISECOND);
}

/// @brief it should read the Core warning delay from --core-warning-delay.
TEST(ArgsTest, CoreWarningDelayFlag) {
    x::errors::Error err;
    const auto cfg = load({"--core-warning-delay", "5"}, err);
    ASSERT_NIL(err);
    EXPECT_EQ(cfg.manager.core_warning_delay, x::telem::SECOND * 5);
}

/// @brief it should read the Core warning delay from SYNNAX_DRIVER_CORE_WARNING_DELAY.
TEST(ArgsTest, CoreWarningDelayEnv) {
    x::env::set("SYNNAX_DRIVER_CORE_WARNING_DELAY", "7");
    Config cfg;
    const auto err = cfg.load_env();
    x::env::unset("SYNNAX_DRIVER_CORE_WARNING_DELAY");
    ASSERT_NIL(err);
    EXPECT_EQ(cfg.manager.core_warning_delay, x::telem::SECOND * 7);
}

/// @brief it should reject a Core warning delay of zero, over an hour, or not finite.
TEST(ArgsTest, RejectOutOfRangeCoreWarningDelay) {
    for (const auto *delay: {"0", "-1", "3601", "1e300", "nan", "inf", "1e-12"}) {
        x::errors::Error err;
        load({"--core-warning-delay", delay}, err);
        ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    }
}

/// @brief it should read the API key renewal settings.
TEST(ArgsTest, ReadsKeyRenewal) {
    x::errors::Error err;
    const auto cfg = load(
        {"--renew-lead",
         "0.5",
         "--renew-retry-base-interval",
         "2",
         "--renew-retry-max-interval",
         "30s"},
        err
    );
    ASSERT_NIL(err);
    EXPECT_EQ(cfg.key_renewal.renew_lead, 0.5);
    EXPECT_EQ(cfg.key_renewal.retry_base_interval, 2 * x::telem::SECOND);
    EXPECT_EQ(cfg.key_renewal.retry_max_interval, 30 * x::telem::SECOND);
}

/// @brief it should reject API key renewal settings that cannot work.
TEST(ArgsTest, RejectsBadKeyRenewal) {
    for (const auto &flags: std::vector<std::vector<std::string>>{
             {"--renew-lead", "1"},
             {"--renew-lead", "0"},
             {"--renew-lead", "nan"},
             {"--renew-lead", "-0.1"},
             {"--renew-lead", "1.5"},
             {"--renew-retry-base-interval", "0"},
             {"--renew-retry-base-interval", "60", "--renew-retry-max-interval", "30"},
             {"--renew-retry-base-interval", "1m", "--renew-retry-max-interval", "30s"},
             {"--renew-retry-base-interval", "soon"},
         }) {
        x::errors::Error err;
        load(flags, err);
        ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    }
}
}
