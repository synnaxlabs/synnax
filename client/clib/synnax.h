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

/// @brief the version of the C interface that this header declares. It changes only
/// when an exported signature or behavior changes, not with each build.
#define SYNNAX_INTERFACE_VERSION 1

/// @brief returns the version of the C interface that the loaded library implements.
/// Compare it with SYNNAX_INTERFACE_VERSION to detect a header and library mismatch.
SYNNAX_EXPORT uint32_t synnax_interface_version(void);

/// @brief allocates options for synnax_client_open with every option at its default.
/// @returns the options, or NULL when the allocation fails. Free them with
/// synnax_options_free.
SYNNAX_EXPORT SynnaxOptions *synnax_options_new(void);

/// @brief frees options. Safe on NULL.
SYNNAX_EXPORT void synnax_options_free(SynnaxOptions *options);

/// @brief sets the host of the Core. NULL restores the default, localhost. An empty
/// host is a validation error. The setter copies host.
SYNNAX_EXPORT int32_t
synnax_options_set_host(SynnaxOptions *options, const char *host, SynnaxError *err);

/// @brief sets the port of the Core, 9090 by default. A port outside 1 to 65535 is a
/// validation error.
SYNNAX_EXPORT int32_t
synnax_options_set_port(SynnaxOptions *options, int32_t port, SynnaxError *err);

/// @brief sets the username to log in with. NULL restores the default. The setter
/// copies username.
SYNNAX_EXPORT int32_t synnax_options_set_username(
    SynnaxOptions *options,
    const char *username,
    SynnaxError *err
);

/// @brief sets the password to log in with. NULL or empty clears it. There is no
/// default. The setter copies password.
SYNNAX_EXPORT int32_t synnax_options_set_password(
    SynnaxOptions *options,
    const char *password,
    SynnaxError *err
);

/// @brief sets an API key to log in with in place of a username and password. NULL or
/// empty clears it. The setter copies api_key.
SYNNAX_EXPORT int32_t synnax_options_set_api_key(
    SynnaxOptions *options,
    const char *api_key,
    SynnaxError *err
);

/// @brief sets whether to connect without TLS, as to a Core that runs with --insecure:
/// any value other than 0 connects in plaintext. When neither this nor a CA certificate
/// is set, the open reads SYNNAX_CLIENT_INSECURE and SYNNAX_CLIENT_CA_CERT, as the C++
/// client does, and uses TLS when both are unset.
SYNNAX_EXPORT int32_t
synnax_options_set_insecure(SynnaxOptions *options, int32_t insecure, SynnaxError *err);

/// @brief sets the path to a PEM file of CA certificates that verify the certificate of
/// the Core. NULL or empty clears it, and the open uses the system trust store. The
/// setter copies ca_cert.
SYNNAX_EXPORT int32_t synnax_options_set_ca_cert(
    SynnaxOptions *options,
    const char *ca_cert,
    SynnaxError *err
);

/// @brief sets the most times to retry a request that fails to reach the Core, when the
/// Core lists the request as safe to send again. The open itself is not retried.
SYNNAX_EXPORT int32_t synnax_options_set_max_retries(
    SynnaxOptions *options,
    uint32_t max_retries,
    SynnaxError *err
);

/// @brief sets the clock skew, in nanoseconds, above which the client logs a warning.
/// A value of 0 or less is a validation error.
SYNNAX_EXPORT int32_t synnax_options_set_clock_skew_threshold(
    SynnaxOptions *options,
    int64_t clock_skew_threshold,
    SynnaxError *err
);

/// @brief connects to a Synnax Core and logs in. The caller keeps options and may free
/// them after the call. A wrong password or API key fails with the login error. An API
/// key given with a username or password, neither an API key nor a password, or a CA
/// certificate given with insecure set to 1, is a validation error. Without an API key,
/// an unset username falls back to synnax.
/// @param options the options of the open. NULL is a validation error.
/// @param out_client receives the client on success. Free it with synnax_client_close.
/// @param err receives the error on failure. May be NULL.
/// @returns SYNNAX_CODE_OK on success, or the code of the error.
SYNNAX_EXPORT int32_t synnax_client_open(
    const SynnaxOptions *options,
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
