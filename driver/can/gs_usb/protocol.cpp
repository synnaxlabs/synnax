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
#include <cstdint>
#include <cstring>
#include <optional>
#include <span>
#include <vector>

#include "x/cpp/binary/binary.h"

#include "driver/can/error_frame.h"
#include "driver/can/frame.h"
#include "driver/can/gs_usb/protocol.h"
#include "driver/can/port.h"
#include "driver/can/timing.h"

namespace driver::can::gs_usb {
namespace {
/// @brief RECEIVED is the tag of a frame that the host did not send.
constexpr std::uint32_t RECEIVED = 0xFFFFFFFFU;
/// @brief HEADER_SIZE is the size of a transfer before its payload.
constexpr std::size_t HEADER_SIZE = 12;

/// @brief OVERRUN_BIT marks a transfer of an adapter that lost frames.
constexpr std::uint8_t OVERRUN_BIT = 1U << 0;
/// @brief FD_BIT marks a CAN FD frame.
constexpr std::uint8_t FD_BIT = 1U << 1;
/// @brief BITRATE_SWITCH_BIT marks a CAN FD frame with its payload at the data bitrate.
constexpr std::uint8_t BITRATE_SWITCH_BIT = 1U << 2;

/// @returns the number of payload bytes of a frame with the length code of the bus.
std::size_t length_of(const std::uint8_t code, const bool fd) {
    if (code <= MAX_CLASSIC_LENGTH) return code;
    if (!fd) return MAX_CLASSIC_LENGTH;
    const auto at = code - MAX_CLASSIC_LENGTH - 1;
    return FD_LENGTHS.at(std::min<std::size_t>(at, FD_LENGTHS.size() - 1));
}

/// @returns the length code of the smallest frame that holds length payload bytes.
std::uint8_t code_of(const std::uint8_t length) {
    if (length <= MAX_CLASSIC_LENGTH) return length;
    const auto at = std::ranges::lower_bound(FD_LENGTHS, length) - FD_LENGTHS.begin();
    return static_cast<std::uint8_t>(MAX_CLASSIC_LENGTH + 1 + at);
}

/// @returns the next bit timing limits of reader, for a controller on clock.
TimingLimits read_limits(x::binary::Reader &reader, const std::uint32_t clock) {
    TimingLimits limits{.clock = clock};
    for (auto *field: {
             &limits.before_min,
             &limits.before_max,
             &limits.after_min,
             &limits.after_max,
             &limits.jump_max,
             &limits.prescaler_min,
             &limits.prescaler_max,
             &limits.prescaler_step,
         })
        *field = reader.uint32();
    return limits;
}

/// @returns numbers as the data of a control request.
std::vector<std::uint8_t> encode(const std::span<const std::uint32_t> numbers) {
    std::vector<std::uint8_t> out;
    x::binary::Writer writer(out, numbers.size_bytes());
    for (const auto n: numbers)
        writer.uint32(n);
    return out;
}
}

std::size_t parse_channels(const std::span<const std::uint8_t, CONFIG_SIZE> bytes) {
    constexpr std::size_t LAST_CHANNEL_OFFSET = 3;
    return std::size_t{bytes[LAST_CHANNEL_OFFSET]} + 1;
}

Limits parse_limits(const std::span<const std::uint8_t, FD_LIMITS_SIZE> bytes) {
    x::binary::Reader reader(bytes.data(), bytes.size());
    Limits limits{.features = reader.uint32()};
    const auto clock = reader.uint32();
    limits.nominal = read_limits(reader, clock);
    limits.data = limits.has(FEATURE_FD_LIMITS) ? read_limits(reader, clock)
                                                : limits.nominal;
    return limits;
}

std::vector<std::uint8_t> encode_timing(const BitTiming &timing) {
    // The adapter adds the propagation and the first phase segment.
    const auto propagation = timing.before / 2;
    return encode(
        std::array{
            propagation,
            timing.before - propagation,
            timing.after,
            timing.jump,
            timing.prescaler,
        }
    );
}

std::vector<std::uint8_t> encode_start(const std::uint32_t flags) {
    return encode(std::array{1U, flags});
}

std::vector<std::uint8_t> encode_reset() {
    return encode(std::array{0U, 0U});
}

State parse_state(const std::span<const std::uint8_t, STATE_SIZE> bytes) {
    constexpr std::array STATES{
        ErrorState::ACTIVE,
        ErrorState::WARNING,
        ErrorState::PASSIVE,
        ErrorState::BUS_OFF,
    };
    x::binary::Reader reader(bytes.data(), bytes.size());
    const auto state = reader.uint32();
    const auto rx = reader.uint32();
    const auto tx = reader.uint32();
    State s{
        .counters = {
            .tx = static_cast<std::uint16_t>(tx),
            .rx = static_cast<std::uint16_t>(rx),
        },
    };
    if (state < STATES.size()) s.error = STATES.at(state);
    return s;
}

std::optional<Transfer> parse_transfer(const std::span<const std::uint8_t> bytes) {
    if (bytes.size() < HEADER_SIZE) return std::nullopt;
    x::binary::Reader reader(bytes.data(), bytes.size());
    const auto tag = reader.uint32();
    const auto word = reader.uint32();
    const auto code = reader.uint8();
    Transfer t{.channel = reader.uint8()};
    const auto flags = reader.uint8();
    t.overrun = (flags & OVERRUN_BIT) != 0;
    const bool fd = (flags & FD_BIT) != 0;
    const auto room = fd ? MAX_FD_LENGTH : MAX_CLASSIC_LENGTH;
    if (const auto end = HEADER_SIZE + room;
        bytes.size() >= end + sizeof(std::uint32_t)) {
        x::binary::Reader time(bytes.data(), bytes.size(), end);
        t.at = time.uint32();
    }
    if (tag != RECEIVED) {
        t.echo = tag;
        return t;
    }
    const auto length = (word & REMOTE_FLAG) != 0 ? 0 : length_of(code, fd);
    if (bytes.size() < HEADER_SIZE + length) return std::nullopt;
    std::array<std::uint8_t, FD_SIZE> raw{};
    std::memcpy(raw.data(), &word, sizeof(word));
    raw[LENGTH_OFFSET] = static_cast<std::uint8_t>(length);
    if ((flags & BITRATE_SWITCH_BIT) != 0) raw[FLAGS_OFFSET] = BITRATE_SWITCH_FLAG;
    std::ranges::copy(bytes.subspan(HEADER_SIZE, length), raw.begin() + DATA_OFFSET);
    if ((word & ERROR_FLAG) != 0) {
        auto error = parse_error(std::span(raw).first<CLASSIC_SIZE>());
        // The adapter says that it is error active again with no event.
        if ((word & CONTROLLER_CLASS) != 0 && !error.overrun &&
            !error.state.has_value())
            error.state = ErrorState::ACTIVE;
        t.error = error;
        return t;
    }
    t.frame = parse(std::span(raw).first(fd ? FD_SIZE : CLASSIC_SIZE)).first;
    return t;
}

void encode_transfer(
    const Frame &frame,
    const std::uint8_t channel,
    const std::uint32_t echo,
    std::vector<std::uint8_t> &out
) {
    std::array<std::uint8_t, FD_SIZE> raw{};
    can::encode(frame, raw);
    std::uint32_t word = 0;
    std::memcpy(&word, raw.data(), sizeof(word));
    std::uint8_t flags = frame.fd ? FD_BIT : 0;
    if (frame.fd && frame.bitrate_switched) flags |= BITRATE_SWITCH_BIT;
    const auto room = frame.fd ? MAX_FD_LENGTH : MAX_CLASSIC_LENGTH;
    x::binary::Writer writer(out, HEADER_SIZE + room);
    writer.uint32(echo);
    writer.uint32(word);
    writer.uint8(code_of(frame.length));
    writer.uint8(channel);
    writer.uint8(flags);
    writer.uint8(0);
    writer.write(raw.data() + DATA_OFFSET, room);
}
}
