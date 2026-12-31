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
#include <functional>
#include <map>
#include <memory>
#include <optional>
#include <span>
#include <utility>
#include <vector>

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/telem.h"

#include "driver/codec/framing/framing.h"
#include "driver/codec/json.h"
#include "driver/common/common.h"
#include "driver/icd/writer.h"
#include "driver/transport/connection.h"
#include "driver/transport/transport.h"

namespace driver::bus {
/// @brief Encode appends to out the transport bytes of one message with payload.
/// @returns VALIDATION when the transport cannot hold payload.
using Encode = std::function<x::errors::Error(
    std::span<const std::uint8_t> payload,
    std::vector<std::uint8_t> &out
)>;

/// @brief Header returns the Encode that puts each payload of message msg of ic in a
/// message of a transport with a header of its own, such as a CAN frame with the CAN
/// identifier of msg.
/// @returns CONFIGURATION_ERROR, naming msg and ic, when the transport cannot send msg.
using Header = std::function<std::pair<Encode, x::errors::Error>(
    const synnax::icd::ICD &ic,
    const synnax::icd::Message &msg
)>;

/// @brief Sender sends the messages of the targets of a task on one transport. A target
/// with no period sends a message for each row of commands, and a target with a period
/// sends the last good command of each field once per period. Each message goes out in
/// one write to the transport: in the header of the transport when it has one, or else
/// in the framing of its ICD, and in the frame kind that frame_kind gives its message.
/// It is not safe for concurrent use.
class Sender {
    /// @brief Delivery sends the message of one target.
    struct Delivery {
        icd::Writer writer;
        /// @brief encode gives the transport bytes of each payload, and is empty when a
        /// payload goes as it is.
        Encode encode;
        /// @brief kind is the frame kind of the message of the target.
        transport::FrameKind kind = transport::FrameKind::TEXT;
        std::optional<x::telem::TimeSpan> period;
        /// @brief next is the time at which a target with a period sends next.
        std::chrono::steady_clock::time_point next;
    };

    std::vector<Delivery> deliveries;
    /// @brief refused_channels holds the channel of each command that the last write
    /// dropped.
    std::vector<synnax::channel::Key> refused_channels;
    /// @brief framed is scratch space for the transport bytes of a message.
    std::vector<std::uint8_t> framed;
    transport::Clock now;

    /// @brief returns the transport bytes of payload for d, valid until the next call.
    std::pair<std::span<const std::uint8_t>, x::errors::Error>
    frame(const Delivery &d, std::span<const std::uint8_t> payload);

public:
    /// @brief creates a Sender.
    /// @param targets the targets to send, in task order.
    /// @param icds the ICDs of targets.
    /// @param channels the channels of the channel bindings of targets.
    /// @param enumerations the enumerations that the fields of icds link.
    /// @param datagram true when each transport write sends one datagram. A datagram
    /// with no framing holds one message.
    /// @param now is the steady clock that schedules the targets with a period.
    /// @param header gives the header of each message of a transport with a header of
    /// its own, which then ignores the framing of the ICDs. Empty for a transport with
    /// no header.
    /// @returns CONFIGURATION_ERROR when icds has no ICD that a target names, a stream
    /// ICD has no framing, or the icd::Writer, framer, or header of a target fails to
    /// create.
    static std::pair<Sender, x::errors::Error> create(
        const std::vector<synnax::bus::WriteTarget> &targets,
        const std::vector<synnax::icd::ICD> &icds,
        const std::map<synnax::channel::Key, synnax::channel::Channel> &channels,
        const codec::Enumerations &enumerations,
        bool datagram,
        transport::Clock now = std::chrono::steady_clock::now,
        const Header &header = nullptr
    );

    /// @brief sends on t the messages of fr for each target with no period, as
    /// icd::Writer::write encodes them, and keeps the last good command of each field
    /// of a target with a period. When the write fails, each target with no period that
    /// binds a channel of fr drops each command that waits for the first command of
    /// another field, as icd::Writer::drop_waiting does. When t is closed or closes in
    /// the write, a target with a period keeps no command of fr, and goes on with the
    /// ones before.
    /// @param t the open transport, or the error that closed it, as
    /// transport::Connection::Guard::transport returns them. A closed transport sends
    /// nothing.
    /// @param taken when not null, gets each command that the write dropped when it
    /// failed, of a field with no good command in fr: one that waited for the first
    /// command of another field and went out in no message before.
    /// @returns a warning about the first command that a field refused, and the error
    /// that closes t, after which the write sends nothing more, or else the first error
    /// of an encode, of the transport bytes, or of a write that t refuses. The error of
    /// a closed t returns only when a target with no period has a message to send, or a
    /// target with a period has a good command in fr.
    std::pair<common::Warning, x::errors::Error> write(
        const std::pair<transport::Transport *, x::errors::Error> &t,
        const x::telem::Frame &fr,
        x::telem::Frame *taken = nullptr
    );

    /// @returns the channel of each command that a field refused in the last write,
    /// once for each channel.
    [[nodiscard]] const std::vector<synnax::channel::Key> &refused() const {
        return this->refused_channels;
    }

    /// @brief sends on t the message of each target with a period that is due. A target
    /// that fails waits for its next period, as one that sends does. After an error
    /// that closes t, the send tries no more targets. After a stall, a target sends one
    /// message, not one for each period it missed.
    /// @returns the wait until the next message is due, or TimeSpan::max() when no
    /// target has a period, and the error that closes t, or else the first error of an
    /// encode, of the transport bytes, or of a write that t refuses.
    std::pair<x::telem::TimeSpan, x::errors::Error> send(transport::Transport &t);

    /// @brief drops the kept commands of each target and makes each target with a
    /// period due at once, as a new Sender does.
    void reset();

    /// @brief returns true when a target has a period.
    [[nodiscard]] bool periodic() const;
};
}
