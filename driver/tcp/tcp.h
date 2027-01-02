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
#include "x/cpp/errors/errors.h"
#include "x/cpp/net/json.gen.h"
#include "x/cpp/net/types.gen.h"
#include "x/cpp/telem/telem.h"

#include "driver/bus/device.h"
#include "driver/task/task.h"
#include "driver/transport/transport.h"

namespace synnax {
class Synnax;
}

namespace driver::tcp {
/// @brief INTEGRATION_NAME is the name of the TCP integration.
inline const std::string INTEGRATION_NAME = ::synnax::rack::INTEGRATION_TCP;

/// @brief READ_TASK_TYPE is the type of the task that reads ICD messages from a TCP
/// device.
inline const std::string READ_TASK_TYPE = INTEGRATION_NAME + "_read";

/// @brief WRITE_TASK_TYPE is the type of the task that sends ICD messages to a TCP
/// device.
inline const std::string WRITE_TASK_TYPE = INTEGRATION_NAME + "_write";

/// @brief SCAN_TASK_TYPE is the type of the task that tests the connection to a TCP
/// server.
inline const std::string SCAN_TASK_TYPE = INTEGRATION_NAME + "_scan";

/// @brief SCAN_TASK_NAME is the name of the scan task that the Driver adds to its rack.
inline const std::string SCAN_TASK_NAME = "TCP Scanner";

/// @brief CONNECT_TIMEOUT bounds the resolve and the connect of each open of a device.
inline constexpr x::telem::TimeSpan CONNECT_TIMEOUT = 2 * x::telem::SECOND;

/// @brief Device is a TCP server that tasks run on. Its key is the key of the server,
/// and its properties are the address of the server.
using Device = bus::Device<x::net::Endpoint>;

/// @brief Devices shares the connection to each TCP server among the tasks on the
/// server.
using Devices = bus::Devices<x::net::Endpoint>;

/// @brief connects to the server at address.
/// @returns transport::CONFIG_ERROR when address names no host or no port.
std::pair<std::unique_ptr<transport::Transport>, x::errors::Error>
open(const x::net::Endpoint &address);

/// @brief reads the TCP server with key through client.
/// @returns VALIDATION when key is not a UUID, and NOT_FOUND when no server has the
/// key.
std::pair<Device, x::errors::Error>
retrieve(const synnax::Synnax &client, const std::string &key);

/// @brief returns a report that sets the status of the TCP server of dev to whether
/// its tasks reach it. The report keeps the status in ctx, and never waits for the
/// Core.
transport::Report report_status(std::shared_ptr<task::Context> ctx, const Device &dev);

/// @brief creates the factory of the tasks that read and send ICD messages on TCP
/// connections. The tasks on one device share its connection.
std::unique_ptr<task::Factory> create_factory();
}
