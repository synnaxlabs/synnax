// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <limits>

#include "absl/log/log.h"

#include "x/cpp/telem/telem.h"
#include "x/cpp/thread/thread.h"

#include "driver/bypass/clocks.h"

namespace driver::bypass {
namespace {
/// @brief the size of a clock record: a u32 little-endian channel key and clock.
constexpr std::size_t RECORD_SIZE = 8;

std::filesystem::path temp_path(const std::filesystem::path &path) {
    auto tmp = path;
    tmp += ".tmp";
    return tmp;
}

void put_u32(std::string &out, const std::size_t at, const std::uint32_t v) {
    for (int i = 0; i < 4; i++)
        out[at + i] = static_cast<char>((v >> (8 * i)) & 0xFF);
}

std::uint32_t get_u32(const std::string &in, const std::size_t at) {
    std::uint32_t v = 0;
    for (int i = 0; i < 4; i++)
        v |= static_cast<std::uint32_t>(static_cast<unsigned char>(in[at + i]))
          << (8 * i);
    return v;
}

std::string encode(const synnax::channel::Key key, const std::uint32_t clock) {
    std::string out(RECORD_SIZE, '\0');
    put_u32(out, 0, key);
    put_u32(out, 4, clock);
    return out;
}

x::errors::Error fs_error(const std::string &action, const std::error_code &ec) {
    return x::errors::Error(journal::BASE_ERROR, action + ": " + ec.message());
}

bool is_damage(const x::errors::Error &err) {
    return err.matches(journal::CORRUPT) || err.matches(journal::UNKNOWN_MAGIC) ||
           err.matches(journal::UNKNOWN_VERSION) ||
           err.matches(journal::UNKNOWN_FLAG) || err.matches(journal::UNKNOWN_TYPE);
}
}

Clocks::Clocks(
    std::filesystem::path path,
    std::string cluster,
    const std::size_t max,
    x::fs::OnCreate on_create
):
    path(std::move(path)),
    cluster(std::move(cluster)),
    max(max),
    on_create(std::move(on_create)) {}

std::filesystem::path Clocks::damaged_path(const std::filesystem::path &path) {
    auto damaged = path;
    damaged += ".damaged";
    return damaged;
}

void Clocks::put(const synnax::channel::Key key, const std::uint32_t clock) {
    if (const auto it = this->index.find(key); it != this->index.end())
        this->entries.erase(it->second);
    this->entries.emplace_front(key, clock);
    this->index[key] = this->entries.begin();
    if (this->entries.size() <= this->max) return;
    this->index.erase(this->entries.back().first);
    this->entries.pop_back();
}

std::pair<std::shared_ptr<Clocks>, x::errors::Error> Clocks::open(
    const std::filesystem::path &path,
    const std::string &cluster,
    const std::size_t max,
    x::fs::OnCreate on_create
) {
    auto clocks = std::shared_ptr<Clocks>(
        new Clocks(path, cluster, max, std::move(on_create))
    );
    std::error_code ec;
    if (!std::filesystem::exists(path, ec)) {
        if (ec) return {nullptr, fs_error("failed to read " + path.string(), ec)};
        return {clocks, x::errors::NIL};
    }
    if (!std::filesystem::is_regular_file(path, ec))
        return {
            nullptr,
            x::errors::Error(journal::BASE_ERROR, path.string() + " is not a file")
        };
    const auto [same_cluster, err] = clocks->load();
    if (err && !is_damage(err)) return {nullptr, err};
    if (err) clocks->damaged = true;
    // Channel keys of another cluster name other channels.
    if (err || !same_cluster) {
        clocks->entries.clear();
        clocks->index.clear();
    }
    return {clocks, err};
}

std::pair<bool, x::errors::Error> Clocks::load() {
    auto [reader, err] = journal::Reader::open({
        .path = this->path,
        .magic = CLOCKS_MAGIC,
        .types = {CLOCK_TYPE, CLUSTER_TYPE},
    });
    if (err) return {false, err};
    bool same_cluster = false;
    while (true) {
        auto [record, next_err] = reader->next();
        if (next_err) return {false, next_err};
        if (!record) break;
        if (record->type == CLUSTER_TYPE) {
            same_cluster = record->payload == this->cluster;
            continue;
        }
        if (record->payload.size() != RECORD_SIZE)
            return {
                false,
                x::errors::Error(journal::CORRUPT, "channel clock record has bad size")
            };
        this->put(get_u32(record->payload, 0), get_u32(record->payload, 4));
    }
    if (reader->cut() > 0)
        return {
            false,
            x::errors::Error(
                journal::CORRUPT,
                this->path.string() + " is cut off after byte " +
                    std::to_string(reader->pos())
            )
        };
    return {same_cluster, x::errors::NIL};
}

x::errors::Error Clocks::replace(
    const std::vector<std::pair<synnax::channel::Key, std::uint32_t>> &entries
) {
    const auto tmp = temp_path(this->path);
    std::error_code ec;
    std::filesystem::remove(tmp, ec);
    if (ec) return fs_error("failed to remove " + tmp.string(), ec);
    auto [writer, err] = journal::Writer::open({
        .path = tmp,
        .magic = CLOCKS_MAGIC,
        .sync_interval = x::telem::TimeSpan(std::numeric_limits<std::int64_t>::max()),
        .sync_bytes = std::numeric_limits<std::uint64_t>::max(),
        .on_create = this->on_create,
    });
    if (err) return err;
    if (err = writer->write({.type = CLUSTER_TYPE, .payload = this->cluster}); err)
        return err;
    for (const auto &[key, clock]: entries)
        if (err = writer->write({.type = CLOCK_TYPE, .payload = encode(key, clock)});
            err)
            return err;
    if (err = writer->close(); err) return err;
    if (this->damaged) {
        // A damaged file that was removed before the first save needs no move.
        if (std::filesystem::exists(this->path, ec))
            if (err = x::fs::replace(this->path, damaged_path(this->path)); err)
                return err;
        if (ec) return fs_error("failed to read " + this->path.string(), ec);
        this->damaged = false;
    }
    if (err = x::fs::replace(tmp, this->path); err) return err;
    const auto dir = this->path.parent_path();
    return x::fs::sync_dir(dir.empty() ? "." : dir);
}

x::errors::Error Clocks::remove_temps() const {
    std::error_code ec;
    std::filesystem::remove(temp_path(this->path), ec);
    if (ec) return fs_error("failed to remove " + temp_path(this->path).string(), ec);
    // A writer creates the temp through a temp of its own.
    return x::fs::remove_temps(temp_path(this->path));
}

std::unordered_map<synnax::channel::Key, std::uint32_t>
Clocks::get(const std::vector<synnax::channel::Key> &keys) {
    std::lock_guard lock(this->mu);
    std::unordered_map<synnax::channel::Key, std::uint32_t> clocks;
    for (const auto key: keys)
        if (const auto it = this->index.find(key); it != this->index.end())
            clocks[key] = it->second->second;
    return clocks;
}

void Clocks::set(const std::vector<synnax::channel::Channel> &channels) {
    std::lock_guard lock(this->mu);
    for (const auto &ch: channels) {
        const auto clock = clock_of(ch);
        const auto it = this->index.find(ch.key);
        if (it == this->index.end() || it->second->second != clock) this->dirty = true;
        this->put(ch.key, clock);
    }
}

x::errors::Error Clocks::save() {
    std::lock_guard save_lock(this->save_mu);
    std::vector<std::pair<synnax::channel::Key, std::uint32_t>> entries;
    {
        std::lock_guard lock(this->mu);
        if (!this->dirty) return x::errors::NIL;
        this->dirty = false;
        // The least recently set channel goes first, so a load puts the last one
        // first.
        entries.assign(this->entries.rbegin(), this->entries.rend());
    }
    auto err = this->replace(entries);
    if (err) {
        std::lock_guard lock(this->mu);
        this->dirty = true;
    }
    return err;
}

ClocksSaver::ClocksSaver(std::shared_ptr<Clocks> clocks):
    clocks(std::move(clocks)), thread([this] { this->run(); }) {}

ClocksSaver::~ClocksSaver() {
    {
        std::lock_guard lock(this->mu);
        this->closing = true;
    }
    this->cv.notify_one();
    this->thread.join();
}

void ClocksSaver::request() {
    {
        std::lock_guard lock(this->mu);
        this->due = true;
    }
    this->cv.notify_one();
}

void ClocksSaver::run() {
    x::thread::set_name("clocks");
    std::unique_lock lock(this->mu);
    while (true) {
        this->cv.wait(lock, [this] { return this->due || this->closing; });
        if (!this->due) return;
        this->due = false;
        lock.unlock();
        if (const auto err = this->clocks->save())
            LOG(WARNING) << "[bus] failed to save the channel clocks: " << err;
        lock.lock();
    }
}
}
