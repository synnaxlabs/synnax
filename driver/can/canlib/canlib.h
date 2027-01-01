// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <chrono>
#include <cstdint>
#include <memory>
#include <utility>
#include <vector>

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/lib/lazy.h"
#include "x/cpp/telem/telem.h"

#include "driver/can/canlib/api.h"
#include "driver/can/port.h"
#include "driver/transport/connection.h"

namespace driver::can::canlib {
/// @brief STATE_PERIOD is how often a port asks its adapter for the state of the
/// controller. The adapter answers later, so a read can give a state this old.
inline constexpr x::telem::TimeSpan STATE_PERIOD = 100 * x::telem::MILLISECOND;
/// @brief CONFIRM_WAIT is how long each answer of the adapter must give a better state
/// before a port gives it. On a bad bus, a Kvaser Leaf leaves each bus-off by itself in
/// about 20 ms, and an answer can be older than the controller's state.
inline constexpr x::telem::TimeSpan CONFIRM_WAIT = 100 * x::telem::MILLISECOND;
/// @brief CONFIRM_PERIOD is how often a port asks its adapter for the state while a
/// better state waits.
inline constexpr x::telem::TimeSpan CONFIRM_PERIOD = 10 * x::telem::MILLISECOND;
/// @brief STATISTICS_PERIOD is how often a port asks its adapter for the bus load.
/// Kvaser adapters measure it about once a second.
inline constexpr x::telem::TimeSpan STATISTICS_PERIOD = x::telem::SECOND;
/// @brief QUEUE_SIZE is the number of messages that CANlib holds between two reads of a
/// port: about 0.2 s of the shortest classic frames at 1 Mbit/s.
constexpr std::uint32_t QUEUE_SIZE = 4096;

class Host;

/// @brief Backend opens the interfaces of Kvaser adapters through Kvaser's CANlib,
/// virtual ones included. It loads the library on first use. A bus finds its interface
/// by the EAN and the serial number of the adapter, because the channel numbers of
/// CANlib change when an adapter comes or goes. Each read of a port gives the frames of
/// the interface with the times of the clock of the adapter. Other programs can share
/// the interface, and the first one to open it sets its bitrate and its mode.
class Backend final : public can::Backend {
    x::lib::Lazy<Host> host;
    transport::Clock now;

public:
    /// @param load loads the library. Specs give a fake.
    /// @param now the clock of the periods of each port.
    explicit Backend(
        x::lib::Lazy<API>::Loader load = [] { return canlib::load(); },
        transport::Clock now = std::chrono::steady_clock::now
    );

    ~Backend() override;

    Listing list() override;

    x::errors::Error verify(const synnax::can::bus::Bus &bus) override;

    std::pair<std::unique_ptr<Port>, x::errors::Error>
    open(const synnax::can::bus::Bus &bus, const std::vector<Filter> &filters) override;
};
}
