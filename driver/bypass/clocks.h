// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <condition_variable>
#include <cstddef>
#include <cstdint>
#include <filesystem>
#include <list>
#include <memory>
#include <mutex>
#include <string>
#include <thread>
#include <unordered_map>
#include <utility>
#include <vector>

#include "client/cpp/channel/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/fs/file.h"

#include "driver/journal/journal.h"

namespace driver::bypass {
/// @brief the magic of a channel clocks file.
constexpr journal::Magic CLOCKS_MAGIC = {'S', 'Y', 'C', 'L', 'O', 'C', 'K', 'S'};
/// @brief the record type of a channel and its clock in a channel clocks file.
constexpr std::uint8_t CLOCK_TYPE = 1;
/// @brief the record type of the key of the Core cluster that gave the clocks.
constexpr std::uint8_t CLUSTER_TYPE = 2;
/// @brief the default number of channels whose clock the Driver keeps.
constexpr std::size_t DEFAULT_MAX_CLOCKS = 65536;
/// @brief the file in the data directory that holds the channel clocks.
const std::string CLOCKS_FILE = "channel_clocks";

/// @returns the clock that the Core gives the series of ch: the index of ch, its own
/// key for an index, or zero for a channel with no index.
inline std::uint32_t clock_of(const synnax::channel::Channel &ch) {
    return ch.is_index ? ch.key : ch.index;
}

/// @brief the clocks of the channels that the Core gave, kept in a file across
/// restarts, so a Driver that starts while the Core is unreachable stamps the clocks
/// of the channels it saw before. Holds the max most recently set channels. Safe for
/// concurrent use.
class Clocks {
    std::filesystem::path path;
    std::string cluster;
    std::size_t max;
    x::fs::OnCreate on_create;
    /// @brief held for a whole save, so saves reach the disk in order. Taken before
    /// mu.
    std::mutex save_mu;
    std::mutex mu;
    /// @brief true when the file did not load, so the next save first moves it to
    /// damaged_path. Requires save_mu.
    bool damaged = false;
    /// @brief true when the file does not have every clock. Requires mu.
    bool dirty = false;
    /// @brief the channels and clocks, the most recently set first.
    std::list<std::pair<synnax::channel::Key, std::uint32_t>> entries;
    std::unordered_map<synnax::channel::Key, decltype(entries)::iterator> index;

    Clocks(
        std::filesystem::path path,
        std::string cluster,
        std::size_t max,
        x::fs::OnCreate on_create
    );
    /// @brief reads the file into the clocks.
    /// @returns whether the cluster of the clocks gave them, and an error from the
    /// file.
    std::pair<bool, x::errors::Error> load();
    /// @brief puts key first with clock, and forgets the least recently set channel
    /// past max. Requires mu.
    void put(synnax::channel::Key key, std::uint32_t clock);
    /// @brief replaces the file with entries, the least recently set first.
    /// Requires save_mu.
    [[nodiscard]] x::errors::Error
    replace(const std::vector<std::pair<synnax::channel::Key, std::uint32_t>> &entries);

public:
    /// @brief loads the clocks in the file at path that the Core cluster with the key
    /// cluster gave, or none when the file does not exist or another cluster gave them,
    /// and keeps the max most recently set. Writes nothing. Each save calls on_create
    /// with the temp file before it takes the place of the old file.
    /// @returns no clocks and an error when path is not a regular file. Returns
    /// empty clocks and journal::CORRUPT when the file is not whole, or
    /// UNKNOWN_MAGIC, UNKNOWN_VERSION, UNKNOWN_FLAG, or UNKNOWN_TYPE when it is not a
    /// clocks file this Driver reads. The first save then moves the file to
    /// damaged_path. Returns no clocks and an error from the file when it cannot read
    /// it.
    static std::pair<std::shared_ptr<Clocks>, x::errors::Error> open(
        const std::filesystem::path &path,
        const std::string &cluster,
        std::size_t max = DEFAULT_MAX_CLOCKS,
        x::fs::OnCreate on_create = x::fs::no_create_hook
    );

    /// @returns the path that a save moves a damaged clocks file at path to.
    static std::filesystem::path damaged_path(const std::filesystem::path &path);

    /// @brief removes the temp files that a crash during a save left. Call it only
    /// while this Driver holds the lock of its data directory, before the first save.
    [[nodiscard]] x::errors::Error remove_temps() const;

    /// @returns the clock of each of keys that the clocks hold. A key the Core never
    /// gave has no entry.
    [[nodiscard]] std::unordered_map<synnax::channel::Key, std::uint32_t>
    get(const std::vector<synnax::channel::Key> &keys);

    /// @brief records the clock of each of channels in memory. Never waits for the
    /// disk.
    void set(const std::vector<synnax::channel::Channel> &channels);

    /// @brief replaces the file when a clock changed since the last save that
    /// succeeded, so a crash leaves the old file or the new one. Returns after the new
    /// file is on the disk, so it is slow on a slow disk.
    /// @returns an error from the file, and then the next save tries again.
    [[nodiscard]] x::errors::Error save();
};

/// @brief saves clocks on a thread of its own, so no task waits for the disk.
class ClocksSaver {
    const std::shared_ptr<Clocks> clocks;
    std::mutex mu;
    std::condition_variable cv;
    bool due = false;
    bool closing = false;
    std::thread thread;

    void run();

public:
    explicit ClocksSaver(std::shared_ptr<Clocks> clocks);
    ClocksSaver(const ClocksSaver &) = delete;
    ClocksSaver &operator=(const ClocksSaver &) = delete;
    ClocksSaver(ClocksSaver &&) = delete;
    ClocksSaver &operator=(ClocksSaver &&) = delete;
    /// @brief finishes a requested save.
    ~ClocksSaver();

    /// @brief requests a save and returns at once. Requests during a save share the
    /// next one.
    void request();
};
}
