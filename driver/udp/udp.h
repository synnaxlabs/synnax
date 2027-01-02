// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstdint>
#include <memory>
#include <optional>
#include <string>
#include <utility>

#include "client/cpp/rack/types.gen.h"
#include "client/cpp/udp/socket/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/net/types.gen.h"
#include "x/cpp/telem/telem.h"

#include "driver/bus/device.h"
#include "driver/task/task.h"
#include "driver/transport/transport.h"

namespace synnax {
class Synnax;
}

namespace driver::udp {
/// @brief INTEGRATION_NAME is the name of the UDP integration.
inline const std::string INTEGRATION_NAME = ::synnax::rack::INTEGRATION_UDP;

/// @brief READ_TASK_TYPE is the type of the task that reads ICD messages from a UDP
/// device.
inline const std::string READ_TASK_TYPE = INTEGRATION_NAME + "_read";

/// @brief WRITE_TASK_TYPE is the type of the task that sends ICD messages to a UDP
/// device.
inline const std::string WRITE_TASK_TYPE = INTEGRATION_NAME + "_write";

/// @brief SCAN_TASK_TYPE is the type of the task that tests a UDP socket.
inline const std::string SCAN_TASK_TYPE = INTEGRATION_NAME + "_scan";

/// @brief SCAN_TASK_NAME is the name of the scan task that the Driver adds to its rack.
inline const std::string SCAN_TASK_NAME = "UDP Scanner";

/// @brief RESOLVE_TIMEOUT bounds the resolve of the remote host on each open of a
/// device.
inline constexpr x::telem::TimeSpan RESOLVE_TIMEOUT = 2 * x::telem::SECOND;

/// @brief Properties is the address that a UDP socket binds and sends to.
struct Properties {
    /// @brief local_address is the local address to bind. Empty binds all interfaces.
    std::string local_address;
    /// @brief local_port is the local port to bind. 0 lets the operating system pick
    /// one.
    std::uint16_t local_port = 0;
    /// @brief remote is where the socket sends datagrams. Absent when it only
    /// receives.
    std::optional<x::net::Endpoint> remote;

    /// @brief returns the properties of socket.
    static Properties from(const synnax::udp::socket::Socket &socket);

    [[nodiscard]] x::json::json to_json() const;
};

/// @brief Device is a UDP socket that tasks run on.
using Device = bus::Device<Properties>;

/// @brief Devices shares each UDP socket among the tasks on it.
using Devices = bus::Devices<Properties>;

/// @brief binds the socket of props and resolves its remote host.
/// @returns transport::UNREACHABLE_ERROR when the remote host does not resolve or no
/// interface holds the local address, and transport::CONFIG_ERROR when props are
/// invalid or another socket holds the local port.
std::pair<std::unique_ptr<transport::Transport>, x::errors::Error>
open(const Properties &props);

/// @brief reads the UDP socket with key through client.
std::pair<Device, x::errors::Error>
retrieve(const synnax::Synnax &client, const std::string &key);

/// @brief creates the factory of the tasks that read and send ICD messages on UDP
/// sockets. The tasks on one device share its socket. A write task, or a read task with
/// a polled entry, fails to configure on a device with no remote.
std::unique_ptr<task::Factory> create_factory();
}
