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
constexpr std::int64_t STAMP_MAX = std::numeric_limits<std::int64_t>::max();
constexpr size_t PREFIX = sizeof(std::uint32_t);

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
/// them. When added is true, the first stamp must also follow last, or repeat it when
/// repeats is true.
size_t ordered(
    const std::int64_t *ts,
    const size_t n,
    const std::int64_t last,
    const bool added,
    const bool repeats
) {
    if (n == 0 || (added && (ts[0] < last || (ts[0] == last && !repeats)))) return 0;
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

std::int64_t Join::after(const std::int64_t stamp) {
    if (stamp == STAMP_MAX) return stamp;
    return stamp + 1;
}

Join::Join(std::vector<In> inputs, const size_t primary):
    inputs(std::move(inputs)), primary(primary) {}

std::pair<std::unique_ptr<Join>, x::errors::Error> Join::create(Config cfg) {
    if (cfg.inputs.empty()) return {nullptr, invalid("join needs at least one input")};
    if (cfg.primary != AUTOMATIC && cfg.primary >= cfg.inputs.size())
        return {
            nullptr,
            invalid(
                "primary input " + std::to_string(cfg.primary) + " is not one of the " +
                std::to_string(cfg.inputs.size()) + " inputs"
            )
        };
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
        j.aligned = i == cfg.primary || cfg.primary == AUTOMATIC;
    }
    auto join = std::unique_ptr<Join>(new Join(std::move(inputs), cfg.primary));
    if (cfg.primary == AUTOMATIC)
        if (auto err = join->automate(cfg)) return {nullptr, err};
    return {std::move(join), x::errors::NIL};
}

x::errors::Error
Join::load(const size_t i, const x::telem::Series &data, const x::telem::Series &t) {
    if (auto err = this->validate(i, data, t)) return err;
    auto &in = this->inputs[i];
    if (in.arrival_timed)
        return invalid(
            "input " + std::to_string(i) + " is arrival-timed, so it loads no samples"
        );
    if (in.pushed) {
        if (i == this->primary)
            return invalid(
                "primary input " + std::to_string(i) + " loads after its first push"
            );
        this->load_before_push(i, data, t);
        return x::errors::NIL;
    }
    this->add(i, data, t, t.size(), true);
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
        }
        return x::errors::NIL;
    }
    if (this->automatic && in.loaded && !in.pushed && !t.empty())
        in.unload(*reinterpret_cast<const std::int64_t *>(t.data()));
    const auto from = in.stamps.size();
    this->add(i, data, t, t.size(), false);
    if (!in.pushed && in.stamps.size() > from) {
        in.pushed_from = in.stamps[from];
        in.pushed = true;
    }
    if (this->automatic && !t.empty()) {
        in.trim();
        this->automatic->inputs[i].arrive(this->automatic->now());
    }
    return x::errors::NIL;
}

void Join::load_before_push(
    const size_t i,
    const x::telem::Series &data,
    const x::telem::Series &t
) {
    auto &in = this->inputs[i];
    if (in.full && in.held_stamp >= in.pushed_from) return;
    const auto *ts = reinterpret_cast<const std::int64_t *>(t.data());
    size_t count = 0;
    while (count < t.size() && ts[count] < in.pushed_from)
        count++;
    if (count == 0) return;
    // The pushed samples wait aside while add appends the loaded ones.
    size_t at = in.first;
    while (in.stamps[at] < in.pushed_from)
        at++;
    const auto cut = in.density > 0 ? at * in.density : in.start(at);
    const auto last = in.last;
    const std::vector stamps(
        in.stamps.begin() + static_cast<std::ptrdiff_t>(at),
        in.stamps.end()
    );
    const std::vector bytes(
        in.data.begin() + static_cast<std::ptrdiff_t>(cut),
        in.data.end()
    );
    std::vector<std::uint64_t> alignments;
    std::vector<std::uint32_t> clocks;
    if (in.aligned) {
        const auto from = static_cast<std::ptrdiff_t>(at);
        alignments.assign(in.alignments.begin() + from, in.alignments.end());
        clocks.assign(in.clocks.begin() + from, in.clocks.end());
    }
    std::vector<size_t> offsets;
    if (in.density == 0)
        offsets.assign(
            in.offsets.begin() + static_cast<std::ptrdiff_t>(at),
            in.offsets.end()
        );
    in.truncate(at);
    this->add(i, data, t, count, true);
    if (in.added) {
        in.loaded_to = in.last;
        in.loaded = true;
    }
    const auto moved = in.data.size();
    in.stamps.insert(in.stamps.end(), stamps.begin(), stamps.end());
    in.data.insert(in.data.end(), bytes.begin(), bytes.end());
    in.alignments.insert(in.alignments.end(), alignments.begin(), alignments.end());
    in.clocks.insert(in.clocks.end(), clocks.begin(), clocks.end());
    for (const auto offset: offsets)
        in.offsets.push_back(offset - cut + moved);
    in.last = last;
    in.added = true;
}

