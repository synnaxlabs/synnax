// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cstdint>
#include <cstring>
#include <numeric>
#include <ranges>
#include <span>
#include <string>
#include <utility>
#include <vector>

#include "x/cpp/telem/convert.h"

#include "arc/cpp/stl/channels/state.h"

namespace arc::stl::channels {

std::vector<Group> create_groups(
    const std::vector<Digest> &digests,
    const std::set<types::ChannelKey> &outputs,
    const std::vector<std::vector<types::ChannelKey>> &compiled
) {
    std::unordered_map<types::ChannelKey, size_t> merged;
    for (size_t i = 0; i < compiled.size(); i++)
        for (const auto key: compiled[i])
            merged[key] = i;
    std::set<types::ChannelKey> indexes;
    for (const auto &d: digests)
        if (d.index != 0) indexes.insert(d.index);
    std::vector<const Digest *> grouped;
    for (const auto &d: digests) {
        if (!outputs.contains(d.key) || indexes.contains(d.key)) continue;
        if (d.index == 0 && d.is_virtual) continue;
        grouped.push_back(&d);
    }
    std::ranges::sort(grouped, {}, &Digest::key);
    std::vector<Group> groups;
    std::unordered_map<types::ChannelKey, size_t> by_index;
    std::unordered_map<size_t, size_t> by_compiled;
    for (const auto *d: grouped) {
        if (d->index == 0) {
            const auto c = merged.find(d->key);
            if (c == merged.end()) {
                groups.push_back({.channels = {d->key}, .clock = 0});
                continue;
            }
            const auto [it, added] = by_compiled.try_emplace(c->second, groups.size());
            if (added) groups.push_back({.channels = {}, .clock = 0});
            groups[it->second].channels.push_back(d->key);
            continue;
        }
        const auto [it, added] = by_index.try_emplace(d->index, groups.size());
        if (added) groups.push_back({.channels = {}, .clock = d->index});
        groups[it->second].channels.push_back(d->key);
    }
    return groups;
}

std::vector<std::vector<types::ChannelKey>>
time_groups(const std::vector<Group> &groups) {
    std::vector<std::vector<types::ChannelKey>> declared;
    for (const auto &g: groups)
        if (g.clock == 0) declared.push_back(g.channels);
    return declared;
}

State::State(const std::vector<Digest> &digests, std::vector<Group> groups):
    groups(std::move(groups)),
    declared(this->groups.size(), x::telem::NO_GROUP),
    times(this->groups.size()),
    last_stamps(this->groups.size()),
    writers(this->groups.size()) {
    for (const auto &digest: digests) {
        this->data_types[digest.key] = digest.data_type;
        this->names[digest.key] = digest.name;
        this->named.insert(digest.key);
        this->named.insert(digest.index);
    }
    std::uint32_t position = 0;
    for (size_t g = 0; g < this->groups.size(); g++) {
        if (this->groups[g].clock == 0) this->declared[g] = position++;
        for (const auto key: this->groups[g].channels)
            this->group_of[key] = g;
        if (const auto clock = this->groups[g].clock; clock != 0)
            this->clock_of[clock] = g;
        this->named.insert(this->groups[g].clock);
    }
}

std::string State::channel_text(const types::ChannelKey key) const {
    if (const auto it = this->names.find(key);
        it != this->names.end() && !it->second.empty())
        return "channel " + it->second + " (" + std::to_string(key) + ")";
    return "channel " + std::to_string(key);
}

x::errors::Error State::conversion_error(
    const types::ChannelKey key,
    const x::telem::Series &ser
) const {
    const auto it = this->data_types.find(key);
    if (it == this->data_types.end() || ser.data_type() == it->second)
        return x::errors::NIL;
    return x::telem::convert(ser, it->second).second;
}

std::pair<Series, x::errors::Error>
State::convert(const types::ChannelKey key, const Series &data) const {
    const auto it = this->data_types.find(key);
    const auto dt = it == this->data_types.end() ? x::telem::DataType() : it->second;
    if (data->data_type() == dt) return {data, x::errors::NIL};
    auto [converted, err] = x::telem::convert(*data, dt);
    if (err) return {Series(), err.wrap("write to " + this->channel_text(key))};
    return {
        x::mem::make_local_shared<x::telem::Series>(std::move(converted)),
        x::errors::NIL
    };
}

/// @brief returns the time that the writer of frame gave the time group of the series
/// at i, or null when the series has a clock, has no group, or its group has no time.
static const x::telem::Series *
group_time(const x::telem::Frame &frame, const size_t i) {
    if (frame.series->at(i).clock != 0 || frame.groups == nullptr ||
        frame.times == nullptr)
        return nullptr;
    const auto group = frame.groups->at(i);
    if (group == x::telem::NO_GROUP) return nullptr;
    return frame.time(group);
}

/// @brief how well a time series fits a series of its clock.
enum class Fit : std::uint8_t {
    /// @brief it lacks an alignment of the series, or is on another clock.
    None,
    /// @brief it holds every alignment of the series, and others.
    Contains,
    /// @brief it holds the alignments of the series alone.
    Exact,
};

/// @brief returns how well time fits ser.
static Fit fit_of(const x::telem::Series &ser, const x::telem::Series &time) {
    if (time.clock != ser.clock) return Fit::None;
    const auto lower = ser.alignment.uint64(), t_lower = time.alignment.uint64();
    if (lower == t_lower && ser.size() == time.size()) return Fit::Exact;
    if (t_lower <= lower && lower + ser.size() <= t_lower + time.size())
        return Fit::Contains;
    return Fit::None;
}

/// @brief returns the time of the clock of the series at i that frame holds only beside
/// its channels, or null for none. A time among the channels wins unless the other fits
/// better, since the program reads it as a channel already.
static const x::telem::Series *
clock_time(const x::telem::Frame &frame, const size_t i) {
    const auto &ser = frame.series->at(i);
    if (ser.clock == 0 || ser.clock == frame.channels->at(i) || frame.times == nullptr)
        return nullptr;
    auto best = Fit::None;
    const x::telem::Series *time = nullptr;
    for (const auto &t: *frame.times) {
        if (t.group != x::telem::NO_GROUP) continue;
        if (const auto fit = fit_of(ser, t.series); fit > best) {
            best = fit;
            time = &t.series;
        }
    }
    if (time == nullptr) return nullptr;
    for (size_t j = 0; j < frame.size(); j++)
        if (frame.channels->at(j) == ser.clock &&
            fit_of(ser, frame.series->at(j)) >= best)
            return nullptr;
    return time;
}

void State::ingest(const x::telem::Frame &frame) {
    // The loop below moves each series out of frame, so find the times first.
    std::vector<const x::telem::Series *> clock_times;
    if (frame.times != nullptr) {
        clock_times.reserve(frame.size());
        for (size_t i = 0; i < frame.size(); i++)
            clock_times.push_back(clock_time(frame, i));
    }
    for (size_t i = 0; i < frame.size(); i++) {
        const auto key = frame.channels->at(i);
        auto &[series, ingested, added, truncated] = this->reads[key];
        const auto type = this->data_types.find(key);
        const auto digested = type != this->data_types.end();
        if (!truncated && digested) {
            const auto &from = frame.series->at(i).data_type();
            if (x::telem::truncates(from, type->second)) {
                truncated = true;
                this->truncations.push_back({
                    .channel = this->channel_text(key),
                    .from = from,
                    .to = type->second,
                });
            }
        }
        Buffered buffered;
        const auto *time = clock_times.empty() ? nullptr : clock_times[i];
        if (time == nullptr) {
            time = group_time(frame, i);
            if (time != nullptr) buffered.writer = frame.writer;
        }
        if (time != nullptr)
            buffered.time = x::mem::make_local_shared<x::telem::Series>(
                time->shallow_copy()
            );
        buffered.data = x::mem::make_local_shared<x::telem::Series>(
            std::move(frame.series->at(i))
        );
        series.push_back(std::move(buffered));
        ingested++;
        if (digested) this->most = std::max(this->most, ++added);
    }
}

std::vector<Truncation> State::take_truncations() {
    return std::exchange(this->truncations, {});
}

std::pair<x::telem::MultiSeries, bool> State::read_value(const types::ChannelKey key) {
    const auto it = this->reads.find(key);
    if (it == this->reads.end() || it->second.series.empty())
        return {x::telem::MultiSeries{}, false};
    x::telem::MultiSeries ms;
    for (const auto &s: it->second.series)
        ms.series.push_back(s.data->deep_copy());
    return {std::move(ms), true};
}

static void append_to_write_buffer(Series &dest, const Series &src) {
    if (src == nullptr || src->empty()) return;
    if (dest == nullptr) {
        dest = x::mem::make_local_shared<x::telem::Series>(src->deep_copy());
        return;
    }
    if (dest->data_type() != src->data_type())
        throw std::runtime_error("cannot append series with mismatched data types");
    const auto alignment = dest->empty() ? src->alignment : dest->alignment;
    if (dest->data_type().is_variable()) {
        const auto old_time_range = dest->time_range;
        auto merged = dest->strings();
        auto incoming = src->strings();
        merged.insert(merged.end(), incoming.begin(), incoming.end());
        dest = x::mem::make_local_shared<x::telem::Series>(merged, dest->data_type());
        dest->time_range = old_time_range;
    } else {
        const auto required_cap = dest->size() + src->size();
        if (dest->cap() < required_cap) {
            const auto grown_cap = std::max(required_cap, dest->cap() * 2 + 1);
            auto grown = x::mem::make_local_shared<x::telem::Series>(
                dest->data_type(),
                grown_cap
            );
            grown->write(*dest);
            grown->time_range = dest->time_range;
            grown->alignment = dest->alignment;
            dest = std::move(grown);
        }
        dest->write(*src);
    }
    dest->alignment = alignment;
    if (dest->time_range == x::telem::TimeRange()) {
        dest->time_range = src->time_range;
    } else {
        if (src->time_range.start < dest->time_range.start)
            dest->time_range.start = src->time_range.start;
        if (src->time_range.end > dest->time_range.end)
            dest->time_range.end = src->time_range.end;
    }
}

/// @brief returns true if the buffer for key in bufs holds samples.
static bool has_data(
    const std::unordered_map<types::ChannelKey, Series> &bufs,
    types::ChannelKey key
) {
    const auto it = bufs.find(key);
    return it != bufs.end() && it->second != nullptr && !it->second->empty();
}

size_t State::group_number(const types::ChannelKey key) const {
    const auto it = this->group_of.find(key);
    return it == this->group_of.end() ? NO_GROUP : it->second;
}

std::unordered_map<types::ChannelKey, Series> &
State::body_writes(const types::ChannelKey key) {
    if (this->group_of.contains(key) || this->clock_of.contains(key))
        return this->unstamped;
    return this->writes;
}

void State::activate(const types::ChannelKey key) {
    if (!has_data(this->writes, key) && !has_data(this->unstamped, key))
        this->active_write_keys.push_back(key);
}

x::errors::Error State::write_value(
    const types::ChannelKey key,
    const Series &data,
    const Series &time
) {
    const auto [converted, err] = this->convert(key, data);
    if (err) return err;
    const auto group = this->group_number(key);
    if (group == NO_GROUP) {
        // A flow into the clock of a group counts as a timestamp that the program wrote
        // to it.
        this->append_write(this->body_writes(key), key, converted);
        return x::errors::NIL;
    }
    this->mark_position(key, group);
    this->stamp_write(key, group, converted, time, false);
    return x::errors::NIL;
}

void State::stamp_write(
    const types::ChannelKey key,
    const size_t group,
    const Series &data,
    const Series &time,
    const bool named
) {
    const size_t start = has_data(this->writes, key) ? this->writes[key]->size() : 0;
    this->append_write(this->writes, key, data);
    auto &stamps = this->times[group];
    const size_t have = stamps == nullptr ? 0 : stamps->size();
    const size_t n = time == nullptr ? 0 : time->size();
    const size_t shared = std::min(have > start ? have - start : 0, n);
    if (shared == 0) {
        append_to_write_buffer(stamps, time);
        return;
    }
    const auto incoming = time->values<int64_t>();
    for (size_t i = 0; i < shared; i++) {
        const auto pos = static_cast<int>(start + i);
        if (named || incoming[i] > stamps->at<int64_t>(pos))
            stamps->set(pos, x::telem::Timestamp(incoming[i]));
    }
    if (shared == n) return;
    auto unshared = x::mem::make_local_shared<x::telem::Series>(
        time->data_type(),
        n - shared
    );
    unshared->write(incoming.data() + shared, n - shared);
    unshared->alignment = time->alignment;
    unshared->time_range = time->time_range;
    append_to_write_buffer(stamps, unshared);
}

void State::mark_position(const types::ChannelKey key, const size_t group) {
    if (!has_data(this->unstamped, key)) return;
    const auto body = this->unstamped[key]->size();
    auto &ps = this->positions[key];
    if (!ps.empty() && ps.back().body == body) return;
    const auto &time = this->times[group];
    const size_t stamped = time == nullptr ? 0 : time->size();
    ps.push_back({.body = body, .stamped = stamped});
}

std::vector<size_t> State::write_order(
    const size_t stamped,
    const size_t body,
    const std::vector<Position> &positions
) {
    std::vector<size_t> order;
    order.reserve(stamped + body);
    size_t s = 0, b = 0;
    const auto take = [&](const Position &p) {
        for (; s < p.stamped; s++)
            order.push_back(s);
        for (; b < p.body; b++)
            order.push_back(stamped + b);
    };
    for (const auto &p: positions)
        take(p);
    take({.body = body, .stamped = stamped});
    return order;
}

void State::write_value(const types::ChannelKey key, const Series &data) {
    const auto [converted, err] = this->convert(key, data);
    if (err) {
        if (!this->write_err) this->write_err = err;
        return;
    }
    this->append_write(this->body_writes(key), key, converted);
}

x::errors::Error State::take_write_error() {
    return std::exchange(this->write_err, x::errors::NIL);
}

void State::append_write(
    std::unordered_map<types::ChannelKey, Series> &bufs,
    const types::ChannelKey key,
    const Series &data
) {
    auto &buf = bufs[key];
    if (buf == nullptr || buf->empty()) this->activate(key);
    append_to_write_buffer(buf, data);
}

#define IMPL_WRITE_CHANNEL(suffix, cpptype, dt_const)                                  \
    void State::write_channel_##suffix(                                                \
        const types::ChannelKey key,                                                   \
        const cpptype value                                                            \
    ) {                                                                                \
        this->write_channel_typed(key, dt_const, value);                               \
    }

