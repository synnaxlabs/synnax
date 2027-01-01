// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cctype>
#include <concepts>
#include <future>
#include <ranges>
#include <stdexcept>
#include <utility>

#include "asio/buffer.hpp"
#include "asio/ip/address.hpp"
#include "asio/post.hpp"
#include "asio/read.hpp"
#include "asio/steady_timer.hpp"
#include "asio/write.hpp"

#include "driver/logix/testutil/controller.h"

namespace driver::logix::testutil {
namespace {
constexpr std::size_t ENCAPSULATION_HEADER_SIZE = 24;
constexpr std::size_t REPLY_HEADER_SIZE = 4;

constexpr std::uint16_t REGISTER_SESSION = 0x65;
constexpr std::uint16_t SEND_RR_DATA = 0x6F;
constexpr std::uint16_t SEND_UNIT_DATA = 0x70;

constexpr std::uint16_t NULL_ADDRESS_ITEM = 0x00;
constexpr std::uint16_t CONNECTED_ADDRESS_ITEM = 0xA1;
constexpr std::uint16_t CONNECTED_DATA_ITEM = 0xB1;
constexpr std::uint16_t UNCONNECTED_DATA_ITEM = 0xB2;

constexpr std::uint8_t GET_ATTRIBUTES_ALL = 0x01;
constexpr std::uint8_t GET_ATTRIBUTE_LIST = 0x03;
constexpr std::uint8_t GET_INSTANCE_ATTRIBUTE_LIST = 0x55;
constexpr std::uint8_t FORWARD_CLOSE = 0x4E;
constexpr std::uint8_t FORWARD_OPEN = 0x54;
constexpr std::uint8_t LARGE_FORWARD_OPEN = 0x5B;
/// @brief the largest connection that the plain Forward Open can ask for.
constexpr std::size_t MAX_PLAIN_CONNECTION_SIZE = 504;

constexpr std::uint8_t SYMBOL_CLASS = 0x6B;
constexpr std::uint8_t TEMPLATE_CLASS = 0x6C;
/// @brief the size of a path to an instance of a class.
constexpr std::size_t INSTANCE_PATH_SIZE = 6;
/// @brief the space between the instances of the tags in a list. A controller leaves
/// gaps too.
constexpr std::size_t INSTANCE_STEP = 3;

const Bytes IDENTITY = {0x20, 0x01, 0x24, 0x01};
const Bytes MESSAGE_ROUTER = {0x20, 0x02, 0x24, 0x01};
const Bytes CONNECTION_MANAGER = {0x20, 0x06, 0x24, 0x01};

/// @brief the general status codes of CIP replies.
enum Status : std::uint8_t {
    OK = 0x00,
    CONNECTION_FAILURE = 0x01,
    INVALID_PARAMETER = 0x03,
    PATH_SEGMENT_ERROR = 0x04,
    PATH_DESTINATION_UNKNOWN = 0x05,
    PARTIAL_TRANSFER = 0x06,
    SERVICE_NOT_SUPPORTED = 0x08,
    PRIVILEGE_VIOLATION = 0x0F,
    NOT_ENOUGH_DATA = 0x13,
    TOO_MUCH_DATA = 0x15,
    EMBEDDED_SERVICE_ERROR = 0x1E,
    GENERAL_ERROR = 0xFF,
};

/// @brief the extended status codes of GENERAL_ERROR and CONNECTION_FAILURE.
enum Extended : std::uint16_t {
    INVALID_CONNECTION_SIZE = 0x0109,
    CONNECTION_LIMIT_REACHED = 0x0113,
    PORT_NOT_AVAILABLE = 0x0311,
    LINK_ADDRESS_NOT_VALID = 0x0312,
    BEYOND_END_OF_TAG = 0x2105,
    TYPE_MISMATCH = 0x2107,
};

template<std::integral T>
void append(Bytes &to, const T value) {
    for (std::size_t i = 0; i < sizeof(T); i++)
        to.push_back(static_cast<std::uint8_t>(value >> (8 * i)));
}

void append(Bytes &to, const std::span<const std::uint8_t> bytes) {
    to.insert(to.end(), bytes.begin(), bytes.end());
}

/// @returns a reply to service that carries extended as its extended status words.
Bytes reply(
    const std::uint8_t service,
    const Status status,
    const std::vector<std::uint16_t> &extended = {}
) {
    Bytes out{
        static_cast<std::uint8_t>(service | 0x80),
        0x00,
        status,
        static_cast<std::uint8_t>(extended.size()),
    };
    for (const auto word: extended)
        append(out, word);
    return out;
}

std::string lower(std::string s) {
    for (auto &c: s)
        c = static_cast<char>(std::tolower(static_cast<unsigned char>(c)));
    return s;
}

std::string index_text(const std::vector<std::uint32_t> &index) {
    if (index.empty()) return "";
    std::string text = "[";
    for (const auto i: index)
        text += (text.size() > 1 ? "," : "") + std::to_string(i);
    return text + "]";
}
}

/// @brief reads little-endian values from the front of a request. A read past the end
/// returns zeros and makes overran true.
class Controller::Reader {
    std::span<const std::uint8_t> bytes;
    bool overrun = false;

public:
    explicit Reader(const std::span<const std::uint8_t> bytes): bytes(bytes) {}

