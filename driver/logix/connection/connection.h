// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <atomic>
#include <chrono>
#include <cstddef>
#include <cstdint>
#include <memory>
#include <span>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/logix/controller/types.gen.h"
#include "x/cpp/errors/errors.h"

#include "driver/logix/connection/batch.h"

namespace driver::logix::connection {
/// @brief the port of EtherNet/IP, which a controller without a port uses.
constexpr std::uint16_t DEFAULT_PORT = 44818;
/// @brief the longest time without a reply before a wait gives up.
constexpr std::chrono::milliseconds REQUEST_TIMEOUT{1000};
/// @brief the longest time that the library waits before it connects again.
constexpr std::chrono::milliseconds MAX_RECONNECT_DELAY{5000};
/// @brief the number of tags after which a Client opens its next connection.
constexpr std::size_t TAGS_PER_CONNECTION = 250;
/// @brief the most elements of a request that shares a packet with others. The reply to
/// a larger one would leave them no room, so the controller would send them no data.
constexpr std::size_t MAX_PACKED_ELEMENTS = 64;

/// @brief where a controller is.
struct Config {
    std::string host;
    std::uint16_t port = DEFAULT_PORT;
    /// @brief the CIP path from the address to the controller, such as "1,0".
    std::string path = "1,0";

    /// @returns the host and port, such as "10.0.0.5:44818".
    [[nodiscard]] std::string address() const;

    bool operator==(const Config &) const = default;
};

/// @brief reads the address of the controller and checks that the library accepts it.
/// @returns a validation error for a host that is not a name or an IPv4 address.
[[nodiscard]] std::pair<Config, x::errors::Error>
from_controller(const synnax::logix::controller::Controller &controller);

/// @brief identifies one CIP connection. Handles with the same controller and group
/// share a connection.
using Group = std::uint16_t;

/// @brief gives each task connections of its own, so that a slow request of one task
/// never delays another. Safe for concurrent use.
class Groups {
    std::atomic<std::uint32_t> next{0};

public:
    /// @returns count groups that no earlier call returned, until the numbers start
    /// over after 32,768.
    [[nodiscard]] std::vector<Group> take(std::size_t count);
};

class Client;

/// @brief one tag, or consecutive elements of an array, that a Client reads and writes.
/// Only one thread at a time may use a handle, and only read_type(), get(), and the
/// other methods that name no request may follow a request before it ends.
class Handle {
    const Config &config;
    Batch &batch;
    /// @brief the number of handles on the connection of this one.
    std::size_t &load;
    std::int32_t id = 0;
    /// @brief the result of the last request, or PLCTAG_STATUS_PENDING.
    std::atomic<int> status;

    friend class Client;

    Handle(
        const Config &config,
        Batch &batch,
        std::size_t &load,
        Group group,
        const std::string &name,
        std::size_t count,
        bool list
    );

    /// @brief runs request, a library call that returns before the reply arrives.
    void start(int (*request)(std::int32_t, int));

    /// @brief ends the current request. Does nothing when none is in flight.
    void finish(int result);

    static void on_event(std::int32_t id, int event, int status, void *handle);

public:
    /// @brief drops a request in flight. A write that the controller already received
    /// can still take effect.
    ~Handle();
    Handle(const Handle &) = delete;
    Handle &operator=(const Handle &) = delete;
    Handle(Handle &&) = delete;
    Handle &operator=(Handle &&) = delete;

    /// @brief asks the controller for the current data. A new handle has already asked
    /// once. Does nothing while a request is in flight.
    void read();

    /// @brief sends the data that set() or set_bit() gave. Does nothing while a request
    /// is in flight.
    void write();

    /// @returns whether a request is in flight.
    [[nodiscard]] bool pending() const;

    /// @returns why the last request failed: errors::UNREACHABLE, errors::BAD_PATH,
    /// errors::TYPE_CHANGED, or another errors::REFUSED. Its text reads after the name
    /// of the tag, except for the first two.
    [[nodiscard]] x::errors::Error error() const;

