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

#include "driver/serial/ports.h"
#include "driver/task/task.h"
#include "driver/transport/connection.h"

namespace synnax {
class Synnax;
}

namespace driver::serial {
/// @brief INTEGRATION_NAME is the name of the serial integration.
const std::string INTEGRATION_NAME = ::synnax::rack::INTEGRATION_SERIAL;

/// @brief READ_TASK_TYPE is the type of the task that reads ICD messages from a serial
/// port.
const std::string READ_TASK_TYPE = INTEGRATION_NAME + "_read";

/// @brief WRITE_TASK_TYPE is the type of the task that sends ICD messages on a serial
/// port.
const std::string WRITE_TASK_TYPE = INTEGRATION_NAME + "_write";

/// @brief reads the serial port with key through client.
/// @returns VALIDATION when key is not a UUID, and NOT_FOUND when no port has the key.
std::pair<Device, x::errors::Error>
retrieve(const synnax::Synnax &client, const std::string &key);

/// @brief returns a report that sets the status of the serial port of dev to whether
/// its tasks reach it. The report keeps the status in ctx, and never waits for the
/// Core.
transport::Report report_status(std::shared_ptr<task::Context> ctx, const Device &dev);

/// @brief creates the factory of the tasks that read and send ICD messages on serial
/// ports. The tasks on one port share it.
std::unique_ptr<task::Factory> create_factory();
}
