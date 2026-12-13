// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>

#include "gtest/gtest.h"

#include "x/cpp/testutil/testutil.h"

#include "driver/ni/syscfg/api.h"
#include "driver/ni/syscfg/sugared.h"

namespace driver::ni::syscfg {
/// @brief Mock implementation of syscfg::API for testing.
class MockAPI : public API {
public:
    NISysCfgStatus close_handle_status = NISysCfg_OK;
    std::wstring status_description;

    NISYSCFGCFUNC InitializeSession(
        const char *,
        const char *,
        const char *,
        NISysCfgLocale,
        NISysCfgBool,
        unsigned int,
        NISysCfgEnumExpertHandle *,
        NISysCfgSessionHandle *
    ) override {
        return NISysCfg_OK;
    }

    NISYSCFGCFUNC CreateFilter(NISysCfgSessionHandle, NISysCfgFilterHandle *) override {
        return NISysCfg_OK;
    }

    NISYSCFGCDECL
    SetFilterProperty(NISysCfgFilterHandle, NISysCfgFilterProperty, ...) override {
        return NISysCfg_OK;
    }

    NISYSCFGCFUNC CloseHandle(void *) override { return close_handle_status; }

    NISYSCFGCFUNC FindHardware(
        NISysCfgSessionHandle,
        NISysCfgFilterMode,
        NISysCfgFilterHandle,
        const char *,
        NISysCfgEnumResourceHandle *
    ) override {
        return NISysCfg_OK;
    }

    NISYSCFGCFUNC NextResource(
        NISysCfgSessionHandle,
        NISysCfgEnumResourceHandle,
        NISysCfgResourceHandle *
    ) override {
        return NISysCfg_OK;
    }

    NISYSCFGCFUNC
    NextExpertInfo(NISysCfgEnumExpertHandle, char[], char[], char[]) override {
        return NISysCfg_EndOfEnum;
    }

    NISYSCFGCFUNC
    GetResourceProperty(
        NISysCfgResourceHandle,
        NISysCfgResourceProperty,
        void *
    ) override {
        return NISysCfg_OK;
    }

    NISYSCFGCFUNC GetResourceIndexedProperty(
        NISysCfgResourceHandle,
        NISysCfgIndexedProperty,
        unsigned int,
        void *
    ) override {
        return NISysCfg_OK;
    }

    NISYSCFGCFUNC
    GetStatusDescriptionW(
        NISysCfgSessionHandle,
        NISysCfgStatus,
        wchar_t **description
    ) override {
        if (this->status_description.empty()) return NISysCfg_Fail;
        *description = this->status_description.data();
        return NISysCfg_OK;
    }

    NISYSCFGCFUNC
    SetFilterPropertyV(NISysCfgFilterHandle, NISysCfgFilterProperty, va_list) override {
        return NISysCfg_OK;
    }

    NISYSCFGCFUNC FreeDetailedStringW(wchar_t[]) override { return NISysCfg_OK; }
};

/// @brief CloseHandle should return NIL when the underlying API returns OK.
TEST(SugaredAPITest, CloseHandleReturnsNilOnSuccess) {
    const auto mock = std::make_shared<MockAPI>();
    mock->close_handle_status = NISysCfg_OK;
    SugaredAPI api(mock);
    ASSERT_NIL(api.CloseHandle(nullptr));
}

/// @brief CloseHandle should return NIL when the underlying API returns EndOfEnum.
/// This is the key fix - EndOfEnum is normal when closing an exhausted enumeration.
TEST(SugaredAPITest, CloseHandleReturnsNilOnEndOfEnum) {
    const auto mock = std::make_shared<MockAPI>();
    mock->close_handle_status = NISysCfg_EndOfEnum;
    SugaredAPI api(mock);
    ASSERT_NIL(api.CloseHandle(nullptr));
}

/// @brief CloseHandle should propagate other errors normally.
TEST(SugaredAPITest, CloseHandlePropagatesOtherErrors) {
    const auto mock = std::make_shared<MockAPI>();
    mock->close_handle_status = NISysCfg_InvalidArg;
    SugaredAPI api(mock);
    const auto err = api.CloseHandle(nullptr);
    ASSERT_OCCURRED_AS(err, errors::CRITICAL_HARDWARE_ERROR);
    ASSERT_EQ(
        err.data(),
        "failed to retrieve error message for status code -2147024809"
    );
}

/// @brief it should put the status description, as UTF-8, in the data of a critical
/// hardware error, so that non-ASCII text from a localized NI System Configuration
/// stays intact.
TEST(SugaredAPITest, StatusDescriptionKeepsNonASCIICharacters) {
    const auto mock = std::make_shared<MockAPI>();
    mock->close_handle_status = NISysCfg_InvalidArg;
    mock->status_description =
        L"Ung\u00fcltiger Parameter \u30a8\u30e9\u30fc \U0001F600";
    SugaredAPI api(mock);
    const auto err = api.CloseHandle(nullptr);
    ASSERT_OCCURRED_AS(err, errors::CRITICAL_HARDWARE_ERROR);
    ASSERT_EQ(
        err.data(),
        "Ung\xc3\xbcltiger Parameter \xe3\x82\xa8\xe3\x83\xa9\xe3\x83\xbc "
        "\xf0\x9f\x98\x80"
    );
}

/// @brief it should replace an unpaired surrogate in the status description with
/// U+FFFD.
TEST(SugaredAPITest, StatusDescriptionReplacesUnpairedSurrogate) {
    const auto mock = std::make_shared<MockAPI>();
    mock->close_handle_status = NISysCfg_InvalidArg;
    mock->status_description = std::wstring{L'a', static_cast<wchar_t>(0xD800), L'b'};
    SugaredAPI api(mock);
    const auto err = api.CloseHandle(nullptr);
    ASSERT_OCCURRED_AS(err, errors::CRITICAL_HARDWARE_ERROR);
    ASSERT_EQ(
        err.data(),
        "a\xef\xbf\xbd"
        "b"
    );
}
}
