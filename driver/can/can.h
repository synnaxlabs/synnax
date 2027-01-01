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

#include "client/cpp/rack/types.gen.h"

#include "driver/can/port.h"
#include "driver/task/task.h"

namespace driver::can {
/// @brief INTEGRATION_NAME is the name of the CAN integration.
inline const std::string INTEGRATION_NAME = ::synnax::rack::INTEGRATION_CAN;

/// @brief READ_TASK_TYPE is the type of the task that reads ICD messages from the
/// frames of a CAN bus.
inline const std::string READ_TASK_TYPE = INTEGRATION_NAME + "_read";

/// @brief WRITE_TASK_TYPE is the type of the task that sends ICD messages as frames on
/// a CAN bus.
inline const std::string WRITE_TASK_TYPE = INTEGRATION_NAME + "_write";

/// @brief SCAN_TASK_TYPE is the type of the task that lists and tests the CAN
/// interfaces of the host.
inline const std::string SCAN_TASK_TYPE = INTEGRATION_NAME + "_scan";

/// @brief SCAN_TASK_NAME is the name of the scan task that the Driver adds to its rack.
inline const std::string SCAN_TASK_NAME = "CAN Scanner";

/// @brief LIST_INTERFACES_CMD_TYPE is the command that makes the scan task list the
/// interfaces that the backend finds.
inline const std::string LIST_INTERFACES_CMD_TYPE = "list_interfaces";

/// @brief creates the factory of the CAN tasks, and adds the scan task to the rack.
/// The tasks that read and send ICD messages on one bus share one session, which opens
/// the interface of the bus through backend once, and reads and sends its frames.
std::unique_ptr<task::Factory> create_factory(std::shared_ptr<Backend> backend);
}