IMPL_WRITE_CHANNEL(u8, uint8_t, x::telem::UINT8_T)
IMPL_WRITE_CHANNEL(u16, uint16_t, x::telem::UINT16_T)
IMPL_WRITE_CHANNEL(u32, uint32_t, x::telem::UINT32_T)
IMPL_WRITE_CHANNEL(u64, uint64_t, x::telem::UINT64_T)
IMPL_WRITE_CHANNEL(i8, int8_t, x::telem::INT8_T)
IMPL_WRITE_CHANNEL(i16, int16_t, x::telem::INT16_T)
IMPL_WRITE_CHANNEL(i32, int32_t, x::telem::INT32_T)
IMPL_WRITE_CHANNEL(i64, int64_t, x::telem::INT64_T)
IMPL_WRITE_CHANNEL(f32, float, x::telem::FLOAT32_T)
IMPL_WRITE_CHANNEL(f64, double, x::telem::FLOAT64_T)
IMPL_WRITE_CHANNEL(bool, bool, x::telem::BOOLEAN_T)

#undef IMPL_WRITE_CHANNEL

Read State::read_series(const types::ChannelKey key) {
    Read read;
    auto [data, ok] = this->read_value(key);
    if (const auto it = this->reads.find(key); it != this->reads.end())
        read.first = it->second.ingested - it->second.series.size();
    read.data = std::move(data);
    if (!ok) return read;
    const auto &buffered = this->reads.at(key).series;
    read.writers.reserve(buffered.size());
    for (const auto &b: buffered)
        read.writers.push_back(b.writer);
    read.ok = true;
    return read;
}

