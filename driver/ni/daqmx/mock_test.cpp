// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "x/cpp/testutil/testutil.h"

#include "driver/ni/daqmx/mock.h"
#include "driver/ni/daqmx/sugared.h"

namespace driver::ni::daqmx {
TEST(MockAPI, RecordsCallsThroughSugaredAPI) {
    auto mock = std::make_shared<MockAPI>();
    SugaredAPI dmx(mock);
    ASSERT_NIL(dmx.CreateAOVoltageChan(
        nullptr,
        "Dev1/ao0",
        "ao_0",
        -10.0,
        5.0,
        DAQmx_Val_Volts,
        nullptr
    ));
    const auto calls = mock->calls_to("CreateAOVoltageChan");
    ASSERT_EQ(calls.size(), 1);
    EXPECT_EQ(calls[0]["args"]["physicalChannel"], "Dev1/ao0");
    EXPECT_EQ(calls[0]["args"]["maxVal"], 5.0);
}
}
