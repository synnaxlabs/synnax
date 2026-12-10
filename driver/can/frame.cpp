// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <array>
#include <cstring>
#include <string>
#include <variant>

#include "driver/can/frame.h"
#include "driver/errors/errors.h"

namespace driver::can {
namespace {
/// @brief FD_LENGTHS are the payload lengths above MAX_CLASSIC_LENGTH that a CAN FD
/// frame can hold.
constexpr std::array<std::size_t, 7> FD_LENGTHS = {12, 16, 20, 24, 32, 48, 64};

/// @returns the smallest payload length of a CAN FD frame that holds n bytes.
std::size_t fd_length(const std::size_t n) {
    if (n <= MAX_CLASSIC_LENGTH) return n;
    return *std::ranges::find_if(FD_LENGTHS, [n](const std::size_t l) {
        return l >= n;
    });
}

/// @returns the CONFIGURATION_ERROR of message msg of ic with no CAN identifier.
x::errors::Error
no_identifier(const synnax::icd::ICD &ic, const synnax::icd::Message &msg) {
    return x::errors::Error(
        driver::errors::CONFIGURATION_ERROR,
        "message " + msg.name + " of ICD " + ic.name +
            " has no CAN identifier, so a CAN task cannot match or send its frames"
    );
}
}

std::pair<Frame, x::errors::Error> parse(const std::span<const std::uint8_t> bytes) {
    if (bytes.size() != CLASSIC_SIZE && bytes.size() != FD_SIZE)
        return {
            Frame{},
            x::errors::Error(
                x::errors::VALIDATION,
                "a CAN frame has " + std::to_string(CLASSIC_SIZE) + " or " +
                    std::to_string(FD_SIZE) + " bytes, not " +
                    std::to_string(bytes.size())
            ),
        };
    std::uint32_t word = 0;
    std::memcpy(&word, bytes.data(), sizeof(word));
    const std::size_t length = bytes[LENGTH_OFFSET];
    if (length > bytes.size() - DATA_OFFSET)
        return {
            Frame{},
            x::errors::Error(
                x::errors::VALIDATION,
                "a CAN frame of " + std::to_string(bytes.size()) +
                    " bytes cannot hold a payload of " + std::to_string(length)
            ),
        };
    Frame f;
    f.extended = (word & EXTENDED_FLAG) != 0;
    f.remote = (word & REMOTE_FLAG) != 0;
    f.id = word & (f.extended ? EXTENDED_MASK : STANDARD_MASK);
    if (!f.remote) f.data = bytes.subspan(DATA_OFFSET, length);
    return {f, x::errors::NIL};
}

const synnax::icd::CANIdentifier *identifier(const synnax::icd::Message &msg) {
    const auto *binary = std::get_if<synnax::icd::BinaryPayload>(&msg.payload);
    if (binary == nullptr || !binary->identifier.has_value()) return nullptr;
    return std::get_if<synnax::icd::CANIdentifier>(&*binary->identifier);
}

x::errors::Error check_fd(
    const bus::Device<synnax::can::Properties> &dev,
    const synnax::icd::ICD &ic,
    const synnax::icd::Message &msg
) {
    const auto *can = identifier(msg);
    if (can == nullptr || !can->fd || dev.props.fd.has_value()) return x::errors::NIL;
    return x::errors::Error(
        driver::errors::CONFIGURATION_ERROR,
        "message " + msg.name + " of ICD " + ic.name +
            " is a CAN FD frame, but device " + dev.name + " has no CAN FD"
    );
}

std::pair<bus::Encode, x::errors::Error>
header(const synnax::icd::ICD &ic, const synnax::icd::Message &msg) {
    const auto *can = identifier(msg);
    if (can == nullptr) return {nullptr, no_identifier(ic, msg)};
    std::uint32_t word = can->id & (can->extended ? EXTENDED_MASK : STANDARD_MASK);
    if (can->extended) word |= EXTENDED_FLAG;
    std::uint8_t flags = 0;
    if (can->fd) flags = FD_FLAG;
    if (can->fd && can->bitrate_switched) flags |= BITRATE_SWITCH_FLAG;
    const bool fd = can->fd;
    return {
        [word, flags, fd](
            const std::span<const std::uint8_t> payload,
            std::vector<std::uint8_t> &out
        ) {
            const auto max = fd ? MAX_FD_LENGTH : MAX_CLASSIC_LENGTH;
            if (payload.size() > max)
                return x::errors::Error(
                    x::errors::VALIDATION,
                    "a payload of " + std::to_string(payload.size()) +
                        " bytes does not fit in a " + (fd ? "CAN FD" : "classic CAN") +
                        " frame, which holds at most " + std::to_string(max)
                );
            const auto at = out.size();
            out.resize(at + (fd ? FD_SIZE : CLASSIC_SIZE), 0);
            std::memcpy(out.data() + at, &word, sizeof(word));
            out[at + LENGTH_OFFSET] = static_cast<std::uint8_t>(
                fd ? fd_length(payload.size()) : payload.size()
            );
            out[at + FLAGS_OFFSET] = flags;
            std::ranges::copy(payload, out.begin() + at + DATA_OFFSET);
            return x::errors::NIL;
        },
        x::errors::NIL,
    };
}

Filter filter(const synnax::icd::CANIdentifier &can) {
    const auto width = can.extended ? EXTENDED_MASK : STANDARD_MASK;
    Filter f{
        .id = can.id & width,
        .mask = (can.mask.value_or(width) & width) | EXTENDED_FLAG | REMOTE_FLAG,
    };
    if (can.extended) f.id |= EXTENDED_FLAG;
    return f;
}

std::pair<Filter, x::errors::Error>
filter(const synnax::icd::ICD &ic, const synnax::icd::Message &msg) {
    const auto *can = identifier(msg);
    if (can == nullptr) return {Filter{}, no_identifier(ic, msg)};
    return {filter(*can), x::errors::NIL};
}
}
