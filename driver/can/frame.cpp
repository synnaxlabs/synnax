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
#include <cstddef>
#include <cstring>
#include <format>
#include <string>
#include <variant>
#include <vector>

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

/// @returns the first word of f in the SocketCAN layout: the identifier and its flags.
std::uint32_t word(const Frame &f) {
    std::uint32_t w = f.id;
    if (f.extended) w |= EXTENDED_FLAG;
    if (f.remote) w |= REMOTE_FLAG;
    return w;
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
    std::uint32_t w = 0;
    std::memcpy(&w, bytes.data(), sizeof(w));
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
    f.extended = (w & EXTENDED_FLAG) != 0;
    f.remote = (w & REMOTE_FLAG) != 0;
    f.id = w & (f.extended ? EXTENDED_MASK : STANDARD_MASK);
    f.fd = bytes.size() == FD_SIZE;
    f.bitrate_switched = f.fd && (bytes[FLAGS_OFFSET] & BITRATE_SWITCH_FLAG) != 0;
    if (!f.remote) {
        f.length = static_cast<std::uint8_t>(length);
        std::ranges::copy(bytes.subspan(DATA_OFFSET, length), f.data.begin());
    }
    return {f, x::errors::NIL};
}

std::size_t encode(const Frame &f, const std::span<std::uint8_t, FD_SIZE> out) {
    const auto size = f.fd ? FD_SIZE : CLASSIC_SIZE;
    std::ranges::fill(out, 0);
    const auto w = word(f);
    std::memcpy(out.data(), &w, sizeof(w));
    out[LENGTH_OFFSET] = f.length;
    if (f.fd) {
        out[FLAGS_OFFSET] = FD_FLAG;
        if (f.bitrate_switched) out[FLAGS_OFFSET] |= BITRATE_SWITCH_FLAG;
    }
    std::ranges::copy(f.payload(), out.begin() + DATA_OFFSET);
    return size;
}

const synnax::icd::CANIdentifier *identifier(const synnax::icd::Message &msg) {
    const auto *binary = std::get_if<synnax::icd::BinaryPayload>(&msg.payload);
    if (binary == nullptr || !binary->identifier.has_value()) return nullptr;
    return std::get_if<synnax::icd::CANIdentifier>(&*binary->identifier);
}

x::errors::Error check_fd(
    const bus::Device<synnax::can::bus::Bus> &dev,
    const synnax::icd::ICD &ic,
    const synnax::icd::Message &msg
) {
    const auto *can = identifier(msg);
    if (can == nullptr || !can->fd || dev.props.fd.has_value()) return x::errors::NIL;
    return x::errors::Error(
        driver::errors::CONFIGURATION_ERROR,
        "message " + msg.name + " of ICD " + ic.name +
            " is a CAN FD frame, but CAN bus " + dev.name + " has no CAN FD"
    );
}

std::pair<Frame, x::errors::Error> request_frame(
    const bus::Device<synnax::can::bus::Bus> &dev,
    const synnax::can::FrameRequest &request
) {
    const auto invalid = [&request](const std::string &why) {
        return std::pair{
            Frame{},
            x::errors::Error(
                driver::errors::CONFIGURATION_ERROR,
                std::format("the request with CAN ID 0x{:X} {}", request.id, why)
            ),
        };
    };
    if (request.fd && !dev.props.fd.has_value())
        return invalid("is a CAN FD frame, but CAN bus " + dev.name + " has no CAN FD");
    const auto n = request.data.size();
    if (n > (request.fd ? MAX_FD_LENGTH : MAX_CLASSIC_LENGTH) || fd_length(n) != n)
        return invalid(
            std::format(
                "has {} bytes of data, which no {} frame holds",
                n,
                request.fd ? "CAN FD" : "classic CAN"
            )
        );
    Frame f;
    f.id = request.id & (request.extended ? EXTENDED_MASK : STANDARD_MASK);
    f.extended = request.extended;
    f.fd = request.fd;
    f.bitrate_switched = request.fd && request.bitrate_switched;
    f.length = static_cast<std::uint8_t>(n);
    std::ranges::copy(request.data, f.data.begin());
    return {f, x::errors::NIL};
}

std::pair<bus::Encode, x::errors::Error>
header(const synnax::icd::ICD &ic, const synnax::icd::Message &msg) {
    const auto *can = identifier(msg);
    if (can == nullptr) return {nullptr, no_identifier(ic, msg)};
    if (!std::holds_alternative<synnax::icd::FrameTransport>(can->transport))
        return {
            nullptr,
            x::errors::Error(
                driver::errors::CONFIGURATION_ERROR,
                "message " + msg.name + " of ICD " + ic.name +
                    " can take several frames, but a CAN write task sends only "
                    "messages of one frame"
            ),
        };
    Frame tmpl;
    tmpl.id = can->id & (can->extended ? EXTENDED_MASK : STANDARD_MASK);
    tmpl.extended = can->extended;
    tmpl.fd = can->fd;
    tmpl.bitrate_switched = can->fd && can->bitrate_switched;
    return {
        [tmpl](
            const std::span<const std::uint8_t> payload,
            std::vector<std::uint8_t> &out
        ) {
            const auto max = tmpl.fd ? MAX_FD_LENGTH : MAX_CLASSIC_LENGTH;
            if (payload.size() > max)
                return x::errors::Error(
                    x::errors::VALIDATION,
                    "a payload of " + std::to_string(payload.size()) +
                        " bytes does not fit in a " +
                        (tmpl.fd ? "CAN FD" : "classic CAN") +
                        " frame, which holds at most " + std::to_string(max)
                );
            Frame f = tmpl;
            f.length = static_cast<std::uint8_t>(
                tmpl.fd ? fd_length(payload.size()) : payload.size()
            );
            std::ranges::copy(payload, f.data.begin());
            std::array<std::uint8_t, FD_SIZE> buf{};
            const auto size = encode(f, buf);
            out.insert(
                out.end(),
                buf.begin(),
                buf.begin() + static_cast<std::ptrdiff_t>(size)
            );
            return x::errors::NIL;
        },
        x::errors::NIL,
    };
}

bool Filter::matches(const Frame &f) const {
    return (word(f) & this->mask) == (this->id & this->mask);
}

bool Filter::matches(const std::uint32_t extended_id) const {
    return ((extended_id | EXTENDED_FLAG) & this->mask) == (this->id & this->mask);
}

Filter filter(const synnax::icd::CANIdentifier &can) {
    const auto width = can.extended ? EXTENDED_MASK : STANDARD_MASK;
    Filter f{
        .id = can.id & width,
        .mask = (can.mask.value_or(width) & width) | EXTENDED_FLAG | REMOTE_FLAG,
    };
    if (can.extended) f.id |= EXTENDED_FLAG;
    if (std::holds_alternative<synnax::icd::J1939Transport>(can.transport))
        f.mask &= ~PRIORITY_MASK;
    return f;
}

Selector selector(const synnax::icd::CANIdentifier &can) {
    Selector s{.filter = filter(can)};
    if (std::holds_alternative<synnax::icd::J1939Transport>(can.transport))
        s.transport = Transport::J1939;
    else if (std::holds_alternative<synnax::icd::FastPacketTransport>(can.transport))
        s.transport = Transport::FAST_PACKET;
    return s;
}

std::pair<Selector, x::errors::Error>
selector(const synnax::icd::ICD &ic, const synnax::icd::Message &msg) {
    const auto *can = identifier(msg);
    if (can == nullptr) return {Selector{}, no_identifier(ic, msg)};
    return {selector(*can), x::errors::NIL};
}
}
