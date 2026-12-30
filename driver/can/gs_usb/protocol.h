// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <array>
#include <cstddef>
#include <cstdint>
#include <optional>
#include <span>
#include <vector>

#include "driver/can/error_frame.h"
#include "driver/can/frame.h"
#include "driver/can/port.h"
#include "driver/can/timing.h"

namespace driver::can::gs_usb {
/// @brief REQUEST_HOST_FORMAT sends HOST_FORMAT, which asks for little-endian numbers.
constexpr std::uint8_t REQUEST_HOST_FORMAT = 0;
/// @brief REQUEST_TIMING sets the bit timing of a channel.
constexpr std::uint8_t REQUEST_TIMING = 1;
/// @brief REQUEST_MODE starts a channel or takes it off the bus.
constexpr std::uint8_t REQUEST_MODE = 2;
/// @brief REQUEST_LIMITS gives the Limits of a channel.
constexpr std::uint8_t REQUEST_LIMITS = 4;
/// @brief REQUEST_CONFIG gives the number of channels of the adapter.
constexpr std::uint8_t REQUEST_CONFIG = 5;
/// @brief REQUEST_DATA_TIMING sets the bit timing of the CAN FD data phase.
constexpr std::uint8_t REQUEST_DATA_TIMING = 10;
/// @brief REQUEST_FD_LIMITS gives the Limits of a channel with its CAN FD data phase.
constexpr std::uint8_t REQUEST_FD_LIMITS = 11;
/// @brief REQUEST_STATE gives the State of a channel.
constexpr std::uint8_t REQUEST_STATE = 14;

/// @brief FEATURE_LISTEN_ONLY is a channel that can stay silent on the bus. Each
/// feature is also the flag that turns it on when the channel starts.
constexpr std::uint32_t FEATURE_LISTEN_ONLY = 1U << 0;
/// @brief FEATURE_TIMESTAMPS is a channel that gives the time of each frame on the
/// clock of the adapter.
constexpr std::uint32_t FEATURE_TIMESTAMPS = 1U << 4;
/// @brief FEATURE_FD is a channel that carries CAN FD frames.
constexpr std::uint32_t FEATURE_FD = 1U << 8;
/// @brief FEATURE_FD_LIMITS is a channel that answers REQUEST_FD_LIMITS.
constexpr std::uint32_t FEATURE_FD_LIMITS = 1U << 10;
/// @brief FEATURE_BUS_ERRORS is a channel that reports each error on the bus.
constexpr std::uint32_t FEATURE_BUS_ERRORS = 1U << 12;
/// @brief FEATURE_STATE is a channel that answers REQUEST_STATE.
constexpr std::uint32_t FEATURE_STATE = 1U << 13;

/// @brief HOST_FORMAT is the number 0xBEEF in the byte order of the Driver.
constexpr std::array<std::uint8_t, 4> HOST_FORMAT{0xEF, 0xBE, 0x00, 0x00};
/// @brief CONFIG_SIZE is the size of the answer to REQUEST_CONFIG.
constexpr std::size_t CONFIG_SIZE = 12;
/// @brief LIMITS_SIZE is the size of the answer to REQUEST_LIMITS.
constexpr std::size_t LIMITS_SIZE = 40;
/// @brief FD_LIMITS_SIZE is the size of the answer to REQUEST_FD_LIMITS.
constexpr std::size_t FD_LIMITS_SIZE = 72;
/// @brief STATE_SIZE is the size of the answer to REQUEST_STATE.
constexpr std::size_t STATE_SIZE = 12;

/// @returns the number of channels of an adapter, from its answer to REQUEST_CONFIG.
std::size_t parse_channels(std::span<const std::uint8_t, CONFIG_SIZE> bytes);

/// @brief Limits is what a channel can do.
struct Limits {
    std::uint32_t features = 0;
    /// @brief nominal is the bit timings of classic frames, and of the part of a CAN FD
    /// frame that has no data.
    TimingLimits nominal;
    /// @brief data is the bit timings of the data phase of a CAN FD frame.
    TimingLimits data;

    /// @returns true when the channel has feature.
    [[nodiscard]] bool has(const std::uint32_t feature) const {
        return (this->features & feature) != 0;
    }
};

/// @returns the limits of a channel, from its answer to REQUEST_FD_LIMITS, or from its
/// answer to REQUEST_LIMITS with zeros after it.
Limits parse_limits(std::span<const std::uint8_t, FD_LIMITS_SIZE> bytes);

/// @returns the data of REQUEST_TIMING and REQUEST_DATA_TIMING.
std::vector<std::uint8_t> encode_timing(const BitTiming &timing);

/// @returns the data of REQUEST_MODE that starts a channel with the features in flags.
std::vector<std::uint8_t> encode_start(std::uint32_t flags);

/// @returns the data of REQUEST_MODE that takes a channel off the bus.
std::vector<std::uint8_t> encode_reset();

/// @brief State is the state of the controller of a channel.
struct State {
    /// @brief error is nothing when the controller is not on the bus at all.
    std::optional<ErrorState> error;
    ErrorCounters counters;

    bool operator==(const State &) const = default;
};

/// @returns the state of a channel, from its answer to REQUEST_STATE.
State parse_state(std::span<const std::uint8_t, STATE_SIZE> bytes);

/// @brief Transfer is one transfer of an adapter to the host.
struct Transfer {
    std::uint8_t channel = 0;
    /// @brief echo is the tag of a frame that the host sent and the adapter put on the
    /// bus, or nothing for a frame of another node. An echo can leave out its payload.
    std::optional<std::uint32_t> echo;
    /// @brief at is the low 32 bits of the time on the clock of the adapter, in
    /// microseconds, or nothing when the transfer has no room for one.
    std::optional<std::uint32_t> at;
    /// @brief overrun is true when the adapter lost frames since the last transfer.
    bool overrun = false;
    Frame frame;
    /// @brief error is what an error frame reports, or nothing for another frame.
    std::optional<ErrorFrame> error;
};

/// @returns the transfer in bytes, or nothing when bytes is too short for its frame.
std::optional<Transfer> parse_transfer(std::span<const std::uint8_t> bytes);

/// @brief replaces out with the transfer that makes channel send frame.
/// @param echo the tag that the adapter sends back with the frame.
void encode_transfer(
    const Frame &frame,
    std::uint8_t channel,
    std::uint32_t echo,
    std::vector<std::uint8_t> &out
);
}
