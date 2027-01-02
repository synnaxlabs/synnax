// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <functional>
#include <memory>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/rack/types.gen.h"
#include "x/cpp/errors/errors.h"

#include "driver/serial/list.h"
#include "driver/serial/ports.h"
#include "driver/task/task.h"
#include "driver/transport/connection.h"

namespace synnax {
class Synnax;
}

namespace driver::serial {
/// @brief INTEGRATION_NAME is the name of the serial integration.
inline const std::string INTEGRATION_NAME = ::synnax::rack::INTEGRATION_SERIAL;

/// @brief READ_TASK_TYPE is the type of the task that reads ICD messages from a serial
/// port.
inline const std::string READ_TASK_TYPE = INTEGRATION_NAME + "_read";

/// @brief WRITE_TASK_TYPE is the type of the task that sends ICD messages on a serial
/// port.
inline const std::string WRITE_TASK_TYPE = INTEGRATION_NAME + "_write";

/// @brief SCAN_TASK_TYPE is the type of the task that lists and tests the serial ports
/// of the host.
inline const std::string SCAN_TASK_TYPE = INTEGRATION_NAME + "_scan";

/// @brief SCAN_TASK_NAME is the name of the scan task that the Driver adds to its rack.
inline const std::string SCAN_TASK_NAME = "Serial Scanner";

/// @brief LIST_PORTS_CMD_TYPE is the command that makes the scan task list the serial
/// ports of the host.
inline const std::string LIST_PORTS_CMD_TYPE = "list_ports";

/// @brief Lister lists the serial ports of a host.
using Lister = std::function<std::pair<std::vector<Entry>, x::errors::Error>()>;

/// @brief reads the serial port with key through client.
/// @returns VALIDATION when key is not a UUID, and NOT_FOUND when no port has the key.
std::pair<Device, x::errors::Error>
retrieve(const synnax::Synnax &client, const std::string &key);

/// @brief returns a report that sets the status of the serial port of dev to whether
/// its tasks reach it. The report keeps the status in ctx, and never waits for the
/// Core.
transport::Report report_status(std::shared_ptr<task::Context> ctx, const Device &dev);

/// @brief creates the factory of the serial tasks, and adds the scan task to the rack.
/// The tasks that read and send ICD messages on one port share it.
/// @param lister lists the ports of the host.
std::unique_ptr<task::Factory> create_factory(Lister lister = list);
}
