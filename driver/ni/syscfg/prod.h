// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include "x/cpp/lib/lib.h"

#include "driver/ni/syscfg/api.h"
#include "driver/ni/syscfg/nisyscfg.h"
#include "driver/ni/syscfg/nisyscfg_wide.h"

namespace driver::ni::syscfg {
class ProdAPI final : public API {
public:
    /// @brief loads the library that NI installs.
    static std::pair<std::shared_ptr<API>, x::errors::Error> load();

    /// @brief loads the library at the given path.
    /// @returns x::lib::LOAD_ERROR when the library does not load, or when it lacks a
    /// function that every scan calls.
    static std::pair<std::shared_ptr<API>, x::errors::Error>
    load(const std::string &library);

    NISYSCFGCFUNC InitializeSession(
        const char *targetName,
        const char *username,
        const char *password,
        NISysCfgLocale language,
        NISysCfgBool forcePropertyRefresh,
        unsigned int connectTimeoutMsec,
        NISysCfgEnumExpertHandle *expertEnumHandle,
        NISysCfgSessionHandle *sessionHandle
    ) override;

    NISYSCFGCFUNC CreateFilter(
        NISysCfgSessionHandle sessionHandle,
        NISysCfgFilterHandle *filterHandle
    ) override;

    NISYSCFGCDECL SetFilterProperty(
        NISysCfgFilterHandle filterHandle,
        NISysCfgFilterProperty propertyID,
        ...
    ) override;

    NISYSCFGCFUNC SetFilterPropertyV(
        NISysCfgFilterHandle filterHandle,
        NISysCfgFilterProperty propertyID,
        va_list args
    ) override;

    NISYSCFGCFUNC CloseHandle(void *syscfgHandle) override;

    NISYSCFGCFUNC FindHardware(
        NISysCfgSessionHandle sessionHandle,
        NISysCfgFilterMode filterMode,
        NISysCfgFilterHandle filterHandle,
        const char *expertNames,
        NISysCfgEnumResourceHandle *resourceEnumHandle
    ) override;

    NISYSCFGCFUNC NextResource(
        NISysCfgSessionHandle sessionHandle,
        NISysCfgEnumResourceHandle resourceEnumHandle,
        NISysCfgResourceHandle *resourceHandle
    ) override;

    NISYSCFGCFUNC NextExpertInfo(
        NISysCfgEnumExpertHandle expertEnumHandle,
        char expertName[],
        char displayName[],
        char version[]
    ) override;

    NISYSCFGCFUNC GetResourceProperty(
        NISysCfgResourceHandle resourceHandle,
        NISysCfgResourceProperty propertyID,
        void *value
    ) override;

    NISYSCFGCFUNC GetResourceIndexedProperty(
        NISysCfgResourceHandle resourceHandle,
        NISysCfgIndexedProperty propertyID,
        unsigned int index,
        void *value
    ) override;

    NISysCfgStatus GetStatusDescriptionW(
        NISysCfgSessionHandle sessionHandle,
        NISysCfgStatus status,
        wchar_t **detailedDescription
    ) override;

    NISysCfgStatus FreeDetailedStringW(wchar_t str[]) override;

private:
    using InitializeSessionPtr = decltype(&NISysCfgInitializeSession);
    using CreateFilterPtr = decltype(&NISysCfgCreateFilter);
    using SetFilterPropertyVPtr = decltype(&NISysCfgSetFilterPropertyV);
    using CloseHandlePtr = decltype(&NISysCfgCloseHandle);
    using FindHardwarePtr = decltype(&NISysCfgFindHardware);
    using NextResourcePtr = decltype(&NISysCfgNextResource);
    using NextExpertInfoPtr = decltype(&NISysCfgNextExpertInfo);
    using GetResourcePropertyPtr = decltype(&NISysCfgGetResourceProperty);
    using GetResourceIndexedPropertyPtr = decltype(&NISysCfgGetResourceIndexedProperty);
    using GetStatusDescriptionWPtr = decltype(&NISysCfgGetStatusDescriptionW);
    using FreeDetailedStringWPtr = decltype(&NISysCfgFreeDetailedStringW);

    using FunctionPointers = struct FunctionPointers {
        InitializeSessionPtr InitializeSession;
        CreateFilterPtr CreateFilter;
        SetFilterPropertyVPtr SetFilterPropertyV;
        CloseHandlePtr CloseHandle;
        FindHardwarePtr FindHardware;
        NextResourcePtr NextResource;
        NextExpertInfoPtr NextExpertInfo;
        GetResourcePropertyPtr GetResourceProperty;
        GetResourceIndexedPropertyPtr GetResourceIndexedProperty;
        GetStatusDescriptionWPtr GetStatusDescriptionW;
        FreeDetailedStringWPtr FreeDetailedStringW;
    };

    std::unique_ptr<x::lib::Shared> lib;
    FunctionPointers function_pointers{};

    ProdAPI(
        std::unique_ptr<x::lib::Shared> lib,
        const FunctionPointers &function_pointers
    );
};
}
