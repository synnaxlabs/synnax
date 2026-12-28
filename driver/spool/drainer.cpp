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

#include "driver/common/last_stored.h"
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

/// @brief the samples of variable types that a step of a read asks for first, summed
/// over the channels. Samples of 4 KiB fit in a gRPC message.
constexpr std::int64_t VARIABLE_CHUNK = 1000;

/// @brief the factor by which a read cuts its steps after a message was too large.
constexpr std::int64_t SMALLER_CHUNK = 32;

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

/// @brief adds to times the times that the Core stores on each channel of left, within
/// its range. Ends once half of the channels or fewer have more samples, so the caller
/// can read those in larger chunks, or once none has. After an error, left and times
/// hold what the read got to, so another call goes on from there.
/// @param chunk the samples of each channel that one step reads.
/// @param left set to the channels that can have more samples, with the ranges to read.
x::errors::Error read_part(
    const synnax::framer::Client &client,
    const std::int64_t chunk,
    const std::shared_ptr<freighter::Canceler> &canceler,
    ChannelBounds &left,
    StoredTimes &times
) {
    synnax::framer::IteratorConfig config{
        .bounds = left.begin()->second,
        .chunk_size = chunk,
    };
    for (const auto &[channel, range]: left) {
        config.channels.push_back(channel);
        config.bounds.start = std::min(config.bounds.start, range.start);
        config.bounds.end = std::max(config.bounds.end, range.end);
    }
    auto [iter, err] = client.open_iterator(config, canceler);
    if (err) return err;
    auto [ok, s_err] = iter.seek_ge(config.bounds.start);
    if (!ok) left.clear();
    while (!s_err && !left.empty()) {
        auto [read, n_err] = iter.next();
        s_err = n_err;
        if (s_err) break;
        std::set<std::uint32_t> found;
        for (const auto &[channel, series]: iter.value) {
            const auto range = left.find(channel);
            if (range == left.end()) continue;
            found.insert(channel);
            const auto stamps = common::stamps_of(iter.value, channel, series);
            if (!stamps) continue;
            auto &stored = times[channel];
            const auto &[start, end] = range->second;
            for (const auto t: stamps->values<std::int64_t>())
                if (const x::telem::Timestamp at(t); at >= start && at < end)
                    stored.push_back(at);
        }
        if (read && found.size() * 2 > config.channels.size()) continue;
        std::erase_if(left, [&found](const auto &l) {
            return !found.contains(l.first);
        });
        break;
    }
    // The Core never splits a run of equal times between two steps.
    for (auto &[channel, range]: left)
        if (const auto at = times.find(channel);
            at != times.end() && !at->second.empty())
            range.start = std::ranges::max(at->second) + x::telem::TimeSpan(1);
    std::erase_if(left, [](const auto &l) { return l.second.start >= l.second.end; });
    const auto c_err = iter.close();
    return s_err ? s_err : c_err;
}

/// @brief adds to times the times that the Core stores on each channel of left, within
/// its range.
/// @param shared the samples that one step reads, summed over the channels. The read
/// cuts it when a message is larger than the 4 MiB that gRPC takes.
x::errors::Error read_channels(
    const synnax::framer::Client &client,
    std::int64_t shared,
    const std::shared_ptr<freighter::Canceler> &canceler,
    ChannelBounds left,
    StoredTimes &times
) {
    while (!left.empty()) {
        const auto count = static_cast<std::int64_t>(left.size());
        const auto chunk = std::max<std::int64_t>(1, shared / count);
        const auto err = read_part(client, chunk, canceler, left, times);
        if (!err) continue;
        if (!err.matches(freighter::RESOURCE_EXHAUSTED)) return err;
        if (chunk > 1) {
            shared = std::max<std::int64_t>(1, shared / SMALLER_CHUNK);
            continue;
        }
        if (count == 1) return err;
        // One sample of each channel is too much, so a message holds one sample.
        for (const auto &one: left)
            if (const auto one_err = read_channels(client, 1, canceler, {one}, times))
                return one_err;
        break;
    }
    return x::errors::NIL;
}

}

