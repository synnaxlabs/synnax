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

#include "driver/task/task.h"

namespace driver::serial {
/// @brief INTEGRATION_NAME is the name of the serial integration.
const std::string INTEGRATION_NAME = "serial";

/// @brief READ_TASK_TYPE is the type of the task that reads ICD messages from a serial
/// port.
const std::string READ_TASK_TYPE = INTEGRATION_NAME + "_read";

/// @brief WRITE_TASK_TYPE is the type of the task that sends ICD messages on a serial
/// port.
const std::string WRITE_TASK_TYPE = INTEGRATION_NAME + "_write";

/// @brief creates the factory of the tasks that read and send ICD messages on serial
/// ports. The tasks on one device share its port.
std::unique_ptr<task::Factory> create_factory();
}
