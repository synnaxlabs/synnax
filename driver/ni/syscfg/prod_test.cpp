// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// cspell:words libfake libold

#include <array>
#include <string>

#include "gmock/gmock.h"
#include "gtest/gtest.h"

#include "x/cpp/lib/lib.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/ni/errors/errors.h"
#include "driver/ni/syscfg/prod.h"
#include "driver/ni/syscfg/sugared.h"

namespace driver::ni::syscfg {
const std::string FAKE_LIBRARY = "./driver/ni/syscfg/libfake_nisyscfg.so";

/// @brief it should search for hardware with a library that lacks the functions that
/// describe a failure.
TEST(ProdAPITest, testFindsHardware) {
    SugaredAPI syscfg(ASSERT_NIL_P(ProdAPI::load(FAKE_LIBRARY)));
    NISysCfgEnumExpertHandle experts = nullptr;
    NISysCfgSessionHandle session = nullptr;
    ASSERT_NIL(syscfg.InitializeSession(
        nullptr,
        nullptr,
        nullptr,
        NISysCfgLocaleDefault,
        NISysCfgBoolFalse,
        1000,
        &experts,
        &session
    ));
    std::array<char, NISYSCFG_SIMPLE_STRING_LENGTH> name = {};
    std::array<char, NISYSCFG_SIMPLE_STRING_LENGTH> display_name = {};
    std::array<char, NISYSCFG_SIMPLE_STRING_LENGTH> version = {};
    const auto next_expert = [&] {
        return syscfg
            .NextExpertInfo(experts, name.data(), display_name.data(), version.data());
    };
    ASSERT_NIL(next_expert());
    EXPECT_STREQ(name.data(), "daqmx");
    ASSERT_OCCURRED_AS(next_expert(), errors::END_OF_ENUM);

    NISysCfgFilterHandle filter = nullptr;
    ASSERT_NIL(syscfg.CreateFilter(session, &filter));
    ASSERT_NIL(syscfg.SetFilterProperty(
        filter,
        NISysCfgFilterPropertyIsDevice,
        NISysCfgBoolTrue
    ));
    NISysCfgEnumResourceHandle resources = nullptr;
    ASSERT_NIL(
        syscfg.FindHardware(session, NISysCfgFilterModeAll, filter, "daqmx", &resources)
    );
    NISysCfgResourceHandle resource = nullptr;
    ASSERT_NIL(syscfg.NextResource(session, resources, &resource));
    int value = 0;
    ASSERT_NIL(
        syscfg.GetResourceProperty(resource, NISysCfgResourcePropertyIsDevice, &value)
    );
    EXPECT_EQ(value, static_cast<int>(NISysCfgResourcePropertyIsDevice));
    ASSERT_NIL(syscfg.GetResourceIndexedProperty(
        resource,
        NISysCfgIndexedPropertyExpertName,
        2,
        &value
    ));
    EXPECT_EQ(value, static_cast<int>(NISysCfgIndexedPropertyExpertName) + 2);
    ASSERT_OCCURRED_AS(
        syscfg.NextResource(session, resources, &resource),
        errors::END_OF_ENUM
    );
    ASSERT_NIL(syscfg.CloseHandle(session));
}

/// @brief it should return an error from the functions that describe a failure when the
/// library lacks them.
TEST(ProdAPITest, testMissingDescriptionFunctionsReturnError) {
    const auto api = ASSERT_NIL_P(ProdAPI::load(FAKE_LIBRARY));
    wchar_t *description = nullptr;
    EXPECT_EQ(
        api->GetStatusDescriptionW(nullptr, NISysCfg_InvalidArg, &description),
        NISysCfg_NotImplemented
    );
    EXPECT_EQ(api->FreeDetailedStringW(description), NISysCfg_NotImplemented);
}

/// @brief it should report the status code of a failure when the library lacks the
/// functions that describe it.
TEST(ProdAPITest, testReportsFailureWithoutDescriptionFunctions) {
    SugaredAPI syscfg(ASSERT_NIL_P(ProdAPI::load(FAKE_LIBRARY)));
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
