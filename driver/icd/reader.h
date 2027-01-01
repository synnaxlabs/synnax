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
#include <set>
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
/// @brief how long the time of a group may stay at or before the last one a reader
/// wrote for it before Reader::stall_warning reports it. The delay keeps a coarse
/// timestamp, such as Unix seconds polled at 2 Hz, from raising a warning on each read.
inline const x::telem::TimeSpan STALL_WARNING_DELAY = x::telem::SECOND * 5;

/// @brief the most names that unseen_note lists.
inline constexpr std::size_t MAX_UNSEEN_NAMED = 10;

/// @brief returns the description of the status of a task that waits for the first
/// valid value of each field of names, which Reader::unseen gives. Lists the first
/// MAX_UNSEEN_NAMED and counts the rest. Empty when names is.
[[nodiscard]] std::string unseen_note(std::vector<std::string> names);

/// @brief Selection is a multiplexor and its sorted values that select a binary field.
using Selection = std::pair<synnax::icd::FieldKey, std::vector<std::int32_t>>;

/// @brief Reader reads payloads, each one of several ICD messages of one format, into
/// the channels of that message. It is not safe for concurrent use.
///
/// A read gives the stored channels of a message one time: the value of the time field
/// of the message, or else the time of arrival. These channels form one time group for
/// each selection of multiplexor values, since a payload holds only the fields that its
/// values select. A binding that skips its invalid values has a time group of its own.
class Reader {
public:
    /// @brief Failure is a field that the last read could not decode.
    struct Failure {
        /// @brief channel is the channel that the field writes to, or 0 for a time
        /// field that writes no channel.
        synnax::channel::Key channel = 0;
        /// @brief field names the field: its JSON pointer in a JSON message, or else
        /// its name.
        std::string field;
        /// @brief missing is true when the payload has no value for the field, and the
        /// field has no default.
        bool missing = false;
        /// @brief error is why the field did not decode. It names the field, and also
        /// the message when the reader holds more than one.
        x::errors::Error error;
    };

    /// @brief Drop is a group whose samples the last read dropped, because the time
    /// that its field gave was at or before the last one the reader wrote for it.
    struct Drop {
        /// @brief name names the time field of the message of the group.
        std::string name;
        /// @brief stalled is the time from the read that wrote the last sample of the
        /// group to the read that dropped this one, by their received times.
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
    /// @brief Group is the stored channels of a message that a payload holds together.
    struct Group {
        /// @brief selection selects the fields of the group, or is nothing when each
        /// payload holds them.
        std::optional<Selection> selection;
        /// @brief alone is true for the group of one binding that skips its invalid
        /// values, so a skip drops no other channel.
        bool alone = false;
        /// @brief time_group is the position of the group in the time groups of the
        /// writer.
        std::uint32_t time_group = 0;
        /// @brief channels holds the channels of the group, in binding order.
        std::vector<synnax::channel::Key> channels;
        /// @brief last is the last time that the reader wrote for the group, or nothing
        /// when it wrote none since it was created or reset.
        std::optional<x::telem::Timestamp> last;
        /// @brief written is the received time of the read that wrote last.
        x::telem::Timestamp written;
        /// @brief position is the position of the time of the group in the times of
        /// the frame of the last read, which a read checks before it scans the frame.
        std::size_t position = 0;
    };
    /// @brief Skip is a codec binding that skips its invalid values.
    struct Skip {
        /// @brief binding is the position of the codec binding.
        std::size_t binding = 0;
        /// @brief missed is true once a read skipped a value of the binding.
        bool missed = false;
        /// @brief valid is true once a read gave the binding a valid value.
        bool valid = false;
    };
    struct Message {
        /// @brief channels holds the channel of each codec binding, in binding order,
        /// or 0 for a time field that writes no channel.
        std::vector<synnax::channel::Key> channels;
        /// @brief fields holds how a failure names the field of each codec binding.
        std::vector<std::string> fields;
        /// @brief fillable marks each codec binding whose channel holds floats, so NaN
        /// can stand for a value that did not decode.
        std::vector<bool> fillable;
        /// @brief members holds the position in groups of the group whose channel each
        /// codec binding writes, or nothing for a virtual channel or no channel.
        std::vector<std::optional<std::size_t>> members;
        /// @brief name is the name of the message.
        std::string name;
        /// @brief skips holds the codec bindings that skip their invalid values.
        std::vector<Skip> skips;
        /// @brief time is the position in the codec bindings of the field that gives
        /// the time, or nothing when the message takes the arrival time.
        std::optional<std::size_t> time;
        /// @brief time_name is the name of the time field.
        std::string time_name;
        /// @brief groups holds the groups of the message, in binding order.
        std::vector<Group> groups;
        /// @brief positions holds the position of the series of each binding in the
        /// frame of the last read, which a read checks before it scans the frame.
        std::vector<std::size_t> positions;
    };
    std::vector<Message> messages;
    std::variant<codec::Binary, codec::Text, codec::JSON> decoder;
    /// @brief present is scratch space that marks the groups of a read that take a
    /// sample.
    std::vector<bool> present;
    /// @brief filled is scratch space that marks the bindings of a read that take its
    /// fill value.
    std::vector<bool> filled;
    /// @brief skipped is scratch space that marks the bindings of a read whose invalid
    /// value the reader skips.
    std::vector<bool> skipped;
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

