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
#include <memory>
#include <optional>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "driver/can/frame.h"
#include "driver/transport/errors.h"

namespace driver::can {
/// @brief BATCH_SIZE is the most frames that one read of a port gives.
constexpr std::size_t BATCH_SIZE = 1024;

/// @brief MISSING_ERROR is the error of an adapter that the host does not have now.
inline const x::errors::Error MISSING_ERROR = transport::UNREACHABLE_ERROR.sub(
    "missing"
);

/// @brief ErrorState is the state of a CAN controller by its error counters.
enum class ErrorState {
    /// @brief ACTIVE is a controller with few errors.
    ACTIVE,
    /// @brief WARNING is a controller whose error counter reached 96.
    WARNING,
    /// @brief PASSIVE is a controller whose error counter reached 128, so it no longer
    /// signals errors to the other nodes.
    PASSIVE,
    /// @brief BUS_OFF is a controller that left the bus after too many errors.
    BUS_OFF,
};

/// @brief ErrorCounters are the error counters of a CAN controller.
struct ErrorCounters {
    /// @brief tx is the transmit error counter.
    std::uint16_t tx = 0;
    /// @brief rx is the receive error counter.
    std::uint16_t rx = 0;

    bool operator==(const ErrorCounters &) const = default;
};

/// @brief Health is the condition of the controller of a port.
struct Health {
    ErrorState state = ErrorState::ACTIVE;
    /// @brief errors holds the error counters, or nothing when the adapter does not
    /// report them.
    std::optional<ErrorCounters> errors;
    /// @brief bus_load is the part of the bus time that frames use, in percent, or
    /// nothing when the adapter does not report it.
    std::optional<std::uint8_t> bus_load;

    bool operator==(const Health &) const = default;
};

/// @brief Batch is what one read of a port gives.
struct Batch {
    /// @brief frames is the frames that arrived, in order.
    std::vector<Frame> frames;
    /// @brief dropped is the number of frames that the host dropped since the last
    /// read, because they arrived faster than the port read them. An adapter that
    /// reports a loss with no count adds 1.
    std::size_t dropped = 0;
    /// @brief overruns is the number of frames that the adapter lost since the last
    /// read. An adapter that reports a loss with no count adds 1.
    std::size_t overruns = 0;
    /// @brief error_frames is the number of error frames on the bus since the last
    /// read, one for each protocol error.
    std::size_t error_frames = 0;
    /// @brief health is the health of the port at the end of the read.
    Health health;
};

/// @brief Port is an open interface of a CAN adapter. One thread reads from it, sets
/// its filters, and restarts it while another writes to it. No two threads read, or
/// write, at once.
class Port {
public:
    virtual ~Port() = default;

    /// @brief replaces the contents of batch with the frames that arrive within
    /// timeout, and then the frames that the port holds, up to BATCH_SIZE. Each frame
    /// holds the host time at which it arrived, and the time on the clock of the
    /// adapter when the adapter gives one. The frames include the ones that write sent,
    /// once the adapter has them, so read tasks record the frames of write tasks on
    /// the same bus. A controller that is bus-off gives no error: the health of batch
    /// reports it.
    /// @returns MISSING_ERROR when the adapter is removed, and
    /// transport::UNREACHABLE_ERROR when the interface goes down or fails. batch then
    /// holds the frames that came before the error.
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

    /// @brief puts a controller that is bus-off back on the bus. The health of a later
    /// read tells whether it stays there.
    /// @returns MISSING_ERROR when the adapter is removed, and transport::CONFIG_ERROR
    /// when the Driver cannot restart it now, with why. Another call tries again.
    virtual x::errors::Error restart() = 0;

    /// @brief closes the port. No call may run on the port during or after the close.
    virtual void close() = 0;
};

/// @brief Interface is an interface that a backend finds on the host.
struct Interface {
    /// @brief adapter is the adapter of a bus that opens the interface.
    synnax::can::bus::Adapter adapter;
    /// @brief product is the product name of the adapter, such as its USB product
    /// string. It is absent when the backend gives none.
    std::optional<std::string> product;
    /// @brief serial is the serial number of the adapter. It is absent when the
    /// backend gives none.
    std::optional<std::string> serial;
};

/// @brief ListFailure is why a backend could not list one or more of its interfaces.
struct ListFailure {
    /// @brief backend is the key of the backend, as the adapter of a bus names it.
    std::string backend;
    x::errors::Error error;
};

/// @brief Listing is the interfaces that the host has now.
struct Listing {
    /// @brief interfaces is the interfaces found, in the order that the host gives
    /// them.
    std::vector<Interface> interfaces;
    /// @brief failures is what interfaces can lack, and why.
    std::vector<ListFailure> failures;
};

/// @brief Backend finds and opens the interfaces of one kind of CAN adapter, such as
/// SocketCAN. It is safe for concurrent use.
class Backend {
public:
    virtual ~Backend() = default;

    /// @brief lists the interfaces that the host has now. It puts no interface on its
    /// bus, and changes none that is open.
    virtual Listing list() = 0;

    /// @brief checks that the host has the interface of bus, and that the settings of
    /// the interface let bus open it. It neither opens the interface nor changes it, so
    /// it says nothing about the other nodes of the bus. A bus that a port has open
    /// passes.
    /// @returns the errors of open that it can find that way.
    virtual x::errors::Error verify(const synnax::can::bus::Bus &bus) = 0;

    /// @brief opens the interface of the adapter of bus. The port reads the frames that
    /// match one of filters from the moment that it joins the bus, as set_filters sets.
    /// @returns MISSING_ERROR while the host has no such interface,
    /// transport::UNREACHABLE_ERROR while the interface is down,
    /// transport::CONFIG_ERROR when its settings differ from bus or the adapter refuses
    /// filters, and
    /// transport::CRITICAL_ERROR when reopening cannot fix the failure. An interface
    /// that is bus-off opens.
    virtual std::pair<std::unique_ptr<Port>, x::errors::Error>
    open(const synnax::can::bus::Bus &bus, const std::vector<Filter> &filters) = 0;
};
}
