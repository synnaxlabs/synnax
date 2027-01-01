// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <array>
#include <bit>
#include <chrono>
#include <concepts>
#include <cstddef>
#include <cstdint>
#include <map>
#include <memory>
#include <mutex>
#include <optional>
#include <set>
#include <span>
#include <string>
#include <thread>
#include <type_traits>
#include <utility>
#include <vector>

#include "asio/io_context.hpp"
#include "asio/ip/tcp.hpp"

namespace driver::logix::testutil {
using Bytes = std::vector<std::uint8_t>;

/// @brief the type codes that a controller sends before the data of a tag.
enum class Type : std::uint16_t {
    BOOL = 0xC1,
    SINT = 0xC2,
    INT = 0xC3,
    DINT = 0xC4,
    LINT = 0xC5,
    USINT = 0xC6,
    UINT = 0xC7,
    UDINT = 0xC8,
    ULINT = 0xC9,
    REAL = 0xCA,
    LREAL = 0xCB,
    /// @brief 32 elements of a BOOL array.
    DWORD = 0xD3,
    STRUCTURE = 0x02A0,
};

/// @brief the CIP services that the controller counts.
enum class Service : std::uint8_t {
    MULTIPLE = 0x0A,
    READ_TAG = 0x4C,
    WRITE_TAG = 0x4D,
    READ_MODIFY_WRITE = 0x4E,
    READ_TAG_FRAGMENTED = 0x52,
    WRITE_TAG_FRAGMENTED = 0x53,
};

/// @returns the type code of a tag whose elements are T.
template<typename T>
constexpr Type type_of() {
    if constexpr (std::same_as<T, bool>)
        return Type::BOOL;
    else if constexpr (std::same_as<T, std::int8_t>)
        return Type::SINT;
    else if constexpr (std::same_as<T, std::int16_t>)
        return Type::INT;
    else if constexpr (std::same_as<T, std::int32_t>)
        return Type::DINT;
    else if constexpr (std::same_as<T, std::int64_t>)
        return Type::LINT;
    else if constexpr (std::same_as<T, std::uint8_t>)
        return Type::USINT;
    else if constexpr (std::same_as<T, std::uint16_t>)
        return Type::UINT;
    else if constexpr (std::same_as<T, std::uint32_t>)
        return Type::UDINT;
    else if constexpr (std::same_as<T, std::uint64_t>)
        return Type::ULINT;
    else if constexpr (std::same_as<T, float>)
        return Type::REAL;
    else {
        static_assert(std::same_as<T, double>, "no tag type holds T");
        return Type::LREAL;
    }
}

/// @brief a line of a tag list, or a member of a structure.
struct Symbol {
    std::string name;
    /// @brief a Type, or the number of a layout with STRUCTURE_SYMBOL. SYSTEM_SYMBOL
    /// marks what the controller made for itself.
    std::uint16_t type = 0;
    /// @brief the size of each dimension of an array. A member has at most one.
    std::vector<std::uint32_t> dims;
};

constexpr std::uint16_t STRUCTURE_SYMBOL = 0x8000;
constexpr std::uint16_t SYSTEM_SYMBOL = 0x1000;

/// @brief the settings of a Controller that a test fixes before it starts.
struct Config {
    /// @brief the backplane slot of the controller. A connection to another slot is
    /// refused, as a chassis does for a wrong route.
    std::uint8_t slot = 0;
    /// @brief the largest connection that the controller accepts, in bytes. Below 505,
    /// it refuses the Large Forward Open service, as old controllers do.
    std::uint16_t max_connection_size = 4002;
    /// @brief the most connections that the controller holds at once.
    std::size_t max_connections = 32;
    /// @brief the name of the product that the controller says it is.
    std::string product = "1756-L83E/B";
};

/// @brief plays a Logix controller on the loopback interface: EtherNet/IP sessions, CIP
/// connections, and the tag services of Rockwell publication 1756-PM020. A test may
/// call every method while clients are connected.
///
/// Name a tag as a client addresses it, without its own array index: "Rate",
/// "Program:Main.Rate", "Motor.Speed", or "Motors[1].Temperatures". Names compare
/// without case.
class Controller {
public:
    explicit Controller(Config config = {});
    ~Controller();
    Controller(const Controller &) = delete;
    Controller &operator=(const Controller &) = delete;
    Controller(Controller &&) = delete;
    Controller &operator=(Controller &&) = delete;

    /// @brief listens on 127.0.0.1. The first start takes a free port, and each later
    /// one takes the same port again.
    void start();

