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
#include <cstddef>
#include <functional>
#include <memory>
#include <optional>
#include <string>
#include <utility>
#include <vector>

#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/sample_value.h"

#include "driver/logix/address/address.h"
#include "driver/logix/connection/batch.h"
#include "driver/logix/connection/connection.h"
#include "driver/logix/value/value.h"

namespace driver::logix::tags {
/// @brief a value to write to one tag.
struct Command {
    /// @brief the position of the tag's address in the writer.
    std::size_t position = 0;
    x::telem::SampleValue value;
    /// @brief set by Writer::write: errors::REFUSED when the tag did not take the
    /// value. Its text reads after the name of the tag.
    x::errors::Error error;
};

/// @brief writes a set of tags on one controller. The controller changes a single bit
/// itself, so the other bits of the integer keep their values. Not safe for concurrent
/// use.
class Writer {
    using Clock = std::chrono::steady_clock;

    /// @brief a tag that takes commands.
    struct Target {
        address::Address address;
        /// @brief the type of the tag, or nothing until the controller reports it.
        std::optional<value::Type> type;
        std::unique_ptr<connection::Handle> handle;
        /// @brief whether handle can write. Otherwise, it finds the type of the tag or
        /// waits for its first reply.
        bool ready = false;

        /// @returns whether a command sets one bit of an integer.
        [[nodiscard]] bool writes_bit() const;

        /// @returns the name of the handle that writes to the tag, whose type is known.
        [[nodiscard]] std::string name() const;

        /// @brief closes the handle, so a write in flight is never sent, and makes the
        /// next command ask for the type again.
        void forget();
    };

    connection::Client client;
    std::function<Clock::time_point()> now;
    std::vector<Target> targets;

    /// @brief makes the target of each command without an error ready.
    /// @returns an error only when the connection fails.
    x::errors::Error open(const std::vector<Command *> &commands);

    /// @brief makes the targets ready, sends the commands, and waits for the replies.
    /// @returns the commands that the controller refused after it accepted their tags,
    /// and an error only when the connection fails.
    std::pair<std::vector<Command *>, x::errors::Error>
    send(const std::vector<Command *> &commands, Clock::time_point latest);

public:
    /// @param addresses the tags to write.
    /// @param batch outlives the writer.
    /// @param now the clock that times the wait for a connection in write().
    Writer(
        const std::vector<address::Address> &addresses,
        connection::Config config,
        connection::Batch &batch,
        std::vector<connection::Group> connections,
        std::function<Clock::time_point()> now = Clock::now
    );

    /// @brief finds every tag on the controller, so that the first command goes out at
    /// once. Leaves a tag that the controller refuses for its next command.
    /// @returns errors::UNREACHABLE or errors::BAD_PATH when the connection fails.
    [[nodiscard]] x::errors::Error open();

    /// @brief writes each command and sets its error. Asks for a tag again, and sends
    /// its command once more, when the controller refuses the write, because a download
    /// can change the type of a tag.
    /// @returns errors::UNREACHABLE or errors::BAD_PATH when the connection fails. No
    /// command that did not reach the controller is sent later. Also returns
    /// errors::UNREACHABLE, with nothing sent, when finding the tags took longer than
    /// connection::REQUEST_TIMEOUT, so that the caller checks the age of the commands.
    [[nodiscard]] x::errors::Error write(std::vector<Command> &commands);
};
}
