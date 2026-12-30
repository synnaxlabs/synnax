// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstdint>
#include <string>
#include <utility>

#include "client/cpp/http/auth/types.gen.h"
#include "client/cpp/synnax.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/uuid/uuid.h"

namespace driver::http::testutil {
/// @brief creates a plain text HTTP server on rack at the host and port of base_url,
/// such as "http://127.0.0.1:8080".
/// @param auth the credentials that the Driver sends the server.
/// @returns the server with the key that the Core assigned, or the create error.
inline std::pair<synnax::http::server::Server, x::errors::Error> create_server(
    const synnax::Synnax &client,
    const synnax::rack::Key rack,
    const std::string &base_url,
    const synnax::http::auth::Auth &auth = synnax::http::auth::NoneAuth{}
) {
    const auto authority = base_url.substr(base_url.find("://") + 3);
    const auto colon = authority.rfind(':');
    synnax::http::server::Server server{
        .rack = rack,
        .name = "HTTP Server " + x::uuid::create().to_string(),
        .transport = synnax::tls::PlaintextTransport{},
        .address =
            {
                .host = authority.substr(0, colon),
                .port = static_cast<std::uint16_t>(
                    std::stoi(authority.substr(colon + 1))
                ),
            },
        .auth = auth,
    };
    auto err = client.http.servers.create(server);
    return {std::move(server), err};
}
}
