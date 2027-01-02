// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <string>

#include "open62541/types.h"

#include "x/cpp/errors/errors.h"

#include "driver/errors/errors.h"

namespace driver::opcua::errors {
inline const x::errors::Error CRITICAL = driver::errors::CRITICAL_HARDWARE_ERROR.sub(
    "opc"
);
inline const x::errors::Error TEMPORARY = driver::errors::TEMPORARY_HARDWARE_ERROR.sub(
    "opc"
);
/// @brief the connection to the server is lost or cannot open. A task that gets it
/// connects again.
inline const x::errors::Error UNREACHABLE = TEMPORARY.sub("unreachable");
inline const x::errors::Error NO_CONNECTION = UNREACHABLE.sub("no_connection");
/// @brief a connection attempt that ended before the server opened a channel, such as
/// on a server that is off. It holds no Session on the server.
inline const x::errors::Error NOT_OPENED = UNREACHABLE.sub("not_opened");
/// @brief the server refused to open or activate a Session. The Driver tries again,
/// since a server with a full Session table refuses valid credentials.
inline const x::errors::Error SESSION_REJECTED = TEMPORARY.sub("session_rejected");
/// @brief the server used up the time given to a set of requests.
inline const x::errors::Error DEADLINE_EXCEEDED(
    TEMPORARY.sub("deadline_exceeded"),
    "The server took too long to answer."
);

/// @brief security-related errors for certificate and encryption issues
inline const x::errors::Error SECURITY = CRITICAL.sub("security");
inline const x::errors::Error ENCRYPTION_CONFIG_FAILED = SECURITY.sub(
    "encryption_config"
);
/// @brief client certificate files that cannot be read, or that do not match.
inline const x::errors::Error CLIENT_CERTIFICATE_INVALID = SECURITY.sub(
    "client_certificate_invalid"
);
/// @brief a user certificate to log in with that cannot be read, or that does not
/// match its private key.
inline const x::errors::Error LOGIN_CERTIFICATE_INVALID = SECURITY.sub(
    "login_certificate_invalid"
);
/// @brief the Driver certificate cannot be loaded, made, or saved.
inline const x::errors::Error DRIVER_CERTIFICATE_FAILED = SECURITY.sub(
    "driver_certificate"
);
/// @brief the server rejected the certificate that the client presented.
inline const x::errors::Error CLIENT_CERTIFICATE_REJECTED = SECURITY.sub(
    "client_certificate_rejected"
);
/// @brief the server presented a certificate other than the trusted one.
inline const x::errors::Error SERVER_CERTIFICATE_UNTRUSTED = SECURITY.sub(
    "server_certificate_untrusted"
);
/// @brief the configuration trusts the first server certificate, and no certificate
/// is pinned yet. Only the health check that pins one trusts the first, so a task that
/// gets it tries again until the pin lands.
inline const x::errors::Error SERVER_CERTIFICATE_UNPINNED(
    TEMPORARY.sub("server_certificate_unpinned"),
    "Waiting for the server certificate to be trusted. The OPC UA scan task of the "
    "Driver trusts the certificate that the server presents on its next check of the "
    "server, so that task must run. You can also trust it in the server's connection "
    "settings."
);
/// @brief the server certificate is outside its validity period.
inline const x::errors::Error SERVER_CERTIFICATE_TIME_INVALID = SECURITY.sub(
    "server_certificate_time_invalid"
);

/// @brief specific OPC UA error codes mapped to error types
inline const x::errors::Error INVALID_ENDPOINT = CRITICAL.sub(
    "BadTcpEndpointUrlInvalid"
);
/// @brief the server refused a whole request, since it names more nodes than the
/// server allows.
inline const x::errors::Error TOO_MANY_OPERATIONS = CRITICAL.sub(
    "BadTooManyOperations"
);

/// @brief converts the status of a service call to an error. A status that means the
/// connection is lost is errors::UNREACHABLE, and any other bad status is
/// errors::CRITICAL.
x::errors::Error parse(const UA_StatusCode &status);

/// @brief converts the status of a connection attempt to an error. It is the same as
/// parse, except that a refused Session is errors::SESSION_REJECTED.
x::errors::Error parse_connect(const UA_StatusCode &status);

/// @param subject what the value belongs to, such as "Channel valve".
/// @returns a sentence with the subject and the status of its value, followed by the
/// reason when the status is bad.
std::string value_status(const std::string &subject, const UA_StatusCode &status);
}
