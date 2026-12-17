// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cstring>
#include <numeric>
#include <ranges>
#include <string>
#include <utility>

#include "x/cpp/telem/convert.h"

#include "arc/cpp/stl/channels/state.h"

namespace arc::stl::channels {

State::State(const std::vector<Digest> &digests) {
    for (const auto &digest: digests) {
        this->indexes[digest.key] = digest.index;
        this->data_types[digest.key] = digest.data_type;
        this->names[digest.key] = digest.name;
    }
}

std::string State::channel_text(const types::ChannelKey key) const {
    if (const auto it = this->names.find(key);
        it != this->names.end() && !it->second.empty())
        return "channel " + it->second + " (" + std::to_string(key) + ")";
    return "channel " + std::to_string(key);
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

void State::ingest(const x::telem::Frame &frame) {
    for (size_t i = 0; i < frame.size(); i++) {
        auto &[series, ingested] = this->reads[frame.channels->at(i)];
        series.emplace_back(std::move(frame.series->at(i)));
        ingested++;
    }
}

std::pair<x::telem::MultiSeries, bool> State::read_value(const types::ChannelKey key) {
    const auto it = this->reads.find(key);
    if (it == this->reads.end() || it->second.series.empty())
        return {x::telem::MultiSeries{}, false};
    x::telem::MultiSeries ms;
    for (const auto &s: it->second.series)
        ms.series.push_back(s->deep_copy());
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

types::ChannelKey State::index_of(const types::ChannelKey key) const {
    const auto it = this->indexes.find(key);
    if (it == this->indexes.end() || it->second == key) return 0;
    return it->second;
}

std::unordered_map<types::ChannelKey, Series> &
State::body_writes(const types::ChannelKey key) {
    if (const auto it = this->indexes.find(key);
        it != this->indexes.end() && it->second != 0)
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
    const auto idx = this->index_of(key);
    if (idx == 0) {
        // A flow into an index counts as a timestamp that the program wrote to it.
        this->append_write(this->body_writes(key), key, converted);
        return x::errors::NIL;
    }
    this->mark_position(key, idx);
    this->stamp_write(key, idx, converted, time, false);
    return x::errors::NIL;
}

void State::stamp_write(
    const types::ChannelKey key,
    const types::ChannelKey idx,
    const Series &data,
    const Series &time,
    const bool named
) {
    const size_t start = has_data(this->writes, key) ? this->writes[key]->size() : 0;
    this->append_write(this->writes, key, data);
    auto &stamps = this->writes[idx];
    const size_t have = stamps == nullptr ? 0 : stamps->size();
    const size_t n = time == nullptr ? 0 : time->size();
    const size_t shared = std::min(have > start ? have - start : 0, n);
    if (shared == 0) {
        this->append_write(this->writes, idx, time);
        return;
    }
    const auto incoming = time->values<int64_t>();
    for (size_t i = 0; i < shared; i++) {
        const auto pos = static_cast<int>(start + i);
        if (named || incoming[i] > stamps->at<int64_t>(pos))
            stamps->set(pos, x::telem::Timestamp(incoming[i]));
    }
    if (shared == n) return;
    auto rest = x::mem::make_local_shared<x::telem::Series>(
        time->data_type(),
        n - shared
    );
    rest->write(incoming.data() + shared, n - shared);
    rest->alignment = time->alignment;
    rest->time_range = time->time_range;
    this->append_write(this->writes, idx, rest);
}

void State::mark_position(const types::ChannelKey key, const types::ChannelKey idx) {
    if (!has_data(this->unstamped, key)) return;
    const auto body = this->unstamped[key]->size();
    auto &ps = this->positions[key];
    if (!ps.empty() && ps.back().body == body) return;
    const size_t stamped = has_data(this->writes, idx) ? this->writes[idx]->size() : 0;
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
    std::vector<std::uint32_t> clocks;
    for (const auto &s: read.data.series)
        if (s.clock != 0 && std::ranges::find(clocks, s.clock) == clocks.end())
            clocks.push_back(s.clock);
    x::telem::MultiSeries time;
    for (const auto clock: clocks) {
        auto [t, time_ok] = this->read_value(clock);
        if (!time_ok) return read;
        for (auto &s: t.series)
            time.series.push_back(std::move(s));
    }
    read.time = std::move(time);
    read.ok = true;
    return read;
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

/// @brief moves each timestamp that does not exceed the one before it to 1ns after that
/// one.
/// @returns the last timestamp it moved, or zero when it moved none.
static x::telem::Timestamp break_ties(x::telem::Series &times) {
    auto last = x::telem::Timestamp(0);
    for (size_t i = 1; i < times.size(); i++) {
        const auto prev = times.at<int64_t>(static_cast<int>(i - 1));
        if (times.at<int64_t>(static_cast<int>(i)) > prev) continue;
        last = x::telem::Timestamp(prev + 1);
        times.set(static_cast<int>(i), last);
    }
    return last;
}

void State::stamp_named() {
    std::vector<types::ChannelKey> taken;
    // stamp_write can grow active_write_keys, so index by position.
    const auto count = this->active_write_keys.size();
    for (size_t k = 0; k < count; k++) {
        const auto key = this->active_write_keys[k];
        const auto idx = this->index_of(key);
        if (idx == 0 || !has_data(this->unstamped, idx)) continue;
        const auto named = this->unstamped[idx];
        auto &body = this->unstamped[key];
        if (body == nullptr || body->size() != named->size()) continue;
        this->positions[key].clear();
        // body still holds samples here, so stamp_write does not activate key again.
        this->stamp_write(key, idx, body, named, true);
        this->unstamped[key] = Series{};
        taken.push_back(idx);
    }
    for (size_t k = 0; k < count; k++) {
        const auto key = this->active_write_keys[k];
        if (this->index_of(key) != 0 || !has_data(this->unstamped, key)) continue;
        const auto named = std::exchange(this->unstamped[key], Series{});
        if (std::ranges::find(taken, key) != taken.end()) continue;
        auto &stamps = this->writes[key];
        if (stamps == nullptr || stamps->size() != named->size()) {
            this->append_write(this->writes, key, named);
            continue;
        }
        for (size_t i = 0; i < named->size(); i++) {
            const auto pos = static_cast<int>(i);
            stamps->set(pos, named->at<int64_t>(pos));
        }
    }
}

x::telem::Timestamp State::stamp_indexes(const x::telem::Timestamp now) {
    this->writers.clear();
    for (const auto key: this->active_write_keys)
        if (const auto idx = this->index_of(key); idx != 0) this->writers[idx]++;
    auto highest = x::telem::Timestamp(0);
    // A later iteration can grow active_write_keys, so index by position.
    const auto count = this->active_write_keys.size();
    for (size_t k = 0; k < count; k++) {
        const auto key = this->active_write_keys[k];
        const auto idx = this->index_of(key);
        if (idx == 0) continue;
        const auto last = this->writers[idx] == 1 ? this->stamp_alone(key, idx, now)
                                                  : this->stamp_group(key, idx, now);
        if (last > highest) highest = last;
    }
    for (const auto &[idx, n]: this->writers)
        if (n > 1) this->record_last_stamp(idx);
    return highest;
}

void State::record_last_stamp(const types::ChannelKey idx) {
    const auto it = this->writes.find(idx);
    if (it == this->writes.end() || it->second == nullptr) return;
    auto &last = this->last_stamps[idx];
    for (size_t i = 0; i < it->second->size(); i++)
        last = std::max(last, it->second->at<int64_t>(static_cast<int>(i)));
}

x::telem::Timestamp State::stamp_alone(
    const types::ChannelKey key,
    const types::ChannelKey idx,
    const x::telem::Timestamp now
) {
    auto &data = this->writes[key];
    auto &times = this->writes[idx];
    std::vector<size_t> order;
    auto highest = x::telem::Timestamp(0);
    if (auto &body = this->unstamped[key]; body != nullptr && !body->empty()) {
        if (times == nullptr || times->empty()) this->active_write_keys.push_back(idx);
        const size_t stamped = times == nullptr ? 0 : times->size();
        const auto n = body->size();
        highest = x::telem::Timestamp(
            std::max(now.nanoseconds(), this->last_stamps[idx] + 1)
        );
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
    if (times == nullptr || times->empty()) return highest;
    highest = std::max(highest, break_ties(*times));
    this->last_stamps[idx] = times->at<int64_t>(-1);
    return highest;
}

x::telem::Timestamp State::stamp_group(
    const types::ChannelKey key,
    const types::ChannelKey idx,
    const x::telem::Timestamp now
) {
    auto &data = this->writes[key];
    if (auto &body = this->unstamped[key]; body != nullptr && !body->empty()) {
        append_to_write_buffer(data, body);
        body = Series{};
    }
    this->positions[key].clear();
    if (has_data(this->writes, idx) || data == nullptr || data->empty())
        return x::telem::Timestamp(0);
    const auto n = data->size();
    const auto start = x::telem::Timestamp(
        std::max(now.nanoseconds(), this->last_stamps[idx] + 1)
    );
    const auto last = x::telem::Timestamp(
        start.nanoseconds() + static_cast<int64_t>(n) - 1
    );
    auto stamps = x::mem::make_local_shared<x::telem::Series>(x::telem::TIMESTAMP_T, n);
    stamps->write_linspace(start, last, n, true);
    stamps->alignment = data->alignment;
    stamps->time_range = data->time_range;
    this->writes[idx] = std::move(stamps);
    this->active_write_keys.push_back(idx);
    return last;
}

x::telem::Timestamp
State::flush_into(x::telem::Frame &out, const x::telem::Timestamp now) {
    for (auto &[series_vec, _]: this->reads | std::views::values) {
        if (series_vec.size() <= 1) continue;
        auto last = std::move(series_vec.back());
        series_vec.clear();
        series_vec.push_back(std::move(last));
    }
    this->stamp_named();
    const auto highest = this->stamp_indexes(now);
    for (const auto key: this->active_write_keys) {
        auto it = this->writes.find(key);
        if (it == this->writes.end() || it->second == nullptr || it->second->empty())
            continue;
        out.emplace(key, it->second->shallow_copy());
        it->second->detach_buffer();
        it->second->time_range = x::telem::TimeRange();
        it->second->alignment = x::telem::Alignment();
    }
    this->active_write_keys.clear();
    return highest;
}

void State::reset() {
    for (auto &[series, _]: this->reads | std::views::values)
        series.clear();
    this->writes.clear();
    this->unstamped.clear();
    this->positions.clear();
    this->active_write_keys.clear();
    this->last_stamps.clear();
}

}