std::pair<StoredTimes, x::errors::Error> read_times(
    const synnax::framer::Client &client,
    const ChannelBounds &bounds,
    const std::unordered_map<std::uint32_t, x::telem::DataType> &types,
    const std::shared_ptr<freighter::Canceler> &canceler
) {
    StoredTimes times;
    ChannelBounds fixed, variable;
    for (const auto &[channel, range]: bounds)
        (types.at(channel).is_variable() ? variable : fixed).emplace(channel, range);
    // One iterator reads all channels of a kind, as each iterator costs round trips.
    const auto read_all = [&](ChannelBounds left, const std::int64_t shared) {
        return read_channels(client, shared, canceler, std::move(left), times);
    };
    if (const auto err = read_all(std::move(variable), VARIABLE_CHUNK))
        return {{}, err};
    if (const auto err = read_all(
            std::move(fixed),
            synnax::framer::IteratorConfig{}.chunk_size
        ))
        return {{}, err};
    for (auto &[_, stamps]: times)
        std::ranges::sort(stamps);
    return {std::move(times), x::errors::NIL};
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
                if (!seg_err) std::tie(paused, seg_err) = this->drain(key, bound);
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
            head.next = first_timestamp(*fr);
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

/// @brief sends the frames of one segment to the Core, and moves the read offset of the
/// segment after the frames that are done.
class Drainer::Delivery {
    Drainer &drainer;
    const std::uint64_t key;
    const std::unique_ptr<Reader> reader;
    /// @brief the channels of the segment that the Core has and that the authority
    /// filter kept in the frames.
    Header header;
    /// @brief open on the channels of header while the Core takes each frame.
    std::optional<synnax::framer::Writer> writer;
    /// @brief the frames that are read and not done. The two lists after it hold the
    /// read offset after each frame, and the samples of deleted channels that the
    /// delivery removed from it.
    std::vector<x::telem::Frame> frames;
    std::vector<std::uint64_t> ends;
    std::vector<std::uint64_t> removed;

    /// @brief opens a writer for the channels of header at start. When the Core has
    /// deleted some of the channels, it removes them from header and opens a writer for
    /// the rest.
    [[nodiscard]] std::pair<synnax::framer::Writer, x::errors::Error>
    open(Header &header, const x::telem::Timestamp start) const {
        auto res = this->open_writer(header, start);
        if (!res.second.matches(x::errors::NOT_FOUND) || !this->prune(header))
            return res;
        return this->open_writer(header, start);
    }

    [[nodiscard]] std::pair<synnax::framer::Writer, x::errors::Error>
    open_writer(const Header &header, const x::telem::Timestamp start) const {
        // The samples keep the types they were spooled in, which a channel edit since
        // then may have changed.
        return this->drainer.cfg.client->telem.open_writer(
            {
                .channels = header.channels,
                .start = start,
                .authorities = {DRAIN_AUTHORITY},
                .subject =
                    {
                        .name = header.subject.name + " (spool)",
                        .group = header.subject.group,
                    },
                .mode = synnax::framer::PersistOnly,
                .enable_auto_commit = false,
                .err_on_unauthorized = true,
                .time_groups = header.time_groups,
                .data_types = types_of(header),
            },
            this->drainer.canceler
        );
    }

    /// @brief removes from header each channel that the Core does not have.
    /// @returns true if it removed a channel.
    bool prune(Header &header) const {
        const auto [found, err] = this->drainer.cfg.client->channels.retrieve(
            synnax::channel::Where{.key = header.channels},
            {},
            this->drainer.canceler
        );
        if (err) return false;
        std::set<std::uint32_t> missing(header.channels.begin(), header.channels.end());
        for (const auto &ch: found)
            missing.erase(ch.key);
        if (missing.empty()) return false;
        auto kept = subset(header, [&](const std::uint32_t ch) {
            return missing.contains(ch);
        });
        if (kept.channels.empty()) return false;
        LOG(WARNING) << "[spool.drainer] dropping the samples of "
                     << header.channels.size() - kept.channels.size()
                     << " deleted channels of " << header.subject.name;
        header = std::move(kept);
        return true;
    }

    /// @returns the times of each of the frames from from to to, as frame_times gives
    /// them, without the channels that the Core deleted.
    [[nodiscard]] std::vector<std::vector<ChannelTime>>
    times_of(const std::size_t from, const std::size_t to) const {
        const std::set<std::uint32_t> kept(
            this->header.channels.begin(),
            this->header.channels.end()
        );
        std::vector<std::vector<ChannelTime>> times;
        times.reserve(to - from);
        for (std::size_t i = from; i < to; i++) {
            auto &at = times.emplace_back(frame_times(this->frames[i]));
            std::erase_if(at, [&kept](const ChannelTime &t) {
                return !kept.contains(t.channel);
            });
        }
        return times;
    }

    /// @returns what the Core stores at times, from times_of.
    [[nodiscard]] std::pair<HeldTimes, x::errors::Error>
    held_times(const std::vector<std::vector<ChannelTime>> &times) const {
        return HeldTimes::read(times, [this](const ChannelBounds &bounds) {
            return read_times(
                this->drainer.cfg.client->telem,
                bounds,
                types_of(this->header),
                this->drainer.canceler
            );
        });
    }

    /// @brief removes the samples of deleted channels from frame i.
    void keep(const std::size_t i) {
        this->removed[i] += keep_channels(this->header, *this->reader, this->frames[i]);
    }

    /// @brief moves the read offset after the frames from from to to, which are done,
    /// and counts what they lost. A retry reads the frames after the read offset again,
    /// so nothing counts before it moves.
    /// @param lost the positions of the frames that the Core refused a sample of. They
    /// count as frames, and not with their samples of deleted channels.
    x::errors::Error finish(
        const std::size_t from,
        const std::size_t to,
        const std::set<std::size_t> &lost = {}
    ) {
        if (const auto err = this->reader->commit(this->ends[to - 1])) return err;
        std::uint64_t deleted = 0;
        for (std::size_t i = from; i < to; i++)
            if (!lost.contains(i)) deleted += this->removed[i];
        this->drainer.count(&Losses::deleted_samples, deleted);
        this->drainer.count(&Losses::frames, lost.size());
        return x::errors::NIL;
    }

    /// @brief writes the frames from from to to through writer, and commits them.
    x::errors::Error write_frames(
        synnax::framer::Writer &writer,
        const std::size_t from,
        const std::size_t to
    ) {
        const auto map = group_map(this->reader->header, this->header);
        for (std::size_t i = from; i < to; i++) {
            if (this->frames[i].empty()) continue;
            this->keep(i);
            if (const auto err = writer.write(remap(this->frames[i], map))) return err;
        }
        return writer.commit().second;
    }

    /// @brief sends the samples of the frames from from to to that the Core lacks.
    /// @returns the positions of the frames that lost a sample, or an error when the
    /// frames must go again later.
    std::pair<std::set<std::size_t>, x::errors::Error>
    send_missing(const std::size_t from, const std::size_t to, const HeldTimes &held) {
        for (std::size_t i = from; i < to; i++)
            this->keep(i);
        return write_missing(
            held.missing(this->frames, from, to),
            [this](const MissingRun &run, const std::span<MissingRun::Part> parts)
                -> std::pair<bool, x::errors::Error> {
                auto part = subset(this->header, [&run](const std::uint32_t ch) {
                    return !run.writes(ch);
                });
                auto [writer, err] = this->open(part, parts.front().start);
                if (!err) {
                    const auto map = group_map(this->reader->header, part);
                    for (auto &[frame, start, samples]: parts) {
                        this->removed[frame] += keep_channels(
                            part,
                            *this->reader,
                            samples
                        );
                        err = writer.write(remap(samples, map));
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

    /// @brief finishes frame i, which the Core refused alone for err, or which has no
    /// timestamp when err is nil. After an overlap, it sends only the samples that the
    /// Core lacks. Drops and counts the frame when the Core refuses a sample of it.
    x::errors::Error finish_alone(const std::size_t i, const x::errors::Error &err) {
        std::set<std::size_t> lost;
        if (err.matches(x::errors::OVERLAP)) {
            lost.insert(i);
            const auto times = this->times_of(i, i + 1);
            auto [held, held_err] = this->held_times(times);
            // A frame with no time gives no samples to send again.
            if (!held_err && !times.front().empty())
                std::tie(lost, held_err) = this->send_missing(i, i + 1, held);
            if (held_err && retries(held_err)) return held_err;
            // A live writer sent the frame before a Core error, so the Core holds what
            // it refuses.
            if (this->reader->sent(this->ends[i])) lost.clear();
        } else if (!this->frames[i].empty())
            lost.insert(i);
        if (lost.empty())
            this->keep(i);
        else if (err)
            LOG(WARNING) << "[spool.drainer] the Core refused a frame of "
                         << this->header.subject.name << ": " << err;
        return this->finish(i, i + 1, lost);
    }

    /// @brief sends the frames from from to to in groups, each through its own writer,
    /// and finishes each group, so a retry starts after it. When the Core refuses a
    /// group, it halves the group until it finds the refused frame, which finish_alone
    /// takes. The groups then grow again from one frame.
    /// @param refused true when the Core already refused these frames in one group.
    x::errors::Error
    send_groups(const std::size_t from, const std::size_t to, const bool refused) {
        std::size_t size = to - from;
        // A refused group ends here, so a smaller group before it finds the refused
        // frame.
        std::size_t refused_to = refused ? to : from;
        for (std::size_t i = from; i < to;) {
            const auto start = first_timestamp(this->frames[i]);
            if (!start) {
                if (const auto err = this->finish_alone(i, x::errors::NIL)) return err;
                i++;
                continue;
            }
            if (refused_to > i) size = std::max<std::size_t>((refused_to - i) / 2, 1);
            const auto j = std::min(i + size, to);
            auto [group, open_err] = this->open(this->header, *start);
            auto err = open_err;
            if (!err) {
                err = this->write_frames(group, i, j);
                if (const auto close_err = group.close(); !err) err = close_err;
            }
            if (!err) {
                if (const auto finish_err = this->finish(i, j)) return finish_err;
                size = std::min(2 * size, to - from);
                i = j;
                continue;
            }
            if (retries(err)) return err;
            // A refused open is a refusal of frame i alone.
            if (!open_err && j - i > 1) {
                refused_to = j;
                continue;
            }
            if (const auto alone_err = this->finish_alone(i, err)) return alone_err;
            // Refused frames often come together, so the groups grow again from one
            // frame.
            if (!open_err) size = 1;
            i++;
        }
        return x::errors::NIL;
    }

    /// @brief sends the frames after the Core refused them for err. After an overlap,
    /// it skips the samples that the Core stores, and sends each set of consecutive
    /// frames that the Core holds no part of through one writer. Else, it sends the
    /// frames in smaller groups.
    x::errors::Error send_refused(const x::errors::Error &err) {
        if (retries(err)) return err;
        const auto size = this->frames.size();
        if (!err.matches(x::errors::OVERLAP)) return this->send_groups(0, size, true);
        const auto times = this->times_of(0, size);
        const auto [held, held_err] = this->held_times(times);
        // The frames that the Core refuses alone are read again, one at a time.
        if (held_err) return this->send_groups(0, size, true);
        std::vector<HeldPart> parts;
        parts.reserve(size);
        for (const auto &at: times)
            parts.push_back(held.part(at));
        const auto in_part = [&](const std::size_t i) {
            return this->frames[i].empty() || parts[i] != HeldPart::NONE;
        };
        for (std::size_t i = 0, j = 0; i < size; i = j) {
            if (!in_part(i)) {
                while (j < size && parts[j] == HeldPart::NONE)
                    j++;
                if (const auto group_err = this->send_groups(i, j, false))
                    return group_err;
                continue;
            }
            while (j < size && in_part(j))
                j++;
            const auto [lost, missing_err] = this->send_missing(i, j, held);
            if (missing_err) return missing_err;
            if (const auto finish_err = this->finish(i, j, lost)) return finish_err;
            if (!lost.empty())
                LOG(WARNING) << "[spool.drainer] the Core refused samples of "
                             << lost.size() << " frames of "
                             << this->header.subject.name;
        }
        return x::errors::NIL;
    }

    /// @brief sends the frames through writer, which it opens at their first timestamp
    /// when it is not open. Sends no empty frame.
    x::errors::Error send() {
        const auto size = this->frames.size();
        const auto first = std::ranges::find_if(this->frames, [](const auto &fr) {
            return !fr.empty();
        });
        if (first == this->frames.end()) return this->finish(0, size);
        if (!this->writer) {
            const auto start = first_timestamp(*first);
            if (!start) return this->send_groups(0, size, false);
            auto [opened, err] = this->open(this->header, *start);
            if (err) return this->send_refused(err);
            this->writer = std::move(opened);
        }
        const auto err = this->write_frames(*this->writer, 0, size);
        if (!err) return this->finish(0, size);
        static_cast<void>(this->close());
        return this->send_refused(err);
    }

    /// @brief finishes the frames, as send does, and drops them from the delivery.
    x::errors::Error flush() {
        if (this->frames.empty()) return x::errors::NIL;
        if (const auto err = this->send()) return err;
        this->frames.clear();
        this->ends.clear();
        this->removed.clear();
        return x::errors::NIL;
    }

    x::errors::Error close() {
        if (!this->writer) return x::errors::NIL;
        const auto err = this->writer->close();
        this->writer.reset();
        return err;
    }

    /// @brief finishes the frames and closes the writer.
    x::errors::Error settle() {
        if (const auto err = this->flush()) return err;
        return this->close();
    }

public:
    Delivery(Drainer &drainer, const std::uint64_t key, std::unique_ptr<Reader> reader):
        drainer(drainer),
        key(key),
        reader(std::move(reader)),
        header(this->reader->header) {}

    ~Delivery() { static_cast<void>(this->close()); }

    Delivery(const Delivery &) = delete;
    Delivery &operator=(const Delivery &) = delete;

    /// @brief sends the segment. Stops before the first frame later than bound.
    /// @returns the time of the frame it stopped at, and the error that ended it. An
    /// error that is_bad accepts comes after it sent the frames before the damaged one.
    std::pair<std::optional<x::telem::Timestamp>, x::errors::Error>
    run(const std::optional<x::telem::Timestamp> bound) {
        // The channels that the authority filter dropped from the last frame. A change
        // closes the writer, so the Core gets whole groups.
        std::vector<std::uint32_t> dropped;
        std::uint64_t bytes = 0;
        while (!this->drainer.canceler->is_cancelled()) {
            auto [fr, err] = this->reader->read();
            if (err && !is_bad(err)) return {std::nullopt, err};
            if (!fr) {
                if (const auto settle_err = this->settle())
                    return {std::nullopt, settle_err};
                return {std::nullopt, err};
            }
            auto next = this->reader->dropped();
            std::ranges::sort(next);
            if (next != dropped) {
                if (const auto settle_err = this->settle())
                    return {std::nullopt, settle_err};
                bytes = 0;
                dropped = std::move(next);
                this->header = present(this->reader->header, dropped);
            }
            if (const auto time = bound ? first_timestamp(*fr) : std::nullopt;
                time && *bound < *time) {
                if (const auto settle_err = this->settle())
                    return {std::nullopt, settle_err};
                this->drainer.cfg.spool->order().advance(this->key, *time);
                return {time, x::errors::NIL};
            }
            bytes += byte_size(*fr);
            this->frames.push_back(std::move(*fr));
            this->ends.push_back(this->reader->offset());
            this->removed.push_back(0);
            if (bytes < this->drainer.cfg.commit_bytes) continue;
            if (const auto flush_err = this->flush()) return {std::nullopt, flush_err};
            bytes = 0;
        }
        return {std::nullopt, x::errors::CANCELLED};
    }
};

std::pair<std::optional<x::telem::Timestamp>, x::errors::Error> Drainer::drain(
    const std::uint64_t key,
    const std::optional<x::telem::Timestamp> bound
) {
    auto &spool = *this->cfg.spool;
    auto [reader, err] = spool.open_shared_reader(key);
    // A running task claimed or removed the segment after the drainer listed it.
    if (err.matches({HELD, NOT_FOUND})) return {std::nullopt, x::errors::NIL};
    if (is_bad(err)) return {std::nullopt, spool.set_aside(key, err)};
    if (err) return {std::nullopt, err};
    const auto &header = reader->header;
    if (header.cluster.is_nil()) {
        reader.reset();
        return {
            std::nullopt,
            spool.set_aside(key, x::errors::Error(CORRUPT, "segment has no cluster"))
        };
    }
    if (header.cluster != this->cfg.cluster) {
        LOG(WARNING) << "[spool.drainer] deleting a segment of " << header.subject.name
                     << " for cluster " << header.cluster << ", not "
                     << this->cfg.cluster;
        reader.reset();
        const auto rm_err = spool.remove(key);
        if (!rm_err || !spool.is_closed(key)) this->count(&Losses::segments, 1);
        return {std::nullopt, rm_err};
    }
    std::optional<x::telem::Timestamp> paused;
    std::tie(paused, err) = Delivery(*this, key, std::move(reader)).run(bound);
    if (is_bad(err)) return {std::nullopt, spool.set_aside(key, err)};
    if (err || paused) return {paused, err};
    return {std::nullopt, spool.remove(key)};
}
}
