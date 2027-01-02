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
#include <optional>
#include <string>
#include <utility>

#include "client/cpp/rack/types.gen.h"
#include "client/cpp/secret/secret.h"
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
inline const std::string INTEGRATION_NAME = ::synnax::rack::INTEGRATION_WEBSOCKET;

/// @brief READ_TASK_TYPE is the type of the task that reads ICD messages from a
/// WebSocket server.
inline const std::string READ_TASK_TYPE = INTEGRATION_NAME + "_read";

/// @brief WRITE_TASK_TYPE is the type of the task that sends ICD messages to a
/// WebSocket server.
inline const std::string WRITE_TASK_TYPE = INTEGRATION_NAME + "_write";

/// @brief SCAN_TASK_TYPE is the type of the task that tests the connection to a
/// WebSocket server.
inline const std::string SCAN_TASK_TYPE = INTEGRATION_NAME + "_scan";

/// @brief SCAN_TASK_NAME is the name of the scan task that the Driver adds to its rack.
inline const std::string SCAN_TASK_NAME = "WebSocket Scanner";

/// @brief CONNECT_TIMEOUT bounds the connect and the upgrade of each open of a device.
inline constexpr x::telem::TimeSpan CONNECT_TIMEOUT = 2 * x::telem::SECOND;

/// @brief PING_INTERVAL is the time between the pings that the Driver sends a server.
inline constexpr x::telem::TimeSpan PING_INTERVAL = 10 * x::telem::SECOND;

/// @brief PONG_TIMEOUT is how long the Driver waits for the pong of a ping before it
/// drops the connection and opens it again.
inline constexpr x::telem::TimeSpan PONG_TIMEOUT = 10 * x::telem::SECOND;

/// @brief Device is a WebSocket server that tasks run on. Its key is the key of the
/// server, and its properties are the server as the Core stores it.
using Device = bus::Device<synnax::websocket::server::Server>;

/// @brief reads how the Driver connects to server, with the secrets of its login and
/// its TLS certificates, through reader.
/// @param grant a spent grant, which secret::Reader::read takes.
/// @returns transport::CONFIG_ERROR when server names no host, has a maximum message
/// size of 0, or has a URL that curl cannot parse, and the error of a secret read.
std::pair<Config, x::errors::Error> read_connection(
    const synnax::websocket::server::Server &server,
    const secret::Reader &reader,
    const std::optional<synnax::secret::Grant> &grant = std::nullopt
);

/// @brief connects to the server of cfg.
std::pair<std::unique_ptr<transport::Transport>, x::errors::Error>
open(const Config &cfg);

/// @brief reads the WebSocket server with key through client, and checks that the
/// Driver can read its secrets through reader.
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
/// WebSocket connections. The tasks on one device share its connection. A task reads
/// the secrets of the device through reader on each start, and a connection opens again
/// with the secrets that the last start read, so a reopen does not need the Core.
std::unique_ptr<task::Factory>
create_factory(const std::shared_ptr<secret::Reader> &reader);
}
