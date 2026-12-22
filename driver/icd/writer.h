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
#include <functional>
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
#include "x/cpp/telem/series.h"

#include "driver/codec/binary.h"
#include "driver/codec/json.h"
#include "driver/codec/text.h"

namespace driver::icd {
/// @brief Writer encodes the commands of the channels of one ICD message into payloads
/// of that message. Payload i of a frame holds command i of each bound channel, and the
/// last good command of a channel with fewer. A field with no command yet sends its
/// default, and the writer encodes nothing until each field that the multiplexors
/// select has a command or a default. A command that its field refuses is dropped, and
/// the field keeps its last good command. When send fails, each command that no earlier
/// payload held is dropped too, so that it never goes out later in the payload of
/// another command. It is not safe for concurrent use.
class Writer {
public:
    /// @brief Fields holds the last good command of each binding in the data type of
    /// its series, or no sample before its first.
    using Fields = std::vector<x::telem::Series>;
    /// @brief Send sends one payload.
    using Send = std::function<x::errors::Error(std::span<const std::uint8_t>)>;

private:
    std::variant<codec::BinaryEncoder, codec::TextEncoder, codec::JSONEncoder> encoder;
    /// @brief channels holds the command channel of each binding.
    std::vector<synnax::channel::Key> channels;
    Fields last;
    /// @brief previous holds what last held before the latest row, so that a failed
    /// send goes back to it without a copy of each command.
    Fields previous;
    /// @brief updated holds whether last and previous can differ at each binding: the
    /// latest row has a good command for it.
    std::vector<bool> updated;
    /// @brief waiting holds, for each binding whose command no payload has held yet,
    /// the command before it, or no sample with none.
    std::map<std::size_t, x::telem::Series> waiting;
    /// @brief commands is scratch space that holds the series of each binding in a
    /// frame, in frame order.
    std::vector<std::vector<const x::telem::Series *>> commands;
    /// @brief payload is scratch space for the payload to send.
    std::vector<std::uint8_t> payload;

    /// @brief Command is the sample at index of series.
    struct Command {
        const x::telem::Series *series;
        std::size_t index;
    };

    /// @brief returns command i of binding in the frame of the current write, or
    /// nothing when binding has fewer.
    [[nodiscard]] std::optional<Command>
    command(std::size_t binding, std::size_t i) const;
    /// @brief points commands at the series of each binding in fr.
    /// @returns the number of rows of commands in fr.
    std::size_t gather(const x::telem::Frame &fr);
    /// @returns whether each field that the multiplexors select has a command or a
    /// default.
    [[nodiscard]] bool ready();
    /// @brief encodes one payload of the last good command of each field, once ready()
    /// is true, and passes it to send.
    /// @returns the error of the encode or of send.
    x::errors::Error send_ready(const Send &send);
    /// @brief drops the commands that only the latest payload of a write of fr held,
    /// the ones that waited for it included, as drop_waiting does.
    void take_back(const x::telem::Frame &fr, x::telem::Frame *taken);
    /// @returns the error that the field of binding gives command i of s, or NIL when
    /// the field can hold it.
    x::errors::Error
    check(std::size_t binding, const x::telem::Series &s, std::size_t i);
    /// @returns whether fr holds a command of binding that its field can hold.
    bool has_good_command(const x::telem::Frame &fr, std::size_t binding);

public:
    /// @brief Result is the outcome of a write.
    struct Result {
        /// @brief error is the error of send or of an encode, after which the write
        /// sends no more payloads.
        x::errors::Error error;
        /// @brief refused is the VALIDATION error of the first command that the write
        /// dropped.
        x::errors::Error refused;
        /// @brief refused_channels holds the channel of each command that the write
        /// dropped, once for each channel.
        std::vector<synnax::channel::Key> refused_channels;
    };

private:
    /// @brief keeps the good commands of row, and adds each command that it drops to
    /// the refusals of result.
    /// @returns true when row holds a good command.
    bool apply(std::size_t row, Result &result);

public:
    /// @brief creates a Writer of the message of ic that wm sends. A value binding
    /// sends its value as its field's default.
    /// @param channels the channels of the channel bindings of wm.
    /// @param enumerations the enumerations that the fields of ic link.
    /// @returns CONFIGURATION_ERROR when ic has no message that wm names, wm binds no
    /// channels, channels has no channel that a binding names, a value binding names no
    /// field, a field has two bindings, a value is not of its field's kind, a value
    /// decodes outside the min and max of its field, or the encoder refuses the
    /// message.
    static std::pair<Writer, x::errors::Error> create(
        const synnax::icd::WriteMessage &wm,
        const synnax::icd::ICD &ic,
        const std::map<synnax::channel::Key, synnax::channel::Channel> &channels,
        const codec::Enumerations &enumerations
    );

