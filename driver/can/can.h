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

#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/rack/types.gen.h"
#include "x/cpp/errors/errors.h"

#include "driver/can/frame.h"
#include "driver/task/task.h"
#include "driver/transport/transport.h"

namespace driver::can {
/// @brief INTEGRATION_NAME is the name of the CAN integration.
const std::string INTEGRATION_NAME = ::synnax::rack::INTEGRATION_CAN;

/// @brief READ_TASK_TYPE is the type of the task that reads ICD messages from the
/// frames of a CAN bus.
const std::string READ_TASK_TYPE = INTEGRATION_NAME + "_read";

/// @brief WRITE_TASK_TYPE is the type of the task that sends ICD messages as frames on
/// a CAN bus.
const std::string WRITE_TASK_TYPE = INTEGRATION_NAME + "_write";

/// @brief Open opens a socket on the CAN interface of a device, in which each read and
/// write is one frame in the layout of frame.h.
/// @param filters the frames that the socket reads. Empty reads no frames.
/// @returns transport::UNREACHABLE_ERROR while the interface is missing, down, or
/// bus-off, and transport::CONFIG_ERROR when its settings differ from props.
using Open = std::function<
    std::pair<std::unique_ptr<transport::Transport>, x::errors::Error>(
        const synnax::can::bus::Bus &props,
        const std::vector<Filter> &filters
    )>;

/// @brief creates the factory of the tasks that read and send ICD messages on CAN
/// buses. Each task opens a socket of its own with open, so the tasks on one bus do not
/// take turns.
std::unique_ptr<task::Factory> create_factory(const Open &open);
}
