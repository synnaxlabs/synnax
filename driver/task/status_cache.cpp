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
#include <string>
#include <tuple>
#include <utility>
#include <vector>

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
        status.time = x::telem::TimeStamp::now();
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

DeviceStatusCache::DeviceStatusCache(
    synnax::status::Client statuses,
    std::shared_ptr<const synnax::device::Client> devices,
    const synnax::rack::Key rack
):
    statuses(std::move(statuses)), devices(std::move(devices)), rack(rack) {}

DeviceStatusCache::DeviceStatusCache(
    const std::shared_ptr<synnax::Synnax> &client,
    const synnax::rack::Key rack
):
    DeviceStatusCache(
        client->statuses,
        // Keeps client, which holds the device client, alive with the cache.
        std::shared_ptr<const synnax::device::Client>(client, &client->devices),
        rack
    ) {}

void DeviceStatusCache::set(synnax::device::Status status) {
    auto owner = status.owner.value();
    std::lock_guard lock{this->mu};
    this->entries[std::move(owner)] = Entry{
        .status = std::move(status),
        .version = ++this->versions,
    };
}

x::errors::Error DeviceStatusCache::flush() {
    std::lock_guard flushing{this->flush_mu};
    std::vector<std::tuple<synnax::resource::ID, std::uint64_t, synnax::device::Status>>
        pending;
    std::vector<std::string> keys;
    {
        std::lock_guard lock{this->mu};
        for (const auto &[owner, entry]: this->entries) {
            if (!entry.pending) continue;
            pending.emplace_back(owner, entry.version, entry.status);
            keys.push_back(owner.key);
        }
    }
    if (pending.empty()) return x::errors::NIL;
    auto [found, retrieve_err] = this->devices->retrieve(keys);
    if (retrieve_err) return retrieve_err;
    const auto by_key = synnax::device::map_device_keys(found);
    x::errors::Error first_err = x::errors::NIL;
    for (auto &[owner, version, status]: pending) {
        const auto dev = by_key.find(owner.key);
        const bool here = dev != by_key.end() && dev->second.rack == this->rack;
        x::errors::Error err = x::errors::NIL;
        if (here) {
            status.name = dev->second.name;
            status.details.rack = this->rack;
            err = this->statuses.set<synnax::device::StatusDetails>(status);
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
    return first_err;
}

x::errors::Error DeviceStatusCache::resend() {
    {
        std::lock_guard lock{this->mu};
        const auto now = x::telem::TimeStamp::now();
        for (auto &[_, entry]: this->entries) {
            entry.status.time = now;
            entry.pending = true;
            entry.version = ++this->versions;
        }
    }
    return this->flush();
}
}