    std::span<const std::uint8_t> take(const std::size_t count) {
        if (count > this->bytes.size()) {
            this->overrun = true;
            this->bytes = {};
            return {};
        }
        const auto taken = this->bytes.first(count);
        this->bytes = this->bytes.subspan(count);
        return taken;
    }

    template<typename T>
    T next() {
        T value = 0;
        std::size_t shift = 0;
        for (const auto byte: this->take(sizeof(T))) {
            value = static_cast<T>(value | (static_cast<T>(byte) << shift));
            shift += 8;
        }
        return value;
    }

    /// @returns the bytes not read yet, without reading them.
    [[nodiscard]] std::span<const std::uint8_t> rest() const { return this->bytes; }

    /// @returns whether a read passed the end.
    [[nodiscard]] bool overran() const { return this->overrun; }
};

/// @brief one client's TCP connection. Only the server thread uses it.
class Controller::Session : public std::enable_shared_from_this<Session> {
    Controller &controller;
    asio::ip::tcp::socket socket;
    asio::steady_timer timer;
    Bytes packet;
    Bytes answer;

public:
    Session(Controller &controller, asio::ip::tcp::socket socket):
        controller(controller),
        socket(std::move(socket)),
        timer(this->socket.get_executor()) {}

    void shut() {
        asio::error_code ignored;
        this->timer.cancel();
        // NOLINTNEXTLINE(bugprone-unused-return-value): a failed close is closed.
        this->socket.close(ignored);
    }

    void read() {
        this->packet.resize(ENCAPSULATION_HEADER_SIZE);
        asio::async_read(
            this->socket,
            asio::buffer(this->packet),
            [self = this->shared_from_this()](const auto ec, std::size_t) {
                if (ec)
                    self->controller.close(self);
                else
                    self->read_body();
            }
        );
    }

private:
    void read_body() {
        const std::size_t size = this->packet[2] | (this->packet[3] << 8);
        this->packet.resize(ENCAPSULATION_HEADER_SIZE + size);
        asio::async_read(
            this->socket,
            asio::buffer(this->packet.data() + ENCAPSULATION_HEADER_SIZE, size),
            [self = this->shared_from_this()](const auto ec, std::size_t) {
                if (ec)
                    self->controller.close(self);
                else
                    self->respond();
            }
        );
    }

    void respond() {
        auto reply = this->controller.handle(this, this->packet);
        if (!reply.has_value()) {
            this->read();
            return;
        }
        this->answer = std::move(*reply);
        std::chrono::milliseconds delay;
        {
            const std::scoped_lock lock(this->controller.mu);
            delay = this->controller.delay;
        }
        if (delay.count() == 0) {
            this->write();
            return;
        }
        this->timer.expires_after(delay);
        this->timer.async_wait([self = this->shared_from_this()](const auto ec) {
            if (!ec) self->write();
        });
    }

