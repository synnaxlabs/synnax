// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <atomic>
#include <chrono>
#include <cstddef>
#include <cstdint>
#include <memory>
#include <span>
#include <string>
#include <utility>
#include <vector>

#include "libplctag/lib/libplctag.h"

#include "client/cpp/logix/controller/types.gen.h"
#include "x/cpp/errors/errors.h"

#include "driver/errors/errors.h"
#include "driver/logix/connection/batch.h"
#include "driver/logix/connection/connection.h"
#include "driver/logix/errors/errors.h"

namespace driver::logix::connection {
namespace {
/// @brief the number of values that the library accepts for connection_group_id.
constexpr std::uint32_t GROUP_COUNT = 32768;

bool in_host(const char c) {
    return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
           c == '.' || c == '-' || c == '_';
}

x::errors::Error unreachable_error(const Config &config) {
    return {
        errors::UNREACHABLE,
        "No answer from " + config.address() +
            ". Check that the controller is on, that the Driver can reach it, and that "
            "it has a free connection."
    };
}

/// @returns the text of a request that the controller refused for one tag.
std::string refusal(const int status) {
    switch (status) {
        case PLCTAG_ERR_NOT_FOUND:
        case PLCTAG_ERR_BAD_PARAM:
            return "the controller has no tag or array element of this name";
        case PLCTAG_ERR_OUT_OF_BOUNDS:
            return "the index is past the end of the array";
        case PLCTAG_ERR_NOT_ALLOWED:
            return "the controller does not allow it: check External Access in the "
                   "properties of the tag";
        case PLCTAG_ERR_BAD_STATUS:
            return "the controller does not allow it in its current mode";
        default:
            return "the controller refused the request (" +
                   std::string(plc_tag_decode_error(status)) + ")";
    }
}
}

std::string Config::address() const {
    return this->host + ":" + std::to_string(this->port);
}

std::pair<Config, x::errors::Error>
from_controller(const synnax::logix::controller::Controller &controller) {
    Config config{
        .host = controller.address.host,
        .port = controller.address.port.value_or(DEFAULT_PORT),
        .path = controller.path,
    };
    if (config.host.empty() || !std::ranges::all_of(config.host, in_host))
        return {
            config,
            x::errors::Error(
                x::errors::VALIDATION,
                "\"" + config.host + "\" is not a host name or an IPv4 address"
            )
        };
    return {config, x::errors::NIL};
}

std::vector<Group> Groups::take(const std::size_t count) {
    std::vector<Group> groups(count);
    for (auto &group: groups)
        group = static_cast<Group>(this->next.fetch_add(1) % GROUP_COUNT);
    return groups;
}

Handle::Handle(
    const Config &config,
    Batch &batch,
    std::size_t &load,
    const Group group,
    const std::string &name,
    const std::size_t count,
    const bool list
):
    config(config), batch(batch), load(load), status(PLCTAG_STATUS_PENDING) {
    this->load++;
    const auto attributes = "protocol=ab-eip&plc=ControlLogix&gateway=" +
                            config.address() + "&path=" + config.path +
                            "&connection_group_id=" + std::to_string(group) +
                            "&connection_retry_max_delay_ms=" +
                            std::to_string(MAX_RECONNECT_DELAY.count()) +
                            "&elem_count=" + std::to_string(count) + "&allow_packing=" +
                            (list || count > MAX_PACKED_ELEMENTS ? "0" : "1") +
                            (list ? "&data_format=json" : "") + "&name=" + name;
    this->batch.add();
    this->id = plc_tag_create_ex(attributes.c_str(), &Handle::on_event, this, 0);
    if (this->id < 0) this->finish(this->id);
}

Handle::~Handle() {
    if (this->id > 0) plc_tag_destroy(this->id);
    // The library makes no callback after plc_tag_destroy returns, and it can drop the
    // event that ends a request when its queue is full.
    this->finish(PLCTAG_ERR_ABORT);
    this->load--;
}

void Handle::on_event(
    std::int32_t /*id*/,
    const int event,
    const int status,
    void *handle
) {
    if (event != PLCTAG_EVENT_CREATED && event != PLCTAG_EVENT_READ_COMPLETED &&
        event != PLCTAG_EVENT_WRITE_COMPLETED)
        return;
    static_cast<Handle *>(handle)->finish(status);
}

void Handle::finish(const int result) {
    int pending = PLCTAG_STATUS_PENDING;
    if (result == pending) return;
    if (this->status.compare_exchange_strong(pending, result)) this->batch.done();
}

void Handle::start(int (*request)(std::int32_t, int)) {
    if (this->pending()) return;
    this->batch.add();
    this->status = PLCTAG_STATUS_PENDING;
    this->finish(request(this->id, 0));
}

void Handle::read() {
    this->start(plc_tag_read);
}

void Handle::write() {
    this->start(plc_tag_write);
}

bool Handle::pending() const {
    return this->status == PLCTAG_STATUS_PENDING;
}

x::errors::Error Handle::error() const {
    const int result = this->status;
    switch (result) {
        case PLCTAG_STATUS_OK:
            return x::errors::NIL;
        case PLCTAG_ERR_NO_MATCH:
            return {errors::TYPE_CHANGED, "its type changed on the controller"};
        case PLCTAG_STATUS_PENDING:
        case PLCTAG_ERR_ABORT:
        case PLCTAG_ERR_BAD_CONNECTION:
        case PLCTAG_ERR_BAD_GATEWAY:
        case PLCTAG_ERR_CLOSE:
        case PLCTAG_ERR_NO_RESOURCES:
        case PLCTAG_ERR_OPEN:
        case PLCTAG_ERR_READ:
        case PLCTAG_ERR_TIMEOUT:
        case PLCTAG_ERR_WINSOCK:
        case PLCTAG_ERR_WRITE:
            return unreachable_error(this->config);
        default:
            break;
    }
    // A device that refuses the path fails each waiting tag with the code that a
    // controller sends for a missing tag. Only the state of the connection differs.
    if (plc_tag_get_int_attribute(
            this->id,
            "connection_status",
            PLCTAG_CONN_STATUS_UP
        ) != PLCTAG_CONN_STATUS_UP)
        return {
            errors::BAD_PATH,
            "The device at " + this->config.address() + " has no controller at path " +
                this->config.path + ". Check the slot of the controller."
        };
    return {errors::REFUSED, refusal(result)};
}

std::vector<std::uint8_t> Handle::type() const {
    constexpr const char *ATTRIBUTE = "raw_tag_type_bytes";
    const int size = plc_tag_get_attribute_size(this->id, ATTRIBUTE);
    if (size <= 0) return {};
    std::vector<std::uint8_t> bytes(size);
    if (plc_tag_get_byte_array_attribute(this->id, ATTRIBUTE, bytes.data(), size) !=
        size)
        return {};
    return bytes;
}

std::size_t Handle::size() const {
    return static_cast<std::size_t>(std::max(0, plc_tag_get_size(this->id)));
}

std::string Handle::text() const {
    std::vector<std::uint8_t> data(this->size());
    if (!this->get(data)) return "";
    return {data.begin(), data.end()};
}

bool Handle::get(const std::span<std::uint8_t> out) const {
    return plc_tag_get_raw_bytes(
               this->id,
               0,
               out.data(),
               static_cast<int>(out.size())
           ) == PLCTAG_STATUS_OK;
}

bool Handle::set(const std::span<const std::uint8_t> data) const {
    if (data.size() != this->size()) return false;
    std::vector<std::uint8_t> copy(data.begin(), data.end());
    return plc_tag_set_raw_bytes(
               this->id,
               0,
               copy.data(),
               static_cast<int>(copy.size())
           ) == PLCTAG_STATUS_OK;
}

bool Handle::set_bit(const bool on) const {
    return plc_tag_set_bit(this->id, 0, on ? 1 : 0) == PLCTAG_STATUS_OK;
}

Client::Client(Config config, Batch &batch, std::vector<Group> groups):
    config(std::move(config)),
    batch(batch),
    groups(std::move(groups)),
    loads(this->groups.size()) {}

std::unique_ptr<Handle> Client::open(const std::string &name, const std::size_t count) {
    return this->open(name, count, false);
}

std::unique_ptr<Handle>
Client::open(const std::string &name, const std::size_t count, const bool list) {
    auto place = std::ranges::find_if(this->loads, [](const std::size_t load) {
        return load < TAGS_PER_CONNECTION;
    });
    if (place == this->loads.end()) place = std::ranges::min_element(this->loads);
    const auto group = this->groups[place - this->loads.begin()];
    return std::unique_ptr<Handle>(
        new Handle(this->config, this->batch, *place, group, name, count, list)
    );
}

std::unique_ptr<Handle> Client::open_special(const std::string &name, const bool list) {
    auto handle = this->open(name, 1, list);
    // The library sends nothing for these names until the first explicit read.
    if (!handle->error()) handle->read();
    return handle;
}

std::unique_ptr<Handle> Client::open_identity() {
    return this->open_special("@identity", false);
}

std::unique_ptr<Handle> Client::open_tags() {
    return this->open_special("@tags", true);
}

std::unique_ptr<Handle> Client::open_members(const std::uint16_t structure) {
    return this->open_special("@udt/" + std::to_string(structure), true);
}

x::errors::Error Client::unreachable() const {
    return unreachable_error(this->config);
}

x::errors::Error Client::wait(const std::chrono::milliseconds timeout) const {
    switch (this->batch.wait(timeout)) {
        case Wait::DONE:
            return x::errors::NIL;
        case Wait::INTERRUPTED:
            return driver::errors::NOMINAL_SHUTDOWN_ERROR;
        case Wait::TIMED_OUT:
            break;
    }
    return this->unreachable();
}

std::pair<Identity, x::errors::Error> read_identity(const Handle &handle) {
    // The vendor, the device type, and the product code come before the revision, and
    // the status and the serial number after it.
    constexpr std::size_t REVISION = 6;
    constexpr std::size_t NAME_SIZE = 14;
    std::vector<std::uint8_t> data(handle.size());
    if (data.size() <= NAME_SIZE || !handle.get(data) ||
        data.size() <= NAME_SIZE + data[NAME_SIZE])
        return {
            Identity{},
            x::errors::Error(
                errors::REFUSED,
                "The device did not say what product it is."
            )
        };
    const auto name = data.begin() + NAME_SIZE + 1;
    return {
        Identity{
            .product = std::string(name, name + data[NAME_SIZE]),
            .major_revision = data[REVISION],
            .minor_revision = data[REVISION + 1],
        },
        x::errors::NIL
    };
}
}
