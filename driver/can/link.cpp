// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>

#include "driver/can/frame.h"
#include "driver/can/link.h"
#include "driver/transport/errors.h"

namespace driver::can {
namespace {
/// @returns the command that brings the interface of props up with its settings.
std::string up(const synnax::can::Properties &props) {
    std::string cmd = "ip link set " + props.port + " up type can bitrate " +
                      std::to_string(props.bitrate);
    if (props.fd.has_value())
        cmd += " dbitrate " + std::to_string(props.fd->data_bitrate) + " fd on";
    if (props.listen_only) cmd += " listen-only on";
    return cmd;
}

/// @returns the commands that apply the settings of props to its interface, which must
/// be down to change.
std::string reset(const synnax::can::Properties &props) {
    return "ip link set " + props.port + " down && " + up(props);
}

x::errors::Error refuse(const std::string &msg) {
    return x::errors::Error(transport::CONFIG_ERROR, msg);
}
}

bool Link::is_virtual() const {
    return this->kind == "vcan" || this->kind == "vxcan";
}

x::errors::Error bus_off(const synnax::can::Properties &props) {
    return x::errors::Error(
        transport::UNREACHABLE_ERROR,
        props.port +
            " is bus-off after too many errors on the bus. Check the wiring, "
            "the termination, and the bitrate, then restart it with: ip link "
            "set " +
            props.port + " type can restart"
    );
}

x::errors::Error
check(const std::optional<Link> &link, const synnax::can::Properties &props) {
    const auto &port = props.port;
    if (!link.has_value())
        return x::errors::Error(
            transport::UNREACHABLE_ERROR,
            "there is no network interface named " + port +
                ". Check that the CAN adapter is plugged in and its kernel driver is "
                "loaded."
        );
    if (!link->can) return refuse(port + " is not a CAN interface.");
    if (!link->up)
        return x::errors::Error(
            transport::UNREACHABLE_ERROR,
            port + " is down. Bring it up with: " +
                (link->is_virtual() ? "ip link set " + port + " up" : up(props))
        );
    if (link->bus_off) return bus_off(props);
    if (props.fd.has_value() && link->mtu != FD_SIZE)
        return refuse(
            port +
            " does not run CAN FD, but the device uses CAN FD. Turn off CAN FD "
            "on the device, or run: " +
            (link->is_virtual() ? "ip link set " + port + " down && ip link set " +
                                      port + " mtu " + std::to_string(FD_SIZE) + " up"
                                : reset(props))
        );
    if (link->is_virtual()) return x::errors::NIL;
    if (link->bitrate.has_value() && *link->bitrate != props.bitrate)
        return refuse(
            port + " runs at " + std::to_string(*link->bitrate) +
            " bit/s, but the device sets " + std::to_string(props.bitrate) +
            " bit/s. Change the bitrate of the device, or run: " + reset(props)
        );
    if (props.fd.has_value() && link->data_bitrate.has_value() &&
        *link->data_bitrate != props.fd->data_bitrate)
        return refuse(
            port + " runs its CAN FD data phase at " +
            std::to_string(*link->data_bitrate) + " bit/s, but the device sets " +
            std::to_string(props.fd->data_bitrate) +
            " bit/s. Change the data bitrate of the device, or run: " + reset(props)
        );
    if (props.listen_only && !link->listen_only)
        return refuse(
            port +
            " is not in listen-only mode, so it acknowledges frames, but the "
            "device is listen-only. Turn off listen-only on the device, or run: " +
            reset(props)
        );
    if (!props.listen_only && link->listen_only)
        return refuse(
            port +
            " is in listen-only mode, so it cannot send or acknowledge frames. "
            "Make the device listen-only, or run: " +
            reset(props) + " listen-only off"
        );
    return x::errors::NIL;
}
}
