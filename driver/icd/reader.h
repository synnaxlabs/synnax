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
#include <map>
#include <optional>
#include <span>
#include <string>
#include <utility>
#include <variant>
#include <vector>

#include "client/cpp/channel/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/telem.h"

#include "driver/codec/binary.h"
#include "driver/codec/json.h"
#include "driver/codec/text.h"

namespace driver::icd {
/// @brief how long an index field may stay at or before the last timestamp a reader
/// wrote to it before Reader::stall_warning reports it. The delay keeps a coarse
/// timestamp, such as Unix seconds polled at 2 Hz, from raising a warning on each read.
inline const x::telem::TimeSpan STALL_WARNING_DELAY = x::telem::SECOND * 5;

/// @brief Reader reads payloads, each one of several ICD messages of one format, into
/// the channels of that message. It is not safe for concurrent use.
class Reader {
public:
    /// @brief Failure is a channel whose field the last read could not decode.
    struct Failure {
        /// @brief channel is the channel that the field writes to.
        synnax::channel::Key channel = 0;
        /// @brief missing is true when the payload has no value for the field, and the
        /// field has no default.
        bool missing = false;
        /// @brief error is why the field did not decode. It names the field, and also
        /// the message when the reader holds more than one.
        x::errors::Error error;
    };

    /// @brief Drop is an index channel whose sample the last read dropped, because the
    /// timestamp of its index field was at or before the last one the reader wrote.
    struct Drop {
        /// @brief channel is the index channel.
        synnax::channel::Key channel = 0;
        /// @brief stalled is the time from the read that wrote the last sample of the
        /// index to the read that dropped this one, by their received times.
        x::telem::TimeSpan stalled;
    };

    /// @brief Source is the messages that a reader reads from one ICD.
    struct Source {
        /// @brief ic is the ICD that holds the messages of reads.
        const synnax::icd::ICD &ic;
        /// @brief reads holds the messages to read and the channel of each field.
        const std::vector<synnax::icd::ReadMessage> &reads;
    };

private:
    /// @brief Index is an index channel that a message writes.
    struct Index {
        synnax::channel::Key key = 0;
        /// @brief field is the position in the bindings of the field that gives the
        /// timestamp, or nothing when the index takes the arrival time.
        std::optional<std::size_t> field;
        /// @brief name is the name of the index channel of the index field.
        std::string name;
        /// @brief last is the last timestamp that the index field wrote, or nothing
        /// when it wrote none since the reader was created or reset.
        std::optional<x::telem::Timestamp> last;
        /// @brief written is the received time of the read that wrote last.
        x::telem::Timestamp written;
    };
    struct Message {
        /// @brief channels holds the channel of each binding, in binding order.
        std::vector<synnax::channel::Key> channels;
        /// @brief groups holds the position in indexes of the index of each binding,
        /// or nothing for a virtual channel.
        std::vector<std::optional<std::size_t>> groups;
        /// @brief indexes holds the index channel of each bound channel once, in
        /// binding order. Virtual channels add none.
        std::vector<Index> indexes;
        /// @brief index_field is the position in the bindings of the index field.
        std::optional<std::size_t> index_field;
        /// @brief positions holds the position of the series of each binding in the
        /// frame of the last read, and index_positions that of each index. A read
        /// checks one before it scans the frame.
        std::vector<std::size_t> positions;
        std::vector<std::size_t> index_positions;
    };
    std::vector<Message> messages;
    std::variant<codec::Binary, codec::Text, codec::JSON> decoder;
    /// @brief present is scratch space that marks the index groups of a read whose
    /// channels all have a sample.
    std::vector<bool> present;
    /// @brief filled is scratch space that marks the bindings of a read that take its
    /// fill value.
    std::vector<bool> filled;
    /// @brief failed holds the failures of the last read.
    std::vector<Failure> failed;
    /// @brief dropped holds the drops of the last read.
    std::vector<Drop> dropped;

    /// @brief adds to fr the samples of the last decode of message msg, as read does.
    void
    add(std::size_t msg,
        x::telem::Timestamp received,
        x::telem::Frame &fr,
        std::size_t cap,
        bool nan_filled);

    /// @brief sets the channels, the index groups, and the index field of m from the
    /// bindings of rm, which reads msg, and returns the codec binding of each.
    static std::pair<std::vector<codec::Binding>, x::errors::Error> bind(
        const synnax::icd::ReadMessage &rm,
        const synnax::icd::Message &msg,
        const std::map<synnax::channel::Key, synnax::channel::Channel> &channels,
        Message &m
    );

public:
    Reader() = default;
    Reader(Reader &&) = default;
    Reader &operator=(Reader &&) = default;
    // The decoder holds vectors of move-only fields, which hide from type traits that
    // it cannot be copied. Without these, MSVC grows a vector of readers by copying.
    Reader(const Reader &) = delete;
    Reader &operator=(const Reader &) = delete;

