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
#include <functional>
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

/// @brief Read is what one read of a Device gives.
struct Read {
    /// @brief size is the number of bytes in the transfer, or 0 when none came.
    std::size_t size = 0;
    /// @brief starved is true when the host had no read left for the transfers after
    /// this one, so the device may have lost some.
    bool starved = false;
};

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
    /// bytes, and waits up to timeout for it. The device can send several transfers
    /// between two reads.
    virtual std::pair<Read, x::errors::Error>
    read(std::span<std::uint8_t> out, x::telem::TimeSpan timeout) = 0;

    /// @brief queues transfer for the device, and waits up to timeout while the queue
    /// is full. A later call gives the error of a transfer that fails in the queue.
    virtual x::errors::Error
    write(std::span<const std::uint8_t> transfer, x::telem::TimeSpan timeout) = 0;

    /// @brief makes the device call release when the host asks to remove it, while the
    /// device still works and before it closes. Release runs on a thread of the host,
    /// and gets the error that each later call gives. A call with nullptr returns after
    /// a release that runs.
    virtual void
    on_remove_request(std::function<void(const x::errors::Error &)> release) = 0;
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
}
