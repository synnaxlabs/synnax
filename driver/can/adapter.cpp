// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstddef>
#include <cstdint>
#include <string>
#include <variant>

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"

#include "driver/can/adapter.h"
#include "driver/can/port.h"
#include "driver/transport/errors.h"

namespace driver::can {
namespace {
std::string name_of(const synnax::can::bus::SocketcanAdapter &a) {
    return a.interface;
}

std::string name_of(const synnax::can::bus::KvaserAdapter &a) {
    std::string name = "Kvaser " + a.ean;
    if (a.serial != 0) name += " SN " + std::to_string(a.serial);
    // The labels of Kvaser adapters count from 1.
    return name + " CH " + std::to_string(a.interface + 1);
}

std::string name_of(const synnax::can::bus::GsUSBAdapter &a) {
    return "gs_usb SN " + a.serial + " CH " + std::to_string(a.interface + 1);
}
}

std::string describe(const synnax::can::bus::Adapter &adapter) {
    return std::visit([](const auto &a) { return name_of(a); }, adapter);
}

const std::string &backend_of(const synnax::can::bus::Adapter &adapter) {
    return std::visit(
        [](const auto &a) -> const std::string & { return a.backend; },
        adapter
    );
}

x::errors::Error
check_found(const std::size_t count, const synnax::can::bus::Adapter &adapter) {
    if (count == 0)
        return x::errors::Error(
            MISSING_ERROR,
            "The host has no CAN interface " + describe(adapter) +
                ". Check that the adapter is plugged in."
        );
    if (count > 1)
        return x::errors::Error(
            transport::CONFIG_ERROR,
            "The host has " + std::to_string(count) + " CAN interfaces that are " +
                describe(adapter) +
                ", and the Driver cannot tell them apart. Unplug the other adapters of "
                "this kind."
        );
    return x::errors::NIL;
}

x::errors::Error
check_modes(const synnax::can::bus::Bus &bus, const bool fd, const bool listen_only) {
    if (bus.fd.has_value() && !fd)
        return x::errors::Error(
            transport::CONFIG_ERROR,
            "Interface " + describe(bus.adapter) +
                " has no CAN FD, but the bus uses CAN FD. Turn off CAN FD on the bus."
        );
    if (bus.listen_only && !listen_only)
        return x::errors::Error(
            transport::CONFIG_ERROR,
            "Interface " + describe(bus.adapter) +
                " has no listen-only mode, but the bus is listen-only. Turn off "
                "listen-only on the bus."
        );
    return x::errors::NIL;
}

x::errors::Error held(const std::string &name) {
    return x::errors::Error(
        transport::UNREACHABLE_ERROR,
        "Another program keeps " + name + " for itself. Close the other program."
    );
}

x::errors::Error
unreachable_data_bitrate(const std::string &name, const std::uint32_t bitrate) {
    return x::errors::Error(
        transport::CONFIG_ERROR,
        "Interface " + name + " cannot run its CAN FD data phase at " +
            std::to_string(bitrate) + " bit/s. Change the data bitrate of the bus."
    );
}

x::errors::Error
wrong_backend(const synnax::can::bus::Bus &bus, const std::string &opens) {
    return x::errors::Error(
        transport::CONFIG_ERROR,
        "This Driver opens " + opens + ", but the bus uses " + describe(bus.adapter) +
            ". Edit the bus, and pick an interface that this Driver finds."
    );
}

x::errors::Error queue_full(const std::string &name) {
    return x::errors::Error(
        transport::UNREACHABLE_ERROR,
        "Interface " + name +
            " cannot queue more frames. Check that another node on the bus "
            "acknowledges frames, and that its bitrate matches the bus."
    );
}
}
