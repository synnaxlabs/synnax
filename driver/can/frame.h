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
#include <span>
#include <utility>

#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/errors/errors.h"

#include "driver/bus/device.h"
#include "driver/bus/sender.h"

namespace driver::can {
/// @brief CLASSIC_SIZE is the size of a classic frame, as the Linux CAN_MTU.
constexpr std::size_t CLASSIC_SIZE = 16;
/// @brief FD_SIZE is the size of a CAN FD frame, as the Linux CANFD_MTU.
constexpr std::size_t FD_SIZE = 72;
/// @brief LENGTH_OFFSET is the offset of the payload length in a frame.
constexpr std::size_t LENGTH_OFFSET = 4;
/// @brief FLAGS_OFFSET is the offset of the CAN FD flags in a frame.
constexpr std::size_t FLAGS_OFFSET = 5;
/// @brief DATA_OFFSET is the offset of the payload in a frame.
constexpr std::size_t DATA_OFFSET = 8;
/// @brief MAX_CLASSIC_LENGTH is the largest payload of a classic frame.
constexpr std::size_t MAX_CLASSIC_LENGTH = 8;
/// @brief MAX_FD_LENGTH is the largest payload of a CAN FD frame.
constexpr std::size_t MAX_FD_LENGTH = 64;

/// @brief EXTENDED_FLAG marks a 29-bit identifier in the first word of a frame.
constexpr std::uint32_t EXTENDED_FLAG = 0x80000000U;
/// @brief REMOTE_FLAG marks a remote frame in the first word of a frame.
constexpr std::uint32_t REMOTE_FLAG = 0x40000000U;
/// @brief ERROR_FLAG marks an error frame in the first word of a frame.
constexpr std::uint32_t ERROR_FLAG = 0x20000000U;
/// @brief STANDARD_MASK holds the bits of an 11-bit identifier.
constexpr std::uint32_t STANDARD_MASK = 0x7FFU;
/// @brief EXTENDED_MASK holds the bits of a 29-bit identifier.
constexpr std::uint32_t EXTENDED_MASK = 0x1FFFFFFFU;
/// @brief BITRATE_SWITCH_FLAG marks a CAN FD frame that sends its payload at the data
/// bitrate.
constexpr std::uint8_t BITRATE_SWITCH_FLAG = 0x01;
/// @brief FD_FLAG marks a CAN FD frame.
constexpr std::uint8_t FD_FLAG = 0x04;

/// @brief Frame is a data or remote frame read from a CAN bus. Frames hold the Linux
/// SocketCAN layout on every platform: the identifier and its flags as a host-order
/// word, the payload length at LENGTH_OFFSET, the CAN FD flags at FLAGS_OFFSET, and the
/// payload at DATA_OFFSET.
struct Frame {
    /// @brief id is the arbitration identifier, with no flags.
    std::uint32_t id = 0;
    /// @brief extended is true when id is a 29-bit identifier.
    bool extended = false;
    /// @brief remote is true for a remote frame, which has no payload.
    bool remote = false;
    /// @brief data is the payload, valid while the bytes of the frame are.
    std::span<const std::uint8_t> data;
};

/// @brief parses a frame from the bytes of one read.
/// @returns VALIDATION when bytes is not CLASSIC_SIZE or FD_SIZE long, or its payload
/// length does not fit the frame.
std::pair<Frame, x::errors::Error> parse(std::span<const std::uint8_t> bytes);

/// @returns the CAN identifier of msg, or nullptr when msg has none.
const synnax::icd::CANIdentifier *identifier(const synnax::icd::Message &msg);

/// @brief checks that the CAN device dev can carry the frames of message msg of ic.
/// @returns CONFIGURATION_ERROR when msg is a CAN FD frame and dev has no CAN FD.
x::errors::Error check_fd(
    const bus::Device<synnax::can::bus::Bus> &dev,
    const synnax::icd::ICD &ic,
    const synnax::icd::Message &msg
);

/// @brief header is the bus::Header of a CAN socket: it puts each payload of message
/// msg of ic in a frame with the CAN identifier of msg. A CAN FD payload pads with
/// zeros to the next length that a CAN FD frame can hold.
/// @returns CONFIGURATION_ERROR when msg has no CAN identifier. The Encode returns
/// VALIDATION when a payload does not fit one frame.
std::pair<bus::Encode, x::errors::Error>
header(const synnax::icd::ICD &ic, const synnax::icd::Message &msg);

/// @brief Filter selects the frames whose first word, masked with mask, equals id
/// masked with mask, as the Linux can_filter does.
struct Filter {
    /// @brief id is the identifier and the flags to match.
    std::uint32_t id = 0;
    /// @brief mask is the bits of id to compare.
    std::uint32_t mask = 0;

    bool operator==(const Filter &) const = default;
};

/// @brief returns the filter of the data frames that match can.
Filter filter(const synnax::icd::CANIdentifier &can);

/// @brief returns the filter of the data frames of message msg of ic.
/// @returns CONFIGURATION_ERROR when msg has no CAN identifier, with the text that
/// header gives.
std::pair<Filter, x::errors::Error>
filter(const synnax::icd::ICD &ic, const synnax::icd::Message &msg);
}