    /// @brief creates a Reader for messages that share one source of payloads. Its
    /// errors and failures name a message with its ICD when sources hold more than one
    /// ICD.
    /// @param sources the messages to read, by ICD.
    /// @param channels the channels of the bindings of sources.
    /// @param enumerations the enumerations that the fields of sources link.
    /// @returns CONFIGURATION_ERROR when an ICD has no message that a read names, two
    /// reads name one message, two messages have different formats, a message binds no
    /// fields, channels has no channel that a binding names, the index field does not
    /// write to an index channel or takes a default, another field writes to an index
    /// channel, two bindings or two messages write to one channel (an index channel
    /// included), different multiplexor values select two fields on one index channel,
    /// or the decoder rejects the messages.
    static std::pair<Reader, x::errors::Error> create(
        const std::vector<Source> &sources,
        const std::map<synnax::channel::Key, synnax::channel::Channel> &channels,
        const codec::Enumerations &enumerations
    );

    /// @brief returns each channel that the reader writes, index channels last.
    [[nodiscard]] std::vector<synnax::channel::Key> channels() const;

    /// @brief reads payload as the message it belongs to, and adds one sample for each
    /// channel of that message to fr. The index channel of the index field takes its
    /// value, and every other index channel takes received. An index channel and the
    /// channels it indexes take no sample when the multiplexors of payload select none
    /// of their fields, or when the decoder cannot decode one of their fields. A
    /// virtual channel whose field the decoder cannot decode takes no sample. failures
    /// lists the fields that the decoder could not decode. The index channel of the
    /// index field and the channels it indexes also take no sample when the field is at
    /// or before the last timestamp the reader wrote to it, because the Core rejects an
    /// index that does not strictly increase. drops lists these index channels.
    /// @param cap the capacity of each series that read adds to fr. A series that fr
    /// already holds for a channel takes the sample instead, and must have room for it.
    /// @param nan_filled true when a field on a float channel that the decoder cannot
    /// decode takes NaN, which keeps its index group.
    /// @returns the position of the message that payload matches among the reads of
    /// all sources, in order, or nothing, adding nothing, when it matches no message.
    /// @returns VALIDATION, adding nothing, when the decoder cannot decode payload. The
    /// message is there when payload matched it before the error, and absent when
    /// payload cannot match one, such as a document that is not JSON.
    std::pair<std::optional<std::size_t>, x::errors::Error> read(
        std::span<const std::uint8_t> payload,
        x::telem::Timestamp received,
        x::telem::Frame &fr,
        std::size_t cap = 1,
        bool nan_filled = false
    );

    /// @brief reads the payload of a CAN frame as the message whose CAN identifier
    /// matches the arbitration identifier of the frame, and adds its samples to fr as
    /// the read of a payload does. A message with a field identifier never matches.
    /// @param id the arbitration identifier of the frame.
    /// @param extended true when id is a 29-bit extended identifier.
    /// @returns the position of the message, or nothing when the frame matches no
    /// message, as the read of a payload does.
    /// @returns VALIDATION, adding nothing, when the messages of the reader are not
    /// binary, or the decoder cannot decode payload.
    std::pair<std::optional<std::size_t>, x::errors::Error> read(
        std::uint32_t id,
        bool extended,
        std::span<const std::uint8_t> payload,
        x::telem::Timestamp received,
        x::telem::Frame &fr,
        std::size_t cap = 1,
        bool nan_filled = false
    );

    /// @brief returns the failures of the last read, in binding order. Empty after a
    /// read that returned no message or an error.
    [[nodiscard]] const std::vector<Failure> &failures() const { return this->failed; }

    /// @brief returns the drops of the last read, in index order. Empty after a read
    /// that returned no message or an error.
    [[nodiscard]] const std::vector<Drop> &drops() const { return this->dropped; }

    /// @brief describes the drops of the last read whose index field has not increased
    /// for delay or more, as the text of a warning that names each index channel.
    /// Empty when there are none.
    [[nodiscard]] std::string
    stall_warning(x::telem::TimeSpan delay = STALL_WARNING_DELAY) const;

    /// @brief forgets the last timestamp of each index field, so the next read of the
    /// field writes its sample whatever its timestamp. The reader keeps these
    /// timestamps from its creation until a reset, so a task that keeps one reader
    /// across a stop and a start never writes a timestamp that it wrote before.
    void reset();
};
}