State::Stamps State::find_stamps(Buffered &b, const ReserveStamps &reserve) {
    const auto &data = *b.data;
    if (const auto clock = data.clock; clock != 0) {
        const auto stamps_in = [&data](const x::telem::Series *time) -> Stamps {
            return {
                .series = time,
                .offset = data.alignment.uint64() - time->alignment.uint64(),
            };
        };
        // The time of the frame of data comes first. A time with the same alignments
        // as data comes before a longer one, so that a result that holds fewer samples
        // than its input, such as an average, takes its own time.
        if (b.time != nullptr && fit_of(data, *b.time) != Fit::None)
            return stamps_in(b.time.get());
        const auto it = this->reads.find(clock);
        if (it == this->reads.end()) return {};
        for (const auto fit: {Fit::Exact, Fit::Contains})
            for (const auto &t: it->second.series)
                if (fit_of(data, *t.data) == fit) return stamps_in(t.data.get());
        return {};
    }
    if (b.time != nullptr) {
        if (b.time->size() != data.size()) return {};
        return {.series = b.time.get()};
    }
    if (b.arrival == nullptr) {
        if (!reserve) return {};
        const auto n = data.size();
        const auto first = reserve(n);
        b.arrival = x::mem::make_local_shared<x::telem::Series>(
            x::telem::TIMESTAMP_T,
            n
        );
        for (size_t j = 0; j < n; j++)
            b.arrival->write(first + static_cast<int64_t>(j));
        b.arrival->alignment = data.alignment;
    }
    return {.series = b.arrival.get(), .arrival = true};
}

