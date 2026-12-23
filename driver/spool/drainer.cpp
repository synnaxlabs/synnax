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
#include <map>
#include <optional>
#include <set>
#include <span>
#include <sstream>
#include <string>
#include <tuple>
#include <unordered_map>
#include <utility>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/auth/auth.h"
#include "client/cpp/errors/errors.h"
#include "client/cpp/synnax.h"
#include "x/cpp/control/control.h"
#include "x/cpp/thread/thread.h"

#include "driver/spool/drainer.h"

namespace driver::spool {
namespace {
std::uint64_t byte_size(const x::telem::Frame &fr) {
    std::uint64_t size = 0;
    for (std::size_t i = 0; i < fr.size(); i++)
        size += fr.series->at(i).byte_size();
    if (fr.times != nullptr)
        for (const auto &t: *fr.times)
            size += t.series.byte_size();
    return size;
}

/// @brief the authority of a drain writer. Any live writer takes control from it.
constexpr x::control::Authority DRAIN_AUTHORITY = 0;

/// @returns false when the Core refuses the frames for good, so the drainer drops
/// them. A refusal for control that an old live writer still holds, a login or access
/// refusal that an operator can fix, and every error that is not a refusal, send the
/// frames again later.
bool retries(const x::errors::Error &err) {
    return synnax::errors::classify(err) != synnax::errors::Kind::REJECTED ||
           err.matches(x::errors::UNAUTHORIZED) || err.matches(synnax::auth::ERR);
}

/// @returns the earliest next frame time of the segments in heads other than key that
/// share a channel with key.
template<typename Heads>
std::optional<x::telem::Timestamp>
earliest_other(const Heads &heads, const std::uint64_t key) {
    std::optional<x::telem::Timestamp> earliest;
    const auto self = heads.find(key);
    if (self == heads.end()) return earliest;
    for (const auto &[other, head]: heads) {
        if (other == key || !head.next) continue;
        if (earliest && !(*head.next < *earliest)) continue;
        const bool shared = std::ranges::any_of(head.channels, [&](const auto ch) {
            return std::ranges::find(self->second.channels, ch) !=
                   self->second.channels.end();
        });
        if (shared) earliest = head.next;
    }
    return earliest;
}

/// @brief removes from fr the series of the channels that prune removed from header,
/// and the time of each group that keeps no series. fr keeps the time group positions
/// of the reader, so a second call removes nothing.
/// @returns the samples it removed.
std::uint64_t
keep_channels(const Header &header, const Reader &reader, x::telem::Frame &fr) {
    if (header.channels.size() == reader.header.channels.size()) return 0;
    const std::set<std::uint32_t> kept(header.channels.begin(), header.channels.end());
    std::uint64_t removed = 0;
    for (std::size_t i = 0; i < fr.size(); i++)
        if (!kept.contains(fr.channels->at(i))) removed += fr.series->at(i).size();
    fr = fr.keep([&](const std::uint32_t key) { return kept.contains(key); });
    return removed;
}

}

std::pair<std::vector<x::telem::Timestamp>, x::errors::Error> read_samples(
    const synnax::framer::Client &client,
    const std::uint32_t channel,
    const x::telem::TimeRange bounds,
    const std::shared_ptr<freighter::Canceler> &canceler
) {
    auto [iter, err] = client.open_iterator(
        {.channels = {channel}, .bounds = bounds},
        canceler
    );
    if (err) return {{}, err};
    std::vector<x::telem::Timestamp> samples;
    const auto add = [&samples](const x::telem::Series &series) {
        for (std::size_t j = 0; j < series.size(); j++)
            samples.emplace_back(series.at<std::int64_t>(static_cast<int>(j)));
    };
    auto [ok, s_err] = iter.seek_ge(bounds.start);
    while (!s_err && ok) {
        auto [read, n_err] = iter.next();
        s_err = n_err;
        if (!read || s_err) break;
        // The Core sends the times of a data channel beside its series. An index
        // channel is its own time.
        if (iter.value.times != nullptr && !iter.value.times->empty()) {
            for (const auto &t: *iter.value.times)
                add(t.series);
            continue;
        }
        for (std::size_t i = 0; i < iter.value.size(); i++)
            if (iter.value.channels->at(i) == channel) add(iter.value.series->at(i));
    }
    const auto c_err = iter.close();
    if (s_err) return {{}, s_err};
    if (c_err) return {{}, c_err};
    std::ranges::sort(samples);
    return {std::move(samples), x::errors::NIL};
}

x::errors::Error Drainer::find_indexes(const Header &header) const {
    std::vector<std::uint32_t> unknown;
    for (const auto key: header.channels)
        if (!this->index_of.contains(key)) unknown.push_back(key);
    if (!unknown.empty()) {
        const auto [found, err] = this->cfg.client->channels.retrieve(
            synnax::channel::Where{.key = unknown},
            {},
            this->canceler
        );
        if (err) return err;
        for (const auto &ch: found)
            this->index_of[ch.key] = ch.is_index ? ch.key : ch.index;
    }
    return x::errors::NIL;
}

std::pair<std::vector<std::vector<std::uint32_t>>, x::errors::Error>
Drainer::group_indexes(const Header &header) const {
    if (header.time_groups.empty()) return {{}, x::errors::NIL};
    if (const auto err = this->find_indexes(header)) return {{}, err};
    return {
        spool::group_indexes(
            header.time_groups,
            [this](const std::uint32_t key) -> std::uint32_t {
                const auto it = this->index_of.find(key);
                return it == this->index_of.end() ? 0 : it->second;
            }
        ),
        x::errors::NIL,
    };
}

x::errors::Error Drainer::write_placed(
    synnax::framer::Writer &writer,
    const Header &header,
    const Reader &reader,
    const std::vector<std::uint32_t> &map,
    const x::telem::Frame &fr
) const {
    if (reader.header.time_groups.empty()) return writer.write(fr);
    const auto placed = remap(fr, map);
    const auto [indexes, err] = this->group_indexes(header);
    if (err) return err;
    return writer.write(place_times(placed, indexes));
}

Drainer::Removed &Drainer::Removed::operator+=(const Removed &other) {
    this->deleted += other.deleted;
    this->uncontrolled += other.uncontrolled;
    return *this;
}

Drainer::Drainer(DrainerConfig cfg): cfg(std::move(cfg)) {
    this->thread = std::thread([this] { this->run(); });
}

Drainer::~Drainer() {
    {
        std::lock_guard lock(this->mu);
        this->stopped = true;
    }
    this->cv.notify_all();
    this->canceler->cancel();
    this->thread.join();
}

Losses Drainer::lost() {
    std::lock_guard lock(this->mu);
    return this->losses;
}

void Drainer::count(std::uint64_t Losses::*cause, const std::uint64_t n) {
    std::lock_guard lock(this->mu);
    this->losses.*cause += n;
}

void Drainer::count(const Removed &removed) {
    std::lock_guard lock(this->mu);
    this->losses.deleted_samples += removed.deleted;
    this->losses.uncontrolled_samples += removed.uncontrolled;
}

bool Drainer::wait(const x::telem::TimeSpan span) {
    std::unique_lock lock(this->mu);
    return !this->cv.wait_for(lock, span.chrono(), [this] { return this->stopped; });
}

void Drainer::run() {
    x::thread::set_name("spool.drainer");
    std::size_t failures = 0;
    Losses reported;
    std::size_t reported_bad = 0;
    // The rack reports the cut that the spool found at its open.
    auto reported_cut = this->cfg.spool->cut();
    while (true) {
        x::errors::Error err;
        const auto keys = this->cfg.spool->segments();
        std::map<std::uint64_t, Head> heads;
        auto &order = this->cfg.spool->order();
        // One segment needs its head only to compare it with the marks of forwarders.
        bool peeked = keys.size() < 2 && order.empty();
        std::set<std::uint64_t> done;
        bool moved = true;
        bool stop = false;
        while (moved && !stop) {
            moved = false;
            for (const auto key: keys) {
                if (done.contains(key)) continue;
                auto seg_err = this->check_cluster();
                // The heads wait for a reachable Core, so an outage reads no files.
                if (!seg_err && !peeked) {
                    heads = this->heads(keys);
                    peeked = true;
                }
                auto bound = earliest_other(heads, key);
                const auto head = heads.find(key);
                // A forwarder with an earlier mark on these channels goes first.
                if (head != heads.end())
                    if (const auto fwd = order.first_forwarder(head->second.channels);
                        fwd && (!bound || *fwd < *bound))
                        bound = fwd;
                if (!seg_err && bound && head != heads.end() && head->second.next &&
                    *bound < *head->second.next)
                    continue;
                std::optional<x::telem::Timestamp> paused;
                if (!seg_err) seg_err = this->drain(key, bound, paused);
                if (!seg_err && paused) {
                    head->second.next = paused;
                    moved = true;
                    continue;
                }
                done.insert(key);
                if (!seg_err) {
                    heads.erase(key);
                    moved = true;
                    continue;
                }
                err = seg_err;
                // A live writer that holds the channels of one segment leaves the
                // segments of other tasks free to drain. Its head still bounds the
                // segments that share a channel with it.
                if (!seg_err.matches(x::errors::UNAUTHORIZED)) {
                    stop = true;
                    break;
                }
            }
        }
        const auto lost = this->lost();
        const auto bad = this->cfg.spool->bad_segments();
        const auto cut = this->cfg.spool->cut();
        if (lost != reported || bad.size() != reported_bad || cut != reported_cut) {
            reported = lost;
            reported_bad = bad.size();
            reported_cut = cut;
            this->cfg.on_loss(lost, bad);
        }
        if (!err)
            failures = 0;
        else if (
            !this->canceler->is_cancelled() && !err.matches(x::errors::CANCELLED)
        ) {
            failures++;
            LOG(WARNING) << "[spool.drainer] retry " << failures << " in "
                         << this->cfg.retry.interval(failures).seconds()
                         << " s: " << err;
        }
        const auto interval = err ? this->cfg.retry.interval(failures)
                                  : this->cfg.poll_interval;
        if (!this->wait(interval)) return;
    }
}

std::map<std::uint64_t, Drainer::Head>
Drainer::heads(const std::vector<std::uint64_t> &keys) const {
    std::map<std::uint64_t, Head> heads;
    for (const auto key: keys) {
        auto [reader, err] = this->cfg.spool->open_peek_reader(key);
        if (err) continue;
        this->cfg.on_peek(key);
        Head head{.channels = reader->header.channels};
        if (auto [fr, read_err] = reader->read(); !read_err && fr)
            head.next = first_timestamp(reader->header, *fr);
        heads.emplace(key, std::move(head));
    }
    return heads;
}

x::errors::Error Drainer::check_cluster() const {
    const auto state = this->cfg.client->connectivity->check();
    if (state.error) return state.error;
    auto [cluster, err] = x::uuid::UUID::parse(state.cluster_key);
    if (err) return err;
    if (cluster == this->cfg.cluster) return x::errors::NIL;
    std::ostringstream msg;
    msg << "the Core is cluster " << cluster << ", not " << this->cfg.cluster;
    return x::errors::Error(BASE_ERROR, msg.str());
}

std::pair<synnax::framer::Writer, x::errors::Error>
Drainer::open(Header &header, const x::telem::Timestamp start) const {
    auto res = this->open_writer(header, start);
    if (!res.second.matches(x::errors::NOT_FOUND) || !this->prune(header)) return res;
    return this->open_writer(header, start);
}

bool Drainer::prune(Header &header) const {
    const auto [found, err] = this->cfg.client->channels.retrieve(
        synnax::channel::Where{.key = header.channels},
        {},
        this->canceler
    );
    if (err) return false;
    std::set<std::uint32_t> missing(header.channels.begin(), header.channels.end());
    for (const auto &ch: found)
        missing.erase(ch.key);
    if (missing.empty()) return false;
    auto kept = subset(header, [&](const std::uint32_t key) {
        return missing.contains(key);
    });
    if (kept.channels.empty()) return false;
    LOG(WARNING) << "[spool.drainer] dropping the samples of "
                 << header.channels.size() - kept.channels.size()
                 << " deleted channels of " << header.subject.name;
    header = std::move(kept);
    return true;
}

std::pair<synnax::framer::Writer, x::errors::Error>
Drainer::open_writer(const Header &header, const x::telem::Timestamp start) const {
    // Each group's index is among the keys, as the clock of its group, so the Core
    // checks the drain by the range of the index. It lands before samples that a live
    // writer stored later, as a writer with no index of its groups cannot.
    const auto [indexes, err] = this->group_indexes(header);
    if (err) return {synnax::framer::Writer(), err};
    auto channels = header.channels;
    for (const auto &missing: missing_indexes(header.channels, indexes))
        channels.push_back(missing.index);
    // The samples keep the types they were spooled in, which a channel edit since then
    // may have changed.
    std::unordered_map<synnax::channel::Key, x::telem::DataType> types;
    for (std::size_t i = 0; i < header.channels.size(); i++)
        types.emplace(header.channels[i], header.data_types[i]);
    return this->cfg.client->telem.open_writer(
        {
            .channels = channels,
            .start = start,
            .authorities = {DRAIN_AUTHORITY},
            .subject =
                {
                    .key = x::uuid::create().to_string(),
                    .name = header.subject.name + " (spool)",
                    .group = header.subject.group,
                },
            .mode = synnax::framer::PersistOnly,
            .enable_auto_commit = false,
            .err_on_unauthorized = true,
            .time_groups = header.time_groups,
            .data_types = std::move(types),
        },
        this->canceler
    );
}

std::vector<std::vector<ChannelTime>> Drainer::times_of(
    const Header &header,
    const Reader &reader,
    const std::vector<x::telem::Frame> &frames,
    const std::size_t from,
    const std::size_t to
) {
    // The Core has no data on the channels that prune removed from header.
    const std::set<std::uint32_t> kept(header.channels.begin(), header.channels.end());
    std::vector<std::vector<ChannelTime>> times;
    times.reserve(to - from);
    for (std::size_t i = from; i < to; i++) {
        auto &at = times.emplace_back(frame_times(reader.header, frames[i]));
        std::erase_if(at, [&kept](const ChannelTime &t) {
            return !kept.contains(t.channel);
        });
    }
    return times;
}

std::pair<HeldTimes, x::errors::Error> Drainer::held_times(
    const Header &header,
    const std::vector<std::vector<ChannelTime>> &times
) const {
    if (!header.time_groups.empty())
        if (const auto err = this->find_indexes(header)) return {HeldTimes(), err};
    return HeldTimes::read(
        times,
        [this](const std::uint32_t key) -> std::uint32_t {
            const auto it = this->index_of.find(key);
            return it == this->index_of.end() ? 0 : it->second;
        },
        [this](const std::uint32_t channel, const x::telem::TimeRange bounds) {
            return read_samples(
                this->cfg.client->telem,
                channel,
                bounds,
                this->canceler
            );
        }
    );
}

std::pair<std::set<std::size_t>, x::errors::Error> Drainer::flush_missing(
    const Header &header,
    const Reader &reader,
    std::vector<x::telem::Frame> &frames,
    std::vector<Removed> &removed,
    const std::size_t from,
    const std::size_t to,
    const HeldTimes &held
) const {
    for (std::size_t i = from; i < to; i++)
        removed[i].deleted += keep_channels(header, reader, frames[i]);
    return write_missing(
        held.missing(reader.header, frames, from, to),
        [&](const MissingRun &run, const std::span<MissingRun::Part> parts)
            -> std::pair<bool, x::errors::Error> {
            auto part = subset(header, [&run](const std::uint32_t key) {
                return !run.writes(key);
            });
            auto [writer, err] = this->open(part, parts.front().start);
            if (!err) {
                const auto map = group_map(reader.header, part);
                for (auto &[frame, start, samples]: parts) {
                    removed[frame].deleted += keep_channels(part, reader, samples);
                    err = this->write_placed(writer, part, reader, map, samples);
                    if (err) break;
                }
                if (!err) err = writer.commit().second;
                if (const auto close_err = writer.close(); !err) err = close_err;
            }
            if (err && retries(err)) return {false, err};
            return {!err, x::errors::NIL};
        }
    );
}

x::errors::Error Drainer::write_frames(
    synnax::framer::Writer &writer,
    const Header &header,
    const Reader &reader,
    std::vector<x::telem::Frame> &frames,
    std::vector<Removed> &removed,
    const std::size_t from,
    const std::size_t to
) const {
    const auto map = group_map(reader.header, header);
    for (std::size_t i = from; i < to; i++) {
        if (frames[i].empty()) continue;
        removed[i].deleted += keep_channels(header, reader, frames[i]);
        if (const auto err = this->write_placed(writer, header, reader, map, frames[i]))
            return err;
    }
    return writer.commit().second;
}

x::errors::Error Drainer::flush_each(
    Header &header,
    std::vector<x::telem::Frame> &frames,
    const std::vector<std::uint64_t> &ends,
    Reader &reader,
    std::vector<Removed> &removed,
    const std::size_t from,
    const std::size_t to
) {
    for (std::size_t i = from; i < to; i++) {
        auto &fr = frames[i];
        if (fr.empty()) {
            if (const auto commit_err = reader.commit(ends[i])) return commit_err;
            this->count(removed[i]);
            continue;
        }
        const auto start = first_timestamp(header, fr);
        x::errors::Error err;
        if (start) {
            auto [writer, open_err] = this->open(header, *start);
            err = open_err;
            if (!err) {
                err = this->write_frames(
                    writer,
                    header,
                    reader,
                    frames,
                    removed,
                    i,
                    i + 1
                );
                if (const auto close_err = writer.close(); !err) err = close_err;
            }
        }
        bool delivered = start && !err;
        if (!start)
            this->count(&Losses::frames, 1);
        else if (err) {
            if (retries(err)) return err;
            if (err.matches(x::errors::OVERLAP)) {
                const auto times = times_of(header, reader, frames, i, i + 1);
                auto [held, held_err] = this->held_times(header, times);
                std::set<std::size_t> lost{i};
                // A frame with no time gives no samples to send again.
                if (!held_err && !times.front().empty())
                    std::tie(lost, held_err) = this->flush_missing(
                        header,
                        reader,
                        frames,
                        removed,
                        i,
                        i + 1,
                        held
                    );
                if (held_err && retries(held_err)) return held_err;
                // A live writer sent the frame before a Core error, so the Core holds
                // what it refuses.
                delivered = lost.empty() || reader.sent(ends[i]);
            }
            if (!delivered) {
                LOG(WARNING) << "[spool.drainer] the Core refused a frame of "
                             << header.subject.name << ": " << err;
                this->count(&Losses::frames, 1);
            }
        }
        // A retry starts after the frames that are done.
        if (const auto commit_err = reader.commit(ends[i])) return commit_err;
        // A refused frame counts in frames, and a delivered one counts the samples
        // that the drain removed from it.
        if (delivered) {
            removed[i].deleted += keep_channels(header, reader, fr);
            this->count(removed[i]);
        }
    }
    return x::errors::NIL;
}

x::errors::Error Drainer::flush_refused(
    Header &header,
    std::vector<x::telem::Frame> &frames,
    const std::vector<std::uint64_t> &ends,
    Reader &reader,
    std::vector<Removed> &removed,
    const x::errors::Error &err
) {
    if (retries(err)) return err;
    const auto size = frames.size();
    const auto each = [&]() -> x::errors::Error {
        if (const auto each_err = this->flush_each(
                header,
                frames,
                ends,
                reader,
                removed,
                0,
                size
            ))
            return each_err;
        frames.clear();
        return x::errors::NIL;
    };
    if (!err.matches(x::errors::OVERLAP)) return each();
    const auto times = times_of(header, reader, frames, 0, size);
    const auto [held, held_err] = this->held_times(header, times);
    // The frames that the Core refuses again are read again, one at a time.
    if (held_err) return each();
    std::vector<HeldPart> parts;
    parts.reserve(size);
    for (const auto &at: times)
        parts.push_back(held.part(at));
    const auto in_part = [&](const std::size_t i) {
        return frames[i].empty() || parts[i] != HeldPart::NONE;
    };
    for (std::size_t i = 0; i < size;) {
        std::size_t j = i;
        if (in_part(i)) {
            while (j < size && in_part(j))
                j++;
            const auto [lost, missing_err] = this->flush_missing(
                header,
                reader,
                frames,
                removed,
                i,
                j,
                held
            );
            if (missing_err) return missing_err;
            if (const auto commit_err = reader.commit(ends[j - 1])) return commit_err;
            Removed done;
            for (std::size_t k = i; k < j; k++)
                if (!lost.contains(k)) done += removed[k];
            this->count(done);
            if (!lost.empty()) {
                LOG(WARNING) << "[spool.drainer] the Core refused samples of "
                             << lost.size() << " frames of " << header.subject.name;
                this->count(&Losses::frames, lost.size());
            }
            i = j;
            continue;
        }
        while (j < size && parts[j] == HeldPart::NONE)
            j++;
        const auto start = first_timestamp(header, frames[i]);
        x::errors::Error write_err;
        if (start) {
            auto [writer, open_err] = this->open(header, *start);
            // A refused open is a refusal of frame i alone, so only frame i goes
            // through its own writer, and the next frames try one writer again.
            if (open_err && !retries(open_err)) j = i + 1;
            write_err = open_err;
            if (!write_err) {
                write_err = this->write_frames(
                    writer,
                    header,
                    reader,
                    frames,
                    removed,
                    i,
                    j
                );
                if (const auto close_err = writer.close(); !write_err)
                    write_err = close_err;
            }
        } else
            j = i + 1;
        if (start && !write_err) {
            if (const auto commit_err = reader.commit(ends[j - 1])) return commit_err;
            Removed done;
            for (std::size_t k = i; k < j; k++)
                done += removed[k];
            this->count(done);
        } else {
            // flush_each counts a frame with no start as lost.
            if (write_err && retries(write_err)) return write_err;
            if (const auto each_err = this->flush_each(
                    header,
                    frames,
                    ends,
                    reader,
                    removed,
                    i,
                    j
                ))
                return each_err;
        }
        i = j;
    }
    frames.clear();
    return x::errors::NIL;
}

x::errors::Error Drainer::flush(
    Header &header,
    std::optional<synnax::framer::Writer> &writer,
    std::vector<x::telem::Frame> &frames,
    const std::vector<std::uint64_t> &ends,
    const std::vector<std::uint64_t> &stripped,
    Reader &reader,
    Removed &pruned
) {
    if (frames.empty()) return x::errors::NIL;
    // A retry reads the frames again, so the samples count only once their read offset
    // moves.
    std::vector<Removed> removed(frames.size());
    for (std::size_t i = 0; i < frames.size(); i++)
        removed[i].uncontrolled = stripped[i];
    const auto first = std::ranges::find_if(frames, [](const auto &fr) {
        return !fr.empty();
    });
    if (first == frames.end()) {
        for (const auto &r: removed)
            pruned += r;
        frames.clear();
        return x::errors::NIL;
    }
    if (!writer) {
        const auto start = first_timestamp(header, *first);
        if (!start) {
            const auto size = frames.size();
            if (const auto each_err = this->flush_each(
                    header,
                    frames,
                    ends,
                    reader,
                    removed,
                    0,
                    size
                ))
                return each_err;
            frames.clear();
            return x::errors::NIL;
        }
        auto [opened, open_err] = this->open(header, *start);
        if (open_err)
            return this->flush_refused(header, frames, ends, reader, removed, open_err);
        writer = std::move(opened);
    }
    auto &w = writer.value();
    const auto
        err = this->write_frames(w, header, reader, frames, removed, 0, frames.size());
    if (!err) {
        for (const auto &r: removed)
            pruned += r;
        frames.clear();
        return x::errors::NIL;
    }
    static_cast<void>(w.close());
    writer.reset();
    return this->flush_refused(header, frames, ends, reader, removed, err);
}

x::errors::Error Drainer::drain(
    const std::uint64_t key,
    const std::optional<x::telem::Timestamp> bound,
    std::optional<x::telem::Timestamp> &paused
) {
    auto [reader, err] = this->cfg.spool->open_shared_reader(key);
    // A running task claimed or removed the segment after the drainer listed it.
    if (err.matches({HELD, NOT_FOUND})) return x::errors::NIL;
    if (err) {
        if (!is_bad(err)) return err;
        return this->cfg.spool->set_aside(key, err);
    }
    if (reader->header.cluster.is_nil()) {
        reader.reset();
        return this->cfg.spool->set_aside(
            key,
            x::errors::Error(CORRUPT, "segment has no cluster")
        );
    }
    if (reader->header.cluster != this->cfg.cluster) {
        LOG(WARNING) << "[spool.drainer] deleting a segment of "
                     << reader->header.subject.name << " for cluster "
                     << reader->header.cluster << ", not " << this->cfg.cluster;
        reader.reset();
        const auto rm_err = this->cfg.spool->remove(key);
        if (rm_err && this->cfg.spool->is_closed(key)) return rm_err;
        this->count(&Losses::segments, 1);
        return rm_err;
    }
    // The channels that the authority filter dropped from the frames since the
    // writer opened. A change closes the writer, so the Core gets whole groups.
    std::vector<std::uint32_t> dropped;
    std::set<std::uint32_t> orphaned;
    auto header = reader->header;
    std::optional<synnax::framer::Writer> writer;
    std::vector<x::telem::Frame> frames;
    std::vector<std::uint64_t> ends;
    std::vector<std::uint64_t> stripped;
    std::uint64_t bytes = 0;
    // Sends the frames read so far and commits end as the read offset.
    const auto send = [&](const std::uint64_t end) -> x::errors::Error {
        Removed pruned;
        if (const auto flush_err = this->flush(
                header,
                writer,
                frames,
                ends,
                stripped,
                *reader,
                pruned
            ))
            return flush_err;
        ends.clear();
        stripped.clear();
        bytes = 0;
        if (const auto commit_err = reader->commit(end)) return commit_err;
        this->count(pruned);
        return x::errors::NIL;
    };
    const auto commit = [&] { return send(reader->offset()); };
    // Sends the frames before the last one read, and closes the writer.
    const auto settle = [&]() -> x::errors::Error {
        if (!ends.empty())
            if (const auto send_err = send(ends.back())) return send_err;
        if (!writer) return x::errors::NIL;
        const auto close_err = writer->close();
        writer.reset();
        return close_err;
    };
    const auto finish = [&](const x::errors::Error &cause) {
        if (writer) {
            if (const auto close_err = writer->close(); !cause && close_err)
                return close_err;
        }
        return cause;
    };
    while (true) {
        {
            std::lock_guard lock(this->mu);
            if (this->stopped) return finish(x::errors::CANCELLED);
        }
        auto [fr, read_err] = reader->read();
        if (read_err) {
            if (!is_bad(read_err)) return finish(read_err);
            if (const auto commit_err = commit()) return finish(commit_err);
            if (const auto close_err = finish(x::errors::NIL)) return close_err;
            writer.reset();
            reader.reset();
            return this->cfg.spool->set_aside(key, read_err);
        }
        if (!fr) break;
        if (auto next = reader->dropped(); !(next.empty() && dropped.empty())) {
            std::ranges::sort(next);
            if (next != dropped) {
                if (const auto settle_err = settle()) return finish(settle_err);
                dropped = std::move(next);
                header = present(reader->header, dropped);
                orphaned = orphans(reader->header, dropped);
            }
        }
        if (const auto time = bound ? first_timestamp(header, *fr) : std::nullopt;
            time && *bound < *time) {
            if (const auto settle_err = settle()) return finish(settle_err);
            this->cfg.spool->order().advance(key, *time);
            paused = time;
            return x::errors::NIL;
        }
        stripped.push_back(strip(orphaned, *fr));
        bytes += byte_size(*fr);
        frames.push_back(std::move(*fr));
        ends.push_back(reader->offset());
        if (bytes < this->cfg.commit_bytes) continue;
        if (const auto commit_err = commit()) return finish(commit_err);
    }
    if (const auto commit_err = commit()) return finish(commit_err);
    if (const auto close_err = finish(x::errors::NIL)) return close_err;
    writer.reset();
    reader.reset();
    return this->cfg.spool->remove(key);
}
}
