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
#include <functional>
#include <limits>
#include <optional>

#include "arc/cpp/stl/join/join.h"

namespace arc::stl::join {
namespace {
/// @brief the longest median interval of a fast input.
constexpr std::int64_t FASTEST = STOP / 2;
/// @brief the most samples that a join looks at in bulk after a short stretch.
constexpr size_t WINDOW = 64;
/// @brief the number of usual intervals between arrivals after which an input has
/// stopped.
constexpr std::int64_t FRAMES = 3;
/// @brief marks the alignment of data that is not stored.
constexpr std::uint64_t LEADING = std::uint64_t{1} << 63;
constexpr std::uint64_t LOW = (std::uint64_t{1} << 32) - 1;

/// @brief returns h with each of its bits spread over all of them, by the last steps of
/// splitmix64: keys that are near give hashes that are near without it.
std::uint64_t mix(std::uint64_t h) {
    h = (h ^ h >> 30) * 0xbf58476d1ce4e5b9;
    h = (h ^ h >> 27) * 0x94d049bb133111eb;
    return h ^ h >> 31;
}

/// @brief returns how many of the n elements of a, from the first, equal those of b.
template<typename T>
size_t prefix(const T *a, const T *b, const size_t n) {
    if (std::memcmp(a, b, n * sizeof(T)) == 0) return n;
    return static_cast<size_t>(std::mismatch(a, a + n, b).first - a);
}
}

void Join::Median::sort() {
    if (!this->stale) return;
    this->sorted = this->last;
    std::sort(this->sorted.begin(), this->sorted.begin() + this->n);
    this->stale = false;
}

void Join::Median::add(const std::int64_t interval) {
    this->sort();
    const bool full = this->n == COUNT;
    const auto old = this->last[this->next];
    this->last[this->next] = interval;
    this->next = (this->next + 1) % COUNT;
    if (full && old == interval) return;
    auto *end = this->sorted.data() + this->n;
    if (full) {
        auto *const at = std::lower_bound(this->sorted.data(), end, old);
        std::copy(at + 1, end, at);
        end--;
    } else
        this->n++;
    auto *const at = std::lower_bound(this->sorted.data(), end, interval);
    std::copy_backward(at, end, end + 1);
    *at = interval;
}

void Join::Median::extend(
    const std::optional<std::int64_t> held,
    const std::int64_t *stamps,
    const size_t n
) {
    for (size_t k = n > COUNT ? n - COUNT : 0; k < n; k++) {
        const auto before = k > 0 ? std::optional(stamps[k - 1]) : held;
        if (!before.has_value()) continue;
        this->last[this->next] = stamps[k] - *before;
        this->next = (this->next + 1) % COUNT;
        this->n = std::min(this->n + 1, COUNT);
        this->stale = true;
    }
}

std::optional<std::int64_t> Join::Median::low() {
    if (this->n < 2) return std::nullopt;
    this->sort();
    return this->sorted[(this->n - 1) / 2];
}

std::optional<std::int64_t> Join::Median::median() {
    const auto low = this->low();
    if (!low.has_value()) return std::nullopt;
    return *low + (this->sorted[this->n / 2] - *low) / 2;
}

std::optional<std::int64_t> Join::Median::median_with(const std::int64_t interval) {
    this->sort();
    auto *const begin = this->sorted.data();
    auto *const end = begin + this->n;
    const bool full = this->n == COUNT;
    const auto count = full ? COUNT : this->n + 1;
    if (count < 2) return std::nullopt;
    auto *const dropped = full ? std::lower_bound(begin, end, this->last[this->next])
                               : end;
    // The place of interval among the others that stay.
    auto place = std::lower_bound(begin, end, interval) - begin;
    if (place > dropped - begin) place--;
    const auto nth = [&](std::ptrdiff_t k) {
        if (k == place) return interval;
        if (k > place) k--;
        if (k >= dropped - begin) k++;
        return begin[k];
    };
    const auto low = nth(static_cast<std::ptrdiff_t>((count - 1) / 2));
    return low + (nth(static_cast<std::ptrdiff_t>(count / 2)) - low) / 2;
}

void Join::Timed::arrive(const std::int64_t now) {
    if (this->pushed && now > this->arrived) this->arrivals.add(now - this->arrived);
    this->arrived = std::max(this->arrived, now);
    this->quiet_from = this->arrived;
    this->pushed = true;
}

std::int64_t Join::Timed::stops_at() {
    // Of two intervals, one long pause does not count.
    const auto usual = this->arrivals.low().value_or(0);
    return this->quiet_from + std::max(STOP, FRAMES * usual) + 1;
}

std::optional<std::int64_t> Join::median_at(const size_t i, const size_t end) {
    const auto &in = this->inputs[i];
    auto &samples = this->automatic->inputs[i].samples;
    if (end == in.first || (end == in.first + 1 && !in.full)) return samples.median();
    if (end == in.first + 1)
        return samples.median_with(in.stamps[in.first] - in.held_stamp);
    auto next = samples;
    next.extend(
        in.full ? std::optional(in.held_stamp) : std::nullopt,
        in.stamps.data() + in.first,
        end - in.first
    );
    return next.median();
}

bool Join::fast(const size_t i) {
    const auto &in = this->inputs[i];
    if (in.arrival_timed) return false;
    const auto median = this->median_at(i, in.stamps.size());
    return median.has_value() && *median <= FASTEST;
}

void Join::arrive(const size_t i) {
    auto &in = this->automatic->inputs[i];
    const auto now = this->automatic->now();
    if (!in.pushed || now > in.arrived + STOP) this->resume(i, now);
    in.arrive(now);
}

void Join::restart_stops() {
    auto &a = *this->automatic;
    for (size_t i = 0; i < a.inputs.size(); i++) {
        if (!a.inputs[i].pushed || !this->fast(i)) continue;
        a.started = true;
        for (auto &in: a.inputs)
            if (!in.pushed)
                in.quiet_from = std::max(in.quiet_from, a.inputs[i].arrived);
    }
}

void Join::resume(const size_t i, const std::int64_t now) {
    if (!this->fast(i)) return;
    auto &a = *this->automatic;
    auto last = std::numeric_limits<std::int64_t>::min();
    for (size_t k = 0; k < a.inputs.size(); k++) {
        auto &in = a.inputs[k];
        if (!in.pushed || !this->fast(k)) continue;
        if (now < in.stops_at()) return;
        last = std::max(last, in.arrived);
    }
    for (size_t k = 0; k < a.inputs.size(); k++) {
        auto &in = a.inputs[k];
        if (in.pushed && in.quiet_from == in.arrived && last < in.stops_at() &&
            this->fast(k))
            in.quiet_from += now - last;
    }
}

void Join::Auto::wake_for(const size_t i) {
    const auto at = this->inputs[i].stops_at();
    if (!this->wake.has_value() || at < *this->wake) this->wake = at;
}

x::errors::Error Join::automate(const Config &cfg) {
    if (!cfg.now)
        return x::errors::Error(
            x::errors::VALIDATION,
            "a live join with no primary needs a clock"
        );
    auto a = std::make_unique<Auto>();
    a->now = cfg.now;
    a->inputs.resize(this->inputs.size());
    a->bulk = this->inputs.size() > 1;
    a->window = WINDOW;
    bool stamped = false;
    for (size_t i = 0; i < this->inputs.size(); i++) {
        const auto &in = this->inputs[i];
        stamped = stamped || !in.arrival_timed;
        a->bulk = a->bulk && in.density > 0 && !in.arrival_timed;
        a->inputs[i].arrived = a->inputs[i].quiet_from = cfg.now();
    }
    if (!stamped)
        return x::errors::Error(
            x::errors::VALIDATION,
            "a join with no primary needs an input that is not arrival-timed"
        );
    this->automatic = std::move(a);
    return x::errors::NIL;
}

void Join::next_automatic(const std::int64_t until, Output &out) {
    auto &a = *this->automatic;
    a.wake.reset();
    if (!a.started) this->restart_stops();
    while (true) {
        if (const auto n = this->together(until); n > 0) {
            this->emit_together(n, out);
            continue;
        }
        const auto next = this->earliest();
        if (!next.has_value() || *next > until) break;
        // A late sample counts after the last passed stamp.
        const auto stamp = std::max(*next, a.passed + 1);
        if (this->add_absent(stamp, out)) {
            this->pass_all(stamp);
            this->joined = false;
            continue;
        }
        const auto [input, known] = this->lead(stamp);
        if (!known) break;
        this->pass_all(stamp);
        if (!input.has_value() || input->own)
            this->emit_held(this->number(input), stamp, out);
    }
    for (auto &in: this->inputs)
        in.compact();
}

std::optional<std::int64_t> Join::earliest() const {
    std::optional<std::int64_t> stamp;
    for (const auto &in: this->inputs) {
        auto k = in.first;
        while (in.loaded && k < in.stamps.size() && in.stamps[k] <= in.loaded_to)
            k++;
        if (k < in.stamps.size() && (!stamp.has_value() || in.stamps[k] < *stamp))
            stamp = in.stamps[k];
    }
    return stamp;
}

bool Join::add_absent(const std::int64_t stamp, Output &out) const {
    bool any = false;
    for (size_t i = 0; i < this->inputs.size(); i++) {
        const auto &in = this->inputs[i];
        if (in.full || (in.first < in.stamps.size() && in.stamps[in.first] <= stamp))
            continue;
        any = true;
        if (std::ranges::find(out.missing, i) == out.missing.end())
            out.missing.push_back(i);
    }
    return any;
}

void Join::pass_all(const std::int64_t stamp) {
    for (size_t i = 0; i < this->inputs.size(); i++) {
        auto &in = this->inputs[i];
        auto &timed = this->automatic->inputs[i];
        auto k = in.first;
        auto last = in.held_stamp;
        auto full = in.full;
        for (; k < in.stamps.size() && in.stamps[k] <= stamp; k++) {
            if (full) timed.samples.add(in.stamps[k] - last);
            last = in.stamps[k];
            full = true;
        }
        if (k == in.first) continue;
        timed.held = {.clock = in.clocks[k - 1], .alignment = in.alignments[k - 1]};
        in.pass(k - in.first);
    }
    this->automatic->passed = stamp;
}

size_t Join::together(const std::int64_t until) {
    auto &a = *this->automatic;
    const auto &p = this->inputs[0];
    if (!a.bulk || p.first == p.stamps.size()) return 0;
    const auto *stamps = p.stamps.data() + p.first;
    const auto *alignments = p.alignments.data() + p.first;
    const auto *clocks = p.clocks.data() + p.first;
    if (stamps[0] <= a.passed || stamps[0] > until) return 0;
    auto n = std::min(p.stamps.size() - p.first, a.window);
    for (const auto &in: this->inputs) {
        const auto k = in.first;
        if (k == in.stamps.size() || in.stamps[k] != stamps[0] ||
            in.alignments[k] != alignments[0] || in.clocks[k] != clocks[0] ||
            (in.loaded && stamps[0] <= in.loaded_to))
            return 0;
        n = std::min(n, in.stamps.size() - k);
    }
    const auto whole = n;
    // Of the samples of an input at one stamp only the last counts, so the stretch ends
    // before a repeat.
    size_t m = 1;
    while (m < n && stamps[m] > stamps[m - 1] && stamps[m] <= until &&
           alignments[m] == alignments[0] + m && clocks[m] == clocks[0])
        m++;
    if (m < n && stamps[m] == stamps[m - 1]) m--;
    n = m;
    for (size_t i = 1; i < this->inputs.size(); i++) {
        const auto &in = this->inputs[i];
        n = prefix(in.stamps.data() + in.first, stamps, n);
        n = prefix(in.alignments.data() + in.first, alignments, n);
        n = prefix(in.clocks.data() + in.first, clocks, n);
    }
    for (const auto &in: this->inputs)
        if (const auto end = in.first + n;
            n > 0 && end < in.stamps.size() && in.stamps[end] == in.stamps[end - 1])
            n--;
    a.window = n == whole ? std::min(2 * a.window, MOST) : WINDOW;
    return n;
}

void Join::emit_together(size_t n, Output &out) {
    auto &a = *this->automatic;
    const auto &p = this->inputs[0];
    a.counted.assign(
        1,
        {.clock = p.clocks[p.first], .alignment = p.alignments[p.first]}
    );
    const auto alignment = number_of(a.counted, {});
    // The samples past the last sample index of the domain are for the next call.
    n = std::min<std::uint64_t>(n, LOW + 1 - (alignment & LOW));
    const auto *stamps = p.stamps.data() + p.first;
    if (!this->joined || alignment != this->last + 1 || out.count == 0)
        this->start_run(out, alignment, stamps[0]);
    auto &run = out.runs[out.count - 1];
    run.stamps.insert(run.stamps.end(), stamps, stamps + n);
    run.time_range.end = x::telem::Timestamp(after(stamps[n - 1]));
    for (size_t i = 0; i < this->inputs.size(); i++) {
        auto &in = this->inputs[i];
        const auto *b = in.data.data() + in.first * in.density;
        run.values[i].insert(run.values[i].end(), b, b + n * in.density);
        auto &timed = a.inputs[i];
        timed.samples.extend(
            in.full ? std::optional(in.held_stamp) : std::nullopt,
            in.stamps.data() + in.first,
            n
        );
        const auto end = in.first + n - 1;
        timed.held = {.clock = in.clocks[end], .alignment = in.alignments[end]};
        in.pass(n);
    }
    a.passed = p.held_stamp;
    this->last = alignment + n - 1;
    this->joined = true;
}

Join::Lead Join::lead(const std::int64_t stamp) {
    if (this->on_one_clock(stamp))
        return {.input = std::nullopt, .known = !this->unsent(stamp)};
    auto &a = *this->automatic;
    a.running.clear();
    a.unknown.clear();
    for (size_t i = 0; i < this->inputs.size(); i++) {
        const auto &in = this->inputs[i];
        if (in.arrival_timed) continue;
        auto k = in.first;
        while (k < in.stamps.size() && in.stamps[k] <= stamp)
            k++;
        const auto last = k > in.first ? in.stamps[k - 1] : in.held_stamp;
        // Pushes can still add samples before stamp, so the input keeps its own
        // intervals until the join passes stamp.
        const auto median = this->median_at(i, k);
        if (!median.has_value() || *median > FASTEST) continue;
        const Running r{.place = i, .median = *median, .own = last == stamp};
        const bool more = k < in.stamps.size();
        const bool unpushed = in.loaded && !in.pushed;
        if ((unpushed || (!r.own && !more)) && this->waits(i))
            a.unknown.push_back(r);
        else if (r.own || (more && in.stamps[k] - last <= STOP))
            a.running.push_back(r);
    }
    auto least = std::numeric_limits<std::int64_t>::max() / 7;
    for (const auto &r: a.running)
        least = std::min(least, r.median);
    Lead lead;
    for (const auto &r: a.running)
        if (r.leads(least)) {
            lead.input = r;
            break;
        }
    for (const auto &u: a.unknown) {
        // Several unknown inputs together change the lead only if one alone does.
        const bool takes = u.leads(std::min(least, u.median)) &&
                           (!lead.input.has_value() || u.place < lead.input->place);
        const bool beats = lead.input.has_value() && !lead.input->leads(u.median);
        if (!takes && !beats) continue;
        lead.known = false;
        a.wake_for(u.place);
    }
    if (lead.known && !lead.input.has_value()) lead.known = !this->unsent(stamp);
    return lead;
}

bool Join::waits(const size_t i) {
    auto &a = *this->automatic;
    return a.now() < a.inputs[i].stops_at() &&
           std::ranges::none_of(
               this->inputs,
               [](const In &in) { return in.pushed && in.over(in.first); }
           );
}

bool Join::unsent(const std::int64_t stamp) {
    auto &a = *this->automatic;
    if (a.passed == std::numeric_limits<std::int64_t>::min()) return false;
    bool found = false;
    for (size_t i = 0; i < this->inputs.size(); i++) {
        const auto &in = this->inputs[i];
        if (!in.loaded || in.pushed) continue;
        const auto next = std::upper_bound(
            in.stamps.begin() + static_cast<std::ptrdiff_t>(in.first),
            in.stamps.end(),
            a.passed
        );
        if (next == in.stamps.end() || *next >= stamp || !this->waits(i)) continue;
        a.wake_for(i);
        found = true;
    }
    return found;
}

bool Join::on_one_clock(const std::int64_t stamp) const {
    std::uint32_t shared = 0;
    size_t n = 0;
    for (size_t i = 0; i < this->inputs.size(); i++) {
        const auto &in = this->inputs[i];
        if (in.arrival_timed) continue;
        auto clock = this->automatic->inputs[i].held.clock;
        for (auto k = in.first; k < in.stamps.size() && in.stamps[k] <= stamp; k++)
            clock = in.clocks[k];
        if (n > 0 && clock != shared) return false;
        shared = clock;
        n++;
    }
    return n > 1;
}

std::uint64_t Join::number(const std::optional<Running> &lead) {
    auto &a = *this->automatic;
    a.newest.clear();
    a.counted.clear();
    a.clocks.clear();
    const auto clock_of = [&](const size_t i) { return a.inputs[i].held.clock; };
    for (size_t i = 0; i < this->inputs.size(); i++) {
        const auto &in = this->inputs[i];
        if (in.arrival_timed) continue;
        a.clocks.push_back(clock_of(i));
        if (lead.has_value() && clock_of(i) != clock_of(lead->place)) continue;
        const auto at = std::ranges::lower_bound(a.newest, clock_of(i), {}, clock_of);
        if (at == a.newest.end() || clock_of(*at) != clock_of(i)) {
            a.newest.insert(at, i);
            continue;
        }
        // Samples that repeat a stamp are 1 ns apart in a calculation that one of them
        // leads, so its output of the first is beside the last of an input.
        const auto stamp = this->inputs[*at].held_stamp;
        if (in.held_stamp > stamp ||
            (in.held_stamp == stamp &&
             a.inputs[i].held.alignment < a.inputs[*at].held.alignment))
            *at = i;
    }
    for (const auto i: a.newest)
        a.counted.push_back(a.inputs[i].held);
    return number_of(a.counted, a.clocks);
}

std::uint64_t Join::number_of(
    const std::vector<Counted> &counted,
    const std::vector<std::uint32_t> &clocks
) {
    std::uint64_t hash = 14695981039346656037U;
    std::uint64_t samples = 0;
    std::uint64_t leading = 0;
    // FNV-1a over 32 bit words.
    const auto add = [&](const std::uint64_t word) {
        hash = (hash ^ word) * 1099511628211U;
    };
    for (const auto &[clock, alignment]: counted) {
        add(clock);
        add(alignment >> 32);
        samples += alignment & LOW;
        leading |= alignment & LEADING;
    }
    if (counted.size() > 1)
        for (const auto clock: clocks)
            add(clock);
    auto domain = mix(hash);
    samples += domain & ((1U << 28) - 1);
    // Past the last sample index, a new domain starts at index 0.
    if (const auto carry = samples >> 32; carry > 0) {
        add(carry);
        domain = mix(hash);
    }
    return leading | (domain >> 33) << 32 | (samples & LOW);
}
}