    /// @brief closes every connection and refuses new ones, as a controller without
    /// power does. Keeps the tags.
    void stop();

    [[nodiscard]] std::uint16_t port() const { return this->listen_port; }

    /// @brief creates a tag or replaces it, its type included, as a program download
    /// does.
    /// @param dims the size of each dimension of an array, or empty for a tag with one
    /// element.
    template<typename T>
    void
    set(const std::string &name,
        const std::vector<T> &values,
        const std::vector<std::uint32_t> &dims) {
        Bytes data(values.size() * sizeof(T));
        for (std::size_t i = 0; i < values.size(); i++) {
            const auto raw = std::bit_cast<std::array<std::uint8_t, sizeof(T)>>(
                static_cast<T>(values[i])
            );
            std::copy(raw.begin(), raw.end(), data.begin() + i * sizeof(T));
        }
        this->put(
            name,
            Tag{
                .type = type_of<T>(),
                .element_size = sizeof(T),
                .dims = dims,
                .data = std::move(data),
            }
        );
    }

    /// @brief creates or replaces an array with one dimension.
    template<typename T>
    void set(const std::string &name, const std::vector<T> &values) {
        this->set(name, values, {static_cast<std::uint32_t>(values.size())});
    }

    /// @brief creates or replaces a tag with one element.
    template<typename T>
        requires std::is_arithmetic_v<T>
    void set(const std::string &name, const T value) {
        this->set(name, std::vector<T>{value}, {});
    }

    /// @brief creates or replaces a BOOL array, which a controller holds as 32-bit
    /// words. The size of values is a multiple of 32.
    void set_bits(const std::string &name, const std::vector<bool> &values);

    /// @brief creates or replaces a structure that a client may only read whole, such
    /// as a STRING.
    void
    set_structure(const std::string &name, std::uint16_t handle, const Bytes &data);

    /// @brief sets the answer to a request for the list of tags. It lists symbols only,
    /// not the tags that set() creates.
    /// @param program the program of the tags, such as "Program:Main", or empty for the
    /// tags of the controller, which name each program too.
    void list(const std::string &program, const std::vector<Symbol> &symbols);

    /// @brief sets the answer to a request for the layout of a structure.
    /// @param structure the number of the layout.
    void set_layout(
        std::uint16_t structure,
        const std::string &name,
        const std::vector<Symbol> &members
    );

    /// @returns the elements of a tag.
    /// @throws std::out_of_range when no tag has the name, and std::invalid_argument
    /// when its type is not T.
    template<typename T>
    [[nodiscard]] std::vector<T> get(const std::string &name) const {
        const auto data = this->read(name, type_of<T>());
        std::vector<T> values(data.size() / sizeof(T));
        for (std::size_t i = 0; i < values.size(); i++) {
            std::array<std::uint8_t, sizeof(T)> raw{};
            std::copy_n(data.begin() + i * sizeof(T), sizeof(T), raw.begin());
            if constexpr (std::same_as<T, bool>)
                values[i] = raw[0] != 0;
            else
                values[i] = std::bit_cast<T>(raw);
        }
        return values;
    }

    /// @returns the elements of a BOOL array. Throws as get does.
    [[nodiscard]] std::vector<bool> get_bits(const std::string &name) const;

    /// @brief deletes a tag, so requests for it fail as for a wrong name.
    void remove(const std::string &name);

    /// @brief refuses every request for a tag for lack of privilege, as a controller
    /// does for a tag whose external access is None. set lifts it.
    void deny(const std::string &name);

    /// @brief makes the controller answer that it does not support a service. A refused
    /// Service::MULTIPLE refuses the whole packet.
    void refuse(Service service);

    /// @brief makes the controller take this long to answer each packet. Each
    /// connection waits for its own answers only.
    void set_delay(std::chrono::milliseconds delay);

    /// @brief makes the controller read requests and answer none, or answer again. A
    /// request that arrives while it is silent never gets an answer.
    void set_silent(bool silent);

    /// @brief closes every client's TCP connection. Clients may connect again at once.
    void drop_connections();

    /// @returns the number of open CIP connections.
    [[nodiscard]] std::size_t connections() const;

    /// @returns the number of TCP connections accepted since the first start.
    [[nodiscard]] std::size_t accepted() const;

    /// @returns the number of requests received for a service. A request inside a
    /// Multiple Service Packet counts by itself.
    [[nodiscard]] std::size_t requests(Service service) const;

    /// @returns the path of each tag request received, in order, with its index, such
    /// as "motors[1].temperatures[4]", in lowercase.
    [[nodiscard]] std::vector<std::string> paths() const;

