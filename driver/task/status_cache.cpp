// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cstddef>
#include <cstdint>
#include <deque>
#include <iterator>
#include <memory>
#include <mutex>
#include <optional>
#include <stdexcept>
#include <string>
#include <tuple>
#include <unordered_map>
#include <utility>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/auth/auth.h"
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
#include "x/cpp/strings/strings.h"
#include "x/cpp/thread/thread.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/task/status_cache.h"

namespace driver::task {
namespace {
/// @returns true when err says that the Core is out of reach or refuses the login, and
/// not that one write failed.
bool is_outage(const x::errors::Error &err) {
    const auto kind = synnax::errors::classify(err);
    return kind == synnax::errors::Kind::TRANSIENT ||
           kind == synnax::errors::Kind::INTERRUPTED ||
           synnax::auth::refuses_login(err);
}

/// @brief removes each status that answers no command.
void keep_answers(std::vector<synnax::task::Status> &statuses) {
    std::erase_if(statuses, [](const synnax::task::Status &status) {
        return status.details.cmd.empty();
    });
}

/// @returns true when err refuses one status, so the writes of others can succeed.
bool is_refusal(const x::errors::Error &err) {
    return synnax::errors::classify(err) == synnax::errors::Kind::REJECTED &&
           !synnax::auth::refuses_login(err);
}
}

StatusCache::StatusCache(synnax::status::Client client):
    client(std::move(client)), writer([this] { this->run(); }) {}

StatusCache::~StatusCache() {
    this->stop_writer();
}

void StatusCache::stop_writer() {
    {
        std::lock_guard lock{this->mu};
        this->finished = true;
    }
    this->cv.notify_all();
    if (this->writer.joinable()) this->writer.join();
}

void StatusCache::run() {
    x::thread::set_name("task.status");
    std::unique_lock lock{this->mu};
    while (true) {
        this->cv.wait(lock, [this] { return this->finished || !this->queue.empty(); });
        if (this->finished) return;
        const auto entry = this->queue.front();
        this->begin_writes(lock, entry);
        const auto err = this->write_next(lock, *entry, this->client);
        this->end_writes(entry);
        // A stop cancels the write, and finish sends the status.
        if (!err || err.matches(x::errors::CANCELLED)) continue;
        lock.unlock();
        LOG(ERROR) << "failed to write task status update: " << err;
        lock.lock();
    }
}

void StatusCache::begin_writes(
    std::unique_lock<std::mutex> &lock,
    const std::shared_ptr<Entry> &entry
) {
    this->cv.wait(lock, [&] { return !entry->writing; });
    entry->writing = true;
    std::erase(this->queue, entry);
}

void StatusCache::end_writes(const std::shared_ptr<Entry> &entry) {
    entry->writing = false;
    if (!entry->dropped && !entry->tried && !entry->waiting.empty())
        this->queue.push_back(entry);
    this->cv.notify_all();
}

void StatusCache::keep_latest(Entry &entry) {
    if (entry.waiting.empty()) return;
    entry.waiting.clear();
    entry.waiting.push_back(entry.status);
    entry.restamp = true;
}

x::errors::Error StatusCache::write_next(
    std::unique_lock<std::mutex> &lock,
    Entry &entry,
    const synnax::status::Client &client
) {
    auto status = std::move(entry.waiting.front());
    entry.waiting.erase(entry.waiting.begin());
    if (entry.waiting.empty() && std::exchange(entry.restamp, false))
        status.time = x::telem::Timestamp::now();
    lock.unlock();
    const auto err = client.set<synnax::task::StatusDetails>(status);
    lock.lock();
    if (!err) return err;
    this->is_stale = true;
    const bool latest = entry.waiting.empty();
    if (err.matches(x::errors::CANCELLED)) {
        entry.tried = true;
        if (!entry.dropped && (latest || !status.details.cmd.empty()))
            entry.waiting.insert(entry.waiting.begin(), std::move(status));
        return err;
    }
    // A status that a newer one replaced is never written again, since the Core would
    // keep the older one.
    if (latest && !entry.dropped) {
        entry.tried = true;
        entry.waiting.push_back(std::move(status));
        keep_latest(entry);
    }
    if (is_outage(err)) {
        keep_latest(entry);
        for (const auto &other: this->queue)
            keep_latest(*other);
    }
    return err;
}

std::vector<std::shared_ptr<StatusCache::Entry>> StatusCache::all() const {
    std::vector<std::shared_ptr<Entry>> out;
    out.reserve(this->entries.size());
    for (const auto &[_, entry]: this->entries)
        out.push_back(entry);
    return out;
}

void StatusCache::set(synnax::task::Status status) {
    status.description = x::strings::start_sentence(std::move(status.description));
    const auto &owner = status.owner.value();
    std::lock_guard lock{this->mu};
    if (this->released.contains(owner)) return;
    auto &entry = this->entries[owner];
    // A drop in progress keeps the entry until its last write ends.
    if (entry == nullptr || entry->dropped) entry = std::make_shared<Entry>();
    entry->status = status;
    entry->status.details.cmd.clear();
    auto &waiting = entry->waiting;
    keep_answers(waiting);
    waiting.push_back(std::move(status));
    entry->tried = false;
    entry->restamp = false;
    // end_writes queues an entry that a thread writes for.
    if (entry->writing || std::ranges::contains(this->queue, entry)) return;
    this->queue.push_back(entry);
    this->cv.notify_all();
}

x::errors::Error StatusCache::resend() {
    // Cleared first, so a write that fails during the re-send marks the cache again.
    this->is_stale = false;
    x::errors::Error first_err = x::errors::NIL;
    std::unique_lock lock{this->mu};
    for (const auto &entry: this->all()) {
        this->begin_writes(lock, entry);
        // drop can run during the writes of the entries before this one.
        if (!entry->dropped) {
            keep_answers(entry->waiting);
            entry->waiting.push_back(entry->status);
            entry->restamp = true;
            entry->tried = false;
        }
        for (auto n = entry->waiting.size(); n > 0 && !entry->waiting.empty(); n--) {
            const auto err = this->write_next(lock, *entry, this->client);
            if (err && !first_err) first_err = err;
            if (err && !is_refusal(err)) break;
        }
        this->end_writes(entry);
    }
    return first_err;
}

void StatusCache::finish(const synnax::status::Client &client) {
    this->stop_writer();
    std::unique_lock lock{this->mu};
    for (const auto &entry: this->all()) {
        this->begin_writes(lock, entry);
        for (auto n = entry->waiting.size(); n > 0 && !entry->waiting.empty(); n--) {
            const auto err = this->write_next(lock, *entry, client);
            if (!err) continue;
            LOG(WARNING) << "failed to write the last status of a task: " << err;
            if (is_refusal(err)) continue;
            this->end_writes(entry);
            return;
        }
        this->end_writes(entry);
    }
}

std::optional<synnax::task::Status> StatusCache::latest(const synnax::task::Key &key) {
    std::lock_guard lock{this->mu};
    const auto it = this->entries.find(synnax::task::resource_id(key));
    if (it == this->entries.end() || it->second->dropped) return std::nullopt;
    return it->second->status;
}

void StatusCache::drop(const synnax::task::Key &key, const Departure why) {
    const auto owner = synnax::task::resource_id(key);
    std::unique_lock lock{this->mu};
    this->released.insert(owner);
    const auto it = this->entries.find(owner);
    if (it == this->entries.end()) return;
    const auto entry = it->second;
    entry->dropped = true;
    if (why == Departure::DELETED) keep_answers(entry->waiting);
    this->begin_writes(lock, entry);
    // A write that failed during the wait can leave the latest status in place of the
    // answers.
    if (why == Departure::DELETED) keep_answers(entry->waiting);
    while (!entry->tried && !entry->waiting.empty()) {
        const auto err = this->write_next(lock, *entry, this->client);
        if (!err) continue;
        lock.unlock();
        LOG(WARNING) << "failed to write a status of a dropped task: " << err;
        lock.lock();
        if (!is_refusal(err)) break;
    }
    entry->waiting.clear();
    this->end_writes(entry);
    if (const auto last = this->entries.find(owner);
        last != this->entries.end() && last->second == entry)
        this->entries.erase(last);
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
    status.description = x::strings::start_sentence(std::move(status.description));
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
