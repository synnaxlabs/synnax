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
    std::vector<types::ChannelKey> grouped;
    for (const auto &d: digests)
        if (outputs.contains(d.key) && !d.is_virtual) grouped.push_back(d.key);
    std::ranges::sort(grouped);
    std::vector<Group> groups;
    std::unordered_map<size_t, size_t> by_compiled;
    for (const auto key: grouped) {
        const auto c = merged.find(key);
        if (c == merged.end()) {
            groups.push_back({key});
            continue;
        }
        const auto [it, added] = by_compiled.try_emplace(c->second, groups.size());
        if (added) groups.emplace_back();
        groups[it->second].push_back(key);
    }
    return groups;
}

State::State(const std::vector<Digest> &digests, std::vector<Group> groups):
    groups(std::move(groups)),
    times(this->groups.size()),
    last_stamps(this->groups.size()),
    writers(this->groups.size()) {
    for (const auto &digest: digests) {
        this->data_types[digest.key] = digest.data_type;
        this->names[digest.key] = digest.name;
    }
    for (size_t g = 0; g < this->groups.size(); g++)
        for (const auto key: this->groups[g])
            this->group_of[key] = g;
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

/// @brief returns the time of the clock of the series at i, or null when the series has
/// no clock or frame holds no time for it. A channel that is its own clock times
/// itself.
static const x::telem::Series *
clock_time(const x::telem::Frame &frame, const size_t i) {
    const auto &ser = frame.series->at(i);
    if (ser.clock == 0) return nullptr;
    if (ser.clock == frame.channels->at(i)) return &ser;
    if (frame.times == nullptr) return nullptr;
    auto best = Fit::None;
    const x::telem::Series *time = nullptr;
    for (const auto &t: *frame.times) {
        if (t.group != x::telem::NO_GROUP) continue;
        if (const auto fit = fit_of(ser, t.series); fit > best) {
            best = fit;
            time = &t.series;
        }
    }
    return time;
}

void State::ingest(const x::telem::Frame &frame) {
    if (frame.has_times())
        for (const auto &t: *frame.times)
            if (t.group == x::telem::NO_GROUP && t.series.clock != 0)
                this->add_time(
                    t.series.clock,
                    x::mem::make_local_shared<x::telem::Series>(t.series.shallow_copy())
                );
    for (size_t i = 0; i < frame.size(); i++) {
        const auto key = frame.channels->at(i);
        auto &buffer = this->reads[key];
        const auto type = this->data_types.find(key);
        const auto digested = type != this->data_types.end();
        if (!buffer.truncated && digested) {
            const auto &from = frame.series->at(i).data_type();
            if (x::telem::truncates(from, type->second)) {
                buffer.truncated = true;
                this->truncations.push_back({
                    .channel = this->channel_text(key),
                    .from = from,
                    .to = type->second,
                });
            }
        }
        Buffered buffered;
        const auto *time = clock_time(frame, i);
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
        if (buffered.data->clock == key && key != 0) this->add_time(key, buffered.data);
        buffer.series.push_back(std::move(buffered));
        buffer.ingested++;
        if (digested) this->most = std::max(this->most, ++buffer.added + buffer.ready);
    }
    this->find_ready();
}

void State::add_time(const types::ChannelKey clock, Series time) {
    auto &held = this->clocks[clock];
    this->brought = this->brought || held.awaited.has_value();
    held.times.push_back(std::move(time));
}

void State::find_ready() {
    const auto count = [this](Buffer &buffer, const size_t n) {
        const auto before = buffer.ready;
        for (auto &b: std::span(buffer.series).first(n)) {
            if (b.time != nullptr) continue;
            b.time = this->held_time(*b.data);
            if (b.time != nullptr) buffer.ready++;
        }
        if (buffer.ready > before)
            this->most = std::max(this->most, buffer.added + buffer.ready);
    };
    if (this->brought)
        for (auto *buffer: this->waiting)
            count(*buffer, buffer->waits);
    for (auto *buffer: this->late)
        count(*buffer, 1);
}

std::vector<Skip> State::take_skips() {
    return std::exchange(this->skips, {});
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

void append_series(Series &dest, const Series &src) {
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
    return this->group_of.contains(key) ? this->unstamped : this->writes;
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
        this->append_write(this->writes, key, converted);
        return x::errors::NIL;
    }
    this->mark_position(key, group);
    this->stamp_write(key, group, converted, time);
    return x::errors::NIL;
}

void State::stamp_write(
    const types::ChannelKey key,
    const size_t group,
    const Series &data,
    const Series &time
) {
    const size_t start = has_data(this->writes, key) ? this->writes[key]->size() : 0;
    this->append_write(this->writes, key, data);
    auto &stamps = this->times[group];
    const size_t have = stamps == nullptr ? 0 : stamps->size();
    const size_t n = time == nullptr ? 0 : time->size();
    const size_t shared = std::min(have > start ? have - start : 0, n);
    if (shared == 0) {
        append_series(stamps, time);
        return;
    }
    const auto incoming = time->values<int64_t>();
    for (size_t i = 0; i < shared; i++) {
        const auto pos = static_cast<int>(start + i);
        if (incoming[i] > stamps->at<int64_t>(pos))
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
    append_series(stamps, unshared);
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
    append_series(buf, data);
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
    const auto it = this->reads.find(key);
    if (it == this->reads.end()) return read;
    const auto &buffer = it->second;
    const auto live = std::span(buffer.series).subspan(buffer.idle());
    read.first = buffer.ingested - live.size();
    read.data.series.reserve(live.size());
    read.writers.reserve(live.size());
    for (const auto &b: live) {
        read.data.series.push_back(b.data->deep_copy());
        read.writers.push_back(b.writer);
    }
    read.ok = !live.empty();
    return read;
}

const x::telem::Series *State::newest(const types::ChannelKey key) const {
    const auto it = this->reads.find(key);
    if (it == this->reads.end() || it->second.series.empty()) return nullptr;
    return it->second.series.back().data.get();
}

/// @brief returns the alignment after the last sample of ser.
static std::uint64_t end_of(const x::telem::Series &ser) {
    return ser.alignment.uint64() + ser.size();
}

/// @brief returns the one of times that holds ser, one with its alignments alone first,
/// or null for none.
static Series holder_of(const std::vector<Series> &times, const x::telem::Series &ser) {
    Series holder;
    for (const auto &time: times) {
        const auto fit = fit_of(ser, *time);
        if (fit == Fit::Exact) return time;
        if (fit == Fit::Contains && holder == nullptr) holder = time;
    }
    return holder;
}

/// @brief adds to dest the samples of src past its end. src starts at or before the end
/// of dest.
static void extend(Series &dest, const x::telem::Series &src) {
    const auto end = end_of(*dest);
    if (end_of(src) <= end) return;
    const auto clock = dest->clock;
    append_series(
        dest,
        x::mem::make_local_shared<x::telem::Series>(
            tail(src, end - src.alignment.uint64())
        )
    );
    // An append that grows the buffer makes a series with no clock.
    dest->clock = clock;
}

/// @brief adds time to joined, which holds times that do not touch, in the order of
/// their alignments.
static void join_time(std::vector<Series> &joined, const x::telem::Series &time) {
    auto at = std::ranges::upper_bound(
        joined,
        time.alignment.uint64(),
        {},
        [](const Series &held) { return held->alignment.uint64(); }
    );
    if (at != joined.begin() && end_of(**std::prev(at)) >= time.alignment.uint64())
        extend(*--at, time);
    else
        at = joined.insert(
            at,
            x::mem::make_local_shared<x::telem::Series>(time.deep_copy())
        );
    const auto next = std::next(at);
    auto touched = next;
    for (; touched != joined.end() && (*touched)->alignment.uint64() <= end_of(**at);
         ++touched)
        extend(*at, **touched);
    joined.erase(next, touched);
}

void State::fold(Clock &clock) {
    for (; clock.folded < clock.times.size(); clock.folded++) {
        // The stamp of an average stands for several alignments, so it never joins.
        const auto &time = *clock.times[clock.folded];
        if (!time.empty() && time.alignment_multiple <= 1)
            join_time(clock.joined, time);
    }
}

Series State::held_time(const x::telem::Series &ser) {
    const auto it = this->clocks.find(ser.clock);
    if (it == this->clocks.end()) return {};
    auto &clock = it->second;
    if (auto time = holder_of(clock.times, ser); time != nullptr) return time;
    if (clock.joined.empty() && clock.times.size() < 2) return {};
    fold(clock);
    return holder_of(clock.joined, ser);
}

bool State::use_times(
    const std::vector<x::telem::GroupTime> &times,
    const std::span<const std::size_t> by_clock,
    std::vector<std::size_t> &used
) const {
    used.clear();
    auto completes = false;
    for (const auto &[key, clock]: this->clocks) {
        const auto on_clock = std::ranges::equal_range(
            by_clock,
            key,
            {},
            [&times](const std::size_t i) { return times[i].series.clock; }
        );
        for (const auto i: on_clock) {
            used.push_back(i);
            completes = completes || (clock.awaited.has_value() &&
                                      end_of(times[i].series) >= clock.awaited->end);
        }
    }
    return completes;
}

State::Stamps State::find_stamps(Buffered &b, const ReserveStamps &reserve) {
    const auto &data = *b.data;
    if (data.clock != 0) {
        if (b.time == nullptr) b.time = this->held_time(data);
        if (b.time == nullptr) return {};
        return {
            .series = b.time.get(),
            .offset = data.alignment.uint64() - b.time->alignment.uint64(),
        };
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
    if (it == this->reads.end()) return std::nullopt;
    const auto at = it->second.idle() + i;
    if (at >= it->second.series.size()) return std::nullopt;
    auto &buffered = it->second.series[at];
    const auto &data = *buffered.data;
    const auto [series, offset, arrival] = this->find_stamps(buffered, reserve);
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

x::telem::Timestamp State::stamp_writes(const x::telem::Timestamp now) {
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
        append_series(times, stamps);
        append_series(data, body);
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
        append_series(data, body);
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

void State::clear_reads(const x::telem::Timestamp now) {
    this->most = 0;
    this->joins = false;
    this->waiting.clear();
    this->late.clear();
    for (auto &clock: this->clocks | std::views::values)
        clock.used = false;
    // Whether a clock can hold an awaited span that no series waits for.
    auto stale = this->brought;
    for (auto &[key, buf]: this->reads) {
        buf.added = 0;
        buf.ready = 0;
        if (buf.series.empty()) continue;
        auto &last = buf.series.back();
        if (last.data->clock != 0)
            this->clocks[last.data->clock].used = true;
        else if (
            last.time == nullptr && last.arrival == nullptr && !last.arrived.has_value()
        )
            last.arrived = now;
        if (buf.waits == buf.series.size() && !this->brought)
            this->waiting.push_back(&buf);
        else if (
            buf.waits > 0 || buf.series.size() > 1 ||
            (last.data->clock != 0 && last.time == nullptr)
        )
            stale = this->settle(key, buf) || stale;
    }
    if (stale) {
        for (auto &clock: this->clocks | std::views::values)
            clock.awaited.reset();
        for (const auto *buf: this->waiting)
            for (const auto &b: std::span(buf->series).first(buf->waits))
                this->await(*b.data);
    }
    this->brought = false;
    this->clear_times();
}

bool State::settle(const types::ChannelKey key, Buffer &buf) {
    const auto n = buf.series.size(), old = buf.waits;
    // The series from start on wait.
    auto start = n;
    auto skipped = false;
    for (auto i = n; i-- > 0;) {
        if (i < old && !this->brought && start == i + 1) {
            // No time came for the older series, so they all still wait.
            start = 0;
            break;
        }
        auto &b = buf.series[i];
        if (b.data->clock == 0 || b.time != nullptr) continue;
        b.time = this->held_time(*b.data);
        if (b.time != nullptr) continue;
        if (start == i + 1 && this->can_come(*b.data))
            start = i;
        else
            skipped = true;
    }
    if ((start < n || skipped) && !this->data_types.contains(key)) {
        start = n;
        skipped = false;
    }
    size_t bytes = 0;
    for (auto i = start; i + 1 < n; i++)
        bytes += buf.series[i].data->byte_size();
    this->wait_bytes = this->wait_bytes - buf.wait_bytes + bytes;
    for (; start + 1 < n &&
           (n - 1 - start > MAX_WAITS || this->wait_bytes > MAX_WAIT_BYTES);
         start++) {
        const auto size = buf.series[start].data->byte_size();
        bytes -= size;
        this->wait_bytes -= size;
        skipped = true;
    }
    buf.wait_bytes = bytes;
    buf.waits = n - start;
    if (skipped && !buf.skipped) {
        buf.skipped = true;
        const auto name = this->names.find(key);
        this->skips.push_back({
            .key = key,
            .name = name == this->names.end() ? std::string() : name->second,
        });
    }
    if (start < n) {
        this->waiting.push_back(&buf);
        for (auto i = std::max(start, old); i < n; i++)
            this->await(*buf.series[i].data);
    }
    const auto kept = std::min(start, n - 1);
    buf.series.erase(
        buf.series.begin(),
        buf.series.begin() + static_cast<std::ptrdiff_t>(kept)
    );
    const auto &newest = buf.series.back();
    if (start == n && newest.data->clock != 0 && newest.time == nullptr &&
        this->data_types.contains(key))
        this->late.push_back(&buf);
    return start > 0 && old > 0;
}

void State::await(const x::telem::Series &ser) {
    auto &awaited = this->clocks[ser.clock].awaited;
    if (!awaited.has_value()) awaited.emplace();
    awaited->first = std::min(awaited->first, ser.alignment.uint64());
    awaited->end = std::min(awaited->end, end_of(ser));
}

bool State::can_come(const x::telem::Series &ser) const {
    const auto it = this->clocks.find(ser.clock);
    return it == this->clocks.end() ||
           std::ranges::none_of(it->second.times, [&ser](const Series &time) {
               return end_of(*time) >= end_of(ser);
           });
}

void State::hold(const x::telem::Frame &frame) {
    this->ingest(frame);
    this->clear_times();
}

/// @brief reports whether time brings stamps past those of held, a time of the same
/// clock. A result, and a time that comes again, only repeat stamps.
static bool extends(const x::telem::Series &time, const x::telem::Series &held) {
    if (time.alignment.domain_index() != held.alignment.domain_index()) return true;
    const auto end = end_of(time), held_end = end_of(held);
    return end > held_end || (end == held_end && time.size() > held.size());
}

void State::clear_times() {
    std::erase_if(this->clocks, [](auto &held) {
        auto &clock = held.second;
        if (!clock.used && !clock.awaited.has_value()) return true;
        if (!clock.awaited.has_value()) {
            clock.joined.clear();
            clock.folded = 0;
        } else {
            fold(clock);
            const auto from = clock.awaited->first;
            std::erase_if(clock.joined, [from](const Series &time) {
                return end_of(*time) <= from;
            });
            // A trim copies what is left, so it waits until half can go.
            if (!clock.joined.empty()) {
                auto &first = clock.joined.front();
                const auto start = first->alignment.uint64();
                if (start < from && 2 * (from - start) >= first->size()) {
                    auto rest = tail(*first, from - start);
                    rest.alignment = x::telem::Alignment(from);
                    first = x::mem::make_local_shared<x::telem::Series>(
                        std::move(rest)
                    );
                }
            }
            clock.folded = 1;
        }
        if (clock.times.size() > 1) {
            auto held = clock.times.front();
            for (const auto &time: clock.times)
                if (extends(*time, *held)) held = time;
            clock.times.assign(1, std::move(held));
        }
        clock.folded = std::min(clock.folded, clock.times.size());
        return false;
    });
}

x::telem::Timestamp
State::flush_into(x::telem::Frame &out, const x::telem::Timestamp now) {
    this->clear_reads(now);
    return this->flush_writes(out, now);
}

x::telem::Timestamp
State::flush_writes(x::telem::Frame &out, const x::telem::Timestamp now) {
    const auto highest = this->stamp_writes(now);
    for (const auto key: this->active_write_keys)
        if (const auto it = this->writes.find(key); it != this->writes.end())
            emit(out, key, it->second);
    for (size_t g = 0; g < this->groups.size(); g++) {
        auto &time = this->times[g];
        if (time == nullptr || time->empty()) continue;
        out.emplace_time(static_cast<std::uint32_t>(g), time->shallow_copy());
        clear(time);
    }
    this->active_write_keys.clear();
    return highest;
}

void State::reset() {
    for (auto &buffer: this->reads | std::views::values) {
        buffer.series.clear();
        buffer.added = 0;
        buffer.waits = 0;
        buffer.ready = 0;
        buffer.wait_bytes = 0;
        buffer.truncated = false;
        buffer.skipped = false;
    }
    this->clocks.clear();
    this->waiting.clear();
    this->late.clear();
    this->wait_bytes = 0;
    this->brought = false;
    this->skips.clear();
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
