// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// cspell:words libfake libold libunreadable

#include <string>

#include "absl/log/scoped_mock_log.h"
#include "gmock/gmock.h"
#include "gtest/gtest.h"

#include "x/cpp/lib/lib.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/ni/daqmx/prod.h"
#include "driver/ni/daqmx/sugared.h"

namespace driver::ni::daqmx {
const std::string FAKE_LIBRARY = "./driver/ni/daqmx/libfake_nidaqmx.so";

/// @brief it should load a library that lacks only functions that some tasks call.
TEST(ProdAPITest, testLoadsLibraryWithoutOptionalFunctions) {
    SugaredAPI dmx(ASSERT_NIL_P(ProdAPI::load(FAKE_LIBRARY)));
    TaskHandle task = nullptr;
    ASSERT_NIL(dmx.CreateTask("", &task));
    ASSERT_NIL(dmx.TaskControl(task, DAQmx_Val_Task_Verify));
    ASSERT_NIL(dmx.StartTask(task));
    ASSERT_NIL(dmx.StopTask(task));
    ASSERT_NIL(dmx.ClearTask(task));
}

/// @brief it should return the code and the text that the library gives for a failure.
TEST(ProdAPITest, testReturnsLibraryError) {
    SugaredAPI dmx(ASSERT_NIL_P(ProdAPI::load(FAKE_LIBRARY)));
    const auto err = dmx.StartTask(nullptr);
    ASSERT_OCCURRED_AS(err, CRITICAL_ERROR.sub("200088"));
    EXPECT_EQ(err.data(), "Task specified is invalid.");
}

/// @brief it should reach the library through each function that times, reads, and
/// writes, and return its error.
TEST(ProdAPITest, testCallsTimingReadAndWriteFunctions) {
    SugaredAPI dmx(ASSERT_NIL_P(ProdAPI::load(FAKE_LIBRARY)));
    const auto expect_invalid = [](const x::errors::Error &err) {
        ASSERT_OCCURRED_AS(err, CRITICAL_ERROR.sub("200088"));
    };
    TaskHandle task = nullptr;
    uInt32 state = 0;
    uInt64 acquired = 0;
    float64 analog = 0;
    uInt8 digital = 0;
    int32 count = 0;
    int32 bytes = 0;
    bool32 late = 0;
    expect_invalid(
        dmx.CfgSampClkTiming(task, "", 10, DAQmx_Val_Rising, DAQmx_Val_ContSamps, 1)
    );
    expect_invalid(dmx.GetTaskAttributeUInt32(task, DAQmx_Task_NumChans, &state));
    expect_invalid(dmx.GetTimingAttributeDouble(task, DAQmx_SampClk_MaxRate, &analog));
    expect_invalid(dmx.GetReadTotalSampPerChanAcquired(task, &acquired));
    expect_invalid(dmx.SetReadAttributeBool(task, DAQmx_Read_AutoStart, 1));
    expect_invalid(dmx.SetReadOverWrite(task, DAQmx_Val_OverwriteUnreadSamps));
    expect_invalid(dmx.WaitForNextSampleClock(task, 1, &late));
    expect_invalid(dmx.ReadAnalogF64(
        task,
        1,
        1,
        DAQmx_Val_GroupByChannel,
        &analog,
        1,
        &count,
        nullptr
    ));
    expect_invalid(dmx.ReadCounterF64(task, 1, 1, &analog, 1, &count, nullptr));
    expect_invalid(dmx.ReadDigitalLines(
        task,
        1,
        1,
        DAQmx_Val_GroupByChannel,
        &digital,
        1,
        &count,
        &bytes,
        nullptr
    ));
    expect_invalid(dmx.WriteAnalogF64(
        task,
        1,
        0,
        1,
        DAQmx_Val_GroupByChannel,
        &analog,
        &count,
        nullptr
    ));
    expect_invalid(dmx.WriteDigitalLines(
        task,
        1,
        0,
        1,
        DAQmx_Val_GroupByChannel,
        &digital,
        &count,
        nullptr
    ));
}

/// @brief it should return an error from a function that the library lacks.
TEST(ProdAPITest, testMissingFunctionReturnsError) {
    SugaredAPI dmx(ASSERT_NIL_P(ProdAPI::load(FAKE_LIBRARY)));
    const auto err = dmx.CreateLinScale("scale", 2, 1, DAQmx_Val_Volts, "Pascals");
    ASSERT_OCCURRED_AS(err, FUNCTION_NOT_IN_LIBRARY);
    EXPECT_THAT(err.data(), ::testing::HasSubstr("Install a newer version"));
}

/// @brief it should return an error from a variadic function that the library lacks.
TEST(ProdAPITest, testMissingVariadicFunctionReturnsError) {
    SugaredAPI dmx(ASSERT_NIL_P(ProdAPI::load(FAKE_LIBRARY)));
    ASSERT_OCCURRED_AS_P(
        dmx.GetDeviceAttributeString("Dev1", DAQmx_Dev_ProductType),
        FUNCTION_NOT_IN_LIBRARY
    );
}

/// @brief it should log one warning that names each function that the library lacks and
/// the Driver uses, once, and none that the Driver does not use.
TEST(ProdAPITest, testWarnsAboutMissingUsedFunctions) {
    absl::ScopedMockLog log(absl::MockLogDefault::kIgnoreUnexpected);
    std::string warning;
    EXPECT_CALL(log, Log(absl::LogSeverity::kWarning, ::testing::_, ::testing::_))
        .WillOnce(::testing::SaveArg<2>(&warning));
    log.StartCapturingLogs();
    ASSERT_NIL_P(ProdAPI::load(FAKE_LIBRARY));
    log.StopCapturingLogs();
    EXPECT_THAT(warning, ::testing::HasSubstr("DAQmxCreateAIAccelChargeChan"));
    EXPECT_THAT(warning, ::testing::HasSubstr("Install a newer version"));
    EXPECT_THAT(
        warning,
        ::testing::Not(::testing::HasSubstr("DAQmxSetRuntimeEnvironment"))
    );
    const std::string repeated = "DAQmxGetDeviceAttribute";
    const auto first = warning.find(repeated);
    ASSERT_NE(first, std::string::npos);
    EXPECT_EQ(warning.find(repeated, first + 1), std::string::npos);
}

/// @brief it should refuse a library that lacks a function that every task calls, and
/// name the function.
TEST(ProdAPITest, testRefusesLibraryWithoutRequiredFunction) {
    const auto [api, err] = ProdAPI::load("./driver/ni/daqmx/libold_nidaqmx.so");
    ASSERT_OCCURRED_AS(err, x::lib::LOAD_ERROR);
    EXPECT_THAT(err.data(), ::testing::HasSubstr("DAQmxTaskControl"));
    EXPECT_EQ(api, nullptr);
}

/// @brief it should refuse a library that lacks a read function, though a task would
/// call it only after it starts.
TEST(ProdAPITest, testRefusesLibraryWithoutReadFunction) {
    const auto [api, err] = ProdAPI::load("./driver/ni/daqmx/libunreadable_nidaqmx.so");
    ASSERT_OCCURRED_AS(err, x::lib::LOAD_ERROR);
    EXPECT_THAT(err.data(), ::testing::HasSubstr("DAQmxReadAnalogF64"));
    EXPECT_EQ(api, nullptr);
}
}