    /// @brief forgets the counts and paths of the requests received.
    void clear_requests();

    /// @brief answers one CIP request, as the controller does for a connected client.
    /// @param limit the most bytes that the reply may hold.
    [[nodiscard]] Bytes
    answer(std::span<const std::uint8_t> request, std::size_t limit);

private:
    class Session;
    class Reader;

    struct Tag {
        Type type = Type::DINT;
        /// @brief the template handle of a structure.
        std::uint16_t handle = 0;
        std::size_t element_size = 0;
        std::vector<std::uint32_t> dims;
        Bytes data;
        bool denied = false;
    };

    /// @brief the tag that a request names, and its index in the tag.
    struct Path {
        std::string tag;
        std::vector<std::uint32_t> index;
    };

    /// @brief the elements of a tag that a request path names, from offset to the end.
    struct Target {
        Tag *tag = nullptr;
        std::size_t offset = 0;
    };

    /// @brief the layout of a structure, as a controller sends it.
    struct Layout {
        std::uint16_t members = 0;
        /// @brief the members and then the names.
        Bytes data;
    };

    /// @brief an open CIP connection.
    struct Connection {
        /// @brief the identifier that the client gave for messages to it.
        std::uint32_t client_id = 0;
        std::uint16_t serial = 0;
        /// @brief the most bytes in a packet, its sequence number included.
        std::size_t size = 0;
        /// @brief the session that opened the connection.
        const Session *session = nullptr;
    };

    Config config;
    std::uint16_t listen_port = 0;
    std::unique_ptr<asio::io_context> ctx;
    std::unique_ptr<asio::ip::tcp::acceptor> acceptor;
    std::thread thread;

    /// @brief guards the members below, which the test and the server thread share.
    mutable std::mutex mu;
    std::map<std::string, Tag> tags;
    /// @brief the tag list of each program, by its name in lowercase.
    std::map<std::string, std::vector<Symbol>> lists;
    std::map<std::uint16_t, Layout> layouts;
    std::map<std::uint32_t, Connection> open;
    std::set<std::shared_ptr<Session>> sessions;
    std::uint32_t next_id = 1;
    std::size_t accept_count = 0;
    std::map<Service, std::size_t> request_counts;
    std::set<Service> refused;
    std::vector<std::string> request_paths;
    std::chrono::milliseconds delay{0};
    bool silent = false;

    void put(const std::string &name, Tag tag);
    [[nodiscard]] Bytes read(const std::string &name, Type type) const;
    void accept();

    /// @brief removes a session and the connections that it opened.
    void close(const std::shared_ptr<Session> &session);

    /// @brief answers one EtherNet/IP packet, header included.
    /// @returns nothing when the packet needs no reply.
    [[nodiscard]] std::optional<Bytes>
    handle(const Session *session, const Bytes &packet);

    // The methods below need mu.
    [[nodiscard]] static std::optional<Path> parse_path(std::span<const std::uint8_t>);
    [[nodiscard]] std::optional<Target> find(const Path &path);
    [[nodiscard]] Bytes
    dispatch(std::span<const std::uint8_t> request, std::size_t limit);
    /// @brief answers a request for the product name and revision.
    [[nodiscard]] Bytes identity() const;
    /// @brief answers a request for the tags of a program from an instance on.
    [[nodiscard]] Bytes list_tags(
        const std::string &program,
        std::uint16_t instance,
        std::size_t limit
    ) const;
    /// @brief answers a request for the size or the members of a layout.
    [[nodiscard]] Bytes read_layout(
        std::uint8_t service,
        std::uint16_t structure,
        Reader &body,
        std::size_t limit
    ) const;
    [[nodiscard]] Bytes multiple(Reader &body, std::size_t limit);
    [[nodiscard]] static Bytes read_tag(
        std::uint8_t service,
        const Target &target,
        Reader &body,
        std::size_t limit
    );
    [[nodiscard]] static Bytes
    write_tag(std::uint8_t service, const Target &target, Reader &body);
    [[nodiscard]] static Bytes
    modify_tag(std::uint8_t service, const Target &target, Reader &body);
    /// @brief answers a request that came outside a connection.
    [[nodiscard]] Bytes
    manage(const Session *session, std::span<const std::uint8_t> request);
    [[nodiscard]] Bytes
    open_connection(const Session *session, std::uint8_t service, Reader &body);
    [[nodiscard]] Bytes close_connection(std::uint8_t service, Reader &body);
};
}
