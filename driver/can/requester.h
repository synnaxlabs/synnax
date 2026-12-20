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
#include <optional>
#include <utility>
#include <vector>

#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/can/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "driver/bus/device.h"
#include "driver/bus/poller.h"
#include "driver/can/frame.h"
#include "driver/can/session.h"
#include "driver/common/common.h"
#include "driver/transport/connection.h"

namespace driver::can {
/// @brief Requester sends the requests of the entries of a read task. The next request
/// of an entry waits for a message of the entry, or for bus::REPLY_TIMEOUT. A reply
/// that arrives after the next request went out counts for that request, since a frame
/// does not name the request it answers. A device that does not answer holds back only
/// its own entry. It is not safe for concurrent use.
class Requester {
    /// @brief Entry is an entry with requests.
    struct Entry {
        /// @brief frames holds the frame of each request, as poller numbers them.
        std::vector<Frame> frames;
        bus::Poller poller;
    };

    std::vector<Entry> entries;
    /// @brief owners holds the position in entries of the entry of each message that
    /// the task reads, or nothing when that entry has no requests.
    std::vector<std::optional<std::size_t>> owners;
    transport::Clock now;
    common::Warning failure;

public:
    /// @brief creates a Requester with no requests.
    Requester() = default;

    /// @param dev the bus that carries the requests.
    /// @param entries the entries of the task, whose messages received numbers in
    /// order.
    /// @param now the steady clock that schedules the requests.
    /// @returns the error of request_frame.
    static std::pair<Requester, x::errors::Error> create(
        const bus::Device<synnax::can::bus::Bus> &dev,
        const std::vector<synnax::can::ReadEntry> &entries,
        transport::Clock now
    );

    /// @returns how long a read may wait for messages before a request is due, at most
    /// bus::READ_TIMEOUT.
    [[nodiscard]] x::telem::TimeSpan wait() const;

    /// @brief sends on session each request that is due, and waits up to
    /// bus::READ_TIMEOUT for room for each one. A request that fails waits for its next
    /// period, and the requests after it wait for the next send. Call received first
    /// for each message that arrived, or a reply counts for the wrong request.
    void send(Session &session);

    /// @brief records that a message arrived, which is the reply that its entry waits
    /// for. The echo of the request is not: a message with the identifier of the
    /// request that waits.
    /// @param message the position of the message among the messages of the entries.
    /// @param id the identifier of the message, and extended true for a 29-bit one.
    void received(std::size_t message, std::uint32_t id, bool extended);

    /// @returns the warning that the last request did not go out, or an empty one when
    /// it did.
    [[nodiscard]] const common::Warning &warning() const { return this->failure; }

    /// @brief makes each request due at once, for a bus that just opened.
    void reset();
};
}
