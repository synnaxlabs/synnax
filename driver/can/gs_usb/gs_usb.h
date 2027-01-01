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
#include <memory>
#include <utility>
#include <vector>

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"

#include "driver/can/gs_usb/usb.h"
#include "driver/can/port.h"
#include "driver/transport/connection.h"

namespace driver::can::gs_usb {
/// @brief Adapters is the adapters that the ports of a Backend have open.
class Adapters;

/// @brief Backend opens the channels of the USB adapters that speak the gs_usb
/// protocol, such as the ones with candleLight firmware. Each channel is an interface,
/// and the ports of one adapter share its USB device. The adapter sends back each frame
/// when its controller takes it, before another node acknowledges it, so a port reads a
/// frame that it wrote even when no node is there.
class Backend final : public can::Backend {
    std::shared_ptr<Adapters> adapters;
    transport::Clock now;

public:
    /// @param host the USB devices of the host.
    /// @param now the clock that times the polls of the state of a controller, and the
    /// warnings about late reads.
    explicit Backend(
        std::shared_ptr<Host> host,
        transport::Clock now = std::chrono::steady_clock::now
    );

    /// @brief lists each channel of each adapter. An adapter that another program has
    /// open gives one channel, because the Driver cannot count them.
    Listing list() override;

    x::errors::Error verify(const synnax::can::bus::Bus &bus) override;

    std::pair<std::unique_ptr<Port>, x::errors::Error>
    open(const synnax::can::bus::Bus &bus, const std::vector<Filter> &filters) override;
};
}