std::optional<Time> State::time_of(
    const types::ChannelKey key,
    const size_t i,
    const ReserveStamps &reserve
) {
    const auto it = this->reads.find(key);
    if (it == this->reads.end() || i >= it->second.series.size()) return std::nullopt;
    const auto &data = *it->second.series[i].data;
    const auto [series, offset, arrival] = this->find_stamps(
        it->second.series[i],
        reserve
    );
    if (series == nullptr) return std::nullopt;
    if (offset == 0 && series->size() == data.size())
        return Time{.series = series->deep_copy(), .arrival = arrival};
    const auto density = series->data_type().density();
    x::telem::Series time(series->data_type(), data.size());
    time.write(
        reinterpret_cast<const std::uint8_t *>(series->data()) + offset * density,
        data.size()
    );
    time.alignment = data.alignment;
    time.time_range = series->time_range;
    time.clock = series->clock;
    return Time{.series = std::move(time), .arrival = arrival};
}

x::telem::Timestamp State::read_stamp(const types::ChannelKey key) {
    const auto it = this->reads.find(key);
    if (it == this->reads.end() || it->second.series.empty())
        return x::telem::Timestamp(0);
    auto &last = it->second.series.back();
    if (last.data->empty()) return x::telem::Timestamp(0);
    if (last.arrived.has_value()) return *last.arrived;
    const auto stamps = this->find_stamps(last, this->reserve);
    if (stamps.series == nullptr) return x::telem::Timestamp(0);
    const auto at = stamps.offset + last.data->size() - 1;
    return stamps.series->at<x::telem::Timestamp>(static_cast<int>(at));
}

