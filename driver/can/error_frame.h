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
#include <span>

#include "driver/can/port.h"

namespace driver::can {
/// @brief CONTROLLER_CLASS marks an error frame that holds a controller event, as the
/// Linux CAN_ERR_CRTL.
constexpr std::uint32_t CONTROLLER_CLASS = 0x00000004U;
/// @brief PROTOCOL_CLASS marks a protocol error, as the Linux CAN_ERR_PROT.
constexpr std::uint32_t PROTOCOL_CLASS = 0x00000008U;
/// @brief ACK_CLASS marks a sent frame that no node acknowledged, as the Linux
/// CAN_ERR_ACK.
constexpr std::uint32_t ACK_CLASS = 0x00000020U;
/// @brief BUS_OFF_CLASS marks a controller that left the bus, as the Linux
/// CAN_ERR_BUSOFF.
constexpr std::uint32_t BUS_OFF_CLASS = 0x00000040U;
/// @brief BUS_ERROR_CLASS marks an error on the bus, as the Linux CAN_ERR_BUSERROR.
constexpr std::uint32_t BUS_ERROR_CLASS = 0x00000080U;
/// @brief RESTARTED_CLASS marks a controller that came back from bus-off, as the Linux
/// CAN_ERR_RESTARTED.
constexpr std::uint32_t RESTARTED_CLASS = 0x00000100U;
/// @brief COUNTERS_CLASS marks an error frame that holds the error counters, as the
/// Linux CAN_ERR_CNT, which older kernels do not have.
constexpr std::uint32_t COUNTERS_CLASS = 0x00000200U;
/// @brief ERROR_CLASSES is every class that parse_error reads.
constexpr std::uint32_t ERROR_CLASSES = CONTROLLER_CLASS | PROTOCOL_CLASS | ACK_CLASS |
                                        BUS_OFF_CLASS | BUS_ERROR_CLASS |
                                        RESTARTED_CLASS | COUNTERS_CLASS;

/// @brief OVERRUN_EVENT marks received frames that the controller lost, as the Linux
/// CAN_ERR_CRTL_RX_OVERFLOW.
constexpr std::uint8_t OVERRUN_EVENT = 0x01;
/// @brief WARNING_EVENT holds the Linux CAN_ERR_CRTL_RX_WARNING and
/// CAN_ERR_CRTL_TX_WARNING.
constexpr std::uint8_t WARNING_EVENT = 0x04 | 0x08;
/// @brief PASSIVE_EVENT holds the Linux CAN_ERR_CRTL_RX_PASSIVE and
/// CAN_ERR_CRTL_TX_PASSIVE.
constexpr std::uint8_t PASSIVE_EVENT = 0x10 | 0x20;
/// @brief ACTIVE_EVENT marks a controller that is error active again, as the Linux
/// CAN_ERR_CRTL_ACTIVE.
constexpr std::uint8_t ACTIVE_EVENT = 0x40;

/// @brief ErrorFrame is what one SocketCAN error frame reports.
struct ErrorFrame {
    /// @brief state is the new state of the controller, or nothing when the state did
    /// not change.
    std::optional<ErrorState> state;
    /// @brief errors holds the error counters of the controller, or nothing when the
    /// frame has none.
    std::optional<ErrorCounters> errors;
    /// @brief bus_error is true when the controller saw an error on the bus.
    bool bus_error = false;
    /// @brief overrun is true when the controller lost received frames.
    bool overrun = false;

    bool operator==(const ErrorFrame &) const = default;
};

/// @brief reads a SocketCAN error frame of CLASSIC_SIZE bytes, whose first word has
/// ERROR_FLAG.
ErrorFrame parse_error(std::span<const std::uint8_t, CLASSIC_SIZE> bytes);
}
