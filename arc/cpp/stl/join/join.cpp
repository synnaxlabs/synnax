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
#include <limits>
#include <string>

#include "arc/cpp/stl/join/join.h"

namespace arc::stl::join {
namespace {
constexpr std::int64_t SPAN_MAX = std::numeric_limits<std::int64_t>::max();
constexpr std::int64_t STAMP_MAX = std::numeric_limits<std::int64_t>::max();
constexpr size_t PREFIX = sizeof(std::uint32_t);

/// @brief returns 3 times span, or SPAN_MAX when that overflows.
std::int64_t thrice(const std::int64_t span) {
    if (span > SPAN_MAX / 3) return SPAN_MAX;
    return 3 * span;
}

/// @brief returns a plus b, or SPAN_MAX when that overflows.
std::int64_t sum(const std::int64_t a, const std::int64_t b) {
    if (a > SPAN_MAX - b) return SPAN_MAX;
    return a + b;
}

/// @brief reports whether at least 3 in 4 of sorted lie within a factor of 2 of their
/// median, given as twice the median.
bool steady(const std::int64_t *sorted, const size_t n, const std::int64_t twice) {
    size_t near = 0;
    for (size_t k = 0; k < n; k++) {
        const auto span = sorted[k];
        if (span <= twice && (span > SPAN_MAX / 4 || twice <= 4 * span)) near++;
    }
    return 4 * near >= 3 * n;
}

/// @brief returns the span from from to to, which does not lie before it, or SPAN_MAX
/// when that overflows.
std::int64_t between(const std::int64_t from, const std::int64_t to) {
    const auto span = static_cast<std::uint64_t>(to) - static_cast<std::uint64_t>(from);
    if (span <= static_cast<std::uint64_t>(SPAN_MAX))
        return static_cast<std::int64_t>(span);
    return SPAN_MAX;
}

/// @brief returns the end of a time range whose last stamp is stamp.
std::int64_t after(const std::int64_t stamp) {
    if (stamp == STAMP_MAX) return stamp;
    return stamp + 1;
}

/// @brief returns the size of the variable-density sample at the start of b, with its
/// length prefix, or 0 when b holds no whole sample.
size_t variable_sample(const std::byte *b, const size_t size) {
    if (size < PREFIX) return 0;
    std::uint32_t len = 0;
    std::memcpy(&len, b, PREFIX);
    if (len > size - PREFIX) return 0;
    return PREFIX + len;
}

/// @brief returns how many stamps of ts, from the first, each follow the one before
/// them. When added is true, the first stamp must also follow last.
size_t ordered(
    const std::int64_t *ts,
    const size_t n,
    const std::int64_t last,
    const bool added
) {
    if (n == 0 || (added && ts[0] <= last)) return 0;
    for (size_t k = 1; k < n; k++)
        if (ts[k] <= ts[k - 1]) return k;
    return n;
}

/// @brief returns the smallest d in [0, n) for which f(d) is true, or n, given that f
/// is false and then true over [0, n).
template<typename F>
size_t search(const size_t n, F f) {
    size_t lo = 0;
    size_t hi = n;
    while (lo < hi) {
        const size_t mid = lo + (hi - lo) / 2;
        if (!f(mid))
            lo = mid + 1;
        else
            hi = mid;
    }
    return lo;
}

/// @brief returns how many alignments of a, from the first, follow it one by one,
/// given that the first from of them do.
size_t contiguous(const std::uint64_t *a, const size_t n, const size_t from) {
    size_t d = from;
    while (d < n && a[d] == a[0] + d)
        d++;
    return d;
}

x::errors::Error invalid(const std::string &msg) {
    return x::errors::Error(x::errors::VALIDATION, msg);
}
}

void Intervals::add(const std::int64_t span) {
    this->ring[this->next] = span;
    this->next = (this->next + 1) % LAST_INTERVALS;
    this->n = std::min(this->n + 1, LAST_INTERVALS);
    this->fresh = false;
}

std::int64_t Intervals::limit() {
    this->update();
    return this->limit_span;
}

std::int64_t Intervals::within() {
    this->update();
    return this->within_span;
}

void Intervals::update() {
    if (this->fresh) return;
    this->fresh = true;
    const auto n = this->n;
    if (n == 0) {
        this->limit_span = 0;
        this->within_span = 0;
        return;
    }
    std::array<std::int64_t, LAST_INTERVALS> sorted{};
    std::copy_n(this->ring.begin(), n, sorted.begin());
    std::sort(sorted.begin(), sorted.begin() + static_cast<std::ptrdiff_t>(n));
    // The median is the mean of the two middle intervals, which are one for an odd
    // count.
    const auto lo = sorted[(n - 1) / 2];
    const auto hi = sorted[n / 2];
    this->within_span = sum(thrice(lo), thrice(hi - lo) / 2);
    this->limit_span = 0;
    if (steady(sorted.data(), n, sum(lo, hi))) this->limit_span = this->within_span;
}

void Join::Cadence::arrive(const std::int64_t at) {
    if (!this->framed)
        this->started = at;
    else if (at != this->arrived)
        this->gaps.add(at - this->arrived);
    this->arrived = at;
    this->framed = true;
}

Join::Join(std::vector<In> inputs, const size_t primary, x::telem::NowFunc now):
    inputs(std::move(inputs)), primary(primary), now(std::move(now)) {}

std::pair<std::unique_ptr<Join>, x::errors::Error> Join::create(Config cfg) {
    if (cfg.inputs.empty()) return {nullptr, invalid("join needs at least one input")};
    if (cfg.primary >= cfg.inputs.size())
        return {
            nullptr,
            invalid(
                "primary input " + std::to_string(cfg.primary) + " is not one of the " +
                std::to_string(cfg.inputs.size()) + " inputs"
            )
        };
    if (!cfg.now) return {nullptr, invalid("a join needs now")};
    std::vector<In> inputs(cfg.inputs.size());
    for (size_t i = 0; i < cfg.inputs.size(); i++) {
        const auto &in = cfg.inputs[i];
        if (!in.data_type.is_variable() && in.data_type.density() == 0)
            return {
                nullptr,
                invalid(
                    "input " + std::to_string(i) + " has data type \"" +
                    in.data_type.name() + "\", which has no known density"
                )
            };
        if (in.arrival_timed && i == cfg.primary)
            return {
                nullptr,
                invalid(
                    "primary input " + std::to_string(i) + " cannot pair by arrival"
                )
            };
        auto &j = inputs[i];
        j.data_type = in.data_type;
        j.density = in.data_type.is_variable() ? 0 : in.data_type.density();
        j.arrival_timed = in.arrival_timed;
        j.held.resize(j.density);
    }
    return {
        std::unique_ptr<Join>(new Join(std::move(inputs), cfg.primary, cfg.now)),
        x::errors::NIL
    };
}

bool Join::pushed(const size_t i) const {
    return i < this->inputs.size() && this->inputs[i].pushed;
}

x::errors::Error
Join::load(const size_t i, const x::telem::Series &data, const x::telem::Series &t) {
    if (auto err = this->validate(i, data, t)) return err;
    auto &in = this->inputs[i];
    if (in.arrival_timed)
        return invalid(
            "input " + std::to_string(i) + " is arrival-timed, so it loads no samples"
        );
    if (in.pushed)
        return invalid("input " + std::to_string(i) + " loads after its first push");
    if (auto err = this->add(i, data, t, false)) return err;
    if (in.added) {
        in.loaded_to = in.last;
        in.loaded = true;
    }
    return x::errors::NIL;
}

x::errors::Error
Join::push(const size_t i, const x::telem::Series &data, const x::telem::Series &t) {
    if (auto err = this->validate(i, data, t)) return err;
    auto &in = this->inputs[i];
    if (in.arrival_timed) {
        if (!data.empty()) {
            in.set_newest(data);
            in.full = true;
            in.frames.arrive(this->now().nanoseconds());
        }
        return x::errors::NIL;
    }
    if (auto err = this->add(i, data, t, true)) return err;
    if (!t.empty()) {
        in.pushed = true;
        in.frames.arrive(this->now().nanoseconds());
    }
    return x::errors::NIL;
}

x::errors::Error Join::add(
    const size_t i,
    const x::telem::Series &data,
    const x::telem::Series &t,
    const bool skip
) {
    auto &in = this->inputs[i];
    const auto *ts = reinterpret_cast<const std::int64_t *>(t.data());
    const size_t count = t.size();
    const auto *bytes = data.data();
    const size_t n_bytes = data.byte_size();
    const auto stamps_size = in.stamps.size();
    const auto alignments_size = in.alignments.size();
    const auto offsets_size = in.offsets.size();
    const auto data_size = in.data.size();
    auto last = in.last;
    auto added = in.added;
    const auto alignment = t.alignment.uint64();
    // pos is the byte of data where sample k starts, and kept the byte where the run
    // that follows the last skip starts, which add appends at the next skip or at the
    // end.
    size_t pos = 0;
    size_t kept = 0;
    size_t first = 0;
    if (in.density > 0) {
        first = ordered(ts, count, last, added);
        pos = first * in.density;
        kept = pos;
        in.stamps.insert(in.stamps.end(), ts, ts + first);
        in.data.insert(in.data.end(), bytes, bytes + pos);
        if (i == this->primary)
            for (size_t k = 0; k < first; k++)
                in.alignments.push_back(alignment + k);
        if (first > 0) {
            last = ts[first - 1];
            added = true;
        }
    }
    for (size_t k = first; k < count; k++) {
        size_t next = pos + in.density;
        if (in.density == 0) next = pos + variable_sample(bytes + pos, n_bytes - pos);
        const auto stamp = ts[k];
        if (added && stamp <= last) {
            if (!skip) {
                in.stamps.resize(stamps_size);
                in.alignments.resize(alignments_size);
                in.offsets.resize(offsets_size);
                in.data.resize(data_size);
                return invalid(
                    "stamp " + std::to_string(stamp) + " of input " +
                    std::to_string(i) + " does not follow " + std::to_string(last)
                );
            }
            in.data.insert(in.data.end(), bytes + kept, bytes + pos);
            pos = next;
            kept = next;
            continue;
        }
        last = stamp;
        added = true;
        in.stamps.push_back(stamp);
        if (in.density == 0) in.offsets.push_back(in.data.size() + pos - kept);
        if (i == this->primary) in.alignments.push_back(alignment + k);
        pos = next;
    }
    in.data.insert(in.data.end(), bytes + kept, bytes + pos);
    in.last = last;
    in.added = added;
    return x::errors::NIL;
}

void Join::In::set_newest(const x::telem::Series &data) {
    const auto *b = data.data();
    const auto size = data.byte_size();
    if (this->density > 0) {
        this->held.assign(b + size - this->density, b + size);
        return;
    }
    size_t from = 0;
    size_t n = 0;
    for (size_t pos = 0;;) {
        const auto k = variable_sample(b + pos, size - pos);
        if (k == 0) break;
        from = pos;
        n = k;
        pos += k;
    }
    this->held.assign(b + from, b + from + n);
}

void Join::In::hold(const size_t k) {
    if (this->density == 0) {
        this->held.assign(
            this->data.begin() + static_cast<std::ptrdiff_t>(this->start(k)),
            this->data.begin() + static_cast<std::ptrdiff_t>(this->start(k + 1))
        );
        return;
    }
    std::memcpy(
        this->held.data(),
        this->data.data() + k * this->density,
        this->density
    );
}

size_t Join::In::start(const size_t k) const {
    if (k == this->offsets.size()) return this->data.size();
    return this->offsets[k];
}

x::errors::Error Join::validate(
    const size_t i,
    const x::telem::Series &data,
    const x::telem::Series &t
) const {
    if (i >= this->inputs.size())
        return invalid("input " + std::to_string(i) + " does not exist");
    const auto &in = this->inputs[i];
    if (data.data_type() != in.data_type)
        return invalid(
            "input " + std::to_string(i) + " has data type " + in.data_type.name() +
            ", not " + data.data_type().name()
        );
    if (in.arrival_timed) return x::errors::NIL;
    if (t.data_type() != x::telem::TIMESTAMP_T)
        return invalid(
            "stamps of input " + std::to_string(i) + " have data type " +
            t.data_type().name() + ", not timestamp"
        );
    if (data.size() != t.size())
        return invalid(
            "input " + std::to_string(i) + " has " + std::to_string(data.size()) +
            " samples and " + std::to_string(t.size()) + " stamps"
        );
    if (i == this->primary && t.alignment_multiple > 1)
        return invalid(
            "primary input " + std::to_string(i) + " steps its alignment by " +
            std::to_string(t.alignment_multiple) + ", not 1"
        );
    return x::errors::NIL;
}

void Join::next(const std::int64_t until, Output &out) {
    auto &p = this->inputs[this->primary];
    while (p.first < p.stamps.size() && p.stamps[p.first] <= until) {
        if (const auto n = this->stretch(until); n > 0)
            this->emit_stretch(n, out);
        else
            this->next_stamp(out);
    }
    // No later primary stamp comes at or before until, so the other inputs pass it
    // too, which bounds their buffers across a gap of the primary.
    if (p.first < p.stamps.size()) this->pass(until);
    for (size_t i = 0; i < this->inputs.size(); i++) {
        auto &in = this->inputs[i];
        if (i != this->primary) in.bound();
        in.compact();
    }
    auto &frames = p.frames;
    out.settled = frames.gaps.size() > 0 &&
                  frames.arrived - frames.started >= frames.gaps.within();
}

void Join::next_stamp(Output &out) {
    auto &p = this->inputs[this->primary];
    const auto stamp = p.stamps[p.first];
    this->pass(stamp);
    p.hold(p.first);
    if (!p.loaded || stamp > p.loaded_to) {
        if (this->all_valid(stamp))
            this->emit(p.first, out);
        else {
            out.dropped++;
            this->add_stale(stamp, out);
            this->joined = false;
        }
    }
    p.first++;
}

size_t Join::stretch(const std::int64_t until) {
    auto &p = this->inputs[this->primary];
    const auto k = p.first;
    if (p.loaded && p.stamps[k] <= p.loaded_to) return 0;
    for (const auto &in: this->inputs)
        if (in.density == 0 || in.arrival_timed) return 0;
    const auto *stamps = p.stamps.data() + k;
    const auto count = p.stamps.size() - k;
    auto n = search(count, [&](const size_t d) { return stamps[d] > until; });
    for (size_t i = 0; i < this->inputs.size(); i++) {
        auto &in = this->inputs[i];
        if (i == this->primary || this->shares(in, stamps[0])) continue;
        // A held sample that is not valid for the stamp, as one that bound stepped to
        // after it, leaves the stamp to a join of its own.
        if (!this->judge(in, stamps[0]).first) return 0;
        if (in.first < in.stamps.size()) {
            const auto next = in.stamps[in.first];
            n = search(n, [&](const size_t d) { return stamps[d] >= next; });
        }
        // From a stamp it is valid for, a held sample stays valid up to some stamp,
        // and is not valid after it.
        n = search(n, [&](const size_t d) {
            return !this->judge(in, stamps[d]).first;
        });
    }
    // The alignments and each input on the primary's clock bound the stretch by linear
    // scans. They scan a window that doubles until one of them ends in it, so that a
    // short stretch never pays for a scan to until.
    for (size_t from = 0, to = std::min<size_t>(n, 64);;
         from = to, to = std::min(2 * to, n)) {
        auto m = contiguous(p.alignments.data() + k, to, from);
        for (size_t i = 0; i < this->inputs.size(); i++) {
            const auto &in = this->inputs[i];
            if (i != this->primary && this->shares(in, stamps[0]))
                m = this->shared_for(in, stamps, m, from);
        }
        if (m < to || to == n) return m;
    }
}

bool Join::shares(const In &in, const std::int64_t stamp) const {
    return in.first < in.stamps.size() && in.stamps[in.first] == stamp;
}

size_t Join::shared_for(
    const In &in,
    const std::int64_t *stamps,
    const size_t n,
    const size_t from
) const {
    // The join judges an input's last sample by arrival.
    auto end = in.stamps.size();
    if (in.frames.framed && end > 0) end--;
    const auto len = end > in.first ? end - in.first : 0;
    const auto *next = in.stamps.data() + in.first;
    size_t d = from;
    while (d < std::min(n, len) && next[d] == stamps[d])
        d++;
    return d;
}

void Join::emit_stretch(const size_t n, Output &out) {
    auto &p = this->inputs[this->primary];
    const auto k = p.first;
    const auto alignment = p.alignments[k];
    const auto stamp = p.stamps[k];
    if (!this->joined || alignment != this->last + 1 || out.count == 0)
        this->start_run(out, alignment, stamp);
    auto &run = out.runs[out.count - 1];
    for (size_t i = 0; i < this->inputs.size(); i++) {
        auto &in = this->inputs[i];
        auto &values = run.values[i];
        if (i == this->primary) {
            const auto *b = p.data.data() + k * p.density;
            values.insert(values.end(), b, b + n * p.density);
        } else if (this->shares(in, stamp)) {
            const auto *b = in.data.data() + in.first * in.density;
            values.insert(values.end(), b, b + n * in.density);
            in.skip(n);
        } else
            for (size_t r = 0; r < n; r++)
                values.insert(values.end(), in.held.begin(), in.held.end());
    }
    const auto *from = p.stamps.data() + k;
    run.stamps.insert(run.stamps.end(), from, from + n);
    run.time_range.end = x::telem::Timestamp(after(p.stamps[k + n - 1]));
    p.hold(k + n - 1);
    p.first += n;
    this->last = alignment + n - 1;
    this->joined = true;
}

void Join::pass(const std::int64_t stamp) {
    for (size_t i = 0; i < this->inputs.size(); i++) {
        if (i == this->primary) continue;
        auto &in = this->inputs[i];
        while (in.first < in.stamps.size() && in.stamps[in.first] <= stamp)
            in.step();
    }
}

void Join::In::step() {
    const auto next = this->stamps[this->first];
    if (this->full) this->intervals.add(between(this->held_stamp, next));
    this->hold(this->first);
    this->held_stamp = next;
    this->full = true;
    this->first++;
}

void Join::In::skip(const size_t n) {
    const auto last = this->first + n - 1;
    const auto from = last + 1 >= LAST_INTERVALS ? last + 1 - LAST_INTERVALS : 0;
    for (auto k = std::max(this->first, from); k <= last; k++) {
        if (k > this->first)
            this->intervals.add(between(this->stamps[k - 1], this->stamps[k]));
        else if (this->full)
            this->intervals.add(between(this->held_stamp, this->stamps[k]));
    }
    this->hold(last);
    this->held_stamp = this->stamps[last];
    this->full = true;
    this->first = last + 1;
}

void Join::In::bound() {
    while (this->stamps.size() - this->first > MOST ||
           (this->density == 0 &&
            this->data.size() - this->start(this->first) > MOST_BYTES))
        this->step();
}

bool Join::all_valid(const std::int64_t stamp) {
    for (size_t i = 0; i < this->inputs.size(); i++) {
        if (i == this->primary) continue;
        if (!this->judge(this->inputs[i], stamp).first) return false;
    }
    return true;
}

void Join::add_stale(const std::int64_t stamp, Output &out) {
    for (size_t i = 0; i < this->inputs.size(); i++) {
        if (i == this->primary) continue;
        const auto [valid, limit] = this->judge(this->inputs[i], stamp);
        if (valid || std::ranges::any_of(out.stale, [i](const Stale &s) {
                return s.input == i;
            }))
            continue;
        out.stale.push_back({.input = i, .limit = x::telem::TimeSpan(limit)});
    }
}

std::pair<bool, std::int64_t> Join::judge(In &in, const std::int64_t stamp) {
    if (in.arrival_timed) {
        if (!in.full) return {false, 0};
        const auto window = this->window(in, 0);
        return {this->arrived_within(in, window), window};
    }
    // A sample that bound stepped to can lie after stamp.
    if (!in.full || stamp < in.held_stamp) return {false, 0};
    const bool by_arrival = in.frames.framed && in.first == in.stamps.size();
    // A sample held at stamp is valid for any hold limit, so the limit is not
    // computed.
    if (stamp == in.held_stamp && !by_arrival) return {true, 0};
    const auto limit = in.intervals.limit();
    if (limit == 0 && in.intervals.size() > 0)
        // The input has no steady rate, so it holds with no limit.
        return {true, 0};
    if (by_arrival) {
        const auto window = this->window(in, limit);
        return {this->arrived_within(in, window), window};
    }
    if (limit == 0) return {true, 0};
    return {between(in.held_stamp, stamp) <= limit, limit};
}

std::int64_t Join::window(In &in, const std::int64_t limit) {
    auto *gaps = &in.frames.gaps;
    if (gaps->size() == 0) gaps = &this->inputs[this->primary].frames.gaps;
    return std::max(limit, gaps->within());
}

bool Join::arrived_within(const In &in, const std::int64_t window) const {
    const auto arrived = this->inputs[this->primary].frames.arrived - in.frames.arrived;
    return window == 0 || arrived <= window;
}

void Join::emit(const size_t k, Output &out) {
    const auto &p = this->inputs[this->primary];
    const auto alignment = p.alignments[k];
    const auto stamp = p.stamps[k];
    if (!this->joined || alignment != this->last + 1 || out.count == 0)
        this->start_run(out, alignment, stamp);
    auto &run = out.runs[out.count - 1];
    for (size_t i = 0; i < this->inputs.size(); i++) {
        const auto &held = this->inputs[i].held;
        run.values[i].insert(run.values[i].end(), held.begin(), held.end());
    }
    run.stamps.push_back(stamp);
    run.time_range.end = x::telem::Timestamp(after(stamp));
    this->last = alignment;
    this->joined = true;
}

void Join::start_run(
    Output &out,
    const std::uint64_t alignment,
    const std::int64_t stamp
) const {
    if (out.count == out.runs.size()) out.runs.emplace_back();
    auto &run = out.runs[out.count++];
    run.values.resize(this->inputs.size());
    for (auto &values: run.values)
        values.clear();
    run.stamps.clear();
    run.alignment = x::telem::Alignment(alignment);
    run.time_range = x::telem::TimeRange(
        x::telem::Timestamp(stamp),
        x::telem::Timestamp(after(stamp))
    );
}

void Join::In::compact() {
    if (this->first == 0 || this->first * 2 < this->stamps.size()) return;
    const auto first = static_cast<std::ptrdiff_t>(this->first);
    this->stamps.erase(this->stamps.begin(), this->stamps.begin() + first);
    if (this->density == 0) {
        const auto from = this->start(this->first);
        this->data.erase(
            this->data.begin(),
            this->data.begin() + static_cast<std::ptrdiff_t>(from)
        );
        this->offsets.erase(this->offsets.begin(), this->offsets.begin() + first);
        for (auto &offset: this->offsets)
            offset -= from;
    } else
        this->data.erase(
            this->data.begin(),
            this->data.begin() +
                static_cast<std::ptrdiff_t>(this->first * this->density)
        );
    if (!this->alignments.empty())
        this->alignments.erase(
            this->alignments.begin(),
            this->alignments.begin() + first
        );
    this->first = 0;
}

}
