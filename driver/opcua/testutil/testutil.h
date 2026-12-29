// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <filesystem>
#include <memory>
#include <string>
#include <utility>

#include "open62541/client.h"

#include "client/cpp/synnax.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/opcua/certificate/store.h"
#include "driver/opcua/connection/connection.h"

namespace driver::opcua::testutil {
std::pair<::x::telem::Series, x::errors::Error>
simple_read(const std::shared_ptr<UA_Client> &client, const std::string &node_id);

/// @brief creates a Store over a new directory in the temporary directory. The Store
/// writes to the directory only when a secured connection needs a Driver certificate.
inline std::shared_ptr<certificate::Store> create_store() {
    return std::make_shared<certificate::Store>(certificate::StoreConfig{
        .dir = std::filesystem::temp_directory_path() /
               ("opcua-pki-" + x::uuid::create().to_string()),
    });
}

/// @brief encodes the configuration as the connection properties of a device.
inline x::json::json connection_json(const connection::Config &cfg) {
    x::json::json j = {
        {"endpoint", cfg.endpoint},
        {"username", cfg.username},
        {"password",
         cfg.password_secret.is_nil() ? "" : cfg.password_secret.to_string()},
        {"security_mode", cfg.security_mode},
        {"security_policy", cfg.security_policy},
        {"client_certificate",
         cfg.client_certificate_item.is_nil()
             ? ""
             : cfg.client_certificate_item.to_string()},
        {"certificate_validation_disabled", cfg.certificate_validation_disabled},
        {"read_node_timeout", cfg.read_node_timeout.nanoseconds()},
    };
    if (!cfg.server_certificate_item.is_nil())
        j["server_certificate"] = cfg.server_certificate_item.to_string();
    return j;
}

/// @brief creates an OPC UA server on rack that connects with conn.
/// @returns the server with the key that the Core assigned, or the create error.
inline std::pair<synnax::opcua::server::Server, x::errors::Error> create_server(
    synnax::Synnax &client,
    const synnax::rack::Key rack,
    synnax::opcua::server::Connection conn
) {
    synnax::opcua::server::Server server{
        .rack = rack,
        .name = "OPC UA Server " + x::uuid::create().to_string(),
        .connection = std::move(conn),
    };
    auto err = client.opcua.servers.create(server);
    return {std::move(server), err};
}

/// @brief replaces the connection of the server with the given key.
inline x::errors::Error set_connection(
    synnax::Synnax &client,
    const std::string &key,
    const synnax::opcua::server::Connection &conn
) {
    return client.opcua.servers
        .dispatch(
            x::uuid::UUID::parse(key).first,
            {synnax::opcua::server::set(
                {.path = {"connection"}, .value = conn.to_json()}
            )}
        )
        .second;
}

/// @brief pins the certificate with key cert on the server with the given key, as the
/// health check does. The server must trust the first certificate.
inline x::errors::Error
pin(synnax::Synnax &client,
    const synnax::opcua::server::Key &key,
    const std::string &endpoint,
    const synnax::certificate::Key &cert) {
    return client.opcua.servers
        .dispatch(
            key,
            {synnax::opcua::server::pin({
                .endpoint = endpoint,
                .policy = synnax::opcua::server::SECURITY_POLICY_BASIC_256_SHA_256,
                .certificate = cert,
                .unconfirmed = true,
            })}
        )
        .second;
}

/// @returns the connection to endpoint, secured with Basic256Sha256, that trusts the
/// server certificates that trust allows.
inline synnax::opcua::server::Connection
secured_connection(const std::string &endpoint, synnax::opcua::server::Trust trust) {
    synnax::opcua::server::SignAndEncryptSecurity security;
    security.policy = synnax::opcua::server::SECURITY_POLICY_BASIC_256_SHA_256;
    security.server_trust = std::move(trust);
    return {.endpoint = endpoint, .security = security};
}

/// @returns the connection to endpoint, secured with Basic256Sha256 and pinned to the
/// certificate with key cert.
inline synnax::opcua::server::Connection
secured_connection(const std::string &endpoint, const synnax::certificate::Key &cert) {
    return secured_connection(
        endpoint,
        synnax::opcua::server::PinnedTrust{.certificate = cert}
    );
}
}