x::errors::Error State::write_series(
    const types::ChannelKey key,
    const Series &data,
    const Series &time
) {
    return this->write_value(key, data, time);
}

/// @brief reorders the samples of data and times together so that times does not
/// decrease. Samples with equal timestamps keep their place in order, or their place in
/// times when order is empty. When data and times hold different numbers of samples, it
/// changes neither, and the writer refuses the frame.
static void sort_by_time(Series &data, Series &times, std::vector<size_t> order) {
    if (times == nullptr) return;
    const auto n = times->size();
    if (order.empty()) {
        bool sorted = true;
        for (size_t i = 1; i < n && sorted; i++)
            sorted = times->at<int64_t>(static_cast<int>(i - 1)) <=
                     times->at<int64_t>(static_cast<int>(i));
        if (sorted) return;
        order.resize(n);
        // NOLINTNEXTLINE(modernize-use-ranges): macOS libc++ has no std::ranges::iota.
        std::iota(order.begin(), order.end(), 0);
    }
    const auto stamps = times->values<int64_t>();
    std::ranges::stable_sort(order, {}, [&stamps](const size_t i) {
        return stamps.at(i);
    });
    if (std::ranges::is_sorted(order) || data->size() != n) return;
    auto sorted_times = x::mem::make_local_shared<x::telem::Series>(times->deep_copy());
    for (size_t i = 0; i < n; i++)
        std::memcpy(
            sorted_times->data() + i * sizeof(int64_t),
            &stamps[order[i]],
            sizeof(int64_t)
        );
    times = std::move(sorted_times);
    if (data->data_type().is_variable()) {
        auto strings = data->strings();
        std::vector<std::string> sorted_strings;
        sorted_strings.reserve(n);
        for (const auto i: order)
            sorted_strings.push_back(std::move(strings[i]));
        auto sorted_data = x::mem::make_local_shared<x::telem::Series>(
            sorted_strings,
            data->data_type()
        );
        sorted_data->time_range = data->time_range;
        sorted_data->alignment = data->alignment;
        data = std::move(sorted_data);
        return;
    }
    const auto density = data->data_type().density();
    auto sorted_data = x::mem::make_local_shared<x::telem::Series>(data->deep_copy());
    for (size_t i = 0; i < n; i++)
        std::memcpy(
            sorted_data->data() + i * density,
            data->data() + order[i] * density,
            density
        );
    data = std::move(sorted_data);
}

