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
#include <cstddef>
#include <cstdint>
#include <functional>
#include <memory>
#include <mutex>
#include <optional>
#include <string>
#include <unordered_map>
#include <unordered_set>
#include <utility>
#include <vector>

#include "client/cpp/rack/types.gen.h"
#include "client/cpp/resource/id.h"
#include "client/cpp/status/status.h"
#include "client/cpp/task/task.h"
#include "x/cpp/errors/errors.h"

namespace synnax {
class Synnax;
}

namespace driver::task {
/// @brief writes task statuses to the Core and keeps the latest status of each task, so
/// it can send them again. Finds the task of a status by its owner. Safe for concurrent
/// use.
class StatusCache {
    /// @brief the latest status of one task, with no command key.
    struct Entry {
        /// @brief guards status and orders the task's writes, so a re-send never lands
        /// after a newer status.
        std::mutex mu;
        synnax::task::Status status;
        /// @brief true once the task has left this Driver. Guarded by mu.
        bool dropped = false;
        /// @brief the statuses that a cancel cut since the Core last took one, in
        /// order. Guarded by mu.
        std::vector<synnax::task::Status> cut;
    };

    const synnax::status::Client client;
    /// @brief guards entries and released. Never held during a write, so a task never
    /// waits on the write of another task.
    std::mutex mu;
    std::unordered_map<synnax::resource::ID, std::shared_ptr<Entry>> entries;
    /// @brief the tasks that left this Driver and were not claimed again.
    std::unordered_set<synnax::resource::ID> released;
    std::atomic<bool> is_stale = false;

    /// @brief returns the entry of the task of status, creating it with status if
    /// absent. Returns null for a released task.
    std::shared_ptr<Entry> entry_for(const synnax::task::Status &status);

    x::errors::Error write(synnax::task::Status &status);

public:
    explicit StatusCache(synnax::status::Client client);

    /// @brief writes the status and keeps it as the latest status of its task, unless
    /// the task left this Driver.
    /// @param status a status whose owner is its task. Throws std::bad_optional_access
    /// when it has no owner.
    /// @returns the error of the write, or NIL for a task that left this Driver.
    [[nodiscard]] x::errors::Error set(synnax::task::Status &status);

    /// @brief sends the latest status of each task again, stamped now and with no
    /// command key. Waits for a write of a task's own status in progress, then sends
    /// the latest status, so a failed write is repaired too. Writes one task at a time,
    /// so a task waits on at most one re-send write.
    /// @returns the first error of the writes. An error does not stop the writes of the
    /// other tasks, and leaves the cache stale.
    [[nodiscard]] x::errors::Error resend();

    /// @brief writes with client the statuses whose writes ended with
    /// x::errors::CANCELLED, as they were, so a stop that cancels the calls of the
    /// first client still reports how each task ended. Gives up at the first error
    /// that is not a refusal of one status.
    void send_cut(const synnax::status::Client &client);

    /// @brief returns true when a write failed, a re-send included, and no re-send has
    /// started since.
    [[nodiscard]] bool stale() const { return this->is_stale; }

    /// @brief returns the latest status of the task, with no command key, or nullopt
    /// when the task has none or left this Driver. Waits for a write of the task's own
    /// status in progress.
    [[nodiscard]] std::optional<synnax::task::Status>
    latest(const synnax::task::Key &key);

    /// @brief forgets the latest status of the task and discards its later statuses, so
    /// that neither a re-send nor a late report writes one. Call it once the task has
    /// left this Driver. Waits for a write of the task's own status in progress.
    void drop(const synnax::task::Key &key);

