// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdarg>
#include <cstring>

namespace {
/// @brief NISysCfg_EndOfEnum.
constexpr int END_OF_ENUM = 1;
/// @brief NISysCfg_InvalidArg.
constexpr int INVALID_ARG = static_cast<int>(0x80070057);

/// @brief an enumeration of one item.
struct Enumeration {
    bool done = false;

    int next() {
        if (this->done) return END_OF_ENUM;
        this->done = true;
        return 0;
    }
};

// NOLINTBEGIN(cppcoreguidelines-avoid-non-const-global-variables): the library is a C
// library, so its handles point at global state.
int handle = 0;
Enumeration experts;
Enumeration resources;
// NOLINTEND(cppcoreguidelines-avoid-non-const-global-variables)
}

#pragma GCC visibility push(default)
extern "C" {
int NISysCfgInitializeSession(
    const char *,
    const char *,
    const char *,
    int,
    int,
    unsigned int,
    void **expert_enum,
    void **session
) {
    experts = {};
    *expert_enum = &experts;
    *session = &handle;
    return 0;
}

int NISysCfgCreateFilter(void *, void **filter) {
    *filter = &handle;
    return 0;
}

/// Accepts only the value 1, NISysCfgBoolTrue.
// NOLINTNEXTLINE(readability-non-const-parameter): va_arg changes the list.
int NISysCfgSetFilterPropertyV(void *, int, va_list args) {
    return va_arg(args, int) == 1 ? 0 : INVALID_ARG;
}

int NISysCfgCloseHandle(void *closed) {
    return closed == nullptr ? INVALID_ARG : 0;
}

int NISysCfgFindHardware(void *, int, void *filter, const char *, void **found) {
    if (filter == nullptr) return INVALID_ARG;
    resources = {};
    *found = &resources;
    return 0;
}

int NISysCfgNextResource(void *, void *found, void **resource) {
    *resource = &handle;
    return static_cast<Enumeration *>(found)->next();
}

int NISysCfgNextExpertInfo(void *expert_enum, char *name, char *, char *) {
    std::strcpy(name, "daqmx");
    return static_cast<Enumeration *>(expert_enum)->next();
}

/// Gives the property ID as the value.
int NISysCfgGetResourceProperty(void *, const int property, void *value) {
    *static_cast<int *>(value) = property;
    return 0;
}

#ifndef OLD_LIBRARY
/// Gives the sum of the property ID and the index as the value.
int NISysCfgGetResourceIndexedProperty(
    void *,
    const int property,
    const unsigned int index,
    void *value
) {
    *static_cast<int *>(value) = property + static_cast<int>(index);
    return 0;
}
#endif
}
#pragma GCC visibility pop
