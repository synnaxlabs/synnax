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
/// the field keeps its last good command. A command that send fails to send is dropped
/// too, so that it never goes out later in the message of another command. It is not
/// safe for concurrent use.
class Writer {
public:
    /// @brief Fields holds the last good command of each binding in the data type of
    /// its series, or no sample before its first.
    using Fields = std::vector<x::telem::Series>;

private:
    std::variant<codec::BinaryEncoder, codec::TextEncoder, codec::JSONEncoder> encoder;
    /// @brief channels holds the command channel of each binding.
    std::vector<synnax::channel::Key> channels;
    Fields last;
    /// @brief previous holds the command that last held before the current row, for
    /// each binding in applied.
    Fields previous;
    /// @brief applied is scratch space for the bindings with a good command in the
    /// current row.
    std::vector<std::size_t> applied;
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
    /// @brief keeps the good commands of row, and sets refused to the error of the
    /// first command that it drops when refused is nil.
    /// @returns true when row holds a good command.
    bool apply(std::size_t row, x::errors::Error &refused);

public:
    /// @brief Send sends one payload.
    using Send = std::function<x::errors::Error(std::span<const std::uint8_t>)>;

    /// @brief Result is the outcome of a write.
    struct Result {
        /// @brief error is the error of send or of an encode, after which the write
        /// sends no more payloads.
        x::errors::Error error;
        /// @brief refused is the VALIDATION error of the first command that the write
        /// dropped.
        x::errors::Error refused;
    };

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
    /// field goes back to its command before the row that failed.
    [[nodiscard]] Result write(const x::telem::Frame &fr, const Send &send);

    /// @brief keeps the last good command of each field in fr and sends nothing.
    /// @returns the VALIDATION error of the first command that it dropped.
    [[nodiscard]] x::errors::Error keep(const x::telem::Frame &fr);

    /// @brief returns a copy of the last good command of each field.
    [[nodiscard]] Fields fields() const;

    /// @brief sets the last good command of each field to fields, which an earlier
    /// fields() of this writer returned.
    void restore(const Fields &fields);

    /// @returns whether a field takes its commands from channel.
    [[nodiscard]] bool binds(synnax::channel::Key channel) const;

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
}
