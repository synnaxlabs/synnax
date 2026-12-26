// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/// std. lib.
#include <cstdarg>
#include <memory>
#include <string>
#include <utility>

#include "driver/errors/errors.h"
#include "driver/ni/syscfg/nisyscfg.h"
#include "driver/ni/syscfg/nisyscfg_errors.h"
#include "driver/ni/syscfg/prod.h"

#ifdef _WIN32
static const std::string LIB_NAME = "nisyscfg.dll";
#else
static const std::string LIB_NAME = "libnisyscfg.so";
#endif

namespace driver::ni::syscfg {
const auto LOAD_ERROR = errors::missing_lib(LIBRARY_INFO);

std::pair<std::shared_ptr<API>, x::errors::Error> ProdAPI::load() {
    return load(LIB_NAME);
}

std::pair<std::shared_ptr<API>, x::errors::Error>
ProdAPI::load(const std::string &library) {
    auto lib = std::make_unique<x::lib::Shared>(library);
    if (!lib->load()) return {nullptr, LOAD_ERROR};
    FunctionPointers f{};
    std::string missing;
    const auto require = [&](auto &fn, const char *name) {
        if (!x::lib::resolve(*lib, fn, name) && missing.empty()) missing = name;
    };
    require(f.InitializeSession, "NISysCfgInitializeSession");
    require(f.CreateFilter, "NISysCfgCreateFilter");
    require(f.SetFilterPropertyV, "NISysCfgSetFilterPropertyV");
    require(f.CloseHandle, "NISysCfgCloseHandle");
    require(f.FindHardware, "NISysCfgFindHardware");
    require(f.NextResource, "NISysCfgNextResource");
    require(f.NextExpertInfo, "NISysCfgNextExpertInfo");
    require(f.GetResourceProperty, "NISysCfgGetResourceProperty");
    require(f.GetResourceIndexedProperty, "NISysCfgGetResourceIndexedProperty");
    if (!missing.empty()) return {nullptr, errors::old_lib(LIBRARY_INFO, missing)};
    // These only describe a failure, so a library that lacks them still loads.
    x::lib::resolve(*lib, f.GetStatusDescriptionW, "NISysCfgGetStatusDescriptionW");
    x::lib::resolve(*lib, f.FreeDetailedStringW, "NISysCfgFreeDetailedStringW");
    return {std::shared_ptr<API>(new ProdAPI(std::move(lib), f)), x::errors::NIL};
}

ProdAPI::ProdAPI(
    std::unique_ptr<x::lib::Shared> lib,
    const FunctionPointers &function_pointers
):
    lib(std::move(lib)), function_pointers(function_pointers) {}

NISYSCFGCFUNC ProdAPI::InitializeSession(
    const char *targetName,
    const char *username,
    const char *password,
    NISysCfgLocale language,
    NISysCfgBool forcePropertyRefresh,
    unsigned int connectTimeoutMsec,
    NISysCfgEnumExpertHandle *expertEnumHandle,
    NISysCfgSessionHandle *sessionHandle
) {
    return function_pointers.InitializeSession(
        targetName,
        username,
        password,
        language,
        forcePropertyRefresh,
        connectTimeoutMsec,
        expertEnumHandle,
        sessionHandle
    );
}

NISYSCFGCFUNC ProdAPI::CreateFilter(
    NISysCfgSessionHandle sessionHandle,
    NISysCfgFilterHandle *filterHandle
) {
    return function_pointers.CreateFilter(sessionHandle, filterHandle);
}

NISYSCFGCDECL ProdAPI::SetFilterPropertyV(
    NISysCfgFilterHandle filterHandle,
    NISysCfgFilterProperty propertyID,
    va_list args
) {
    return function_pointers.SetFilterPropertyV(filterHandle, propertyID, args);
}

NISYSCFGCDECL ProdAPI::SetFilterProperty(
    NISysCfgFilterHandle filterHandle,
    NISysCfgFilterProperty propertyID,
    ...
) {
    va_list args{};
    // Note: Enum types undergo default argument promotion to int in varargs.
    // This is a known limitation of C varargs but is how the NI API is designed.
    // Suppressing the warning to maintain semantic type safety of the enum.
#ifdef __clang__
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wvarargs"
#endif
    va_start(args, propertyID);
#ifdef __clang__
#pragma clang diagnostic pop
#endif
    NISysCfgStatus status = SetFilterPropertyV(filterHandle, propertyID, args);
    va_end(args);
    return status;
}

NISYSCFGCFUNC ProdAPI::CloseHandle(void *syscfgHandle) {
    return function_pointers.CloseHandle(syscfgHandle);
}

NISYSCFGCFUNC ProdAPI::FindHardware(
    NISysCfgSessionHandle sessionHandle,
    NISysCfgFilterMode filterMode,
    NISysCfgFilterHandle filterHandle,
    const char *expertNames,
    NISysCfgEnumResourceHandle *resourceEnumHandle
) {
    return function_pointers.FindHardware(
        sessionHandle,
        filterMode,
        filterHandle,
        expertNames,
        resourceEnumHandle
    );
}

NISYSCFGCFUNC ProdAPI::NextResource(
    NISysCfgSessionHandle sessionHandle,
    NISysCfgEnumResourceHandle resourceEnumHandle,
    NISysCfgResourceHandle *resourceHandle
) {
    return function_pointers
        .NextResource(sessionHandle, resourceEnumHandle, resourceHandle);
}

NISYSCFGCFUNC ProdAPI::NextExpertInfo(
    NISysCfgEnumExpertHandle expertEnumHandle,
    char expertName[],
    char displayName[],
    char version[]
) {
    return function_pointers
        .NextExpertInfo(expertEnumHandle, expertName, displayName, version);
}

NISYSCFGCFUNC ProdAPI::GetResourceProperty(
    NISysCfgResourceHandle resourceHandle,
    NISysCfgResourceProperty propertyID,
    void *value
) {
    return function_pointers.GetResourceProperty(resourceHandle, propertyID, value);
}

NISYSCFGCFUNC ProdAPI::GetResourceIndexedProperty(
    NISysCfgResourceHandle resourceHandle,
    NISysCfgIndexedProperty propertyID,
    unsigned int index,
    void *value
) {
    return function_pointers
        .GetResourceIndexedProperty(resourceHandle, propertyID, index, value);
}

NISysCfgStatus ProdAPI::GetStatusDescriptionW(
    NISysCfgSessionHandle sessionHandle,
    NISysCfgStatus status,
    wchar_t **detailedDescription
) {
    if (function_pointers.GetStatusDescriptionW == nullptr)
        return NISysCfg_NotImplemented;
    return function_pointers
        .GetStatusDescriptionW(sessionHandle, status, detailedDescription);
}

NISYSCFGCFUNC ProdAPI::FreeDetailedStringW(wchar_t str[]) {
    if (function_pointers.FreeDetailedStringW == nullptr)
        return NISysCfg_NotImplemented;
    return function_pointers.FreeDetailedStringW(str);
}
}