x::telem::Timestamp State::break_ties(
    const size_t group,
    const x::telem::Timestamp made,
    const x::telem::Timestamp now
) {
    auto moved = x::telem::Timestamp(0);
    const auto &times = this->times[group];
    if (times == nullptr) return moved;
    auto &last = this->last_stamps[group];
    for (size_t i = 0; i < times->size(); i++) {
        const auto stamp = times->at<x::telem::Timestamp>(static_cast<int>(i));
        const bool own = stamp >= now && stamp <= std::max(now, this->reserved);
        const bool supplied = stamp != made && !own;
        auto flushed = stamp;
        if (stamp < last.next && (!supplied || stamp >= last.supplied)) {
            flushed = last.next;
            if (!supplied) moved = flushed;
            times->set(static_cast<int>(i), flushed);
        }
        if (supplied) last.supplied = stamp;
        last.next = flushed + 1;
    }
    return moved;
}

void State::stamp_named() {
    std::vector<types::ChannelKey> taken;
    // stamp_write can grow active_write_keys, so index by position.
    const auto count = this->active_write_keys.size();
    for (size_t k = 0; k < count; k++) {
        const auto key = this->active_write_keys[k];
        const auto group = this->group_number(key);
        if (group == NO_GROUP) continue;
        const auto clock = this->groups[group].clock;
        if (clock == 0 || !has_data(this->unstamped, clock)) continue;
        const auto named = this->unstamped[clock];
        auto &body = this->unstamped[key];
        if (body == nullptr || body->size() != named->size()) continue;
        this->positions[key].clear();
        // body still holds samples here, so stamp_write does not activate key again.
        this->stamp_write(key, group, body, named, true);
        this->unstamped[key] = Series{};
        taken.push_back(clock);
    }
    for (size_t k = 0; k < count; k++) {
        const auto key = this->active_write_keys[k];
        const auto it = this->clock_of.find(key);
        if (it == this->clock_of.end() || !has_data(this->unstamped, key)) continue;
        const auto named = std::exchange(this->unstamped[key], Series{});
        if (std::ranges::find(taken, key) != taken.end()) continue;
        auto &stamps = this->times[it->second];
        if (stamps == nullptr || stamps->size() != named->size()) {
            append_to_write_buffer(stamps, named);
            continue;
        }
        for (size_t i = 0; i < named->size(); i++) {
            const auto pos = static_cast<int>(i);
            stamps->set(pos, named->at<int64_t>(pos));
        }
    }
}

