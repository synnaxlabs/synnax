// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <memory>
#include <stdexcept>
#include <string>
#include <tuple>
#include <unordered_map>
#include <utility>
#include <vector>

#include "client/cpp/can/bus/bus.h"
#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/serial/port/port.h"
#include "client/cpp/serial/port/types.gen.h"
#include "client/cpp/tcp/server/server.h"
#include "client/cpp/tcp/server/types.gen.h"
#include "client/cpp/websocket/server/server.h"
#include "client/cpp/websocket/server/types.gen.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/task/status_cache.h"

namespace driver::task {
StatusCache::StatusCache(synnax::status::Client client): client(std::move(client)) {}

std::shared_ptr<StatusCache::Entry>
StatusCache::entry_for(const synnax::task::Status &status) {
    const auto &owner = status.owner.value();
    std::lock_guard lock{this->mu};
    if (this->released.contains(owner)) return nullptr;
    auto &entry = this->entries[owner];
    if (entry != nullptr) return entry;
    // Filled before resend can reach it, so a re-send never sends an empty status.
    entry = std::make_shared<Entry>();
    entry->status = status;
    entry->status.details.cmd.clear();
    return entry;
}

x::errors::Error StatusCache::write(synnax::task::Status &status) {
    const auto err = this->client.set<synnax::task::StatusDetails>(status);
    if (err) this->is_stale = true;
    return err;
}

x::errors::Error StatusCache::set(synnax::task::Status &status) {
    const auto entry = this->entry_for(status);
    if (entry == nullptr) return x::errors::NIL;
    std::lock_guard lock{entry->mu};
    // drop can run between the lookup and the lock.
    if (entry->dropped) return x::errors::NIL;
    entry->status = status;
    entry->status.details.cmd.clear();
    return this->write(status);
}

x::errors::Error StatusCache::resend() {
    // Cleared first, so a write that fails during the re-send marks the cache again.
    this->is_stale = false;
    std::vector<std::shared_ptr<Entry>> entries;
    {
        std::lock_guard lock{this->mu};
        entries.reserve(this->entries.size());
        for (const auto &[_, entry]: this->entries)
            entries.push_back(entry);
    }
    x::errors::Error first_err = x::errors::NIL;
    for (const auto &entry: entries) {
        std::lock_guard lock{entry->mu};
        // drop can run between the copy and the lock.
        if (entry->dropped) continue;
        auto status = entry->status;
        status.time = x::telem::Timestamp::now();
        if (const auto err = this->write(status); err && !first_err) first_err = err;
    }
    return first_err;
}

std::optional<synnax::task::Status> StatusCache::latest(const synnax::task::Key &key) {
    std::shared_ptr<Entry> entry;
    {
        std::lock_guard lock{this->mu};
        const auto it = this->entries.find(synnax::task::resource_id(key));
        if (it == this->entries.end()) return std::nullopt;
        entry = it->second;
    }
    std::lock_guard lock{entry->mu};
    // drop can run between the lookup and the lock.
    if (entry->dropped) return std::nullopt;
    return entry->status;
}

void StatusCache::drop(const synnax::task::Key &key) {
    const auto owner = synnax::task::resource_id(key);
    std::shared_ptr<Entry> entry;
    {
        std::lock_guard lock{this->mu};
        this->released.insert(owner);
        const auto it = this->entries.find(owner);
        if (it == this->entries.end()) return;
        entry = it->second;
        this->entries.erase(it);
    }
    // Set under the lock of the writes, so a re-send that passed its check finishes
    // its write first.
    std::lock_guard lock{entry->mu};
    entry->dropped = true;
}

void StatusCache::claim(const synnax::task::Key &key) {
    std::lock_guard lock{this->mu};
    this->released.erase(synnax::task::resource_id(key));
}

namespace {
/// @returns the lookup of the name and rack of the serial ports that ports reads. A key
/// that is not a UUID names no port.
StatusOwnerLookup can_buses(std::shared_ptr<const synnax::can::bus::Client> buses) {
    return [buses = std::move(buses)](const std::vector<std::string> &keys) {
        std::unordered_map<std::string, StatusOwner> found;
        std::vector<synnax::can::bus::Key> bus_keys;
        for (const auto &key: keys)
            if (auto [bus_key, err] = x::uuid::UUID::parse(key); !err)
                bus_keys.push_back(bus_key);
        if (bus_keys.empty()) return std::pair{found, x::errors::NIL};
        auto [found_buses, err] = buses->retrieve(
            synnax::can::bus::Where{.key = bus_keys}
        );
        if (err) return std::pair{found, err};
        for (const auto &bus: found_buses)
            found[bus.key.to_string()] = StatusOwner{
                .name = bus.name,
                .rack = bus.rack,
            };
        return std::pair{found, x::errors::NIL};
    };
}

StatusOwnerLookup
serial_ports(std::shared_ptr<const synnax::serial::port::Client> ports) {
    return [ports = std::move(ports)](const std::vector<std::string> &keys) {
        std::unordered_map<std::string, StatusOwner> found;
        std::vector<synnax::serial::port::Key> port_keys;
        for (const auto &key: keys)
            if (auto [port_key, err] = x::uuid::UUID::parse(key); !err)
                port_keys.push_back(port_key);
        if (port_keys.empty()) return std::pair{found, x::errors::NIL};
        auto [found_ports, err] = ports->retrieve(
            synnax::serial::port::Where{.key = port_keys}
        );
        if (err) return std::pair{found, err};
        for (const auto &port: found_ports)
            found[port.key.to_string()] = StatusOwner{
                .name = port.name,
                .rack = port.rack,
            };
        return std::pair{found, x::errors::NIL};
    };
}

/// @returns the lookup of the name and rack of the TCP servers that servers reads. A
/// key that is not a UUID names no server.
StatusOwnerLookup
tcp_servers(std::shared_ptr<const synnax::tcp::server::Client> servers) {
    return [servers = std::move(servers)](const std::vector<std::string> &keys) {
        std::unordered_map<std::string, StatusOwner> found;
        std::vector<synnax::tcp::server::Key> server_keys;
        for (const auto &key: keys)
            if (auto [server_key, err] = x::uuid::UUID::parse(key); !err)
                server_keys.push_back(server_key);
        if (server_keys.empty()) return std::pair{found, x::errors::NIL};
        auto [found_servers, err] = servers->retrieve(
            synnax::tcp::server::Where{.key = server_keys}
        );
        if (err) return std::pair{found, err};
        for (const auto &server: found_servers)
            found[server.key.to_string()] = StatusOwner{
                .name = server.name,
                .rack = server.rack,
            };
        return std::pair{found, x::errors::NIL};
    };
}

/// @returns the lookup of the name and rack of the WebSocket servers that servers
/// reads. A key that is not a UUID names no server.
StatusOwnerLookup
websocket_servers(std::shared_ptr<const synnax::websocket::server::Client> servers) {
    return [servers = std::move(servers)](const std::vector<std::string> &keys) {
        std::unordered_map<std::string, StatusOwner> found;
        std::vector<synnax::websocket::server::Key> server_keys;
        for (const auto &key: keys)
            if (auto [server_key, err] = x::uuid::UUID::parse(key); !err)
                server_keys.push_back(server_key);
        if (server_keys.empty()) return std::pair{found, x::errors::NIL};
        auto [found_servers, err] = servers->retrieve(
            synnax::websocket::server::Where{.key = server_keys}
        );
        if (err) return std::pair{found, err};
        for (const auto &server: found_servers)
            found[server.key.to_string()] = StatusOwner{
                .name = server.name,
                .rack = server.rack,
            };
        return std::pair{found, x::errors::NIL};
    };
}
}

DeviceStatusCache::DeviceStatusCache(
    synnax::status::Client statuses,
    std::unordered_map<std::string, StatusOwnerLookup> owners,
    const synnax::rack::Key rack
):
    statuses(std::move(statuses)), owners(std::move(owners)), rack(rack) {}

DeviceStatusCache::DeviceStatusCache(
    const std::shared_ptr<synnax::Synnax> &client,
    const synnax::rack::Key rack
):
    DeviceStatusCache(
        client->statuses,
        {
            {synnax::can::bus::TYPE_RESOURCE_ID.type,
             can_buses(
                 std::shared_ptr<const synnax::can::bus::Client>(
                     client,
                     &client->can.buses
                 )
             )},
            {synnax::serial::port::TYPE_RESOURCE_ID.type,
             serial_ports(
                 std::shared_ptr<const synnax::serial::port::Client>(
                     client,
                     &client->serial.ports
                 )
             )},
            {synnax::tcp::server::TYPE_RESOURCE_ID.type,
             tcp_servers(
                 std::shared_ptr<const synnax::tcp::server::Client>(
                     client,
                     &client->tcp.servers
                 )
             )},
            {synnax::websocket::server::TYPE_RESOURCE_ID.type,
             websocket_servers(
                 std::shared_ptr<const synnax::websocket::server::Client>(
                     client,
                     &client->websocket.servers
                 )
             )},
        },
        rack
    ) {}

void DeviceStatusCache::set(synnax::status::Status<x::json::json> status) {
    auto owner = status.owner.value();
    if (!this->owners.contains(owner.type))
        throw std::invalid_argument(
            "the device status cache has no lookup for owners of type " + owner.type
        );
    if (!status.details.is_null() && !status.details.is_object())
        throw std::invalid_argument("the details of a device status must be an object");
    std::lock_guard lock{this->mu};
    this->entries[std::move(owner)] = Entry{
        .status = std::move(status),
        .version = ++this->versions,
    };
}

x::errors::Error DeviceStatusCache::flush() {
    std::lock_guard flushing{this->flush_mu};
    using Pending = std::tuple<
        synnax::resource::ID,
        std::uint64_t,
        synnax::status::Status<x::json::json>>;
    std::unordered_map<std::string, std::vector<Pending>> by_type;
    {
        std::lock_guard lock{this->mu};
        for (const auto &[owner, entry]: this->entries)
            if (entry.pending)
                by_type[owner.type].emplace_back(owner, entry.version, entry.status);
    }
    x::errors::Error first_err = x::errors::NIL;
    for (auto &[type, pending]: by_type) {
        std::vector<std::string> keys;
        keys.reserve(pending.size());
        for (const auto &entry: pending)
            keys.push_back(std::get<0>(entry).key);
        auto [found, retrieve_err] = this->owners.at(type)(keys);
        if (retrieve_err) {
            if (!first_err) first_err = retrieve_err;
            continue;
        }
        for (auto &[owner, version, status]: pending) {
            const auto dev = found.find(owner.key);
            const bool here = dev != found.end() && dev->second.rack == this->rack;
            x::errors::Error err = x::errors::NIL;
            if (here) {
                status.name = dev->second.name;
                status.details["rack"] = this->rack;
                err = this->statuses.set(status);
                if (err && !first_err) first_err = err;
            }
            std::lock_guard lock{this->mu};
            const auto it = this->entries.find(owner);
            if (it == this->entries.end() || it->second.version != version) continue;
            if (!here)
                this->entries.erase(it);
            else if (!err)
                it->second.pending = false;
        }
    }
    return first_err;
}

x::errors::Error DeviceStatusCache::resend() {
    {
        std::lock_guard lock{this->mu};
        const auto now = x::telem::Timestamp::now();
        for (auto &[_, entry]: this->entries) {
            entry.status.time = now;
            entry.pending = true;
            entry.version = ++this->versions;
        }
    }
    return this->flush();
}
}
