// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstddef>
#include <cstdint>
#include <memory>
#include <optional>
#include <span>
#include <string>
#include <utility>
#include <vector>

#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "driver/transport/errors.h"

namespace driver::can::gs_usb {
/// @brief BUSY_ERROR is the error of a device that another program has open.
inline const x::errors::Error BUSY_ERROR = transport::UNREACHABLE_ERROR.sub("busy");

/// @brief MAX_TRANSFER is the size of the longest transfer that a read can give.
constexpr std::size_t MAX_TRANSFER = 512;

/// @brief Device is an open USB device that speaks the gs_usb protocol. One thread
/// reads from it, while others write and send control requests. Each error is a
/// transport::UNREACHABLE_ERROR with the text of the operating system.
class Device {
public:
    virtual ~Device() = default;

    /// @brief sends data with the control request and its value.
    virtual x::errors::Error send(
        std::uint8_t request,
        std::uint16_t value,
        std::span<const std::uint8_t> data
    ) = 0;

    /// @brief reads the answer of the control request and its value into out.
    /// @returns the number of bytes in the answer.
    virtual std::pair<std::size_t, x::errors::Error>
    receive(std::uint8_t request, std::uint16_t value, std::span<std::uint8_t> out) = 0;

    /// @brief reads the next transfer of the device into out, which holds MAX_TRANSFER
    /// bytes. The device can send several transfers between two reads.
    /// @returns the number of bytes in the transfer, or 0 when none came in timeout.
    virtual std::pair<std::size_t, x::errors::Error>
    read(std::span<std::uint8_t> out, x::telem::TimeSpan timeout) = 0;

    /// @brief queues transfer for the device, and waits up to timeout while the queue
    /// is full. A later call gives the error of a transfer that fails in the queue.
    virtual x::errors::Error
    write(std::span<const std::uint8_t> transfer, x::telem::TimeSpan timeout) = 0;
};

/// @brief Listed is a USB device of the host that speaks the gs_usb protocol.
struct Listed {
    /// @brief path opens the device, or is empty when the host has no driver for it. No
    /// two devices have the same path at once.
    std::string path;
    /// @brief product is the USB product string.
    std::optional<std::string> product;
    /// @brief serial is the USB serial number, or nothing when the device has none.
    std::optional<std::string> serial;
};

/// @brief Host finds and opens the USB devices of the host that speak the gs_usb
/// protocol. It is safe for concurrent use.
class Host {
public:
    virtual ~Host() = default;

    /// @returns transport::CRITICAL_ERROR when the host cannot list its devices.
    virtual std::pair<std::vector<Listed>, x::errors::Error> list() = 0;

    /// @brief opens the device at path.
    /// @returns BUSY_ERROR when another program has it open, and
    /// transport::UNREACHABLE_ERROR when it does not open.
    virtual std::pair<std::unique_ptr<Device>, x::errors::Error>
    open(const std::string &path) = 0;
};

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