x::telem::Timestamp State::stamp_indexes(const x::telem::Timestamp now) {
    std::ranges::fill(this->writers, 0);
    for (const auto key: this->active_write_keys)
        if (const auto group = this->group_number(key); group != NO_GROUP)
            this->writers[group]++;
    auto highest = x::telem::Timestamp(0);
    for (size_t g = 0; g < this->writers.size(); g++)
        if (this->writers[g] > 1)
            highest = std::max(highest, this->break_ties(g, NO_STAMP, now));
    for (const auto key: this->active_write_keys) {
        const auto group = this->group_number(key);
        if (group == NO_GROUP) continue;
        const auto last = this->writers[group] == 1
                            ? this->stamp_alone(key, group, now)
                            : this->stamp_group(key, group, now);
        if (last > highest) highest = last;
    }
    for (size_t g = 0; g < this->writers.size(); g++)
        if (this->writers[g] == 0)
            highest = std::max(highest, this->break_ties(g, NO_STAMP, now));
    return highest;
}

x::telem::Timestamp State::stamp_alone(
    const types::ChannelKey key,
    const size_t group,
    const x::telem::Timestamp now
) {
    auto &data = this->writes[key];
    auto &times = this->times[group];
    std::vector<size_t> order;
    auto highest = NO_STAMP;
    if (auto &body = this->unstamped[key]; body != nullptr && !body->empty()) {
        const size_t stamped = times == nullptr ? 0 : times->size();
        const auto n = body->size();
        highest = std::max(now, this->last_stamps[group].next);
        auto stamps = x::mem::make_local_shared<x::telem::Series>(
            x::telem::TIMESTAMP_T,
            n
        );
        for (size_t i = 0; i < n; i++)
            stamps->write(highest);
        stamps->alignment = body->alignment;
        stamps->time_range = body->time_range;
        append_to_write_buffer(times, stamps);
        append_to_write_buffer(data, body);
        body = Series{};
        if (auto &ps = this->positions[key]; !ps.empty()) {
            order = write_order(stamped, n, ps);
            ps.clear();
        }
    }
    sort_by_time(data, times, std::move(order));
    return std::max(highest, this->break_ties(group, highest, now));
}

x::telem::Timestamp State::stamp_group(
    const types::ChannelKey key,
    const size_t group,
    const x::telem::Timestamp now
) {
    auto &data = this->writes[key];
    if (auto &body = this->unstamped[key]; body != nullptr && !body->empty()) {
        append_to_write_buffer(data, body);
        body = Series{};
    }
    this->positions[key].clear();
    auto &times = this->times[group];
    if ((times != nullptr && !times->empty()) || data == nullptr || data->empty())
        return x::telem::Timestamp(0);
    const auto n = data->size();
    auto &last_stamp = this->last_stamps[group];
    const auto start = std::max(now, last_stamp.next);
    const auto last = x::telem::Timestamp(
        start.nanoseconds() + static_cast<int64_t>(n) - 1
    );
    auto stamps = x::mem::make_local_shared<x::telem::Series>(x::telem::TIMESTAMP_T, n);
    stamps->write_linspace(start, last, n, true);
    stamps->alignment = data->alignment;
    stamps->time_range = data->time_range;
    last_stamp.next = last + 1;
    times = std::move(stamps);
    return last;
}

/// @brief clears buf for the next cycle, without changing the samples that a shallow
/// copy of it holds.
static void clear(Series &buf) {
    buf->detach_buffer();
    buf->time_range = x::telem::TimeRange();
    buf->alignment = x::telem::Alignment();
}

/// @brief adds a shallow copy of buf to out under key, when it holds samples, and
/// clears buf for the next cycle.
static void emit(x::telem::Frame &out, const types::ChannelKey key, Series &buf) {
    if (buf == nullptr || buf->empty()) return;
    out.emplace(key, buf->shallow_copy());
    clear(buf);
}

