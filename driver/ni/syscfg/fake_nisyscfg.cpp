// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdarg>

/// @brief NISysCfg_InvalidArg, which every search for hardware returns.
constexpr int INVALID_ARG = static_cast<int>(0x80070057);

#pragma GCC visibility push(default)
extern "C" {
int NISysCfgInitializeSession(
    const char *,
    const char *,
    const char *,
    int,
    int,
    unsigned int,
    void **,
    void **
) {
    return 0;
}

int NISysCfgCreateFilter(void *, void **) {
    return 0;
}

int NISysCfgSetFilterPropertyV(void *, int, va_list) {
    return 0;
}

int NISysCfgCloseHandle(void *) {
    return 0;
}

int NISysCfgFindHardware(void *, int, void *, const char *, void **) {
    return INVALID_ARG;
}

int NISysCfgNextResource(void *, void *, void **) {
    return 0;
}

int NISysCfgNextExpertInfo(void *, char *, char *, char *) {
    return 0;
}

int NISysCfgGetResourceProperty(void *, int, void *) {
    return 0;
}

#ifndef OLD_LIBRARY
int NISysCfgGetResourceIndexedProperty(void *, int, unsigned int, void *) {
    return 0;
}
#endif
}
#pragma GCC visibility pop
