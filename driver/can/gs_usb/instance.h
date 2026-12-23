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

namespace driver::can::gs_usb {
/// @brief Instance is what the instance ID of a USB device on Windows tells about it.
struct Instance {
    std::uint16_t vendor = 0;
    std::uint16_t product = 0;
    /// @brief interface_number is the USB interface of a part of a composite device.
    std::optional<std::uint8_t> interface_number;
    /// @brief serial is the USB serial number. A device with none, and each part of a
    /// composite device, has an identifier that Windows makes instead.
    std::optional<std::string> serial;

    /// @returns true when the USB identifiers are the ones of an adapter that speaks
    /// the gs_usb protocol on the interface.
    [[nodiscard]] bool speaks_gs_usb() const;
};

/// @returns the parts of the instance ID of a USB device, such as
/// USB\VID_1D50&PID_606F\0042002F3033510D35323839, or nothing for an ID of another
/// form.
std::optional<Instance> parse_instance(const std::string &id);
}
