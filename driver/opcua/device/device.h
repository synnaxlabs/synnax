// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <memory>
#include <string>
#include <utility>

#include "client/cpp/errors/errors.h"
#include "client/cpp/synnax.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/opcua/connection/connection.h"
#include "driver/opcua/connection/server.h"
#include "driver/secret/secret.h"

namespace driver::opcua::device {
/// @brief retrieves the OPC UA server with the given key and returns its connection
/// configuration.
/// @returns a validation error for a key that is not a UUID, or the retrieve error.
inline std::pair<connection::Config, x::errors::Error>
retrieve_connection(synnax::Synnax &client, const std::string &key) {
    auto [server_key, key_err] = x::uuid::UUID::parse(key);
    if (key_err)
        return {
            connection::Config(),
            x::errors::Error(x::errors::VALIDATION, "invalid server key: " + key)
        };
    auto [server, err] = client.opcua.servers.retrieve(server_key);
    if (err)
        return {
            connection::Config(),
            x::errors::Error(err, "failed to retrieve server: " + err.data())
        };
    return {connection::from_server(server.connection), x::errors::NIL};
}

/// @brief retrieves the server and reads the password and certificates of its
/// connection. The rack reads them because the server uses them.
/// @returns the retrieve error or the error of a read.
inline std::pair<connection::Config, x::errors::Error> read_connection(
    synnax::Synnax &client,
    const secret::Reader &reader,
    const std::string &key
) {
    auto [cfg, err] = retrieve_connection(client, key);
    if (!err) err = connection::read_password(cfg, reader);
    if (!err) err = connection::read_certificates(cfg, reader);
    return {std::move(cfg), err};
}

/// @brief connects a task to its server with the server's current settings, so a
/// corrected endpoint or login takes effect without a restart.
class Connector {
    std::shared_ptr<synnax::Synnax> client;
    std::shared_ptr<connection::Pool> pool;
    std::shared_ptr<secret::Reader> reader;
    /// @brief the key of the server.
    std::string key;
    std::string log_prefix;
    /// @brief the server's connection settings as of the last retrieve.
    connection::Config cfg;
    /// @brief whether a retrieve has set cfg.
    bool loaded = false;

public:
    Connector(
        std::shared_ptr<synnax::Synnax> client,
        std::shared_ptr<connection::Pool> pool,
        std::shared_ptr<secret::Reader> reader,
        std::string key,
        std::string log_prefix
    ):
        client(std::move(client)),
        pool(std::move(pool)),
        reader(std::move(reader)),
        key(std::move(key)),
        log_prefix(std::move(log_prefix)) {}

    /// @brief retrieves the server and reads its password, so a changed trusted server
    /// certificate or password takes effect when the task starts, then connects.
    /// @returns the error of the retrieve, the read, or the connection.
    std::pair<connection::Pool::Connection, x::errors::Error> start() {
        auto [cfg, err] = read_connection(*this->client, *this->reader, this->key);
        if (err) return {connection::Pool::Connection(nullptr, nullptr, ""), err};
        this->cfg = std::move(cfg);
        this->loaded = true;
        return this->pool->acquire(this->cfg, this->log_prefix);
    }

    /// @brief retrieves the server and reads its password, then connects. Keeps the
    /// last settings while the Core is unavailable.
    /// @returns the error of the retrieve, the read, or the connection. Before any
    /// retrieve has succeeded, returns any retrieve or read error.
    /// @param command_waits see connection::Pool::acquire.
    std::pair<connection::Pool::Connection, x::errors::Error>
    connect(const bool command_waits = false) {
        auto [cfg, err] = read_connection(*this->client, *this->reader, this->key);
        if (!err) {
            this->cfg = std::move(cfg);
            this->loaded = true;
        } else if (
            !this->loaded ||
            synnax::errors::classify(err) != synnax::errors::Kind::TRANSIENT
        )
            return {connection::Pool::Connection(nullptr, nullptr, ""), err};
        return this->pool->acquire(
            this->cfg,
            this->log_prefix,
            std::chrono::steady_clock::time_point::max(),
            command_waits
        );
    }

    /// @brief connects again when the server's settings now resolve to another client
    /// certificate than conn uses. See connection::Pool::refresh.
    std::pair<connection::Pool::Connection, x::errors::Error>
    refresh(const connection::Pool::Connection &conn) {
        return this->pool->refresh(conn, this->cfg, this->log_prefix);
    }
};
}
