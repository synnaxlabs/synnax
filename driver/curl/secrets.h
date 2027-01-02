// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <map>
#include <optional>
#include <string>
#include <utility>

#include "client/cpp/http/auth/types.gen.h"
#include "client/cpp/secret/secret.h"
#include "client/cpp/tls/types.gen.h"
#include "x/cpp/errors/errors.h"

#include "driver/curl/curl.h"
#include "driver/secret/secret.h"

namespace driver::curl {
/// @brief Credentials is the login that a request or a connection sends, with its
/// secret read.
struct Credentials {
    /// @brief headers holds the value of each header that carries the login, by name.
    std::map<std::string, std::string> headers;
    /// @brief query_params holds the value of each URL query parameter that carries
    /// the login, by name.
    std::map<std::string, std::string> query_params;
    /// @brief digest holds the login that answers a Digest challenge of the server.
    std::optional<DigestLogin> digest;
};

/// @brief reads the secret of auth through reader. An empty token or API key sends no
/// credentials, with a warning in the log.
/// @param grant a spent grant, which secret::Reader::read takes.
/// @returns the credentials of auth, and the error of the read.
[[nodiscard]] std::pair<Credentials, x::errors::Error> read_auth(
    const synnax::http::auth::Auth &auth,
    const secret::Reader &reader,
    const std::optional<synnax::secret::Grant> &grant = std::nullopt
);

/// @brief reads the server trust and the client certificate of tls through reader.
/// @param grant a spent grant, which secret::Reader::read_certificate takes.
/// @returns the TLS settings, and the error of a read.
[[nodiscard]] std::pair<TLSConfig, x::errors::Error> read_tls(
    const synnax::tls::TLSTransport &tls,
    const secret::Reader &reader,
    const std::optional<synnax::secret::Grant> &grant = std::nullopt
);

/// @returns true when auth or tls names a secret or a client certificate, which only a
/// grant may give to a connection that a command sends.
[[nodiscard]] bool sends_secrets(
    const synnax::http::auth::Auth &auth,
    const synnax::tls::Transport &transport
);
}
