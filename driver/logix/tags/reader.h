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
#include <cstdint>
#include <functional>
#include <memory>
#include <optional>
#include <string>
#include <vector>

#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/sample_value.h"

#include "driver/logix/address/address.h"
#include "driver/logix/connection/batch.h"
#include "driver/logix/connection/connection.h"
#include "driver/logix/value/value.h"

namespace driver::logix::tags {
/// @brief how long a reader waits before it asks again for a tag that the controller
/// refused when the reader first asked for it.
constexpr std::chrono::milliseconds RETRY_DELAY{5000};
/// @brief the most elements between two elements of an array that one request reads for
/// nothing.
constexpr std::size_t MAX_GAP = 16;
/// @brief the most bytes that one request reads, which fit in one packet of a current
/// controller.
constexpr std::size_t MAX_BLOCK_SIZE = 3900;

/// @brief the outcome of reading one tag.
struct Reading {
    x::telem::SampleValue value;
    /// @brief errors::REFUSED when the tag has no value. Its text reads after the name
    /// of the tag.
    x::errors::Error error;
};

/// @brief reads a set of tags on one controller together. It reads elements of one
/// array in blocks, and bits of one integer once. It learns the type of each tag from
/// the controller, and learns it again when it changes. Not safe for concurrent use.
class Reader {
    using Clock = std::chrono::steady_clock;

    /// @brief where one address reads its value in the data of a request.
    struct Field {
        /// @brief the position of the address in the reader.
        std::size_t position = 0;
        /// @brief the element of the array that holds the value.
        std::uint32_t address = 0;
        /// @brief the bit of the element to read, or nothing for the whole element.
        std::optional<std::uint8_t> bit;

        /// @brief one element, for common::plan_blocks.
        [[nodiscard]] static std::size_t width() { return 1; }
    };

    /// @brief one request that each read sends again, and the fields that it fills.
    struct Request {
        /// @brief the fields in order of element.
        std::vector<Field> fields;
        /// @brief the first element to read.
        std::uint32_t start = 0;
        std::size_t count = 1;
        /// @brief the open handle, or null until the controller accepts the request.
        std::unique_ptr<connection::Handle> handle;
        /// @brief whether the controller has accepted the request on this handle.
        bool accepted = false;
        /// @brief why the controller refused the request.
        x::errors::Error refusal;
        /// @brief when to send a refused request again.
        Clock::time_point retry_at;
    };

    /// @brief a tag with one value, or the elements that addresses name in one
    /// dimension of an array.
    struct Group {
        /// @brief the address and the position in the reader of each member.
        struct Member {
            address::Address address;
            std::size_t position = 0;
        };
        std::vector<Member> members;
        /// @brief the type of the tag, or nothing until the controller reports it.
        std::optional<value::Type> type;
        /// @brief the requests that read the members. While the type is unknown, one
        /// request without fields that finds it. Empty when the type fits no member.
        std::vector<Request> requests;
        /// @brief when to ask for the type again while the group has no requests.
        Clock::time_point retry_at;
    };

    connection::Client client;
    std::function<Clock::time_point()> now;
    std::vector<Group> groups;
    std::vector<Reading> readings;
    /// @brief the bytes of the request being decoded.
    std::vector<std::uint8_t> buffer;

    /// @brief opens each request that is due and waits until the controller accepts or
    /// refuses it, until every group has its requests.
    /// @returns an error only when the connection fails.
    x::errors::Error open();

    /// @brief handles the first reply to a request.
    /// @param next receives the requests that take the place of request.
    /// @returns an error only when the connection fails.
    x::errors::Error settle(Request &request, std::vector<Request> &next);

    /// @brief plans the requests of a group whose type is known.
    void
    plan(Group &group, value::Type type, std::unique_ptr<connection::Handle> probe);

    /// @brief makes the next read ask for the type of the group again.
    static void forget(Group &group);

    /// @brief takes the values of a group from the replies to its requests.
    /// @returns an error only when the connection fails.
    x::errors::Error collect(Group &group);

    void fail(const std::vector<Field> &fields, const x::errors::Error &err);

public:
    /// @param addresses the tags to read. An address may occur more than once.
    /// @param batch outlives the reader. Its interrupt() ends a read.
    /// @param now the clock that times RETRY_DELAY.
    Reader(
        const std::vector<address::Address> &addresses,
        connection::Config config,
        connection::Batch &batch,
        std::vector<connection::Group> connections,
        std::function<Clock::time_point()> now = Clock::now
    );

    /// @brief reads every tag once. Each value comes from a request sent during the
    /// call.
    /// @returns errors::UNREACHABLE or errors::BAD_PATH when the connection fails, and
    /// NOMINAL_SHUTDOWN_ERROR when the batch is interrupted. The next call tries again.
    [[nodiscard]] x::errors::Error read();

    /// @returns the outcome of the last successful read for each address, in order.
    [[nodiscard]] const std::vector<Reading> &results() const { return this->readings; }
};
}
