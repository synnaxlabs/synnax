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
#include <mutex>
#include <optional>
#include <string>
#include <unordered_map>

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"

#include "driver/can/port.h"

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
    /// @brief state is the state of the controller.
    ErrorState state = ErrorState::ACTIVE;
    /// @brief errors holds the error counters of the controller, or nothing when the
    /// kernel driver gives none.
    std::optional<ErrorCounters> errors;
    /// @brief bus_errors counts the errors on the bus that the kernel driver reported
    /// since it loaded. It wraps.
    std::uint32_t bus_errors = 0;
    /// @brief frames counts the frames that the interface sent and received without an
    /// error.
    std::uint64_t frames = 0;
    /// @brief restarts is true when the kernel restarts the controller after bus-off.
    bool restarts = false;

    /// @returns true for a virtual interface, which has no bit timing and no controller
    /// modes.
    [[nodiscard]] bool is_virtual() const;
};

/// @returns the network interface of the adapter of props, which is a SocketCAN one.
const std::string &interface_name(const synnax::can::bus::Bus &props);

/// @brief checks that a bus with props can use link, its interface. An interface
/// that is bus-off passes.
/// @param link the interface, or nothing when no interface has the name of props.
/// @returns MISSING_ERROR when the interface is missing, transport::UNREACHABLE_ERROR
/// when it is down, and transport::CONFIG_ERROR when it is not a CAN interface, or its
/// CAN FD support, bitrates, or listen-only mode differ from props. The message names
/// the interface and the command or the change to the bus that fixes it.
x::errors::Error
check(const std::optional<Link> &link, const synnax::can::bus::Bus &props);

/// @returns the transport::CONFIG_ERROR of a Driver that has no privilege to restart
/// the interface of props, with the command that restarts it.
x::errors::Error restart_refused(const synnax::can::bus::Bus &props);

/// @brief finds the setting of props that its interface did not take.
/// @param link the interface after the Driver gave it the settings of props, still
/// down.
/// @param unsupported true when the kernel refused a setting as not supported. Some
/// kernels set the bitrate first and some set the modes first, so a refused mode can
/// leave an interface with no bitrate.
/// @returns transport::CONFIG_ERROR with the change to the bus that fixes it, or nil
/// when link has every setting.
x::errors::Error
refused(const Link &link, const synnax::can::bus::Bus &props, bool unsupported);

/// @brief Setups knows which network interfaces the Driver may set up: those that
/// nobody set up, and those that are still as the Driver left them. An interface that
/// anyone else set up, changed, or took down is not the Driver's to change until it
/// appears again, as after an unplug. Hold lock from the read of an interface to the
/// last change of it.
class Setups {
    /// @brief Left is an interface as the Driver left it.
    struct Left {
        Link link;
        /// @brief bus holds the settings that the Driver gave the interface, or nothing
        /// when nobody set it up.
        std::optional<synnax::can::bus::Bus> bus;
    };

    std::mutex mu;
    /// @brief left holds each interface that the Driver may change, by index, and
    /// nothing for an interface of someone else.
    std::unordered_map<int, std::optional<Left>> left;

public:
    /// @returns a lock on the interfaces of the host.
    [[nodiscard]] std::unique_lock<std::mutex> lock();

    /// @brief compares link, as the kernel gives it now, with how the Driver left it.
    /// It remembers a link that someone else changed, so call it at each read.
    /// @returns true when the Driver may change link.
    bool allows(const Link &link);

    /// @brief compares the settings that the Driver gave link with those of props. It
    /// finds changes that check accepts, such as CAN FD that is now off.
    /// @returns true when the Driver gave link the settings of props.
    [[nodiscard]] bool gave(const Link &link, const synnax::can::bus::Bus &props) const;

    /// @brief keeps link as the Driver left it, with the settings of props.
    void leave(const Link &link, const synnax::can::bus::Bus &props);
};
}