    void write() {
        asio::async_write(
            this->socket,
            asio::buffer(this->answer),
            [self = this->shared_from_this()](const auto ec, std::size_t) {
                if (ec)
                    self->controller.close(self);
                else
                    self->read();
            }
        );
    }
};

Controller::Controller(Config config): config(std::move(config)) {}

Controller::~Controller() {
    this->stop();
}

void Controller::start() {
    if (this->thread.joinable()) return;
    this->ctx = std::make_unique<asio::io_context>();
    this->acceptor = std::make_unique<asio::ip::tcp::acceptor>(
        *this->ctx,
        asio::ip::tcp::endpoint(asio::ip::make_address("127.0.0.1"), this->listen_port)
    );
    this->listen_port = this->acceptor->local_endpoint().port();
    this->accept();
    this->thread = std::thread([this] { this->ctx->run(); });
}

void Controller::stop() {
    if (!this->thread.joinable()) return;
    this->ctx->stop();
    this->thread.join();
    {
        const std::scoped_lock lock(this->mu);
        this->sessions.clear();
        this->open.clear();
    }
    this->acceptor.reset();
    this->ctx.reset();
}

void Controller::accept() {
    this->acceptor->async_accept([this](const auto ec, asio::ip::tcp::socket socket) {
        if (ec) return;
        asio::error_code ignored;
        // NOLINTNEXTLINE(bugprone-unused-return-value): only the speed depends on it.
        socket.set_option(asio::ip::tcp::no_delay(true), ignored);
        const auto session = std::make_shared<Session>(*this, std::move(socket));
        {
            const std::scoped_lock lock(this->mu);
            this->sessions.insert(session);
            this->accept_count++;
        }
        session->read();
        this->accept();
    });
}

void Controller::close(const std::shared_ptr<Session> &session) {
    session->shut();
    const std::scoped_lock lock(this->mu);
    this->sessions.erase(session);
    std::erase_if(this->open, [&](const auto &entry) {
        return entry.second.session == session.get();
    });
}

void Controller::drop_connections() {
    if (!this->thread.joinable()) return;
    std::promise<void> done;
    asio::post(*this->ctx, [&] {
        std::set<std::shared_ptr<Session>> dropped;
        {
            const std::scoped_lock lock(this->mu);
            dropped.swap(this->sessions);
            this->open.clear();
        }
        for (const auto &session: dropped)
            session->shut();
        done.set_value();
    });
    done.get_future().wait();
}

void Controller::put(const std::string &name, Tag tag) {
    std::size_t count = 1;
    for (const auto dim: tag.dims)
        count *= dim;
    if (tag.data.size() != count * tag.element_size)
        throw std::invalid_argument("the dimensions of " + name + " do not fit it");
    const std::scoped_lock lock(this->mu);
    this->tags[lower(name)] = std::move(tag);
}

void Controller::set_bits(const std::string &name, const std::vector<bool> &values) {
    if (values.size() % 32 != 0)
        throw std::invalid_argument("a BOOL array holds a multiple of 32 elements");
    Bytes data(values.size() / 8);
    for (std::size_t i = 0; i < values.size(); i++)
        if (values[i]) data[i / 8] |= static_cast<std::uint8_t>(1U << (i % 8));
    this->put(
        name,
        Tag{
            .type = Type::DWORD,
            .element_size = 4,
            .dims = {static_cast<std::uint32_t>(values.size() / 32)},
            .data = std::move(data),
        }
    );
}

void Controller::set_structure(
    const std::string &name,
    const std::uint16_t handle,
    const Bytes &data
) {
    this->put(
        name,
        Tag{
            .type = Type::STRUCTURE,
            .handle = handle,
            .element_size = data.size(),
            .data = data,
        }
    );
}

Bytes Controller::read(const std::string &name, const Type type) const {
    const std::scoped_lock lock(this->mu);
    const auto &tag = this->tags.at(lower(name));
    if (tag.type != type)
        throw std::invalid_argument(name + " does not have the requested type");
    return tag.data;
}

std::vector<bool> Controller::get_bits(const std::string &name) const {
    const auto data = this->read(name, Type::DWORD);
    std::vector<bool> values(data.size() * 8);
    for (std::size_t i = 0; i < values.size(); i++)
        values[i] = ((data[i / 8] >> (i % 8)) & 1U) != 0;
    return values;
}

void Controller::list(const std::string &program, const std::vector<Symbol> &symbols) {
    const std::scoped_lock lock(this->mu);
    this->lists[lower(program)] = symbols;
}

void Controller::set_layout(
    const std::uint16_t structure,
    const std::string &name,
    const std::vector<Symbol> &members
) {
    Layout layout{.members = static_cast<std::uint16_t>(members.size())};
    std::uint32_t offset = 0;
    for (const auto &member: members) {
        const bool array = !member.dims.empty();
        append(
            layout.data,
            static_cast<std::uint16_t>(array ? member.dims.front() : 0)
        );
        append(
            layout.data,
            static_cast<std::uint16_t>(member.type | (array ? 0x2000 : 0))
        );
        append(layout.data, offset);
        offset += 4;
    }
    // A controller sends more about the structure after a semicolon.
    std::string names = name + ";n" + '\0';
    for (const auto &member: members)
        names += member.name + '\0';
    layout.data.insert(layout.data.end(), names.begin(), names.end());
    // The size that the controller tells counts whole words after 23 more bytes.
    while ((layout.data.size() + 23) % 4 != 0)
        layout.data.push_back(0);
    const std::scoped_lock lock(this->mu);
    this->layouts[structure] = std::move(layout);
}

void Controller::remove(const std::string &name) {
    const std::scoped_lock lock(this->mu);
    this->tags.erase(lower(name));
}

void Controller::deny(const std::string &name) {
    const std::scoped_lock lock(this->mu);
    this->tags.at(lower(name)).denied = true;
}

void Controller::refuse(const Service service) {
    const std::scoped_lock lock(this->mu);
    this->refused.insert(service);
}

void Controller::set_delay(const std::chrono::milliseconds delay) {
    const std::scoped_lock lock(this->mu);
    this->delay = delay;
}

void Controller::set_silent(const bool silent) {
    const std::scoped_lock lock(this->mu);
    this->silent = silent;
}

std::size_t Controller::connections() const {
    const std::scoped_lock lock(this->mu);
    return this->open.size();
}

std::size_t Controller::accepted() const {
    const std::scoped_lock lock(this->mu);
    return this->accept_count;
}

std::size_t Controller::requests(const Service service) const {
    const std::scoped_lock lock(this->mu);
    const auto it = this->request_counts.find(service);
    return it == this->request_counts.end() ? 0 : it->second;
}

std::vector<std::string> Controller::paths() const {
    const std::scoped_lock lock(this->mu);
    return this->request_paths;
}

void Controller::clear_requests() {
    const std::scoped_lock lock(this->mu);
    this->request_counts.clear();
    this->request_paths.clear();
}

Bytes Controller::answer(
    const std::span<const std::uint8_t> request,
    const std::size_t limit
) {
    const std::scoped_lock lock(this->mu);
    return this->dispatch(request, limit);
}

std::optional<Bytes> Controller::handle(const Session *session, const Bytes &packet) {
    const std::scoped_lock lock(this->mu);
    if (this->silent) return std::nullopt;
    Reader in(packet);
    const auto command = in.next<std::uint16_t>();
    in.take(2);
    auto handle = in.next<std::uint32_t>();
    const auto status = in.next<std::uint32_t>();
    const auto context = in.take(8);
    const auto options = in.next<std::uint32_t>();

    Bytes body;
    if (command == REGISTER_SESSION) {
        handle = this->next_id++;
        append(body, in.rest());
    } else if (command == SEND_RR_DATA || command == SEND_UNIT_DATA) {
        // The interface handle and the timeout.
        append(body, in.take(6));
        if (in.next<std::uint16_t>() != 2) return std::nullopt;
        append<std::uint16_t>(body, 2);
        const auto address_type = in.next<std::uint16_t>();
        const auto address = in.take(in.next<std::uint16_t>());
        const auto data_type = in.next<std::uint16_t>();
        Reader data(in.take(in.next<std::uint16_t>()));
        if (in.overran()) return std::nullopt;
        if (command == SEND_RR_DATA) {
            if (address_type != NULL_ADDRESS_ITEM || data_type != UNCONNECTED_DATA_ITEM)
                return std::nullopt;
            const auto answer = this->manage(session, data.rest());
            append<std::uint32_t>(body, NULL_ADDRESS_ITEM);
            append(body, UNCONNECTED_DATA_ITEM);
            append(body, static_cast<std::uint16_t>(answer.size()));
            append(body, answer);
        } else {
            if (address_type != CONNECTED_ADDRESS_ITEM ||
                data_type != CONNECTED_DATA_ITEM)
                return std::nullopt;
            const auto conn = this->open.find(Reader(address).next<std::uint32_t>());
            // A controller ignores a packet for a connection that it does not hold.
            if (conn == this->open.end() || data.rest().size() > conn->second.size)
                return std::nullopt;
            const auto sequence = data.next<std::uint16_t>();
            const auto answer = this->dispatch(data.rest(), conn->second.size - 2);
            append(body, CONNECTED_ADDRESS_ITEM);
            append<std::uint16_t>(body, 4);
            append(body, conn->second.client_id);
            append(body, CONNECTED_DATA_ITEM);
            append(body, static_cast<std::uint16_t>(answer.size() + 2));
            append(body, sequence);
            append(body, answer);
        }
    } else
        return std::nullopt;

    Bytes out;
    append(out, command);
    append(out, static_cast<std::uint16_t>(body.size()));
    append(out, handle);
    append(out, status);
    append(out, context);
    append(out, options);
    append(out, body);
    return out;
}

Bytes Controller::manage(
    const Session *session,
    const std::span<const std::uint8_t> request
) {
    Reader in(request);
    const auto service = in.next<std::uint8_t>();
    const auto path = in.take(in.next<std::uint8_t>() * std::size_t{2});
    if (in.overran()) return reply(service, NOT_ENOUGH_DATA);
    if (!std::ranges::equal(path, CONNECTION_MANAGER))
        return reply(service, PATH_DESTINATION_UNKNOWN, {0});
    if (service == FORWARD_CLOSE) return this->close_connection(service, in);
    if (service == FORWARD_OPEN ||
        (service == LARGE_FORWARD_OPEN &&
         this->config.max_connection_size > MAX_PLAIN_CONNECTION_SIZE))
        return this->open_connection(session, service, in);
    return reply(service, SERVICE_NOT_SUPPORTED);
}

Bytes Controller::open_connection(
    const Session *session,
    const std::uint8_t service,
    Reader &body
) {
    const auto parameters = [&]() -> std::size_t {
        if (service == LARGE_FORWARD_OPEN) return body.next<std::uint32_t>() & 0xFFFF;
        return body.next<std::uint16_t>() & 0x1FF;
    };
    // The priority, the timeout, and the identifier that the controller picks.
    body.take(6);
    Connection conn{
        .client_id = body.next<std::uint32_t>(),
        .serial = body.next<std::uint16_t>(),
        .session = session,
    };
    const auto originator = body.take(6);
    // The timeout multiplier.
    body.take(4);
    const auto to_controller_interval = body.next<std::uint32_t>();
    conn.size = parameters();
    const auto to_client_interval = body.next<std::uint32_t>();
    conn.size = std::min(conn.size, parameters());
    // The transport class.
    body.take(1);
    const auto path = body.take(body.next<std::uint8_t>() * std::size_t{2});
    if (body.overran()) return reply(service, NOT_ENOUGH_DATA);

    if (path.size() != 2 + MESSAGE_ROUTER.size() ||
        !std::ranges::equal(path.subspan(2), MESSAGE_ROUTER))
        return reply(service, PATH_SEGMENT_ERROR, {0});
    if (path[0] != 0x01)
        return reply(service, CONNECTION_FAILURE, {PORT_NOT_AVAILABLE});
    if (path[1] != this->config.slot)
        return reply(service, CONNECTION_FAILURE, {LINK_ADDRESS_NOT_VALID});
    if (conn.size > this->config.max_connection_size)
        return reply(
            service,
            CONNECTION_FAILURE,
            {INVALID_CONNECTION_SIZE, this->config.max_connection_size}
        );
    if (this->open.size() >= this->config.max_connections)
        return reply(service, CONNECTION_FAILURE, {CONNECTION_LIMIT_REACHED});

    const auto id = this->next_id++;
    this->open[id] = conn;
    auto out = reply(service, OK);
    append(out, id);
    append(out, conn.client_id);
    append(out, conn.serial);
    append(out, originator);
    append(out, to_controller_interval);
    append(out, to_client_interval);
    // The controller has no more to say.
    append<std::uint16_t>(out, 0);
    return out;
}

Bytes Controller::close_connection(const std::uint8_t service, Reader &body) {
    // The priority and the timeout.
    body.take(2);
    const auto serial = body.next<std::uint16_t>();
    const auto originator = body.take(6);
    if (body.overran()) return reply(service, NOT_ENOUGH_DATA);
    std::erase_if(this->open, [&](const auto &entry) {
        return entry.second.serial == serial;
    });
    auto out = reply(service, OK);
    append(out, serial);
    append(out, originator);
    append<std::uint16_t>(out, 0);
    return out;
}

std::optional<Controller::Path>
Controller::parse_path(const std::span<const std::uint8_t> bytes) {
    Reader in(bytes);
    Path path;
    while (!in.rest().empty() && !in.overran()) {
        switch (in.next<std::uint8_t>()) {
            case 0x91: {
                const std::size_t size = in.next<std::uint8_t>();
                const auto name = in.take(size);
                in.take(size % 2);
                if (!path.tag.empty()) path.tag += index_text(path.index) + ".";
                path.tag += lower(std::string(name.begin(), name.end()));
                path.index.clear();
                break;
            }
            case 0x28:
                path.index.push_back(in.next<std::uint8_t>());
                break;
            case 0x29:
                in.take(1);
                path.index.push_back(in.next<std::uint16_t>());
                break;
            case 0x2A:
                in.take(1);
                path.index.push_back(in.next<std::uint32_t>());
                break;
            default:
                return std::nullopt;
        }
    }
    if (in.overran() || path.tag.empty()) return std::nullopt;
    return path;
}

std::optional<Controller::Target> Controller::find(const Path &path) {
    const auto it = this->tags.find(path.tag);
    if (it == this->tags.end()) return std::nullopt;
    auto &tag = it->second;
    if (path.index.empty()) return Target{.tag = &tag};
    if (path.index.size() != tag.dims.size()) return std::nullopt;
    std::size_t element = 0;
    for (std::size_t i = 0; i < tag.dims.size(); i++) {
        if (path.index[i] >= tag.dims[i]) return std::nullopt;
        element = element * tag.dims[i] + path.index[i];
    }
    return Target{.tag = &tag, .offset = element * tag.element_size};
}

Bytes Controller::identity() const {
    auto out = reply(GET_ATTRIBUTES_ALL, OK);
    // Rockwell Automation, a programmable logic controller, and a product code.
    append<std::uint16_t>(out, 0x01);
    append<std::uint16_t>(out, 0x0E);
    append<std::uint16_t>(out, 166);
    // Revision 33.11, the status, and the serial number.
    out.push_back(33);
    out.push_back(11);
    append<std::uint16_t>(out, 0x3160);
    append<std::uint32_t>(out, 0x01020304);
    out.push_back(static_cast<std::uint8_t>(this->config.product.size()));
    for (const char c: this->config.product)
        out.push_back(static_cast<std::uint8_t>(c));
    out.push_back(0x03);
    return out;
}

Bytes Controller::dispatch(
    const std::span<const std::uint8_t> request,
    const std::size_t limit
) {
    Reader in(request);
    const auto service = in.next<std::uint8_t>();
    const auto path_bytes = in.take(in.next<std::uint8_t>() * std::size_t{2});
    if (in.overran()) return reply(service, NOT_ENOUGH_DATA);
    this->request_counts[static_cast<Service>(service)]++;
    if (this->refused.contains(static_cast<Service>(service)))
        return reply(service, SERVICE_NOT_SUPPORTED);

    if (std::ranges::equal(path_bytes, IDENTITY)) {
        if (service != GET_ATTRIBUTES_ALL) return reply(service, SERVICE_NOT_SUPPORTED);
        return this->identity();
    }
    if (std::ranges::equal(path_bytes, MESSAGE_ROUTER)) {
        if (service != static_cast<std::uint8_t>(Service::MULTIPLE))
            return reply(service, SERVICE_NOT_SUPPORTED);
        return this->multiple(in, limit);
    }
    if (path_bytes.size() >= INSTANCE_PATH_SIZE) {
        const auto owner = path_bytes.first(path_bytes.size() - INSTANCE_PATH_SIZE);
        const auto end = path_bytes.last(INSTANCE_PATH_SIZE);
        const auto instance = static_cast<std::uint16_t>(end[4] | end[5] << 8);
        if (end[0] == 0x20 && end[2] == 0x25 && end[3] == 0x00) {
            if (end[1] == SYMBOL_CLASS && service == GET_INSTANCE_ATTRIBUTE_LIST) {
                const auto program = parse_path(owner);
                return this->list_tags(program ? program->tag : "", instance, limit);
            }
            if (end[1] == TEMPLATE_CLASS)
                return this->read_layout(service, instance, in, limit);
        }
    }
    const auto path = parse_path(path_bytes);
    if (!path.has_value()) return reply(service, PATH_SEGMENT_ERROR, {0});
    this->request_paths.push_back(path->tag + index_text(path->index));
    const auto target = this->find(*path);
    if (!target.has_value()) return reply(service, PATH_DESTINATION_UNKNOWN, {0});
    if (target->tag->denied) return reply(service, PRIVILEGE_VIOLATION);
    switch (static_cast<Service>(service)) {
        case Service::READ_TAG:
        case Service::READ_TAG_FRAGMENTED:
            return read_tag(service, *target, in, limit);
        case Service::WRITE_TAG:
        case Service::WRITE_TAG_FRAGMENTED:
            return write_tag(service, *target, in);
        case Service::READ_MODIFY_WRITE:
            return modify_tag(service, *target, in);
        default:
            return reply(service, SERVICE_NOT_SUPPORTED);
    }
}

Bytes Controller::list_tags(
    const std::string &program,
    const std::uint16_t instance,
    const std::size_t limit
) const {
    constexpr auto SERVICE = GET_INSTANCE_ATTRIBUTE_LIST;
    const auto it = this->lists.find(program);
    if (it == this->lists.end()) return reply(SERVICE, PATH_DESTINATION_UNKNOWN, {0});
    auto out = reply(SERVICE, OK);
    for (std::size_t i = 0; i < it->second.size(); i++) {
        const auto &symbol = it->second[i];
        const auto id = static_cast<std::uint32_t>((i + 1) * INSTANCE_STEP);
        if (id < instance) continue;
        Bytes entry;
        append(entry, id);
        append(
            entry,
            static_cast<std::uint16_t>(symbol.type | symbol.dims.size() << 13)
        );
        // The size of one element, which no spec reads.
        append<std::uint16_t>(entry, 4);
        for (std::size_t d = 0; d < 3; d++)
            append<std::uint32_t>(entry, d < symbol.dims.size() ? symbol.dims[d] : 0);
        append(entry, static_cast<std::uint16_t>(symbol.name.size()));
        entry.insert(entry.end(), symbol.name.begin(), symbol.name.end());
        if (out.size() + entry.size() > limit) {
            out[2] = PARTIAL_TRANSFER;
            break;
        }
        append(out, entry);
    }
    return out;
}

Bytes Controller::read_layout(
    const std::uint8_t service,
    const std::uint16_t structure,
    Reader &body,
    const std::size_t limit
) const {
    const auto it = this->layouts.find(structure);
    if (it == this->layouts.end()) return reply(service, PATH_DESTINATION_UNKNOWN, {0});
    const auto &[members, data] = it->second;
    if (service == GET_ATTRIBUTE_LIST) {
        auto out = reply(service, OK);
        append<std::uint16_t>(out, 4);
        const auto attribute = [&out](const std::uint16_t id, const auto value) {
            append(out, id);
            append<std::uint16_t>(out, OK);
            append(out, value);
        };
        // The controller counts 23 bytes more than it sends, in 32-bit words.
        attribute(4, static_cast<std::uint32_t>((data.size() + 23) / 4));
        // The size of the structure and its handle, which no spec reads.
        attribute(5, std::uint32_t{4});
        attribute(2, members);
        attribute(1, structure);
        return out;
    }
    if (service != static_cast<std::uint8_t>(Service::READ_TAG))
        return reply(service, SERVICE_NOT_SUPPORTED);
    const std::size_t offset = body.next<std::uint32_t>();
    const std::size_t size = body.next<std::uint16_t>();
    if (body.overran()) return reply(service, NOT_ENOUGH_DATA);
    if (offset > data.size()) return reply(service, GENERAL_ERROR, {BEYOND_END_OF_TAG});
    const auto rest = std::min(size, data.size() - offset);
    const auto count = std::min(rest, limit - REPLY_HEADER_SIZE);
    auto out = reply(service, count < rest ? PARTIAL_TRANSFER : OK);
    append(out, std::span(data).subspan(offset, count));
    return out;
}

Bytes Controller::multiple(Reader &body, const std::size_t limit) {
    constexpr auto SERVICE = static_cast<std::uint8_t>(Service::MULTIPLE);
    const auto all = body.rest();
    const std::size_t count = body.next<std::uint16_t>();
    std::vector<std::size_t> starts;
    starts.reserve(count + 1);
    for (std::size_t i = 0; i < count; i++)
        starts.push_back(body.next<std::uint16_t>());
    if (body.overran()) return reply(SERVICE, NOT_ENOUGH_DATA);
    starts.push_back(all.size());
    if (!std::ranges::is_sorted(starts)) return reply(SERVICE, INVALID_PARAMETER);

    auto status = OK;
    Bytes offsets;
    Bytes answers;
    const auto offsets_size = 2 + 2 * count;
    for (std::size_t i = 0; i < count; i++) {
        // Each later reply needs room for its header at least.
        const auto used = REPLY_HEADER_SIZE + offsets_size + answers.size() +
                          REPLY_HEADER_SIZE * (count - i - 1);
        const auto answer = this->dispatch(
            all.subspan(starts[i], starts[i + 1] - starts[i]),
            limit > used ? limit - used : 0
        );
        if (answer[2] != OK) status = EMBEDDED_SERVICE_ERROR;
        append(offsets, static_cast<std::uint16_t>(offsets_size + answers.size()));
        append(answers, answer);
    }
    auto out = reply(SERVICE, status);
    append(out, static_cast<std::uint16_t>(count));
    append(out, offsets);
    append(out, answers);
    return out;
}

Bytes Controller::read_tag(
    const std::uint8_t service,
    const Target &target,
    Reader &body,
    const std::size_t limit
) {
    const auto &tag = *target.tag;
    const std::size_t size = body.next<std::uint16_t>() * tag.element_size;
    const std::size_t skip = service == static_cast<std::uint8_t>(
                                            Service::READ_TAG_FRAGMENTED
                                        )
                               ? body.next<std::uint32_t>()
                               : 0;
    if (body.overran()) return reply(service, NOT_ENOUGH_DATA);
    if (!body.rest().empty()) return reply(service, TOO_MUCH_DATA);
    if (size == 0 || skip >= size || target.offset + size > tag.data.size())
        return reply(service, GENERAL_ERROR, {BEYOND_END_OF_TAG});

    const bool structure = tag.type == Type::STRUCTURE;
    const std::size_t head = REPLY_HEADER_SIZE + (structure ? 4 : 2);
    const std::size_t room = limit > head ? limit - head : 0;
    auto count = size - skip;
    const bool partial = count > room;
    // A partial reply ends on a whole element, or a whole word of a structure.
    if (partial) count = room - room % (structure ? 4 : tag.element_size);
    auto out = reply(service, partial ? PARTIAL_TRANSFER : OK);
    append(out, static_cast<std::uint16_t>(tag.type));
    if (structure) append(out, tag.handle);
    append(out, std::span(tag.data).subspan(target.offset + skip, count));
    return out;
}

Bytes Controller::write_tag(
    const std::uint8_t service,
    const Target &target,
    Reader &body
) {
    auto &tag = *target.tag;
    const auto type = static_cast<Type>(body.next<std::uint16_t>());
    const std::uint16_t handle = type == Type::STRUCTURE ? body.next<std::uint16_t>()
                                                         : 0;
    const std::size_t size = body.next<std::uint16_t>() * tag.element_size;
    const bool fragment = service ==
                          static_cast<std::uint8_t>(Service::WRITE_TAG_FRAGMENTED);
    const std::size_t skip = fragment ? body.next<std::uint32_t>() : 0;
    if (body.overran()) return reply(service, NOT_ENOUGH_DATA);
    if (type != tag.type || handle != tag.handle)
        return reply(service, GENERAL_ERROR, {TYPE_MISMATCH});
    const auto data = body.rest();
    if (size == 0 || target.offset + size > tag.data.size() ||
        skip + data.size() > size)
        return reply(service, GENERAL_ERROR, {BEYOND_END_OF_TAG});
    if (data.empty() || (!fragment && data.size() < size))
        return reply(service, NOT_ENOUGH_DATA);
    std::ranges::copy(data, tag.data.begin() + target.offset + skip);
    return reply(service, OK);
}

Bytes Controller::modify_tag(
    const std::uint8_t service,
    const Target &target,
    Reader &body
) {
    auto &tag = *target.tag;
    const std::size_t size = body.next<std::uint16_t>();
    if (body.overran()) return reply(service, NOT_ENOUGH_DATA);
    const std::set<std::size_t> sizes = {1, 2, 4, 8, 12};
    if (!sizes.contains(size) || size > tag.element_size)
        return reply(service, INVALID_PARAMETER);
    const auto set = body.take(size);
    const auto keep = body.take(size);
    if (body.overran()) return reply(service, NOT_ENOUGH_DATA);
    if (!body.rest().empty()) return reply(service, TOO_MUCH_DATA);
    for (std::size_t i = 0; i < size; i++) {
        auto &byte = tag.data[target.offset + i];
        byte = static_cast<std::uint8_t>((byte | set[i]) & keep[i]);
    }
    return reply(service, OK);
}
}
