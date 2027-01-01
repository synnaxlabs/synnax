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
#include <condition_variable>
#include <cstddef>
#include <cstdint>
#include <deque>
#include <functional>
#include <memory>
#include <mutex>
#include <optional>
#include <string>
#include <thread>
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
/// @brief why a task leaves this Driver.
enum class Departure {
    /// @brief the task runs on another rack now.
    MOVED,
    /// @brief the task is deleted, or the Driver cannot tell a move from a delete.
    DELETED,
};

/// @brief keeps the latest status of each task and writes it to the Core on a thread of
/// its own, so a task never waits for the Core. Finds the task of a status by its
/// owner. Safe for concurrent use.
class StatusCache {
    struct Entry {
        /// @brief the latest status of the task, with no command key.
        synnax::task::Status status;
        /// @brief the statuses that the Core has not taken, oldest first. All but the
        /// last answer a command.
        std::vector<synnax::task::Status> waiting;
        /// @brief true when a write already failed, so waiting stays for a re-send or
        /// for finish.
        bool tried = false;
        /// @brief true when the last of waiting gets the time of its write.
        bool restamp = false;
        /// @brief true while one thread writes for the task, which keeps its writes in
        /// order.
        bool writing = false;
        /// @brief true once the task has left this Driver.
        bool dropped = false;
    };

    const synnax::status::Client client;
    /// @brief guards every field below and every entry. Never held during a write, so
    /// set never waits for the Core.
    std::mutex mu;
    std::condition_variable cv;
    std::unordered_map<synnax::resource::ID, std::shared_ptr<Entry>> entries;
    /// @brief the tasks that left this Driver and were not claimed again.
    std::unordered_set<synnax::resource::ID> released;
    /// @brief the entries that the writer writes next, in the order of their statuses.
    std::deque<std::shared_ptr<Entry>> queue;
    bool finished = false;
    std::atomic<bool> is_stale = false;
    std::thread writer;

    /// @brief waits until no other thread writes for entry, then keeps others from it
    /// until end_writes. lock holds mu.
    void begin_writes(
        std::unique_lock<std::mutex> &lock,
        const std::shared_ptr<Entry> &entry
    );

    /// @brief lets other threads write for entry, and queues it when a status of it had
    /// no attempt. Call it with mu held.
    void end_writes(const std::shared_ptr<Entry> &entry);

    /// @brief writes the oldest waiting status of entry with client. Releases lock,
    /// which holds mu, during the write. Call it between begin_writes and end_writes.
    x::errors::Error write_next(
        std::unique_lock<std::mutex> &lock,
        Entry &entry,
        const synnax::status::Client &client
    );

    /// @brief leaves only the latest status of entry to write. Call it with mu held.
    static void keep_latest(Entry &entry);

    /// @brief returns every entry. Call it with mu held.
    std::vector<std::shared_ptr<Entry>> all() const;

    void run();

    void stop_writer();

public:
    explicit StatusCache(synnax::status::Client client);

    /// @brief ends the writes. Waits for the write in progress, and discards the
    /// statuses that the Core has not taken. Call finish first to send them.
    ~StatusCache();

    StatusCache(const StatusCache &) = delete;
    StatusCache &operator=(const StatusCache &) = delete;

    /// @brief keeps the status as the latest status of its task, and writes it in the
    /// background, unless the task left this Driver. Never waits for the Core. A newer
    /// status of the task replaces one that still waits, except an answer to a command.
    /// After a write fails because the Core is out of reach, only the latest status of
    /// each task is written, with no command key. The description gets a capital at its
    /// start.
    /// @param status a status whose owner is its task. Throws std::bad_optional_access
    /// when it has no owner.
    void set(synnax::task::Status status);

    /// @brief sends the latest status of each task again, stamped now and with no
    /// command key, after the answers that still wait. Waits for a write of the same
    /// task in progress, so a failed write is repaired too.
    /// @returns the first error of the writes. An error does not stop the writes of the
    /// other tasks, and leaves the cache stale.
    [[nodiscard]] x::errors::Error resend();

    /// @brief ends the background writes, then tries once to write with client each
    /// status that the Core has not taken. Gives up at the first error that is not a
    /// refusal of one status. Call it once the tasks stopped. The cache writes no
    /// status that is set later.
    void finish(const synnax::status::Client &client);

    /// @brief returns true when a write failed, a re-send included, and no re-send has
    /// started since.
    [[nodiscard]] bool stale() const { return this->is_stale; }

    /// @brief returns the latest status of the task, with no command key, or nullopt
    /// when the task has none or left this Driver. Never waits for the Core.
    [[nodiscard]] std::optional<synnax::task::Status>
    latest(const synnax::task::Key &key);

    /// @brief forgets the statuses of the task and discards its later ones. Call it
    /// once the task has left this Driver. Waits for a write of the task in progress.
    /// Writes nothing for the task after it returns, until claim.
    /// @param why MOVED first tries once to write each status that had no attempt.
    /// DELETED does so only for the answers to commands, since each write can bring
    /// back the status of a deleted task.
    void drop(const synnax::task::Key &key, Departure why);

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
    /// The description gets a capital at its start.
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
