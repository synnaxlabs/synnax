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
#include <utility>
#include <vector>

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "driver/bus/device.h"
#include "driver/bus/poller.h"
#include "driver/can/frame.h"
#include "driver/can/session.h"
#include "driver/codec/json.h"
#include "driver/common/common.h"
#include "driver/icd/writer.h"
#include "driver/transport/connection.h"

namespace driver::can {
/// @brief Requester sends the start requests and the requests of the entries of a read
/// task on the session of its bus. Each start request goes out once after each reset,
/// before any request. The requests of one entry take turns: the next waits until a
/// message that the ICD names as a reply of the last one arrives, or until the reply
/// time of its message passes, or bus::REPLY_TIME when the message states none. The
/// entries do not wait for each other, so a device that does not answer holds back only
/// its own entry. Each send encodes its message again, so a generated default sends a
/// new value. It is not safe for concurrent use.
class Requester {
    /// @brief Outgoing is a request message, encoded at each send, and the frame that
    /// carries it.
    struct Outgoing {
        icd::Request request;
        /// @brief frame holds the CAN ID and the frame kind of the message, with no
        /// data.
        Frame frame;
    };

    /// @brief Request is a request that the poller of its entry sends at its rate.
    struct Request {
        Outgoing outgoing;
        /// @brief replies holds, for each message that the task reads by position,
        /// whether it answers the request.
        std::vector<bool> replies;
    };

    /// @brief Entry holds the requests of an entry that has any, and the timing of each
    /// one, in the order that poller takes them.
    struct Entry {
        std::vector<Request> requests;
        std::vector<bus::Poller::Timing> timings;
        bus::Poller poller;
    };

    /// @brief starts holds the start request of each entry that has one, in task
    /// order.
    std::vector<Outgoing> starts;
    /// @brief started is the number of start requests that went out since the last
    /// reset.
    std::size_t started = 0;
    std::vector<Entry> entries;
    transport::Clock now;
    common::Warning failure;
    /// @brief payload is scratch space for the encoded request.
    std::vector<std::uint8_t> payload;

    /// @brief encodes out and sends it on session. It sets the warning on a failure and
    /// clears it on a success.
    /// @returns true when the request went out.
    bool send(Session &session, Outgoing &out);

public:
    /// @brief creates a Requester with no requests.
    Requester() = default;

    /// @param dev the bus that carries the requests.
    /// @param entries the entries of the task, in the order of the messages of the
    /// reader that reads them.
    /// @param icds the ICDs of entries.
    /// @param enumerations the enumerations that the fields of icds link.
    /// @param now the steady clock that schedules the requests.
    /// @returns CONFIGURATION_ERROR when icds has no ICD that an entry names, or when a
    /// request or a start request does not encode, has no CAN identifier, can take more
    /// than one frame, is a CAN FD frame on a bus with no CAN FD, or holds more bytes
    /// than its frame.
    static std::pair<Requester, x::errors::Error> create(
        const bus::Device<synnax::can::bus::Bus> &dev,
        const std::vector<synnax::bus::ReadEntry> &entries,
        const std::vector<synnax::icd::ICD> &icds,
        const codec::Enumerations &enumerations,
        transport::Clock now
    );

    /// @returns how long a read may wait for messages before a request is due, at most
    /// bus::READ_TIMEOUT. It is zero while a start request has not gone out, unless the
    /// last send failed.
    [[nodiscard]] x::telem::TimeSpan wait() const;

    /// @brief sends on session each start request that has not gone out since the last
    /// reset, and then each request that is due. It waits up to bus::READ_TIMEOUT for
    /// room for each one. After a send fails, the start requests left stay due, a
    /// request waits for its next period, and the requests after it wait for the next
    /// send. Call received first for each message that arrived, or a late reply ends
    /// the wait of the next request.
    void send(Session &session);

    /// @brief records that a message arrived, which ends the wait of each entry whose
    /// waiting request names it as a reply. A frame with the CAN ID of that request
    /// does not, since the session also gives the task each frame that it sends.
    /// @param message the position of the message among the messages that the task
    /// reads.
    /// @param id the CAN ID of the frame, and extended true for a 29-bit one.
    void received(std::size_t message, std::uint32_t id, bool extended);

    /// @returns the warning that the last send did not go out, or an empty one when it
    /// did.
    [[nodiscard]] const common::Warning &warning() const { return this->failure; }

    /// @brief makes each start request and each request due at once, as after the
    /// first open of the bus, and clears the warning.
    void reset();
};
}
