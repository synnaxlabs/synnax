// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gmock/gmock.h"
#include "gtest/gtest.h"

#include "x/cpp/lib/lib.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/ni/errors/errors.h"
#include "driver/ni/syscfg/prod.h"
#include "driver/ni/syscfg/sugared.h"

namespace driver::ni::syscfg {
/// @brief it should report the status code of a failure when the library lacks the
/// functions that describe it.
TEST(ProdAPITest, testReportsFailureWithoutDescriptionFunctions) {
    SugaredAPI syscfg(
        ASSERT_NIL_P(ProdAPI::load("./driver/ni/syscfg/libfake_nisyscfg.so"))
    );
    const auto
        err = syscfg.FindHardware(nullptr, NISysCfgFilterModeAll, nullptr, "", nullptr);
    ASSERT_OCCURRED_AS(err, errors::CRITICAL_HARDWARE_ERROR);
    EXPECT_THAT(err.data(), ::testing::HasSubstr(std::to_string(NISysCfg_InvalidArg)));
}

/// @brief it should refuse a library that lacks a function that every scan calls, and
/// name the function.
TEST(ProdAPITest, testRefusesLibraryWithoutRequiredFunction) {
    const auto [api, err] = ProdAPI::load("./driver/ni/syscfg/libold_nisyscfg.so");
    ASSERT_OCCURRED_AS(err, x::lib::LOAD_ERROR);
    EXPECT_THAT(err.data(), ::testing::HasSubstr("NISysCfgGetResourceIndexedProperty"));
    EXPECT_EQ(api, nullptr);
}
}