    /// @returns the type bytes that came with the data.
    [[nodiscard]] std::vector<std::uint8_t> type() const;

    /// @returns the number of bytes of data.
    [[nodiscard]] std::size_t size() const;

    /// @returns the data that the last read returned, as text.
    [[nodiscard]] std::string text() const;

    /// @brief copies the data that the last read returned from the start into out,
    /// which holds at most size() bytes.
    /// @returns false when the handle holds less data.
    [[nodiscard]] bool get(std::span<std::uint8_t> out) const;

    /// @brief replaces the data to write.
    /// @returns false when the size differs from size().
    [[nodiscard]] bool set(std::span<const std::uint8_t> data) const;

    /// @brief replaces the bit to write, on a handle whose name ends in a bit number.
    /// The controller changes only that bit.
    [[nodiscard]] bool set_bit(bool on) const;
};

/// @brief the connections of one task to one controller. Not safe for concurrent use,
/// except for the batch.
class Client {
    Config config;
    Batch &batch;
    std::vector<Group> groups;
    /// @brief the number of handles on the connection of each group. Never resized,
    /// because each handle refers to its place.
    std::vector<std::size_t> loads;

    /// @param list whether the name asks for a list, which the library turns to JSON.
    [[nodiscard]] std::unique_ptr<Handle>
    open(const std::string &name, std::size_t count, bool list);

    /// @brief creates a handle for a name that the library answers itself, and starts
    /// its first read.
    [[nodiscard]] std::unique_ptr<Handle>
    open_special(const std::string &name, bool list);

public:
    /// @param batch outlives the client.
    /// @param groups the connections that the client may open. It opens each one only
    /// when the ones before it hold TAGS_PER_CONNECTION handles.
    Client(Config config, Batch &batch, std::vector<Group> groups);
    ~Client() = default;
    Client(const Client &) = delete;
    Client &operator=(const Client &) = delete;
    Client(Client &&) = delete;
    Client &operator=(Client &&) = delete;

    /// @brief creates a handle, which starts its first read at once. While the
    /// controller is off, that read stays in flight until the controller answers.
    /// @param name a name in the form that address::parse accepts.
    /// @param count the number of consecutive elements.
    /// @returns the handle, which the client must outlive.
    [[nodiscard]] std::unique_ptr<Handle>
    open(const std::string &name, std::size_t count = 1);

    /// @brief creates a handle whose data read_identity takes. It works like the handle
    /// of a tag that every controller has.
    [[nodiscard]] std::unique_ptr<Handle> open_identity();

    /// @brief creates a handle whose text browse::parse_tags takes. Its read ends after
    /// the controller listed its own tags and those of each program.
    [[nodiscard]] std::unique_ptr<Handle> open_tags();

    /// @brief creates a handle whose text browse::parse_members takes.
    /// @param structure the number of the layout, from browse::Item.
    [[nodiscard]] std::unique_ptr<Handle> open_members(std::uint16_t structure);

    /// @returns the error of a controller that does not answer.
    [[nodiscard]] x::errors::Error unreachable() const;

    /// @brief waits for every request in flight.
    /// @param timeout the longest time in which no request ends.
    /// @returns errors::UNREACHABLE after the timeout, and NOMINAL_SHUTDOWN_ERROR when
    /// the batch is interrupted.
    [[nodiscard]] x::errors::Error
    wait(std::chrono::milliseconds timeout = REQUEST_TIMEOUT) const;
};

/// @brief what a controller says about itself.
struct Identity {
    /// @brief the name of the product, such as "1756-L83E/B".
    std::string product;
    std::uint8_t major_revision = 0;
    std::uint8_t minor_revision = 0;

    bool operator==(const Identity &) const = default;
};

/// @brief reads the data of a handle from Client::open_identity.
/// @returns errors::REFUSED when the data is not an identity.
[[nodiscard]] std::pair<Identity, x::errors::Error> read_identity(const Handle &handle);
}
