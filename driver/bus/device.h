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
#include <optional>
#include <string>
#include <utility>

#include "client/cpp/rack/key.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"

#include "driver/transport/connection.h"

namespace driver::bus {
/// @brief Device is a device that bus tasks run on, with the Properties of its
/// transport.
template<typename Properties>
struct Device {
    /// @brief key is the key of the device.
    std::string key;
    /// @brief name is the name of the device.
    std::string name;
    /// @brief props is the properties of the transport of the device.
    Properties props;
    /// @brief rack is the key of the rack of the device.
    synnax::rack::Key rack = 0;
};

/// @brief opens the transport of a device with the given properties.
template<typename Properties>
using Open = std::function<
    std::pair<std::unique_ptr<transport::Transport>, x::errors::Error>(const Properties
                                                                           &)>;

/// @brief Devices holds the connection of each device, which every task on the device
/// shares. It is safe for concurrent use.
template<typename Properties>
class Devices {
    transport::Connections connections;
    Open<Properties> open;

public:
    explicit Devices(Open<Properties> open): open(std::move(open)) {}

    /// @brief acquires the connection to dev, and opens it when no task on dev holds it
    /// open. A device that cannot be reached does not fail, since each turn on the
    /// connection opens it again.
    /// @param report gets each change in whether the tasks on dev reach it.
    /// @returns transport::CONFIG_ERROR when another task holds dev with other
    /// properties, and the error of an open that reopening cannot fix.
    std::pair<std::shared_ptr<transport::Connection>, x::errors::Error>
    acquire(const Device<Properties> &dev, const transport::Report &report = nullptr) {
        return this->connections.acquire(
            dev.key,
            dev.props.to_json(),
            {
                .open = [open = this->open, props = dev.props] { return open(props); },
                .report = report,
            }
        );
    }

    /// @returns the properties of the open transport of the device with key, as JSON,
    /// or nothing when no task has one open.
    std::optional<x::json::json> open_properties(const std::string &key) {
        return this->connections.open_settings(key);
    }
};
}
