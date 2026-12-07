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

#include "client/cpp/udp/json.gen.h"
#include "client/cpp/udp/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "driver/bus/device.h"
#include "driver/task/task.h"
#include "driver/transport/transport.h"

namespace driver::udp {
/// @brief INTEGRATION_NAME is the name of the UDP integration.
const std::string INTEGRATION_NAME = "udp";

/// @brief READ_TASK_TYPE is the type of the task that reads ICD messages from a UDP
/// device.
const std::string READ_TASK_TYPE = INTEGRATION_NAME + "_read";

/// @brief WRITE_TASK_TYPE is the type of the task that sends ICD messages to a UDP
/// device.
const std::string WRITE_TASK_TYPE = INTEGRATION_NAME + "_write";

/// @brief RESOLVE_TIMEOUT bounds the resolve of the remote host on each open of a
/// device.
const x::telem::TimeSpan RESOLVE_TIMEOUT = 2 * x::telem::SECOND;

/// @brief Device is a UDP device that tasks run on.
using Device = bus::Device<synnax::udp::Properties>;

/// @brief Devices shares the socket of each UDP device among the tasks on the device.
using Devices = bus::Devices<synnax::udp::Properties>;

/// @brief binds the socket of props and resolves its remote host.
/// @returns transport::UNREACHABLE_ERROR when the remote host does not resolve or no
/// interface holds the local address, and transport::CONFIG_ERROR when props are
/// invalid or another socket holds the local port.
std::pair<std::unique_ptr<transport::Transport>, x::errors::Error>
open(const synnax::udp::Properties &props);

/// @brief creates the factory of the tasks that read and send ICD messages on UDP
/// sockets. The tasks on one device share its socket. A write task, or a read task with
/// a polled entry, fails to configure on a device with no remote.
std::unique_ptr<task::Factory> create_factory();
}
