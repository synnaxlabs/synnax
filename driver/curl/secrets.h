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
#include <string>
#include <utility>

#include "client/cpp/http/auth/types.gen.h"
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
};

/// @brief reads the secret of auth through reader.
/// @returns the headers and query parameters that carry auth, and the error of the
/// read.
[[nodiscard]] std::pair<Credentials, x::errors::Error>
read_auth(const synnax::http::auth::Auth &auth, const secret::Reader &reader);

/// @brief reads the server trust and the client certificate of tls through reader.
/// @returns the TLS settings, and the error of a read.
[[nodiscard]] std::pair<TLSConfig, x::errors::Error>
read_tls(const synnax::tls::TLSTransport &tls, const secret::Reader &reader);
}
