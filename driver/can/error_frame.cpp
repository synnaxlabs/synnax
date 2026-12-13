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
#include <cstring>
#include <span>

#include "driver/can/error_frame.h"
#include "driver/can/frame.h"
#include "driver/can/port.h"

namespace driver::can {
namespace {
/// @brief EVENT_OFFSET is the offset of the controller event in an error frame.
constexpr std::size_t EVENT_OFFSET = DATA_OFFSET + 1;
/// @brief TX_OFFSET is the offset of the transmit error counter in an error frame.
constexpr std::size_t TX_OFFSET = DATA_OFFSET + 6;
/// @brief RX_OFFSET is the offset of the receive error counter in an error frame.
constexpr std::size_t RX_OFFSET = DATA_OFFSET + 7;
}

ErrorFrame parse_error(const std::span<const std::uint8_t, CLASSIC_SIZE> bytes) {
    std::uint32_t word = 0;
    std::memcpy(&word, bytes.data(), sizeof(word));
    ErrorFrame f{
        .bus_error = (word & (PROTOCOL_CLASS | ACK_CLASS | BUS_ERROR_CLASS)) != 0,
    };
    if ((word & COUNTERS_CLASS) != 0)
        f.errors = {.tx = bytes[TX_OFFSET], .rx = bytes[RX_OFFSET]};
    if ((word & CONTROLLER_CLASS) != 0) {
        const auto event = bytes[EVENT_OFFSET];
        f.overrun = (event & OVERRUN_EVENT) != 0;
        if ((event & PASSIVE_EVENT) != 0)
            f.state = ErrorState::PASSIVE;
        else if ((event & WARNING_EVENT) != 0)
            f.state = ErrorState::WARNING;
        else if ((event & ACTIVE_EVENT) != 0)
            f.state = ErrorState::ACTIVE;
    }
    if ((word & RESTARTED_CLASS) != 0) f.state = ErrorState::ACTIVE;
    if ((word & BUS_OFF_CLASS) != 0) f.state = ErrorState::BUS_OFF;
    return f;
}
}
