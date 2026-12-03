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

#include "client/cpp/tcp/json.gen.h"
#include "client/cpp/tcp/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "driver/bus/device.h"
#include "driver/task/task.h"
#include "driver/transport/transport.h"

namespace driver::tcp {
/// @brief INTEGRATION_NAME is the name of the TCP integration.
const std::string INTEGRATION_NAME = "tcp";

/// @brief READ_TASK_TYPE is the type of the task that reads ICD messages from a TCP
/// device.
const std::string READ_TASK_TYPE = INTEGRATION_NAME + "_read";

/// @brief WRITE_TASK_TYPE is the type of the task that sends ICD messages to a TCP
/// device.
const std::string WRITE_TASK_TYPE = INTEGRATION_NAME + "_write";

/// @brief CONNECT_TIMEOUT bounds the resolve and the connect of each open of a device.
const x::telem::TimeSpan CONNECT_TIMEOUT = 2 * x::telem::SECOND;

/// @brief Device is a TCP device that tasks run on.
using Device = bus::Device<synnax::tcp::Properties>;

/// @brief Devices shares the connection to each TCP device among the tasks on the
/// device.
using Devices = bus::Devices<synnax::tcp::Properties>;

/// @brief connects to the server of props.
/// @returns transport::CONFIG_ERROR when props name no host or no port.
std::pair<std::unique_ptr<transport::Transport>, x::errors::Error>
open(const synnax::tcp::Properties &props);

/// @brief creates the factory of the tasks that read and send ICD messages on TCP
/// connections. The tasks on one device share its connection.
std::unique_ptr<task::Factory> create_factory();
}
