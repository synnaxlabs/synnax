// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Shared C types for the Synnax C-ABI library (synnax_clib): the error struct, the
// return codes, and the opaque handles. Included by synnax.h, channel/channel.h, and
// framer/framer.h.

#pragma once

// NOLINTBEGIN(modernize-deprecated-headers): C callers include this header.
#include <stddef.h>
#include <stdint.h>
// NOLINTEND(modernize-deprecated-headers)

#ifdef __cplusplus
extern "C" {
#endif

/// @brief opaque handle to the options of a client open (see synnax_options_new).
typedef struct SynnaxOptions SynnaxOptions;

/// @brief opaque handle to a connected client (see synnax_client_open).
typedef struct SynnaxClient SynnaxClient;

/// @brief opaque handle to the options of a writer open (see
/// synnax_writer_options_new).
typedef struct SynnaxWriterOptions SynnaxWriterOptions;

/// @brief opaque handle to an open writer (see synnax_writer_open).
typedef struct SynnaxWriter SynnaxWriter;

/// @brief the codes that a fallible call returns and writes to SynnaxError.code.
typedef enum {
    /// @brief the call succeeded.
    SYNNAX_CODE_OK = 0,
    /// @brief the Core or the client failed the call. SynnaxError.type names the error.
    SYNNAX_CODE_ERROR = 1,
    /// @brief the library failed inside. This is a fault of the library, not of the
    /// caller.
    SYNNAX_CODE_INTERNAL = 2,
    /// @brief the caller gave an argument that is not valid, such as a NULL handle or a
    /// buffer of the wrong size. SynnaxError.type is "sy.validation".
    SYNNAX_CODE_VALIDATION = 3,
} SynnaxCode;

/// @brief result of a fallible call. code is a SynnaxCode: SYNNAX_CODE_OK on success,
/// and on failure a nonzero code with type (e.g. "sy.validation") and a human-readable
/// message filled in. May be NULL to ignore the details and branch on the return code
/// alone.
typedef struct {
    int32_t code;
    char type[128];
    char message[512];
} SynnaxError;

#ifdef __cplusplus
// LabVIEW reads a fixed 644-byte buffer at these offsets (err_bytes_preallocated /
// read_err_bytes VIs); keep both in sync if this struct changes.
static_assert(sizeof(SynnaxError) == 644, "SynnaxError must be 644 bytes");
static_assert(offsetof(SynnaxError, code) == 0, "code at offset 0");
static_assert(offsetof(SynnaxError, type) == 4, "type at offset 4");
static_assert(offsetof(SynnaxError, message) == 132, "message at offset 132");
#endif

#ifdef __cplusplus
}
#endif
