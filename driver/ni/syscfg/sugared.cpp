// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>

#include "driver/ni/errors/errors.h"
#include "driver/ni/syscfg/sugared.h"

namespace driver::ni::syscfg {
namespace {
void append_utf8(std::string &out, const char32_t cp) {
    if (cp < 0x80) {
        out += static_cast<char>(cp);
    } else if (cp < 0x800) {
        out += static_cast<char>(0xC0 | (cp >> 6));
        out += static_cast<char>(0x80 | (cp & 0x3F));
    } else if (cp < 0x10000) {
        out += static_cast<char>(0xE0 | (cp >> 12));
        out += static_cast<char>(0x80 | ((cp >> 6) & 0x3F));
        out += static_cast<char>(0x80 | (cp & 0x3F));
    } else {
        out += static_cast<char>(0xF0 | (cp >> 18));
        out += static_cast<char>(0x80 | ((cp >> 12) & 0x3F));
        out += static_cast<char>(0x80 | ((cp >> 6) & 0x3F));
        out += static_cast<char>(0x80 | (cp & 0x3F));
    }
}

/// @brief converts a wide string to UTF-8. wchar_t is UTF-16 on Windows and UTF-32
/// on Linux. An unpaired surrogate or a value past U+10FFFF becomes U+FFFD.
std::string to_utf8(const std::wstring &wide) {
    std::string out;
    out.reserve(wide.size());
    for (std::size_t i = 0; i < wide.size(); i++) {
        auto cp = static_cast<char32_t>(wide[i]);
        if constexpr (sizeof(wchar_t) == 2) cp &= 0xFFFF;
        if (cp >= 0xD800 && cp <= 0xDBFF && i + 1 < wide.size()) {
            const auto low = static_cast<char32_t>(wide[i + 1]) & 0xFFFF;
            if (low >= 0xDC00 && low <= 0xDFFF) {
                cp = 0x10000 + ((cp - 0xD800) << 10) + (low - 0xDC00);
                i++;
            }
        }
        if ((cp >= 0xD800 && cp <= 0xDFFF) || cp > 0x10FFFF) cp = 0xFFFD;
        append_utf8(out, cp);
    }
    return out;
}
}

x::errors::Error SugaredAPI::process_error(const NISysCfgStatus status) const {
    wchar_t *error_buf = nullptr;
    if (status == NISysCfg_OK) return x::errors::NIL;
    if (status == NISysCfg_EndOfEnum) return errors::END_OF_ENUM;
    const auto desc_status = this->syscfg
                                 ->GetStatusDescriptionW(nullptr, status, &error_buf);
    if (desc_status != NISysCfg_OK || error_buf == nullptr)
        return x::errors::Error(
            errors::CRITICAL_HARDWARE_ERROR,
            "failed to retrieve error message for status code " + std::to_string(status)
        );
    const auto str = std::wstring(error_buf);
    this->syscfg->FreeDetailedStringW(error_buf);
    return x::errors::Error(errors::CRITICAL_HARDWARE_ERROR, to_utf8(str));
}

x::errors::Error SugaredAPI::InitializeSession(
    const char *targetName,
    const char *username,
    const char *password,
    NISysCfgLocale language,
    NISysCfgBool forcePropertyRefresh,
    unsigned int connectTimeoutMsec,
    NISysCfgEnumExpertHandle *expertEnumHandle,
    NISysCfgSessionHandle *sessionHandle
) {
    auto status = syscfg->InitializeSession(
        targetName,
        username,
        password,
        language,
        forcePropertyRefresh,
        connectTimeoutMsec,
        expertEnumHandle,
        sessionHandle
    );
    return process_error(status);
}

x::errors::Error SugaredAPI::CreateFilter(
    NISysCfgSessionHandle sessionHandle,
    NISysCfgFilterHandle *filterHandle
) {
    auto status = syscfg->CreateFilter(sessionHandle, filterHandle);
    return process_error(status);
}

x::errors::Error SugaredAPI::SetFilterProperty(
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
    auto status = syscfg->SetFilterPropertyV(filterHandle, propertyID, args);
    va_end(args);
    return process_error(status);
}

x::errors::Error SugaredAPI::CloseHandle(void *syscfgHandle) {
    auto status = syscfg->CloseHandle(syscfgHandle);
    // END_OF_ENUM is expected when closing an exhausted enumeration handle
    if (status == NISysCfg_EndOfEnum) return x::errors::NIL;
    return process_error(status);
}

x::errors::Error SugaredAPI::FindHardware(
    NISysCfgSessionHandle sessionHandle,
    NISysCfgFilterMode filterMode,
    NISysCfgFilterHandle filterHandle,
    const char *expertNames,
    NISysCfgEnumResourceHandle *resourceEnumHandle
) {
    auto status = syscfg->FindHardware(
        sessionHandle,
        filterMode,
        filterHandle,
        expertNames,
        resourceEnumHandle
    );
    return process_error(status);
}

x::errors::Error SugaredAPI::NextResource(
    NISysCfgSessionHandle sessionHandle,
    NISysCfgEnumResourceHandle resourceEnumHandle,
    NISysCfgResourceHandle *resourceHandle
) {
    auto status = syscfg
                      ->NextResource(sessionHandle, resourceEnumHandle, resourceHandle);
    return process_error(status);
}

x::errors::Error SugaredAPI::NextExpertInfo(
    NISysCfgEnumExpertHandle expertEnumHandle,
    char expertName[],
    char displayName[],
    char version[]
) {
    return process_error(
        syscfg->NextExpertInfo(expertEnumHandle, expertName, displayName, version)
    );
}

x::errors::Error SugaredAPI::GetResourceProperty(
    NISysCfgResourceHandle resourceHandle,
    NISysCfgResourceProperty propertyID,
    void *value
) {
    auto status = syscfg->GetResourceProperty(resourceHandle, propertyID, value);
    return process_error(status);
}

x::errors::Error SugaredAPI::GetResourceIndexedProperty(
    NISysCfgResourceHandle resourceHandle,
    NISysCfgIndexedProperty propertyID,
    unsigned int index,
    void *value
) {
    auto status = syscfg->GetResourceIndexedProperty(
        resourceHandle,
        propertyID,
        index,
        value
    );
    return process_error(status);
}
}
