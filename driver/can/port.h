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
#include <memory>
#include <utility>
#include <vector>

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "driver/can/frame.h"

namespace driver::can {
/// @brief BATCH_SIZE is the most frames that one read of a port gives.
constexpr std::size_t BATCH_SIZE = 1024;

/// @brief Batch is what one read of a port gives.
struct Batch {
    /// @brief frames is the frames that arrived, in order.
    std::vector<Frame> frames;
    /// @brief dropped is the number of frames that the host dropped since the last
    /// read, because they arrived faster than the port read them.
    std::size_t dropped = 0;
};

/// @brief Port is an open interface of a CAN adapter. One thread reads from it and sets
/// its filters while another writes to it. No two threads read, or write, at once.
class Port {
public:
    virtual ~Port() = default;

    /// @brief replaces the contents of batch with the frames that arrive within
    /// timeout, and then the frames that the port holds, up to BATCH_SIZE. Each frame
    /// holds the host time at which it arrived. The frames include the ones that write
    /// sent, after the adapter sends them, so read tasks record the frames of write
    /// tasks on the same bus.
    /// @returns transport::UNREACHABLE_ERROR when the interface goes down, goes
    /// bus-off, or is removed. batch then holds the frames that came before the error.
    virtual x::errors::Error read(Batch &batch, x::telem::TimeSpan timeout) = 0;

    /// @brief sends frame, and waits up to timeout while the send queue of the adapter
    /// is full.
    /// @returns transport::UNREACHABLE_ERROR when the interface fails, or when the
    /// queue stays full for timeout.
    virtual x::errors::Error write(const Frame &frame, x::telem::TimeSpan timeout) = 0;

    /// @brief makes the port read only the frames that match one of filters. Empty
    /// reads no frames.
    /// @returns transport::CONFIG_ERROR when the adapter refuses the filters.
    virtual x::errors::Error set_filters(const std::vector<Filter> &filters) = 0;

    /// @brief closes the port. No call may run on the port during or after the close.
    virtual void close() = 0;
};

/// @brief Backend opens the interfaces of one kind of CAN adapter, such as SocketCAN.
/// It is safe for concurrent use.
class Backend {
public:
    virtual ~Backend() = default;

    /// @brief opens the interface of the adapter of bus. The port reads no frames until
    /// its filters are set.
    /// @returns transport::UNREACHABLE_ERROR while the interface is missing, down, or
    /// bus-off, transport::CONFIG_ERROR when its settings differ from bus, and
    /// transport::CRITICAL_ERROR when reopening cannot fix the failure.
    virtual std::pair<std::unique_ptr<Port>, x::errors::Error>
    open(const synnax::can::bus::Bus &bus) = 0;
};
}