    /// @brief encodes a payload for each row of commands in fr, and passes it to send.
    /// The commands of a channel are the samples of its series in fr, in frame order,
    /// and row i holds command i of each bound channel that has one. Each field reads a
    /// command by the data type of its series. A command that its field cannot hold, or
    /// a command outside the min and max of its field, is dropped. A row with no good
    /// command sends nothing. After an error, the write sends nothing more, and each
    /// field goes back to the last command that went out, or to none.
    /// @param taken when not null, gets each command that the write dropped with the
    /// payload that failed, of a field with no good command in fr: one that waited for
    /// the first command of another field and went out in no payload before. It keeps a
    /// command that it holds for a channel.
    [[nodiscard]] Result write(
        const x::telem::Frame &fr,
        const Send &send,
        x::telem::Frame *taken = nullptr
    );

    /// @brief drops each command that waits for the first command of another field, so
    /// that its field goes back to the command before it, as a write whose payload
    /// fails does. Call it when fr fails elsewhere, such as in the payload of another
    /// writer, after a write of fr or in place of one.
    /// @param taken when not null, gets each dropped command of a field with no good
    /// command in fr, since a write of fr again holds only the good ones. It keeps a
    /// command that it holds for a channel.
    void drop_waiting(const x::telem::Frame &fr, x::telem::Frame *taken = nullptr);

    /// @brief keeps the last good command of each field in fr and sends nothing.
    /// @param closed the error of the transport that sends the payloads, or NIL while
    /// it is open. With an error, each field keeps the command it had before fr.
    /// @returns the commands that it dropped, and closed when fr has a good command.
    [[nodiscard]] Result
    keep(const x::telem::Frame &fr, const x::errors::Error &closed = x::errors::NIL);

    /// @brief returns a copy of the last good command of each field.
    [[nodiscard]] Fields fields() const;

    /// @brief sets the last good command of each field to fields, which an earlier
    /// fields() of this writer returned.
    void restore(Fields fields);

    /// @brief returns fields() without the commands that no payload has held yet.
    [[nodiscard]] Fields sent_fields() const;

    /// @returns the channels whose commands the last payload of a write was the first
    /// to hold. Its other fields repeat an earlier command or send a default.
    [[nodiscard]] std::set<synnax::channel::Key> commanded() const;

    /// @returns whether a field takes its commands from a channel in fr.
    [[nodiscard]] bool binds(const x::telem::Frame &fr) const;

    /// @brief drops the last good command of each field, so that each field sends its
    /// default again.
    void reset();

    /// @brief encodes one payload of the last good command of each field, and passes it
    /// to send. It sends nothing until each field that the multiplexors select has a
    /// command or a default.
    /// @returns the error of the encode or of send.
    [[nodiscard]] x::errors::Error encode(const Send &send);

    /// @brief returns the format of the message that the writer encodes, as one of
    /// x::payload::FORMAT_JSON, FORMAT_TEXT, and FORMAT_BINARY.
    [[nodiscard]] std::string format() const;
};

/// @brief Request encodes the message of an ICD that a read task sends as a request,
/// from the values of its value bindings and the defaults of its other fields. Each
/// encode makes the generated defaults again, so a timestamp field with a now default
/// or a UUID field with a random default sends a new value each time. It is not safe
/// for concurrent use.
class Request {
    std::variant<codec::BinaryEncoder, codec::TextEncoder, codec::JSONEncoder> encoder;

public:
    /// @brief creates the Request of the message of ic that wm sends, and encodes it
    /// once to check it.
    /// @param enumerations the enumerations that the fields of ic link.
    /// @returns CONFIGURATION_ERROR when ic has no message that wm names, wm puts a
    /// field on a channel, a value binding names no field, a field has two bindings, a
    /// value is not of its field's kind, a value decodes outside the min and max of its
    /// field, a field has no value and no default, or the encoder refuses the message.
    static std::pair<Request, x::errors::Error> create(
        const synnax::icd::WriteMessage &wm,
        const synnax::icd::ICD &ic,
        const codec::Enumerations &enumerations
    );

    /// @brief encodes the message into payload, in place of what payload holds.
    /// @returns the error of the encoder.
    [[nodiscard]] x::errors::Error encode(std::vector<std::uint8_t> &payload);
};
}