void Join::add(
    const size_t i,
    const x::telem::Series &data,
    const x::telem::Series &t,
    const size_t count,
    const bool load
) {
    auto &in = this->inputs[i];
    const auto *ts = reinterpret_cast<const std::int64_t *>(t.data());
    const auto *bytes = data.data();
    const size_t n_bytes = data.byte_size();
    auto last = in.last;
    auto added = in.added;
    const auto alignment = t.alignment.uint64();
    const bool timed = this->automatic != nullptr;
    // pos is the byte of data where sample k starts, and kept the byte where the run
    // that follows the last skip starts, which add appends at the next skip or at the
    // end.
    size_t pos = 0;
    size_t kept = 0;
    size_t first = 0;
    if (in.density > 0) {
        first = ordered(ts, count, last, added, this->repeats(in, load, last));
        pos = first * in.density;
        kept = pos;
        in.stamps.insert(in.stamps.end(), ts, ts + first);
        in.data.insert(in.data.end(), bytes, bytes + pos);
        if (in.aligned) {
            const auto from = in.alignments.size();
            in.alignments.resize(from + first);
            for (size_t k = 0; k < first; k++)
                in.alignments[from + k] = alignment + k;
        }
        if (timed) in.clocks.insert(in.clocks.end(), first, t.clock);
        if (first > 0) {
            last = ts[first - 1];
            added = true;
        }
    }
    for (size_t k = first; k < count; k++) {
        size_t next = pos + in.density;
        if (in.density == 0) next = pos + variable_sample(bytes + pos, n_bytes - pos);
        const auto stamp = ts[k];
        if (added &&
            (stamp < last || (stamp == last && !this->repeats(in, load, last)))) {
            in.data.insert(in.data.end(), bytes + kept, bytes + pos);
            pos = next;
            kept = next;
            continue;
        }
        last = stamp;
        added = true;
        in.stamps.push_back(stamp);
        if (in.density == 0) in.offsets.push_back(in.data.size() + pos - kept);
        if (in.aligned) in.alignments.push_back(alignment + k);
        if (timed) in.clocks.push_back(t.clock);
        pos = next;
    }
    in.data.insert(in.data.end(), bytes + kept, bytes + pos);
    in.last = last;
    in.added = added;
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

void Join::In::truncate(const size_t at) {
    this->data.resize(this->density > 0 ? at * this->density : this->start(at));
    this->stamps.resize(at);
    if (this->density == 0) this->offsets.resize(at);
    if (this->aligned) {
        this->alignments.resize(at);
        this->clocks.resize(at);
    }
    this->added = this->full || at > this->first;
    if (this->added)
        this->last = at > this->first ? this->stamps.back() : this->held_stamp;
}

void Join::In::unload(const std::int64_t stamp) {
    auto at = this->first;
    while (at < this->stamps.size() && this->stamps[at] < stamp)
        at++;
    this->truncate(at);
    this->loaded_to = this->last;
    this->loaded = this->added;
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
    if (in.aligned && t.alignment_multiple > 1)
        return invalid(
            (i == this->primary ? "primary input " : "input ") + std::to_string(i) +
            " steps its alignment by " + std::to_string(t.alignment_multiple) +
            ", not 1"
        );
    return x::errors::NIL;
}

void Join::next(const std::int64_t until, Output &out) {
    if (this->automatic) {
        this->next_automatic(until, out);
        return;
    }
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
}

std::int64_t Join::excess() const {
    auto stamp = std::numeric_limits<std::int64_t>::min();
    for (const auto &in: this->inputs) {
        const auto n = search(in.stamps.size() - in.first, [&](const size_t d) {
            return !in.over(in.first + d);
        });
        if (n > 0) stamp = std::max(stamp, in.stamps[in.first + n - 1]);
    }
    return stamp;
}

void Join::next_stamp(Output &out) {
    auto &p = this->inputs[this->primary];
    const auto stamp = p.stamps[p.first];
    this->pass(stamp);
    p.hold(p.first);
    if (!p.loaded || stamp > p.loaded_to) {
        if (this->add_missing(stamp, out))
            this->joined = false;
        else
            this->emit(p.first, out);
    }
    p.first++;
}

size_t Join::stretch(const std::int64_t until) const {
    const auto &p = this->inputs[this->primary];
    const auto k = p.first;
    if (p.loaded && p.stamps[k] <= p.loaded_to) return 0;
    for (const auto &in: this->inputs)
        if (in.density == 0 || in.arrival_timed) return 0;
    const auto *stamps = p.stamps.data() + k;
    const auto count = p.stamps.size() - k;
    auto n = search(count, [&](const size_t d) { return stamps[d] > until; });
    for (size_t i = 0; i < this->inputs.size(); i++) {
        const auto &in = this->inputs[i];
        if (i == this->primary || this->shares(in, stamps[0])) continue;
        if (!in.holds(stamps[0])) return 0;
        if (in.first < in.stamps.size()) {
            const auto next = in.stamps[in.first];
            n = search(n, [&](const size_t d) { return stamps[d] >= next; });
        }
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
    const auto len = in.stamps.size() - in.first;
    const auto *next = in.stamps.data() + in.first;
    size_t d = from;
    // next_stamp takes the last sample of a stamp that the input repeats.
    while (d < std::min(n, len) && next[d] == stamps[d] &&
           (d + 1 == len || next[d + 1] != next[d]))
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
            in.pass(n);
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
        size_t n = 0;
        while (in.first + n < in.stamps.size() && in.stamps[in.first + n] <= stamp)
            n++;
        if (n > 0) in.pass(n);
    }
}

bool Join::In::holds(const std::int64_t stamp) const {
    // A sample that bound passed can lie after stamp.
    return this->full && (this->arrival_timed || this->held_stamp <= stamp);
}

void Join::In::trim() {
    const auto n = this->stamps.size();
    auto from = n;
    while (from > this->first && this->stamps[from - 1] == this->last)
        from--;
    const auto keep = from + LOOK_BACK - 1;
    if (n <= keep + 1) return;
    const auto size = [this](const size_t k) {
        return this->density > 0 ? k * this->density : this->start(k);
    };
    this->data.erase(
        this->data.begin() + static_cast<std::ptrdiff_t>(size(keep)),
        this->data.begin() + static_cast<std::ptrdiff_t>(size(n - 1))
    );
    this->alignments[keep] = this->alignments[n - 1];
    this->clocks[keep] = this->clocks[n - 1];
    this->stamps.resize(keep + 1);
    this->alignments.resize(keep + 1);
    this->clocks.resize(keep + 1);
    if (this->density == 0) this->offsets.resize(keep + 1);
}

void Join::In::pass(const size_t n) {
    const auto last = this->first + n - 1;
    this->hold(last);
    this->held_stamp = this->stamps[last];
    this->full = true;
    this->first = last + 1;
}

bool Join::In::over(const size_t from) const {
    return this->stamps.size() - from > MOST ||
           (this->density == 0 && this->data.size() - this->start(from) > MOST_BYTES);
}

void Join::In::bound() {
    while (this->over(this->first))
        this->pass(1);
}

bool Join::repeats(const In &in, const bool load, const std::int64_t last) const {
    // A stream can repeat the samples that load added.
    return load || (this->automatic && (!in.loaded || last != in.loaded_to));
}

bool Join::add_missing(const std::int64_t stamp, Output &out) const {
    bool any = false;
    for (size_t i = 0; i < this->inputs.size(); i++) {
        if (i == this->primary || this->inputs[i].holds(stamp)) continue;
        any = true;
        if (std::ranges::find(out.missing, i) == out.missing.end())
            out.missing.push_back(i);
    }
    return any;
}

void Join::emit(const size_t k, Output &out) {
    const auto &p = this->inputs[this->primary];
    this->emit_held(p.alignments[k], p.stamps[k], out);
}

void Join::emit_held(
    const std::uint64_t alignment,
    const std::int64_t stamp,
    Output &out
) {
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
    if (!this->clocks.empty())
        this->clocks.erase(this->clocks.begin(), this->clocks.begin() + first);
    this->first = 0;
}

}