    /// @brief writes and keeps the statuses of the task again after drop. Call it
    /// before the task runs on this Driver.
    void claim(const synnax::task::Key &key);
};

/// @brief the name and rack of a resource that owns a status.
struct StatusOwner {
    std::string name;
    synnax::rack::Key rack = 0;
};

/// @brief reads the name and rack of the resources of one type with the given keys. A
/// key that names no resource is absent from the result.
using StatusOwnerLookup = std::function<
    std::pair<std::unordered_map<std::string, StatusOwner>, x::errors::Error>(
        const std::vector<std::string> &keys
    )>;

/// @brief keeps the latest status of each device that this Driver reports, and writes
/// the new ones to the Core on a flush, so a report never waits for the Core. A device
/// is a typed resource, such as a TCP server, and a status names it by its owner.
/// Writes only the statuses of devices on its rack. Safe for concurrent use.
class DeviceStatusCache {
    struct Entry {
        synnax::status::Status<x::json::json> status;
        /// @brief the statuses of other text that status replaced since the last
        /// flush, oldest first, so that a short state of the device still reaches the
        /// Core.
        std::vector<synnax::status::Status<x::json::json>> earlier;
        /// @brief true while the entry holds statuses that no flush took. A flush
        /// clears it when it takes them, and a failed write sets it again.
        bool pending = true;
        /// @brief changes with each new status, so that a flush can tell whether the
        /// status it took is still the latest.
        std::uint64_t version = 0;
    };
    /// @brief bounds the writes of a device whose status changes many times between
    /// two flushes.
    static constexpr std::size_t MAX_EARLIER = 8;

    /// @brief drops the oldest earlier statuses of entry beyond MAX_EARLIER.
    static void trim(Entry &entry);

    /// @brief keeps the statuses of owner that a flush did not write, so that the next
    /// flush writes them. Call it with mu held.
    /// @param version the version of the entry when the flush took the statuses.
    /// @param unsent the statuses not written, oldest first, the last taken last.
    void restore(
        const synnax::resource::ID &owner,
        std::uint64_t version,
        std::vector<synnax::status::Status<x::json::json>> unsent
    );

    const synnax::status::Client statuses;
    /// @brief the lookup of each resource type that can own a status.
    const std::unordered_map<std::string, StatusOwnerLookup> owners;
    const synnax::rack::Key rack;
    /// @brief guards entries and versions. Never held during a call to the Core, so set
    /// never waits for the Core.
    std::mutex mu;
    /// @brief orders the flushes, so the writes of a device reach the Core in order.
    std::mutex flush_mu;
    std::unordered_map<synnax::resource::ID, Entry> entries;
    std::uint64_t versions = 0;

public:
    /// @brief makes a cache for the devices on rack.
    /// @param statuses writes the device statuses.
    /// @param owners reads the name and rack of the devices of each resource type
    /// before their statuses are written.
    /// @param rack the rack of this Driver.
    DeviceStatusCache(
        synnax::status::Client statuses,
        std::unordered_map<std::string, StatusOwnerLookup> owners,
        synnax::rack::Key rack
    );

    /// @brief makes a cache for the devices on rack that writes through the clients of
    /// client. It reads the owners of the status of each type of device that a Driver
    /// task reports.
    DeviceStatusCache(
        const std::shared_ptr<synnax::Synnax> &client,
        synnax::rack::Key rack
    );

    /// @brief keeps the status as the latest status of its device, for the next flush
    /// to write. A status of another variant or message that the flush did not write
    /// yet is written before it, up to MAX_EARLIER of them. Never waits for the Core.
    /// @param status a status whose owner is its device. Throws
    /// std::bad_optional_access when it has no owner, and std::invalid_argument when
    /// the cache has no lookup for the type of the owner or the details are not an
    /// object.
    void set(synnax::status::Status<x::json::json> status);

    /// @brief writes the status of each device that changed since its last write, one
    /// device at a time, with the current name of the device and the rack in its
    /// details. Calls the Core only when a status changed. Each status goes in a call
    /// of its own, so the Core keeps each one. A failed write, and the statuses of its
    /// device after it, are written again on the next flush. A device that the Core no
    /// longer holds, or that moved to another rack, is forgotten and not written.
    /// @returns the first error of the writes, or the error of a device read, in which
    /// case no status of that type of device is written.
    [[nodiscard]] x::errors::Error flush();

    /// @brief writes the latest status of each device again, stamped now.
    /// @returns the first error of the writes, as flush does.
    [[nodiscard]] x::errors::Error resend();
};
}