bool State::times_kept(const types::ChannelKey key, const Series &time) const {
    if (time->clock != key) return false;
    const auto lower = time->alignment.uint64();
    const auto upper = lower + time->size();
    for (const auto &[other, buf]: this->reads) {
        if (other == key || buf.series.empty()) continue;
        const auto &kept = buf.series.back().data;
        if (kept->clock != key) continue;
        const auto kept_lower = kept->alignment.uint64();
        if (lower <= kept_lower && kept_lower + kept->size() <= upper) return true;
    }
    return false;
}

void State::clear_reads(const x::telem::Timestamp now) {
    this->in_use.clear();
    this->most = 0;
    for (auto &[key, buf]: this->reads) {
        buf.added = 0;
        if (buf.series.empty()) continue;
        const auto clock = buf.series.back().data->clock;
        if (clock != key && !this->named.contains(clock)) this->in_use.insert(clock);
    }
    std::erase_if(this->reads, [this](const auto &read) {
        const auto &[key, buf] = read;
        return !buf.series.empty() && buf.series.back().data->clock == key &&
               !this->named.contains(key) && !this->in_use.contains(key);
    });
    for (auto &[key, buf]: this->reads) {
        auto &series = buf.series;
        if (series.empty()) continue;
        auto &last = series.back();
        if (last.data->clock == 0 && last.time == nullptr && last.arrival == nullptr &&
            !last.arrived.has_value())
            last.arrived = now;
        if (series.size() == 1) continue;
        size_t kept = 0;
        for (size_t i = 0; i < series.size(); i++) {
            if (i + 1 < series.size() && !this->times_kept(key, series[i].data))
                continue;
            if (kept != i) series[kept] = std::move(series[i]);
            kept++;
        }
        series.resize(kept);
    }
}

x::telem::Timestamp
State::flush_into(x::telem::Frame &out, const x::telem::Timestamp now) {
    this->clear_reads(now);
    return this->flush_writes(out, now);
}

x::telem::Timestamp
State::flush_writes(x::telem::Frame &out, const x::telem::Timestamp now) {
    this->stamp_named();
    const auto highest = this->stamp_indexes(now);
    for (const auto key: this->active_write_keys)
        if (const auto it = this->writes.find(key); it != this->writes.end())
            emit(out, key, it->second);
    for (size_t g = 0; g < this->groups.size(); g++) {
        auto &time = this->times[g];
        if (time == nullptr || time->empty()) continue;
        if (const auto clock = this->groups[g].clock; clock != 0) {
            emit(out, clock, time);
            continue;
        }
        out.emplace_time(this->declared[g], time->shallow_copy());
        clear(time);
    }
    this->active_write_keys.clear();
    return highest;
}

void State::join_series() {
    if (this->most < 2) return;
    for (auto &buf: this->reads | std::views::values) {
        const auto n = static_cast<size_t>(buf.added);
        if (n < 2) continue;
        const auto added = std::span(buf.series).last(n);
        const auto clock = added.front().data->clock;
        const auto type = added.front().data->data_type();
        if (clock == 0 || !std::ranges::all_of(added, [&](const Buffered &b) {
                return b.time != nullptr && b.data->data_type() == type &&
                       b.data->clock == clock && fit_of(*b.data, *b.time) == Fit::Exact;
            }))
            continue;
        Buffered joined;
        for (const auto &b: added) {
            append_to_write_buffer(joined.data, b.data);
            append_to_write_buffer(joined.time, b.time);
        }
        if (joined.data == nullptr) continue;
        joined.data->clock = joined.time->clock = clock;
        buf.series.resize(buf.series.size() - n);
        buf.series.push_back(std::move(joined));
        buf.ingested -= n - 1;
        buf.added = 1;
    }
}

void State::reset() {
    for (auto &buffer: this->reads | std::views::values) {
        buffer.series.clear();
        buffer.added = 0;
        buffer.truncated = false;
    }
    this->most = 0;
    this->truncations.clear();
    this->writes.clear();
    this->unstamped.clear();
    this->positions.clear();
    this->active_write_keys.clear();
    std::ranges::fill(this->times, Series{});
    std::ranges::fill(this->last_stamps, LastStamp{});
    this->reserved = x::telem::Timestamp(0);
}

}
