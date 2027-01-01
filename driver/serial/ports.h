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

#include "x/cpp/errors/errors.h"

#include "driver/bus/device.h"
#include "driver/common/holders.h"
#include "driver/serial/settings.h"
#include "driver/transport/connection.h"

namespace driver::serial {
/// @brief Device is a serial port that tasks run on. Its key is the key of the port,
/// and its properties are the settings that open the port.
using Device = bus::Device<Settings>;

/// @brief Ports shares the serial ports of an integration among its tasks. Each open
/// port belongs to one device, whatever path names it. It is safe for concurrent use.
class Ports {
    transport::Connections connections;
    /// @brief devices holds each open port for its device.
    std::shared_ptr<common::Holders> devices = std::make_shared<common::Holders>();

public:
    /// @brief acquires the connection to the port of dev, and opens the port when no
    /// task on dev holds it open. Each open claims the port for dev until the port
    /// closes. A missing or busy port does not fail, since each turn on the connection
    /// opens it again.
    /// @param report gets each change in whether the tasks on dev reach it.
    /// @returns transport::CONFIG_ERROR naming the device that has the port open, or
    /// when another task holds dev with other port settings or the port cannot apply
    /// them, and transport::CRITICAL_ERROR when reopening cannot fix the failure.
    std::pair<std::shared_ptr<transport::Connection>, x::errors::Error>
    acquire(const Device &dev, const transport::Report &report = nullptr);

    /// @brief opens the port of dev once and closes it. A port that a task on dev has
    /// open passes with no other open.
    /// @returns the error of the open, or transport::CONFIG_ERROR naming the other
    /// device that has the port open.
    x::errors::Error test(const Device &dev);
};
}
