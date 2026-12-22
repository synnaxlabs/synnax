// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstddef>
#include <cstdint>
#include <iterator>
#include <memory>
#include <stdexcept>
#include <string>
#include <tuple>
#include <unordered_map>
#include <utility>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/can/bus/bus.h"
#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/errors/errors.h"
#include "client/cpp/serial/port/port.h"
#include "client/cpp/serial/port/types.gen.h"
#include "client/cpp/synnax.h"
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
    const auto err = this->write(status);
    if (!err)
        entry->cut.clear();
    else if (err.matches(x::errors::CANCELLED))
        entry->cut.push_back(status);
    return err;
}

void StatusCache::send_cut(const synnax::status::Client &client) {
    std::vector<std::shared_ptr<Entry>> entries;
    {
        std::lock_guard lock{this->mu};
        for (const auto &[_, entry]: this->entries)
            entries.push_back(entry);
    }
    for (const auto &entry: entries) {
        std::lock_guard lock{entry->mu};
        if (entry->dropped) continue;
        for (auto &status: std::exchange(entry->cut, {})) {
            const auto err = client.set<synnax::task::StatusDetails>(status);
            if (!err) continue;
            LOG(WARNING) << "failed to write the last status of a task: " << err;
            if (synnax::errors::classify(err) != synnax::errors::Kind::REJECTED) return;
        }
    }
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
        const auto err = this->write(status);
        if (!err) entry->cut.clear();
        if (err && !first_err) first_err = err;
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
/// @returns the lookup of the name and rack of the devices of one type, which a Where
/// selects. A key that is not a UUID names no device.
/// @param client holds devices, the client of the type.
template<typename Where, typename Client>
StatusOwnerLookup
lookup(const std::shared_ptr<synnax::Synnax> &client, const Client &devices) {
    return [devices = std::shared_ptr<const Client>(client, &devices)](
               const std::vector<std::string> &keys
           ) {
        std::unordered_map<std::string, StatusOwner> found;
        std::vector<x::uuid::UUID> parsed;
        for (const auto &key: keys)
            if (auto [uuid, err] = x::uuid::UUID::parse(key); !err)
                parsed.push_back(uuid);
        if (parsed.empty()) return std::pair{found, x::errors::NIL};
        const auto [matches, err] = devices->retrieve(Where{.key = parsed});
        if (err) return std::pair{found, err};
        for (const auto &dev: matches)
            found[dev.key.to_string()] = StatusOwner{
                .name = dev.name,
                .rack = dev.rack,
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
             lookup<synnax::can::bus::Where>(client, client->can.buses)},
            {synnax::serial::port::TYPE_RESOURCE_ID.type,
             lookup<synnax::serial::port::Where>(client, client->serial.ports)},
            {synnax::tcp::server::TYPE_RESOURCE_ID.type,
             lookup<synnax::tcp::server::Where>(client, client->tcp.servers)},
            {synnax::websocket::server::TYPE_RESOURCE_ID.type,
             lookup<synnax::websocket::server::Where>(
                 client,
                 client->websocket.servers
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
    auto [it, inserted] = this->entries.try_emplace(std::move(owner));
    auto &entry = it->second;
    if (!inserted && entry.pending &&
        (entry.status.variant != status.variant ||
         entry.status.message != status.message))
        entry.earlier.push_back(std::move(entry.status));
    entry.status = std::move(status);
    entry.pending = true;
    entry.version = ++this->versions;
    trim(entry);
}

void DeviceStatusCache::trim(Entry &entry) {
    if (entry.earlier.size() <= MAX_EARLIER) return;
    const auto extra = static_cast<std::ptrdiff_t>(entry.earlier.size() - MAX_EARLIER);
    entry.earlier.erase(entry.earlier.begin(), entry.earlier.begin() + extra);
}

void DeviceStatusCache::restore(
    const synnax::resource::ID &owner,
    const std::uint64_t version,
    std::vector<synnax::status::Status<x::json::json>> unsent
) {
    const auto it = this->entries.find(owner);
    if (it == this->entries.end() || unsent.empty()) return;
    auto &entry = it->second;
    // The last of unsent is the status of the entry, unless a later status replaced it.
    if (entry.version == version) unsent.pop_back();
    entry.earlier.insert(
        entry.earlier.begin(),
        std::make_move_iterator(unsent.begin()),
        std::make_move_iterator(unsent.end())
    );
    entry.pending = true;
    trim(entry);
}

x::errors::Error DeviceStatusCache::flush() {
    std::lock_guard flushing{this->flush_mu};
    using Pending = std::tuple<
        synnax::resource::ID,
        std::uint64_t,
        std::vector<synnax::status::Status<x::json::json>>>;
    std::unordered_map<std::string, std::vector<Pending>> by_type;
    {
        std::lock_guard lock{this->mu};
        for (auto &[owner, entry]: this->entries) {
            if (!entry.pending) continue;
            // Cleared here, so a status set during the writes keeps none of these.
            entry.pending = false;
            auto statuses = std::exchange(entry.earlier, {});
            statuses.push_back(entry.status);
            by_type[owner.type].emplace_back(owner, entry.version, std::move(statuses));
        }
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
            std::lock_guard lock{this->mu};
            for (auto &[owner, version, statuses]: pending)
                this->restore(owner, version, std::move(statuses));
            continue;
        }
        for (auto &[owner, version, statuses]: pending) {
            const auto dev = found.find(owner.key);
            const bool here = dev != found.end() && dev->second.rack == this->rack;
            std::size_t sent = 0;
            x::errors::Error err = x::errors::NIL;
            // One status per call, since the Core streams one change of a status for
            // each call.
            for (; here && sent < statuses.size(); sent++) {
                auto &status = statuses[sent];
                status.name = dev->second.name;
                status.details["rack"] = this->rack;
                if (err = this->statuses.set(status); err) break;
            }
            if (err && !first_err) first_err = err;
            std::lock_guard lock{this->mu};
            if (!here) {
                const auto it = this->entries.find(owner);
                if (it != this->entries.end() && it->second.version == version)
                    this->entries.erase(it);
            } else if (err)
                this->restore(
                    owner,
                    version,
                    {std::make_move_iterator(statuses.begin() + sent),
                     std::make_move_iterator(statuses.end())}
                );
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
