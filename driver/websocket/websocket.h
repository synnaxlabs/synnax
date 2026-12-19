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

#include "client/cpp/rack/types.gen.h"
#include "client/cpp/websocket/server/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "driver/bus/device.h"
#include "driver/secret/secret.h"
#include "driver/task/task.h"
#include "driver/transport/transport.h"
#include "driver/websocket/client.h"

namespace synnax {
class Synnax;
}

namespace driver::websocket {
/// @brief INTEGRATION_NAME is the name of the WebSocket integration.
const std::string INTEGRATION_NAME = ::synnax::rack::INTEGRATION_WEBSOCKET;

/// @brief READ_TASK_TYPE is the type of the task that reads ICD messages from a
/// WebSocket server.
const std::string READ_TASK_TYPE = INTEGRATION_NAME + "_read";

/// @brief WRITE_TASK_TYPE is the type of the task that sends ICD messages to a
/// WebSocket server.
const std::string WRITE_TASK_TYPE = INTEGRATION_NAME + "_write";

/// @brief CONNECT_TIMEOUT bounds the connect and the upgrade of each open of a device.
const x::telem::TimeSpan CONNECT_TIMEOUT = 2 * x::telem::SECOND;

/// @brief PING_INTERVAL is the time between the pings that the Driver sends a server.
const x::telem::TimeSpan PING_INTERVAL = 10 * x::telem::SECOND;

/// @brief PONG_TIMEOUT is how long the Driver waits for the pong of a ping before it
/// drops the connection and opens it again.
const x::telem::TimeSpan PONG_TIMEOUT = 10 * x::telem::SECOND;

/// @brief Device is a WebSocket server that tasks run on. Its key is the key of the
/// server, and its properties are how the Driver connects to it, with the secrets read.
using Device = bus::Device<Config>;

/// @brief Devices shares the connection to each WebSocket server among the tasks on
/// the server.
using Devices = bus::Devices<Config>;

/// @brief reads how the Driver connects to server, with the secrets of its login and
/// its TLS certificates, through reader.
/// @returns transport::CONFIG_ERROR when server names no host, has a maximum message
/// size of 0, or has a URL that curl cannot parse, and the error of a secret read.
std::pair<Config, x::errors::Error> read_connection(
    const synnax::websocket::server::Server &server,
    const secret::Reader &reader
);

/// @brief connects to the server of cfg.
std::pair<std::unique_ptr<transport::Transport>, x::errors::Error>
open(const Config &cfg);

/// @brief reads the WebSocket server with key through client, and its secrets through
/// reader.
/// @returns VALIDATION when key is not a UUID, NOT_FOUND when no server has the key,
/// and the errors of read_connection.
std::pair<Device, x::errors::Error> retrieve(
    const synnax::Synnax &client,
    const secret::Reader &reader,
    const std::string &key
);

/// @brief returns a report that sets the status of the WebSocket server of dev to
/// whether its tasks reach it. The report keeps the status in ctx, and never waits for
/// the Core.
transport::Report report_status(std::shared_ptr<task::Context> ctx, const Device &dev);

/// @brief creates the factory of the tasks that read and send ICD messages on
/// WebSocket connections. The tasks on one device share its connection, and read its
/// secrets through reader when they configure.
std::unique_ptr<task::Factory> create_factory(std::shared_ptr<secret::Reader> reader);
}
