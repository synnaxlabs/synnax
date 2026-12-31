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
#include "x/cpp/unit/unit.h"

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

State::State(const std::vector<Digest> &digests, const std::vector<Group> &groups):
    groups(groups.size()) {
    for (const auto &digest: digests)
        this->digests[digest.key] = digest;
    for (size_t g = 0; g < groups.size(); g++)
        for (const auto key: groups[g])
            this->outputs[key].group = &this->groups[g];
}

std::string State::channel_text(const types::ChannelKey key) const {
    if (const auto it = this->digests.find(key);
        it != this->digests.end() && !it->second.name.empty())
        return "channel " + it->second.name + " (" + std::to_string(key) + ")";
    return "channel " + std::to_string(key);
}

x::errors::Error State::conversion_error(
    const types::ChannelKey key,
    const x::telem::Series &ser
) const {
    const auto it = this->digests.find(key);
    if (it == this->digests.end() || ser.data_type() == it->second.data_type)
        return x::errors::NIL;
    return x::telem::convert(ser, it->second.data_type).second;
}

std::pair<Series, x::errors::Error>
State::convert(const types::ChannelKey key, const Series &data) const {
    const auto it = this->digests.find(key);
    const auto dt = it == this->digests.end() ? x::telem::DataType()
                                              : it->second.data_type;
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

/// @brief the unit of samples whose unit a repair of the store lost.
constexpr std::uint16_t LOST_UNIT = 65535;

std::string Digest::unit_text(const std::uint16_t key) const {
    const auto it = this->units.find(key);
    return it == this->units.end() ? "" : it->second;
}

void Digest::use_unit(const std::uint16_t key) {
    const auto now = this->unit_text(this->unit);
    const auto next = this->unit_text(key);
    this->unit = key;
    if (now == next || now.empty() || next.empty() ||
        this->data_type == x::telem::FLOAT32_T || !x::unit::measures(this->data_type))
        return;
    this->data_type = x::telem::FLOAT64_T;
}

bool Digest::convert_unit(x::telem::Series &series) const {
    const auto from = series.unit_key;
    if (from == this->unit || from == LOST_UNIT ||
        !x::unit::measures(series.data_type()))
        return true;
    const auto to_text = this->unit_text(this->unit);
    if (to_text.empty()) return true;
    const auto it = this->units.find(from);
    // Another key that units does not have is a unit that the channel got later.
    if (it == this->units.end()) return from == 0;
    if (it->second.empty()) return true;
    if (it->second != to_text) {
        const auto *source = x::unit::find(it->second);
        const auto *target = x::unit::find(to_text);
        if (source == nullptr || target == nullptr) return false;
        const auto conversion = x::unit::Conversion::between(*source, *target);
        if (!conversion.has_value()) return false;
        series = conversion->series(series);
    }
    series.unit_key = this->unit;
    return true;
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
        const auto digest = this->digests.find(key);
        const auto digested = digest != this->digests.end();
        if (digested && !digest->second.convert_unit(frame.series->at(i))) {
            const auto from = frame.series->at(i).unit_key;
            if (buffer.mixed.insert(from).second)
                this->mixes.push_back({
                    .channel = this->channel_text(key),
                    .from = digest->second.unit_text(from),
                    .to = digest->second.unit_text(digest->second.unit),
                });
            continue;
        }
        if (!buffer.truncated && digested) {
            const auto &from = frame.series->at(i).data_type();
            if (x::telem::truncates(from, digest->second.data_type)) {
                buffer.truncated = true;
                this->truncations.push_back({
                    .channel = this->channel_text(key),
                    .from = from,
                    .to = digest->second.data_type,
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
        if (buffer.unread != nullptr) this->keep_unread(key, buffer);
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

void State::keep_unread(const types::ChannelKey key, Buffer &buf) {
    auto &unread = *buf.unread;
    unread.series.push_back(buf.series.back().data);
    unread.end = buf.ingested;
    const auto size = unread.series.back()->byte_size();
    unread.bytes += size;
    this->unread_bytes += size;
    if (unread.series.size() > MAX_UNREAD)
        this->skip_unread(key, unread, unread.series.size() - MAX_UNREAD);
    while (this->unread_bytes > MAX_UNREAD_BYTES) {
        const auto [most_key, most] = this->most_unread();
        if (most == nullptr) return;
        size_t n = 0;
        for (auto bytes = this->unread_bytes;
             n + 1 < most->series.size() && bytes > MAX_UNREAD_BYTES;
             n++)
            bytes -= most->series[n]->byte_size();
        this->skip_unread(most_key, *most, n);
    }
}

std::pair<types::ChannelKey, State::Unread *> State::most_unread() const {
    types::ChannelKey key = 0;
    Unread *most = nullptr;
    for (const auto k: this->unread_channels) {
        auto *unread = this->reads.at(k).unread.get();
        if (unread->series.size() < 2) continue;
        if (most == nullptr || unread->bytes > most->bytes) {
            key = k;
            most = unread;
        }
    }
    return {key, most};
}

void State::skip_unread(const types::ChannelKey key, Unread &unread, const size_t n) {
    this->drop_unread(unread, n);
    if (unread.overflowed) return;
    unread.overflowed = true;
    const auto digest = this->digests.find(key);
    this->skips.push_back({
        .key = key,
        .name = digest == this->digests.end() ? "" : digest->second.name,
        .unread = true,
    });
}

void State::drop_taken(Unread &unread) {
    auto next = unread.end;
    for (const auto &reader: unread.readers | std::views::values)
        next = std::min(next, reader.next);
    if (next > unread.first()) this->drop_unread(unread, next - unread.first());
}

void State::drop_unread(Unread &unread, const size_t n) {
    for (const auto &ser: std::span(unread.series).first(n)) {
        unread.bytes -= ser->byte_size();
        this->unread_bytes -= ser->byte_size();
    }
    unread.series.erase(
        unread.series.begin(),
        unread.series.begin() + static_cast<std::ptrdiff_t>(n)
    );
}

void State::clear_node(const std::string_view key) {
    std::erase_if(this->unread_channels, [&](const types::ChannelKey channel) {
        auto &buf = this->reads.at(channel);
        auto &unread = *buf.unread;
        const auto it = unread.readers.find(key);
        if (it == unread.readers.end()) return false;
        unread.readers.erase(it);
        this->drop_taken(unread);
        if (!unread.readers.empty()) return false;
        std::erase(this->given, buf.unread.get());
        buf.unread.reset();
        return true;
    });
}

/// @brief returns the samples of series as one series of dt. It shares the buffer of a
/// lone series of dt.
static std::pair<x::telem::Series, x::errors::Error>
joined(const std::span<const Series> series, const x::telem::DataType &dt) {
    if (series.size() == 1) return x::telem::convert(*series.front(), dt);
    std::vector<x::telem::Series> converted;
    converted.reserve(series.size());
    size_t cap = 0;
    for (const auto &ser: series) {
        auto [samples, err] = x::telem::convert(*ser, dt);
        if (err) return {x::telem::Series(dt, 0), err};
        cap += dt.is_variable() ? samples.byte_size() : samples.size();
        converted.push_back(std::move(samples));
    }
    x::telem::Series out(dt, cap);
    for (const auto &samples: converted)
        out.write(samples);
    return {std::move(out), x::errors::NIL};
}

std::pair<x::telem::Series, x::errors::Error>
State::read_new(const types::ChannelKey key, const x::telem::DataType &dt) {
    auto &buf = this->reads[key];
    if (buf.unread == nullptr) {
        buf.unread = std::make_unique<Unread>();
        buf.unread->end = buf.ingested;
        this->unread_channels.push_back(key);
    }
    auto &unread = *buf.unread;
    auto it = unread.readers.find(this->node);
    std::vector<Series> first;
    std::span<const Series> series;
    if (it == unread.readers.end()) {
        it = unread.readers.emplace(std::string(this->node), Reader{}).first;
        const auto n = std::min<size_t>(buf.added, buf.series.size());
        for (const auto &b: std::span(buf.series).last(n))
            first.push_back(b.data);
        series = first;
    } else if (it->second.run == this->runs) {
        if (!it->second.given.has_value())
            return {x::telem::Series(dt, 0), x::errors::NIL};
        return x::telem::convert(*it->second.given, dt);
    } else {
        const auto from = std::max(it->second.next, unread.first()) - unread.first();
        series = std::span<const Series>(unread.series).subspan(from);
    }
    auto &reader = it->second;
    auto [samples, err] = joined(series, dt);
    reader.run = this->runs;
    reader.next = buf.ingested;
    reader.given = samples.shallow_copy();
    this->given.push_back(&unread);
    this->drop_taken(unread);
    return {std::move(samples), err};
}

std::vector<Skip> State::take_skips() {
    return std::exchange(this->skips, {});
}

std::vector<Truncation> State::take_truncations() {
    return std::exchange(this->truncations, {});
}

std::vector<Mix> State::take_mixes() {
    return std::exchange(this->mixes, {});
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
    const auto clock = dest->empty() ? src->clock : dest->clock;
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
            dest = std::move(grown);
        }
        dest->write(*src);
    }
    dest->alignment = alignment;
    dest->clock = clock;
    if (dest->time_range == x::telem::TimeRange()) {
        dest->time_range = src->time_range;
    } else {
        if (src->time_range.start < dest->time_range.start)
            dest->time_range.start = src->time_range.start;
        if (src->time_range.end > dest->time_range.end)
            dest->time_range.end = src->time_range.end;
    }
}

/// @brief returns the count of samples in buf, which can be null.
static size_t size_of(const Series &buf) {
    return buf == nullptr ? 0 : buf->size();
}

State::Output &State::write_to(const types::ChannelKey key) {
    auto &out = this->outputs[key];
    if (out.written) return out;
    out.key = key;
    out.written = true;
    this->written.push_back(&out);
    if (out.group != nullptr) out.group->writers++;
    return out;
}

x::errors::Error State::write_value(
    const types::ChannelKey key,
    const Series &data,
    const Series &time
) {
    const auto [converted, err] = this->convert(key, data);
    if (err) return err;
    auto &out = this->write_to(key);
    if (out.group != nullptr) {
        out.mark_position();
        out.group->write(size_of(out.samples), time);
    }
    append_series(out.samples, converted);
    return x::errors::NIL;
}

void State::GroupState::write(const size_t start, const Series &time) {
    const size_t have = size_of(this->times), n = size_of(time);
    const size_t shared = std::min(have > start ? have - start : 0, n);
    if (shared == 0) {
        append_series(this->times, time);
        return;
    }
    const auto incoming = time->values<int64_t>();
    for (size_t i = 0; i < shared; i++) {
        const auto pos = static_cast<int>(start + i);
        if (incoming[i] > this->times->at<int64_t>(pos))
            this->times->set(pos, x::telem::Timestamp(incoming[i]));
    }
    if (shared == n) return;
    auto unshared = x::mem::make_local_shared<x::telem::Series>(
        time->data_type(),
        n - shared
    );
    unshared->write(incoming.data() + shared, n - shared);
    unshared->alignment = time->alignment;
    unshared->time_range = time->time_range;
    append_series(this->times, unshared);
}

void State::Output::mark_position() {
    const auto body = size_of(this->body);
    if (body == 0) return;
    if (!this->positions.empty() && this->positions.back().body == body) return;
    this->positions.push_back({.body = body, .stamped = size_of(this->group->times)});
}

std::vector<size_t> State::Output::write_order(const size_t stamped) const {
    if (this->positions.empty()) return {};
    const auto body = size_of(this->body);
    std::vector<size_t> order;
    order.reserve(stamped + body);
    size_t s = 0, b = 0;
    const auto take = [&](const Position &p) {
        for (; s < p.stamped; s++)
            order.push_back(s);
        for (; b < p.body; b++)
            order.push_back(stamped + b);
    };
    for (const auto &p: this->positions)
        take(p);
    take({.body = body, .stamped = stamped});
    return order;
}

void State::Output::take_body() {
    append_series(this->samples, this->body);
    this->body = Series{};
    this->positions.clear();
}

void State::write_value(const types::ChannelKey key, const Series &data) {
    const auto [converted, err] = this->convert(key, data);
    if (err) {
        if (!this->write_err) this->write_err = err;
        return;
    }
    append_series(this->write_to(key).body_writes(), converted);
}

x::errors::Error State::take_write_error() {
    return std::exchange(this->write_err, x::errors::NIL);
}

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
    append_series(
        dest,
        x::mem::make_local_shared<x::telem::Series>(
            tail(src, end - src.alignment.uint64())
        )
    );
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
    GroupState &group,
    const x::telem::Timestamp made,
    const x::telem::Timestamp now
) {
    auto moved = x::telem::Timestamp(0);
    const auto &times = group.times;
    if (times == nullptr) return moved;
    auto &last = group.last;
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
    auto highest = x::telem::Timestamp(0);
    for (auto &group: this->groups)
        if (group.writers > 1)
            highest = std::max(highest, this->break_ties(group, NO_STAMP, now));
    for (auto *out: this->written) {
        if (out->group == nullptr) continue;
        highest = std::max(
            highest,
            out->group->writers == 1 ? this->stamp_alone(*out, now)
                                     : stamp_shared(*out, now)
        );
    }
    return highest;
}

x::telem::Timestamp State::stamp_alone(Output &out, const x::telem::Timestamp now) {
    auto &group = *out.group;
    std::vector<size_t> order;
    auto highest = NO_STAMP;
    if (const auto n = size_of(out.body); n > 0) {
        order = out.write_order(size_of(group.times));
        highest = std::max(now, group.last.next);
        auto stamps = x::mem::make_local_shared<x::telem::Series>(
            x::telem::TIMESTAMP_T,
            n
        );
        for (size_t i = 0; i < n; i++)
            stamps->write(highest);
        stamps->alignment = out.body->alignment;
        stamps->time_range = out.body->time_range;
        append_series(group.times, stamps);
        out.take_body();
    }
    sort_by_time(out.samples, group.times, std::move(order));
    return std::max(highest, this->break_ties(group, highest, now));
}

x::telem::Timestamp State::stamp_shared(Output &out, const x::telem::Timestamp now) {
    out.take_body();
    auto &group = *out.group;
    const auto n = size_of(out.samples);
    if (size_of(group.times) > 0 || n == 0) return x::telem::Timestamp(0);
    const auto start = std::max(now, group.last.next);
    const auto last = start + static_cast<int64_t>(n) - 1;
    group.times = x::mem::make_local_shared<x::telem::Series>(x::telem::TIMESTAMP_T, n);
    group.times->write_linspace(start, last, n, true);
    group.times->alignment = out.samples->alignment;
    group.times->time_range = out.samples->time_range;
    group.last.next = last + 1;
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
    for (auto *unread: this->given)
        for (auto &reader: unread->readers | std::views::values)
            reader.given.reset();
    this->given.clear();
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
    const auto digest = this->digests.find(key);
    const auto digested = digest != this->digests.end();
    if ((start < n || skipped) && !digested) {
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
        this->skips.push_back({.key = key, .name = digest->second.name});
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
    if (start == n && newest.data->clock != 0 && newest.time == nullptr && digested)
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
    for (auto *output: this->written) {
        emit(out, output->key, output->samples);
        output->written = false;
    }
    this->written.clear();
    for (size_t g = 0; g < this->groups.size(); g++) {
        auto &group = this->groups[g];
        group.writers = 0;
        if (size_of(group.times) == 0) continue;
        out.emplace_time(static_cast<std::uint32_t>(g), group.times->shallow_copy());
        clear(group.times);
    }
    return highest;
}

void State::reset() {
    for (auto &buffer: this->reads | std::views::values) {
        buffer.series.clear();
        buffer.unread.reset();
        buffer.added = 0;
        buffer.waits = 0;
        buffer.ready = 0;
        buffer.wait_bytes = 0;
        buffer.truncated = false;
        buffer.skipped = false;
        buffer.mixed.clear();
    }
    this->clocks.clear();
    this->waiting.clear();
    this->late.clear();
    this->wait_bytes = 0;
    this->given.clear();
    this->unread_bytes = 0;
    this->unread_channels.clear();
    this->brought = false;
    this->skips.clear();
    this->most = 0;
    this->truncations.clear();
    this->mixes.clear();
    for (auto &out: this->outputs | std::views::values)
        out = Output{.key = out.key, .group = out.group};
    this->written.clear();
    std::ranges::fill(this->groups, GroupState{});
    this->reserved = x::telem::Timestamp(0);
}

}
