// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Pure-C public umbrella header for the Synnax C-ABI library (synnax_clib), consumed
// by flat-C FFI callers such as LabVIEW's Call Library Function Node. Importing this
// header pulls in the full surface (client + framer). The API is deliberately flat
// because the CLFN cannot build C structs that contain pointers.

#pragma once

// NOLINTBEGIN(modernize-deprecated-headers): C callers include this header.
#include <stdint.h>
// NOLINTEND(modernize-deprecated-headers)

#include "client/clib/channel/channel.h"
#include "client/clib/export.h"
#include "client/clib/framer/framer.h"
#include "client/clib/types.h"

#ifdef __cplusplus
extern "C" {
#endif

/// @brief connects to a Synnax Core and logs in. A wrong password or API key fails with
/// the login error. secure=0 connects in plaintext; secure!=0 uses TLS. ca_cert is the
/// path to a PEM file that verifies the Core's certificate, and NULL or empty uses the
/// system trust store. A ca_cert with secure=0 is a validation error. max_retries is
/// the most times to retry a request that fails to reach the Core, when the Core lists
/// the request as safe to send again; 0 takes the Config default, and the open itself
/// is not retried. clock_skew_threshold<=0 takes the Config default. NULL host falls
/// back to localhost, port 0 to 9090. A non-empty api_key logs in with that key, and a
/// username or password given with it is a validation error. Without a key, NULL
/// username/password fall back to synnax/seldon. On success writes the handle to
/// *out_client and returns 0.
SYNNAX_EXPORT int32_t synnax_client_open(
    const char *host,
    uint16_t port,
    const char *username,
    const char *password,
    const char *api_key,
    int32_t secure,
    const char *ca_cert,
    uint32_t max_retries,
    int64_t clock_skew_threshold,
    SynnaxClient **out_client,
    SynnaxError *err
);

/// @brief closes and frees a client. Safe on NULL.
SYNNAX_EXPORT void synnax_client_close(SynnaxClient *client);

/// @brief returns the version of the Driver build the library came from, or 0.0.0 for
/// a dev build. The caller must not free it.
SYNNAX_EXPORT const char *synnax_client_version(void);

#ifdef __cplusplus
}
#endif
