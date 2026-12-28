// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// cspell:words libfake libold

#include <string>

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

/// @brief it should refuse a library that lacks a function that every task calls, and
/// name the function.
TEST(ProdAPITest, testRefusesLibraryWithoutRequiredFunction) {
    const auto [api, err] = ProdAPI::load("./driver/ni/daqmx/libold_nidaqmx.so");
    ASSERT_OCCURRED_AS(err, x::lib::LOAD_ERROR);
    EXPECT_THAT(err.data(), ::testing::HasSubstr("DAQmxTaskControl"));
    EXPECT_EQ(api, nullptr);
}
}
