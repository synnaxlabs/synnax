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
#include <optional>
#include <string>

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"

namespace driver::can {
/// @brief Link is the state and settings of a network interface, as Linux reports them
/// to a process with no privilege.
struct Link {
    /// @brief index is the interface index.
    int index = 0;
    /// @brief can is true when the interface is a CAN interface.
    bool can = false;
    /// @brief kind is the link kind, such as can, vcan, or vxcan.
    std::string kind;
    /// @brief up is true when the interface is up.
    bool up = false;
    /// @brief mtu is the largest frame that the interface takes.
    std::uint32_t mtu = 0;
    /// @brief bitrate is the nominal bitrate in bits/s, or nothing when the interface
    /// has no bit timing.
    std::optional<std::uint32_t> bitrate;
    /// @brief data_bitrate is the bitrate of the CAN FD data phase in bits/s, or
    /// nothing when the interface has no data bit timing.
    std::optional<std::uint32_t> data_bitrate;
    /// @brief listen_only is true when the controller never sends or acknowledges a
    /// frame.
    bool listen_only = false;
    /// @brief bus_off is true when the controller left the bus after too many errors.
    bool bus_off = false;

    /// @returns true for a virtual interface, which has no bit timing and no controller
    /// modes.
    [[nodiscard]] bool is_virtual() const;
};

/// @returns the network interface that the SocketCAN adapter of props names.
const std::string &interface_name(const synnax::can::bus::Bus &props);

/// @brief checks that a device with props can use link, its interface.
/// @param link the interface, or nothing when no interface has the name of props.
/// @returns transport::UNREACHABLE_ERROR when the interface is missing, down, or
/// bus-off, and transport::CONFIG_ERROR when it is not a CAN interface, or its CAN FD
/// support, bitrates, or listen-only mode differ from props. The message names the
/// interface and the command or the device change that fixes it.
x::errors::Error
check(const std::optional<Link> &link, const synnax::can::bus::Bus &props);

/// @returns the error of the interface of props when it goes bus-off, as check returns
/// it.
x::errors::Error bus_off(const synnax::can::bus::Bus &props);
}