    /// @brief sets the channels and the groups of m from the bindings and the time
    /// field of rm, which reads msg, and returns the codec binding of each.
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
    /// @param first_group the position in the time groups of the writer of the first
    /// group of the reader, for a writer that also takes the groups of other readers.
    /// @param replies the positions of the messages with no identifier, prefix, or
    /// match rule that a request names as its reply. Two or more such messages must
    /// each be in replies, and then a payload that no rule claims reads as the reply
    /// that read takes, or as no message.
    /// @returns CONFIGURATION_ERROR when an ICD has no message that a read names, two
    /// reads name one message, two messages have different formats, a message binds no
    /// fields, channels has no channel that a binding names, the time field is not a
    /// timestamp field of its message or takes a constant default, two bindings or two
    /// messages write to one channel, or the decoder rejects the messages.
    static std::pair<Reader, x::errors::Error> create(
        const std::vector<Source> &sources,
        const std::map<synnax::channel::Key, synnax::channel::Channel> &channels,
        const codec::Enumerations &enumerations,
        std::uint32_t first_group = 0,
        const std::set<std::size_t> &replies = {}
    );

    /// @brief returns each channel that the reader writes, in binding order.
    [[nodiscard]] std::vector<synnax::channel::Key> channels() const;

    /// @brief returns the channels of each time group of the reader, in the order
    /// of their positions from first_group on. A writer takes them as its time groups.
    [[nodiscard]] std::vector<std::vector<synnax::channel::Key>> time_groups() const;

    /// @brief reads payload as the message it belongs to, and adds one sample for each
    /// channel of that message to fr, and one time for each of its groups. A group
    /// takes no sample when the multiplexors of payload select none of its fields,
    /// when the decoder cannot decode one of its fields, or when the decoder cannot
    /// decode the time field. A virtual channel whose field the decoder cannot decode
    /// takes no sample. failures lists the fields that the decoder could not decode. It
    /// leaves out each binding that skips its invalid values, which takes no sample for
    /// a field that the decoder cannot decode or that decodes as NaN. A
    /// group whose time comes from a field also takes no sample when the time is at or
    /// before the last one the reader wrote for it, because the Core rejects times that
    /// do not strictly increase. drops lists these groups.
    /// @param cap the capacity of each series and time that read adds to fr. A series
    /// or a time that fr already holds takes the sample instead, and must have room
    /// for it.
    /// @param nan_filled true when a field on a float channel that the decoder cannot
    /// decode takes NaN, which keeps its group. A binding that skips its invalid values
    /// takes none.
    /// @param reply the position of the message that a payload that no identifier,
    /// prefix, or match rule claims reads as, in place of the one message with no
    /// rule: the reply with no rule of the request that waits, or nothing.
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
        bool nan_filled = false,
        std::optional<std::size_t> reply = std::nullopt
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

    /// @brief returns the drops of the last read, in group order. Empty after a read
    /// that returned no message or an error.
    [[nodiscard]] const std::vector<Drop> &drops() const { return this->dropped; }

    /// @brief describes the drops of the last read whose time has not increased for
    /// delay or more, as the text of a warning that names each time field once. Empty
    /// when there are none.
    [[nodiscard]] std::string
    stall_warning(x::telem::TimeSpan delay = STALL_WARNING_DELAY) const;

    /// @brief returns the name of each field whose invalid values the reader skips and
    /// that had no valid value since its creation or reset_unseen, for unseen_note. A
    /// name holds the message of the field too when the reader holds more than one. A
    /// field that no payload of its message left out is not named.
    [[nodiscard]] std::vector<std::string> unseen() const;

    /// @brief forgets which fields had a valid value for unseen. A task calls it at
    /// each start.
    void reset_unseen();

    /// @brief forgets the last time of each group, so the next read of the group
    /// writes its sample whatever its time. The reader keeps these times from its
    /// creation until a reset, so a task that keeps one reader across a stop and a
    /// start never writes a time that it wrote before.
    void reset();
};
}
