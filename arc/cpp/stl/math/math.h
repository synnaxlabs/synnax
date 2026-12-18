// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <array>
#include <cmath>
#include <cstdint>
#include <cstdio>
#include <deque>
#include <limits>
#include <numbers>
#include <optional>
#include <string>
#include <type_traits>
#include <utility>
#include <vector>

#include "wasmtime.hh"

#include "x/cpp/errors/errors.h"
#include "x/cpp/mem/local_shared.h"
#include "x/cpp/telem/telem.h"

#include "arc/cpp/ir/ir.h"
#include "arc/cpp/runtime/errors/errors.h"
#include "arc/cpp/runtime/node/node.h"
#include "arc/cpp/runtime/state/state.h"
#include "arc/cpp/stl/stl.h"
#include "arc/cpp/types/types.h"

namespace arc::stl::math {

inline constexpr const char *MODULE_NAME = "math";
inline constexpr const char *RESET_INPUT_PARAM = "reset";

/// @brief raises base to exp in O(log exp) steps. The result wraps on overflow. A
/// negative exp truncates 1/base^-exp toward zero, and 0 to a negative exp gives 0.
template<typename T>
T int_pow(T base, T exp) {
    if constexpr (std::is_signed_v<T>)
        if (exp < 0) {
            if (base == 1) return 1;
            if (base == -1) return exp % 2 == 0 ? 1 : -1;
            return 0;
        }
    // Unsigned math wraps instead of overflowing, and unsigned int stops a narrow type
    // from promoting to int.
    using N = std::make_unsigned_t<T>;
    using U = std::common_type_t<N, unsigned>;
    U result = 1;
    auto b = static_cast<U>(static_cast<N>(base));
    for (auto e = static_cast<N>(exp); e > 0; e >>= 1) {
        if ((e & 1U) != 0) result *= b;
        b *= b;
    }
    return static_cast<T>(result);
}

/// @brief Aggregator is a reduction node that computes running statistics (avg, min,
/// max) over input data with optional reset via duration, count, or signal.
class Aggregator : public runtime::node::Node {
public:
    enum class Op { Avg, Min, Max };

private:
    runtime::state::Node state;
    types::Kind kind;
    Op op;
    int64_t sample_count = 0;
    /// @brief the running sum of a float average, cleared when the count restarts.
    double sum = 0;
    /// @brief the high and low words of the exact 128-bit running sum of an integer
    /// average. Each sample is XORed with a bias that maps signed values onto unsigned
    /// ones in order.
    uint64_t sum_hi = 0;
    uint64_t sum_lo = 0;
    x::telem::Timestamp start_time{0};
    x::telem::Timestamp last_reset_time{0};
    size_t input_idx;
    std::optional<size_t> reset_idx;

public:
    Aggregator(
        runtime::state::Node &&state,
        types::Kind kind,
        Op op,
        size_t input_idx,
        std::optional<size_t> reset_idx
    ):
        state(std::move(state)),
        kind(kind),
        op(op),
        input_idx(input_idx),
        reset_idx(reset_idx) {}

    x::errors::Error next(runtime::node::Context &ctx) override {
        if (!this->state.refresh_inputs()) return x::errors::NIL;
        const auto &input_time = this->state.input_time(this->input_idx);
        if (this->start_time == x::telem::Timestamp(0) && !input_time->empty())
            this->start_time = x::telem::Timestamp(input_time->at<int64_t>(0));

        bool should_reset = false;

        if (this->reset_idx.has_value()) {
            const auto &reset_data = this->state.input(*this->reset_idx);
            const auto &reset_time = this->state.input_time(*this->reset_idx);
            for (size_t i = 0; i < reset_data->size(); i++) {
                auto ts = x::telem::Timestamp(reset_time->at<int64_t>(i));
                if (ts > this->last_reset_time && reset_data->at<bool>(i))
                    should_reset = true;
            }
            if (!reset_time->empty())
                this->last_reset_time = x::telem::Timestamp(
                    reset_time->at<int64_t>(-1)
                );
        }

        if (should_reset) this->restart();
        // A pass with no new sample and no true reset folds nothing.
        else if (this->state.input_stale(this->input_idx))
            return x::errors::NIL;

        const auto &input_data = this->state.input(this->input_idx);
        if (input_data->empty()) return x::errors::NIL;

        const auto duration = x::telem::TimeSpan(
            this->state.numeric_input<int64_t>("duration")
        );
        const auto count = this->state.numeric_input<int64_t>("count");
        const bool windowed = duration > x::telem::TimeSpan(0) && !input_time->empty();
        const auto n = static_cast<int64_t>(input_data->size());
        for (int64_t first = 0; first < n;) {
            auto end = n;
            if (windowed) {
                const auto stamp = x::telem::Timestamp(
                    input_time->at<int64_t>(static_cast<int>(first))
                );
                // A window that starts at the first stamp ends at the first sample a
                // duration or more after its start, and the next window starts there.
                if (x::telem::TimeSpan(stamp - this->start_time) >= duration) {
                    this->restart();
                    this->start_time = stamp;
                }
                const auto boundary = this->start_time + duration;
                end = first + 1;
                while (end < n && x::telem::Timestamp(
                                      input_time->at<int64_t>(static_cast<int>(end))
                                  ) < boundary)
                    end++;
            }
            if (count > 0) {
                if (this->sample_count >= count) this->restart();
                if (const auto rem = count - this->sample_count; rem < end - first)
                    end = first + rem;
            }
            this->fold(input_data, first, end);
            first = end;
        }

        if (this->state.has_time(this->input_idx))
            *this->state.output_time(0) = x::telem::Series(
                std::vector<int64_t>{input_time->at<int64_t>(-1)}
            );
        else
            this->state.stamp_cycle(ctx.cycle.now, 0);

        auto &output = this->state.output(0);
        auto &output_time = this->state.output_time(0);
        auto alignment = input_data->alignment;
        auto time_range = input_data->time_range;
        if (this->reset_idx.has_value()) {
            const auto &reset_data = this->state.input(*this->reset_idx);
            alignment += reset_data->alignment;
            if (reset_data->time_range.start != x::telem::Timestamp(0) &&
                (time_range.start == x::telem::Timestamp(0) ||
                 reset_data->time_range.start < time_range.start))
                time_range.start = reset_data->time_range.start;
            if (reset_data->time_range.end > time_range.end)
                time_range.end = reset_data->time_range.end;
        }
        output->alignment = alignment;
        output->time_range = time_range;
        output_time->alignment = alignment;
        output_time->time_range = time_range;
        this->state.emit(ctx.mark_changed, 0);
        return x::errors::NIL;
    }

    void reset(runtime::node::Context &) override {
        this->state.reset();
        this->sample_count = 0;
        this->start_time = x::telem::Timestamp(0);
        this->last_reset_time = x::telem::Timestamp(0);
    }

    [[nodiscard]] bool is_output_truthy(size_t output_idx) const override {
        return this->state.is_output_truthy(output_idx);
    }

private:
    /// @brief clears the reduction, so the next sample starts a new one.
    void restart() {
        this->sample_count = 0;
        this->state.output(0)->resize(0);
    }

    /// @brief folds the samples of input_data from first up to end into the reduction.
    void fold(const runtime::state::Series &input_data, int64_t first, int64_t end) {
        switch (this->kind) {
            case types::Kind::F64:
                this->reduce<double>(input_data, first, end);
                break;
            case types::Kind::F32:
                this->reduce<float>(input_data, first, end);
                break;
            case types::Kind::I64:
                this->reduce<int64_t>(input_data, first, end);
                break;
            case types::Kind::I32:
                this->reduce<int32_t>(input_data, first, end);
                break;
            case types::Kind::I16:
                this->reduce<int16_t>(input_data, first, end);
                break;
            case types::Kind::I8:
                this->reduce<int8_t>(input_data, first, end);
                break;
            case types::Kind::U64:
                this->reduce<uint64_t>(input_data, first, end);
                break;
            case types::Kind::U32:
                this->reduce<uint32_t>(input_data, first, end);
                break;
            case types::Kind::U16:
                this->reduce<uint16_t>(input_data, first, end);
                break;
            case types::Kind::U8:
                this->reduce<uint8_t>(input_data, first, end);
                break;
            default:
                break;
        }
    }

    template<typename T>
    void reduce(const runtime::state::Series &input_data, int64_t first, int64_t end) {
        const bool fresh = this->sample_count == 0;
        switch (this->op) {
            case Op::Avg:
                this->reduce_avg<T>(input_data, first, end, fresh);
                break;
            case Op::Min:
                this->reduce_min<T>(input_data, first, end, fresh);
                break;
            case Op::Max:
                this->reduce_max<T>(input_data, first, end, fresh);
                break;
        }
        this->sample_count += end - first;
    }

    template<typename T>
    void reduce_avg(
        const runtime::state::Series &input_data,
        int64_t first,
        int64_t end,
        bool fresh
    ) {
        const auto total = this->sample_count + (end - first);
        if constexpr (std::is_floating_point_v<T>) {
            if (fresh) this->sum = 0;
            for (auto i = first; i < end; i++)
                this->sum += static_cast<double>(input_data->at<T>(i));
            *this->state.output(0) = x::telem::Series(
                static_cast<T>(this->sum / static_cast<double>(total))
            );
        } else {
            constexpr uint64_t bias = std::is_signed_v<T> ? uint64_t{1} << 63 : 0;
            if (fresh) this->sum_hi = this->sum_lo = 0;
            for (auto i = first; i < end; i++) {
                const auto v = static_cast<uint64_t>(input_data->at<T>(i)) ^ bias;
                this->sum_lo += v;
                if (this->sum_lo < v) this->sum_hi++;
            }
            auto [quo, rem] = div_128(
                this->sum_hi,
                this->sum_lo,
                static_cast<uint64_t>(total)
            );
            if constexpr (std::is_signed_v<T>) {
                // The quotient is the floor of the mean, so a negative mean with a
                // remainder moves up to truncate toward zero.
                auto avg = static_cast<int64_t>(quo ^ bias);
                if (avg < 0 && rem != 0) avg++;
                *this->state.output(0) = x::telem::Series(static_cast<T>(avg));
            } else
                *this->state.output(0) = x::telem::Series(static_cast<T>(quo));
        }
    }

    /// @brief divides the 128-bit value hi:lo by d, where hi < d.
    /// @returns the quotient and the remainder.
    static std::pair<uint64_t, uint64_t>
    div_128(const uint64_t hi, const uint64_t lo, const uint64_t d) {
        uint64_t quo = 0;
        uint64_t rem = hi;
        for (int i = 63; i >= 0; i--) {
            const bool carry = (rem >> 63) != 0;
            rem = (rem << 1) | ((lo >> i) & 1U);
            quo <<= 1;
            if (carry || rem >= d) {
                rem -= d;
                quo |= 1U;
            }
        }
        return {quo, rem};
    }

    template<typename T>
    void reduce_min(
        const runtime::state::Series &input_data,
        int64_t first,
        int64_t end,
        bool fresh
    ) {
        T new_min = input_data->at<T>(first);
        for (auto i = first + 1; i < end; i++) {
            auto val = input_data->at<T>(i);
            if (val < new_min) new_min = val;
        }
        auto &output = this->state.output(0);
        if (fresh || new_min < output->at<T>(0)) *output = x::telem::Series(new_min);
    }

    template<typename T>
    void reduce_max(
        const runtime::state::Series &input_data,
        int64_t first,
        int64_t end,
        bool fresh
    ) {
        T new_max = input_data->at<T>(first);
        for (auto i = first + 1; i < end; i++) {
            auto val = input_data->at<T>(i);
            if (val > new_max) new_max = val;
        }
        auto &output = this->state.output(0);
        if (fresh || new_max > output->at<T>(0)) *output = x::telem::Series(new_max);
    }
};

/// @brief Derivative computes the pointwise rate of change (units per second)
/// of an input signal using timestamps.
class Derivative : public runtime::node::Node {
    runtime::state::Node state;
    types::Kind kind;
    size_t input_idx;
    double prev_value = 0.0;
    int64_t prev_timestamp_ns = 0;
    bool has_prev = false;

public:
    Derivative(runtime::state::Node &&state, types::Kind kind, size_t input_idx):
        state(std::move(state)), kind(kind), input_idx(input_idx) {}

    x::errors::Error next(runtime::node::Context &ctx) override {
        if (!this->state.refresh_inputs()) return x::errors::NIL;
        const auto &input_data = this->state.input(this->input_idx);
        const auto &input_time = this->state.input_time(this->input_idx);
        if (input_data->empty()) return x::errors::NIL;
        switch (this->kind) {
            case types::Kind::F64:
                this->compute<double>(input_data, input_time, ctx);
                break;
            case types::Kind::F32:
                this->compute<float>(input_data, input_time, ctx);
                break;
            case types::Kind::I64:
                this->compute<int64_t>(input_data, input_time, ctx);
                break;
            case types::Kind::I32:
                this->compute<int32_t>(input_data, input_time, ctx);
                break;
            case types::Kind::I16:
                this->compute<int16_t>(input_data, input_time, ctx);
                break;
            case types::Kind::I8:
                this->compute<int8_t>(input_data, input_time, ctx);
                break;
            case types::Kind::U64:
                this->compute<uint64_t>(input_data, input_time, ctx);
                break;
            case types::Kind::U32:
                this->compute<uint32_t>(input_data, input_time, ctx);
                break;
            case types::Kind::U16:
                this->compute<uint16_t>(input_data, input_time, ctx);
                break;
            case types::Kind::U8:
                this->compute<uint8_t>(input_data, input_time, ctx);
                break;
            default:
                break;
        }
        if (this->state.time_source_idx() < 0)
            this->state.stamp_cycle(ctx.cycle.now, 0);
        return x::errors::NIL;
    }

    void reset(runtime::node::Context &) override {
        this->state.reset();
        this->has_prev = false;
        this->prev_value = 0.0;
        this->prev_timestamp_ns = 0;
    }

    [[nodiscard]] bool is_output_truthy(size_t output_idx) const override {
        return this->state.is_output_truthy(output_idx);
    }

private:
    template<typename T>
    void compute(
        const runtime::state::Series &input_data,
        const runtime::state::Series &input_time,
        runtime::node::Context &ctx
    ) {
        const auto n = static_cast<int64_t>(input_data->size());
        auto &output = this->state.output(0);
        auto &output_time = this->state.output_time(0);
        output->resize(n);
        output_time->resize(n);
        for (int64_t i = 0; i < n; i++) {
            const auto current_val = static_cast<double>(input_data->at<T>(i));
            const auto current_ts = input_time->at<int64_t>(static_cast<int>(i));
            output_time->set(static_cast<int>(i), current_ts);
            if (!this->has_prev) {
                output->set(static_cast<int>(i), 0.0);
            } else {
                const double dt_seconds = static_cast<double>(
                                              current_ts - this->prev_timestamp_ns
                                          ) /
                                          1e9;
                if (dt_seconds <= 0)
                    output->set(static_cast<int>(i), 0.0);
                else
                    output->set(
                        static_cast<int>(i),
                        (current_val - this->prev_value) / dt_seconds
                    );
            }
            this->prev_value = current_val;
            this->prev_timestamp_ns = current_ts;
            this->has_prev = true;
        }
        output->alignment = input_data->alignment;
        output->time_range = input_data->time_range;
        output_time->alignment = input_data->alignment;
        output_time->time_range = input_data->time_range;
        this->state.emit(ctx.mark_changed, 0);
    }
};

inline constexpr const char
    *WINDOW_ERROR = "moving_avg needs exactly one positive count or duration";

/// @brief MovingSum is a running sum that samples join and leave. It keeps a Neumaier
/// compensation term, so the sum does not drift as samples leave. It counts NaN and
/// infinite samples apart from the sum, so the mean recovers once they leave.
class MovingSum {
    double sum = 0;
    double compensation = 0;
    int64_t nan = 0;
    int64_t pos_inf = 0;
    int64_t neg_inf = 0;

    void update(double v, const int64_t sign) {
        if (std::isnan(v))
            this->nan += sign;
        else if (std::isinf(v))
            (v > 0 ? this->pos_inf : this->neg_inf) += sign;
        else {
            if (sign < 0) v = -v;
            const double t = this->sum + v;
            if (std::abs(this->sum) >= std::abs(v))
                this->compensation += (this->sum - t) + v;
            else
                this->compensation += (v - t) + this->sum;
            this->sum = t;
        }
    }

public:
    void add(const double v) { this->update(v, 1); }

    void remove(const double v) { this->update(v, -1); }

    [[nodiscard]] double mean(const size_t n) const {
        if (this->nan > 0 || (this->pos_inf > 0 && this->neg_inf > 0))
            return std::numeric_limits<double>::quiet_NaN();
        if (this->pos_inf > 0) return std::numeric_limits<double>::infinity();
        if (this->neg_inf > 0) return -std::numeric_limits<double>::infinity();
        return (this->sum + this->compensation) / static_cast<double>(n);
    }
};

/// @brief returns whether count and duration set exactly one window.
inline bool valid_window(const int64_t count, const x::telem::TimeSpan duration) {
    return (count > 0) != (duration > x::telem::TimeSpan(0));
}

/// @brief returns sample i of data, of the given kind, as an f64.
inline double
sample_as_f64(const types::Kind kind, const runtime::state::Series &data, const int i) {
    switch (kind) {
        case types::Kind::F64:
            return data->at<double>(i);
        case types::Kind::F32:
            return static_cast<double>(data->at<float>(i));
        case types::Kind::I64:
            return static_cast<double>(data->at<int64_t>(i));
        case types::Kind::I32:
            return static_cast<double>(data->at<int32_t>(i));
        case types::Kind::I16:
            return static_cast<double>(data->at<int16_t>(i));
        case types::Kind::I8:
            return static_cast<double>(data->at<int8_t>(i));
        case types::Kind::U64:
            return static_cast<double>(data->at<uint64_t>(i));
        case types::Kind::U32:
            return static_cast<double>(data->at<uint32_t>(i));
        case types::Kind::U16:
            return static_cast<double>(data->at<uint16_t>(i));
        case types::Kind::U8:
            return static_cast<double>(data->at<uint8_t>(i));
        default:
            return 0;
    }
}

/// @brief MovingAvg averages the last count samples, or the samples in the last
/// duration, and outputs one f64 for each input sample.
class MovingAvg : public runtime::node::Node {
    struct Sample {
        double value;
        int64_t stamp;
    };

    runtime::state::Node state;
    types::Kind kind;
    size_t input_idx;
    /// @brief the samples of the average, oldest first.
    std::deque<Sample> window;
    MovingSum sum;
    /// @brief true once next reported an invalid live window, so it reports once.
    bool reported = false;

public:
    MovingAvg(runtime::state::Node &&state, types::Kind kind, size_t input_idx):
        state(std::move(state)), kind(kind), input_idx(input_idx) {}

    x::errors::Error next(runtime::node::Context &ctx) override {
        if (!this->state.refresh_inputs() || this->state.input_stale(this->input_idx))
            return x::errors::NIL;
        const auto count = this->state.numeric_input<int64_t>("count");
        const auto duration = x::telem::TimeSpan(
            this->state.numeric_input<int64_t>("duration")
        );
        if (!valid_window(count, duration)) {
            if (!this->reported)
                ctx.report_error(x::errors::Error(x::errors::VALIDATION, WINDOW_ERROR));
            this->reported = true;
            return x::errors::NIL;
        }
        this->reported = false;
        const auto &input_data = this->state.input(this->input_idx);
        const auto &input_time = this->state.input_time(this->input_idx);
        const auto n = input_data->size();
        if (n == 0) return x::errors::NIL;
        const bool timed = this->state.has_time(this->input_idx);
        auto &output = this->state.output(0);
        auto &output_time = this->state.output_time(0);
        output->resize(n);
        output_time->resize(n);
        for (size_t i = 0; i < n; i++) {
            const auto idx = static_cast<int>(i);
            const int64_t stamp = timed ? input_time->at<int64_t>(idx)
                                        : ctx.cycle.now.nanoseconds();
            this->evict(count, duration, stamp);
            const double value = sample_as_f64(this->kind, input_data, idx);
            this->window.push_back({value, stamp});
            this->sum.add(value);
            output->set(idx, this->sum.mean(this->window.size()));
            output_time->set(idx, stamp);
        }
        output->alignment = input_data->alignment;
        output->time_range = input_data->time_range;
        output_time->alignment = input_data->alignment;
        output_time->time_range = input_data->time_range;
        this->state.emit(ctx.mark_changed, 0);
        return x::errors::NIL;
    }

    void reset(runtime::node::Context &) override {
        this->state.reset();
        this->window.clear();
        this->sum = MovingSum();
        this->reported = false;
    }

    [[nodiscard]] bool is_output_truthy(size_t output_idx) const override {
        return this->state.is_output_truthy(output_idx);
    }

private:
    /// @brief drops the samples that leave the window when a sample stamped stamp
    /// joins it.
    void evict(const int64_t count, const x::telem::TimeSpan duration, int64_t stamp) {
        while (!this->window.empty() &&
               (count > 0
                    ? std::cmp_greater_equal(this->window.size(), count)
                    : stamp - this->window.front().stamp >= duration.nanoseconds())) {
            this->sum.remove(this->window.front().value);
            this->window.pop_front();
        }
        if (this->window.empty()) this->sum = MovingSum();
    }
};

/// @brief the product of a cutoff and a sample period at and above which the cutoff
/// is near the Nyquist frequency.
inline constexpr double NYQUIST_RATIO = 0.49;
/// @brief the number of time steps in a row with the cutoff near the Nyquist frequency
/// at which a filter warns, so one long gap in the data does not warn.
inline constexpr int NYQUIST_RUN = 3;

enum class FilterKind { LowPass, HighPass, BandPass };

/// @brief returns the filter kind of a node type, or nothing for a type that is not a
/// filter.
inline std::optional<FilterKind> filter_kind(const std::string &node_type) {
    if (node_type == "low_pass") return FilterKind::LowPass;
    if (node_type == "high_pass") return FilterKind::HighPass;
    if (node_type == "band_pass") return FilterKind::BandPass;
    return std::nullopt;
}

inline std::string filter_name(const FilterKind kind) {
    switch (kind) {
        case FilterKind::LowPass:
            return "low_pass";
        case FilterKind::HighPass:
            return "high_pass";
        default:
            return "band_pass";
    }
}

/// @brief Cutoffs holds the cutoffs of a filter in Hz.
struct Cutoffs {
    double cutoff = 0;
    double low = 0;
    double high = 0;

    /// @brief reads the cutoffs of a filter of the given kind from state.
    static Cutoffs read(const runtime::state::Node &state, const FilterKind kind) {
        if (kind == FilterKind::BandPass)
            return {
                .low = state.numeric_input<double>("low"),
                .high = state.numeric_input<double>("high"),
            };
        return {.cutoff = state.numeric_input<double>("cutoff")};
    }

    /// @brief returns a validation error when a cutoff of kind is not positive and
    /// finite, or when the low cutoff of band_pass is not below its high cutoff.
    [[nodiscard]] x::errors::Error check(const FilterKind kind) const {
        const auto valid = [](const double v) { return v > 0 && !std::isinf(v); };
        const auto name = filter_name(kind);
        if (kind != FilterKind::BandPass) {
            if (valid(this->cutoff)) return x::errors::NIL;
            return x::errors::Error(
                x::errors::VALIDATION,
                name + " cutoff must be positive and finite"
            );
        }
        if (!valid(this->low))
            return x::errors::Error(
                x::errors::VALIDATION,
                name + " low must be positive and finite"
            );
        if (!valid(this->high))
            return x::errors::Error(
                x::errors::VALIDATION,
                name + " high must be positive and finite"
            );
        if (this->low >= this->high)
            return x::errors::Error(
                x::errors::VALIDATION,
                name + " high must be above low"
            );
        return x::errors::NIL;
    }

    /// @brief returns the highest cutoff of kind.
    [[nodiscard]] double top(const FilterKind kind) const {
        return kind == FilterKind::BandPass ? this->high : this->cutoff;
    }
};

/// @brief LowPass is one first-order low-pass stage in exponential form.
struct LowPass {
    double y = 0;
    bool primed = false;

    /// @brief folds x, sampled dt seconds after the last sample, into the stage at the
    /// cutoff fc, and returns the output. The first sample primes the stage to x.
    double next(const double x, const double fc, const double dt) {
        if (!this->primed) {
            this->y = x;
            this->primed = true;
            return x;
        }
        this->y += -std::expm1(-2 * std::numbers::pi * fc * dt) * (x - this->y);
        return this->y;
    }
};

/// @brief Filter applies a first-order low-pass, high-pass, or band-pass filter, and
/// outputs one f64 for each input sample. It uses the time step of each sample, so
/// uneven sample rates stay correct.
class Filter : public runtime::node::Node {
    runtime::state::Node state;
    types::Kind kind;
    FilterKind filter;
    size_t input_idx;
    /// @brief first is the low-pass stage of every kind. second is the low-pass stage
    /// at the high cutoff of band_pass.
    LowPass first, second;
    /// @brief the latest stamp of a finite sample.
    int64_t last = 0;
    /// @brief the last output for a finite sample.
    double out = 0;
    /// @brief the number of time steps in a row with the top cutoff near the Nyquist
    /// frequency.
    int nyquist_steps = 0;
    /// @brief true once next reported invalid live cutoffs, so it reports once until
    /// they are valid again.
    bool invalid_reported = false;
    /// @brief true once next reported a cutoff near the Nyquist frequency, so it
    /// reports once until a reset.
    bool nyquist_reported = false;

public:
    Filter(
        runtime::state::Node &&state,
        const types::Kind kind,
        const FilterKind filter,
        const size_t input_idx
    ):
        state(std::move(state)), kind(kind), filter(filter), input_idx(input_idx) {}

    x::errors::Error next(runtime::node::Context &ctx) override {
        if (!this->state.refresh_inputs() || this->state.input_stale(this->input_idx))
            return x::errors::NIL;
        const auto c = Cutoffs::read(this->state, this->filter);
        if (const auto err = c.check(this->filter)) {
            if (!this->invalid_reported) ctx.report_error(err);
            this->invalid_reported = true;
            return x::errors::NIL;
        }
        this->invalid_reported = false;
        const auto &input_data = this->state.input(this->input_idx);
        const auto &input_time = this->state.input_time(this->input_idx);
        const auto n = input_data->size();
        if (n == 0) return x::errors::NIL;
        const bool timed = this->state.has_time(this->input_idx);
        auto &output = this->state.output(0);
        auto &output_time = this->state.output_time(0);
        output->resize(n);
        output_time->resize(n);
        for (size_t i = 0; i < n; i++) {
            const auto idx = static_cast<int>(i);
            const int64_t stamp = timed ? input_time->at<int64_t>(idx)
                                        : ctx.cycle.now.nanoseconds();
            const double x = sample_as_f64(this->kind, input_data, idx);
            output->set(idx, this->step(ctx, x, stamp, c));
            output_time->set(idx, stamp);
        }
        output->alignment = input_data->alignment;
        output->time_range = input_data->time_range;
        output_time->alignment = input_data->alignment;
        output_time->time_range = input_data->time_range;
        this->state.emit(ctx.mark_changed, 0);
        return x::errors::NIL;
    }

    void reset(runtime::node::Context &) override {
        this->state.reset();
        this->first = LowPass();
        this->second = LowPass();
        this->last = 0;
        this->out = 0;
        this->nyquist_steps = 0;
        this->invalid_reported = false;
        this->nyquist_reported = false;
    }

    [[nodiscard]] bool is_output_truthy(size_t output_idx) const override {
        return this->state.is_output_truthy(output_idx);
    }

private:
    /// @brief filters x, stamped stamp, and returns the output.
    double step(
        runtime::node::Context &ctx,
        const double x,
        const int64_t stamp,
        const Cutoffs &c
    ) {
        if (!std::isfinite(x)) return x;
        double dt = 0;
        if (this->first.primed) {
            if (stamp <= this->last) return this->out;
            dt = static_cast<double>(stamp - this->last) / 1e9;
            this->warn_near_nyquist(ctx, c, dt);
        }
        this->last = stamp;
        switch (this->filter) {
            case FilterKind::LowPass:
                this->out = this->first.next(x, c.cutoff, dt);
                break;
            case FilterKind::HighPass:
                this->out = x - this->first.next(x, c.cutoff, dt);
                break;
            default:
                this->out = this->second
                                .next(x - this->first.next(x, c.low, dt), c.high, dt);
        }
        return this->out;
    }

    /// @brief reports, once until a reset, a top cutoff that is at or above
    /// NYQUIST_RATIO of the sample rate for NYQUIST_RUN time steps in a row. dt is the
    /// current time step in seconds.
    void
    warn_near_nyquist(runtime::node::Context &ctx, const Cutoffs &c, const double dt) {
        const double fc = c.top(this->filter);
        if (fc * dt < NYQUIST_RATIO) {
            this->nyquist_steps = 0;
            return;
        }
        this->nyquist_steps++;
        if (this->nyquist_reported || this->nyquist_steps < NYQUIST_RUN) return;
        this->nyquist_reported = true;
        std::array<char, 256> msg{};
        std::snprintf(
            msg.data(),
            msg.size(),
            "The %s cutoff of %.6g Hz is 0.49 or more times the %.6g Hz sample rate, so "
            "the filter has almost no effect. Lower the cutoff or sample faster.",
            filter_name(this->filter).c_str(),
            fc,
            1 / dt
        );
        ctx.report_error(x::errors::Error(runtime::errors::NEAR_NYQUIST, msg.data()));
    }
};

/// @brief ArithmeticBinary applies a binary arithmetic operation (add, subtract,
/// multiply, divide, mod) element-wise to two input series.
class ArithmeticBinary : public runtime::node::Node {
public:
    enum class Op { Add, Subtract, Multiply, Divide, Mod };

private:
    runtime::state::Node state;
    types::Kind kind;
    Op op;
    size_t lhs_idx;
    size_t rhs_idx;

public:
    ArithmeticBinary(
        runtime::state::Node &&state,
        types::Kind kind,
        Op op,
        size_t lhs_idx,
        size_t rhs_idx
    ):
        state(std::move(state)),
        kind(kind),
        op(op),
        lhs_idx(lhs_idx),
        rhs_idx(rhs_idx) {}

    x::errors::Error next(runtime::node::Context &ctx) override {
        if (!this->state.refresh_inputs()) return x::errors::NIL;
        const auto &lhs = this->state.input(this->lhs_idx);
        const auto &rhs = this->state.input(this->rhs_idx);
        x::errors::Error err;
        switch (this->kind) {
            case types::Kind::F64:
                err = this->compute<double>(lhs, rhs);
                break;
            case types::Kind::F32:
                err = this->compute<float>(lhs, rhs);
                break;
            case types::Kind::I64:
                err = this->compute<int64_t>(lhs, rhs);
                break;
            case types::Kind::I32:
                err = this->compute<int32_t>(lhs, rhs);
                break;
            case types::Kind::I16:
                err = this->compute<int16_t>(lhs, rhs);
                break;
            case types::Kind::I8:
                err = this->compute<int8_t>(lhs, rhs);
                break;
            case types::Kind::U64:
                err = this->compute<uint64_t>(lhs, rhs);
                break;
            case types::Kind::U32:
                err = this->compute<uint32_t>(lhs, rhs);
                break;
            case types::Kind::U16:
                err = this->compute<uint16_t>(lhs, rhs);
                break;
            case types::Kind::U8:
                err = this->compute<uint8_t>(lhs, rhs);
                break;
            default:
                break;
        }
        if (err) {
            ctx.report_error(err);
            return x::errors::NIL;
        }
        auto &output = this->state.output(0);
        auto &output_time = this->state.output_time(0);
        // A literal input has no time, so it is never the time source.
        if (const auto time_idx = this->state.time_source_idx(); time_idx < 0)
            this->state.stamp_cycle(ctx.cycle.now, 0);
        else
            output_time->copy_from(
                *this->state.input_time(static_cast<size_t>(time_idx))
            );
        auto alignment = lhs->alignment + rhs->alignment;
        auto time_range = lhs->time_range;
        if (rhs->time_range.start != 0 &&
            (time_range.start == 0 || rhs->time_range.start < time_range.start))
            time_range.start = rhs->time_range.start;
        if (rhs->time_range.end > time_range.end) time_range.end = rhs->time_range.end;
        output->alignment = alignment;
        output->time_range = time_range;
        output_time->alignment = alignment;
        output_time->time_range = time_range;
        this->state.emit(ctx.mark_changed, 0);
        return x::errors::NIL;
    }

    void reset(runtime::node::Context &) override { this->state.reset(); }

    [[nodiscard]] bool is_output_truthy(size_t) const override { return false; }

private:
    template<typename T>
    x::errors::Error
    compute(const runtime::state::Series &lhs, const runtime::state::Series &rhs) {
        if constexpr (std::is_integral_v<T>)
            if (this->op == Op::Divide || this->op == Op::Mod)
                for (size_t i = 0; i < rhs->size(); i++)
                    if (rhs->at<T>(static_cast<int>(i)) == 0)
                        return x::errors::Error(
                            runtime::errors::DIVIDE_BY_ZERO,
                            "The node divided an integer by zero."
                        );
        const auto n = std::max(lhs->size(), rhs->size());
        auto &output = this->state.output(0);
        output->resize(n);
        for (size_t i = 0; i < n; i++) {
            auto a = lhs->at<T>(static_cast<int>(std::min(i, lhs->size() - 1)));
            auto b = rhs->at<T>(static_cast<int>(std::min(i, rhs->size() - 1)));
            T result{};
            switch (this->op) {
                case Op::Add:
                    result = a + b;
                    break;
                case Op::Subtract:
                    result = a - b;
                    break;
                case Op::Multiply:
                    result = a * b;
                    break;
                case Op::Divide:
                    result = div_impl(a, b);
                    break;
                case Op::Mod:
                    result = mod_impl(a, b);
                    break;
            }
            output->set(static_cast<int>(i), result);
        }
        return x::errors::NIL;
    }

    /// @brief divides a by b. A signed integer divided by -1 wraps, so the minimum
    /// value divided by -1 is itself instead of a hardware trap.
    template<typename T>
    static T div_impl(T a, T b) {
        if constexpr (std::is_integral_v<T> && std::is_signed_v<T>)
            if (b == -1)
                return static_cast<T>(-static_cast<std::make_unsigned_t<T>>(a));
        return a / b;
    }

    template<typename T>
    static T mod_impl(T a, T b) {
        if constexpr (std::is_floating_point_v<T>)
            return static_cast<T>(
                std::fmod(static_cast<double>(a), static_cast<double>(b))
            );
        else if constexpr (std::is_signed_v<T>)
            return b == -1 ? T{0} : static_cast<T>(a % b);
        else
            return a % b;
    }
};

/// @brief ArithmeticUnary applies a unary arithmetic operation (neg)
/// element-wise to an input series.
class ArithmeticUnary : public runtime::node::Node {
    runtime::state::Node state;
    types::Kind kind;
    size_t input_idx;

public:
    ArithmeticUnary(runtime::state::Node &&state, types::Kind kind, size_t input_idx):
        state(std::move(state)), kind(kind), input_idx(input_idx) {}

    x::errors::Error next(runtime::node::Context &ctx) override {
        if (!this->state.refresh_inputs()) return x::errors::NIL;
        const auto &input = this->state.input(this->input_idx);
        switch (this->kind) {
            case types::Kind::F64:
                this->compute<double>(input);
                break;
            case types::Kind::F32:
                this->compute<float>(input);
                break;
            case types::Kind::I64:
                this->compute<int64_t>(input);
                break;
            case types::Kind::I32:
                this->compute<int32_t>(input);
                break;
            case types::Kind::I16:
                this->compute<int16_t>(input);
                break;
            case types::Kind::I8:
                this->compute<int8_t>(input);
                break;
            default:
                break;
        }
        auto &output = this->state.output(0);
        auto &output_time = this->state.output_time(0);
        // A literal input has no time, so it is never the time source.
        if (const auto time_idx = this->state.time_source_idx(); time_idx < 0)
            this->state.stamp_cycle(ctx.cycle.now, 0);
        else
            output_time = this->state.input_time(static_cast<size_t>(time_idx));
        output->alignment = input->alignment;
        output->time_range = input->time_range;
        output_time->alignment = input->alignment;
        output_time->time_range = input->time_range;
        this->state.emit(ctx.mark_changed, 0);
        return x::errors::NIL;
    }

    void reset(runtime::node::Context &) override { this->state.reset(); }

    [[nodiscard]] bool is_output_truthy(size_t) const override { return false; }

private:
    template<typename T>
    void compute(const runtime::state::Series &input) {
        const auto n = input->size();
        auto &output = this->state.output(0);
        output->resize(n);
        for (size_t i = 0; i < n; i++)
            output->set(static_cast<int>(i), -input->at<T>(i));
    }
};

class Module : public stl::Module {
public:
    [[nodiscard]] std::string module_name() const override { return MODULE_NAME; }

    void bind_to(wasmtime::Linker &linker, wasmtime::Store::Context cx) override {
        bind_float<float>(linker, "f32");
        bind_float<double>(linker, "f64");
        bind_int<uint8_t>(linker, "u8");
        bind_int<uint16_t>(linker, "u16");
        bind_int<uint32_t>(linker, "u32");
        bind_int<uint64_t>(linker, "u64");
        bind_int<int8_t>(linker, "i8");
        bind_int<int16_t>(linker, "i16");
        bind_int<int32_t>(linker, "i32");
        bind_int<int64_t>(linker, "i64");
        bind_neg<int8_t>(linker, "i8");
        bind_neg<int16_t>(linker, "i16");
        bind_neg<int32_t>(linker, "i32");
        bind_neg<int64_t>(linker, "i64");
        bind_neg<float>(linker, "f32");
        bind_neg<double>(linker, "f64");
    }

    [[nodiscard]] bool handles(const std::string &node_type) const override {
        return node_type == "avg" || node_type == "min" || node_type == "max" ||
               node_type == "derivative" || node_type == "moving_avg" ||
               filter_kind(node_type).has_value() || node_type == "add" ||
               node_type == "subtract" || node_type == "multiply" ||
               node_type == "divide" || node_type == "mod" || node_type == "neg";
    }

    /// @brief handles the operators and the deprecated bare reductions.
    [[nodiscard]] bool handles_bare(const std::string &node_type) const override {
        return node_type != "moving_avg" && !filter_kind(node_type) &&
               this->handles(node_type);
    }

    std::pair<std::unique_ptr<runtime::node::Node>, x::errors::Error>
    create(runtime::node::Config &&cfg) override {
        if (!this->handles(cfg.node.type)) return {nullptr, x::errors::NOT_FOUND};

        if (cfg.node.type == "derivative") {
            auto [input_idx, err] = cfg.node.resolve_input(ir::default_input_param);
            if (err) return {nullptr, err};
            const auto kind = cfg.node.inputs[input_idx].type.kind;
            return {
                std::make_unique<Derivative>(std::move(cfg.state), kind, input_idx),
                x::errors::NIL
            };
        }

        if (cfg.node.type == "moving_avg") {
            auto [input_idx, err] = cfg.node.resolve_input(ir::default_input_param);
            if (err) return {nullptr, err};
            const auto kind = cfg.node.inputs[input_idx].type.kind;
            bool var_bound = false;
            for (const auto &p: cfg.node.inputs)
                if ((p.name == "count" || p.name == "duration") &&
                    p.type.kind == types::Kind::VarRef)
                    var_bound = true;
            if (!var_bound &&
                !valid_window(
                    cfg.state.numeric_input<int64_t>("count"),
                    x::telem::TimeSpan(cfg.state.numeric_input<int64_t>("duration"))
                ))
                return {nullptr, x::errors::Error(x::errors::VALIDATION, WINDOW_ERROR)};
            return {
                std::make_unique<MovingAvg>(std::move(cfg.state), kind, input_idx),
                x::errors::NIL
            };
        }

        if (const auto filter = filter_kind(cfg.node.type)) {
            auto [input_idx, err] = cfg.node.resolve_input(ir::default_input_param);
            if (err) return {nullptr, err};
            const auto kind = cfg.node.inputs[input_idx].type.kind;
            bool var_bound = false;
            for (const auto &p: cfg.node.inputs)
                if (p.name != ir::default_input_param &&
                    p.type.kind == types::Kind::VarRef)
                    var_bound = true;
            if (!var_bound)
                if (auto check_err = Cutoffs::read(cfg.state, *filter).check(*filter))
                    return {nullptr, check_err};
            return {
                std::make_unique<Filter>(
                    std::move(cfg.state),
                    kind,
                    *filter,
                    input_idx
                ),
                x::errors::NIL
            };
        }

        if (cfg.node.type == "neg") {
            auto [input_idx, err] = cfg.node.resolve_input(ir::default_input_param);
            if (err) return {nullptr, err};
            const auto kind = cfg.node.inputs[input_idx].type.kind;
            return {
                std::make_unique<ArithmeticUnary>(
                    std::move(cfg.state),
                    kind,
                    input_idx
                ),
                x::errors::NIL
            };
        }

        static const std::unordered_map<std::string, ArithmeticBinary::Op> arith_ops = {
            {"add", ArithmeticBinary::Op::Add},
            {"subtract", ArithmeticBinary::Op::Subtract},
            {"multiply", ArithmeticBinary::Op::Multiply},
            {"divide", ArithmeticBinary::Op::Divide},
            {"mod", ArithmeticBinary::Op::Mod},
        };
        if (auto it = arith_ops.find(cfg.node.type); it != arith_ops.end()) {
            auto [lhs_idx, lhs_err] = cfg.node.resolve_input(ir::lhs_input_param);
            if (lhs_err) return {nullptr, lhs_err};
            auto [rhs_idx, rhs_err] = cfg.node.resolve_input(ir::rhs_input_param);
            if (rhs_err) return {nullptr, rhs_err};
            const auto kind = cfg.node.inputs[lhs_idx].type.kind;
            return {
                std::make_unique<ArithmeticBinary>(
                    std::move(cfg.state),
                    kind,
                    it->second,
                    lhs_idx,
                    rhs_idx
                ),
                x::errors::NIL
            };
        }

        auto op = Aggregator::Op::Max;
        if (cfg.node.type == "avg")
            op = Aggregator::Op::Avg;
        else if (cfg.node.type == "min")
            op = Aggregator::Op::Min;

        auto [input_idx, in_err] = cfg.node.resolve_input(ir::default_input_param);
        if (in_err) return {nullptr, in_err};
        const auto kind = cfg.node.inputs[input_idx].type.kind;

        std::optional<size_t> reset_idx;
        if (cfg.prog.edge_to(ir::Handle(cfg.node.key, RESET_INPUT_PARAM)).has_value()) {
            auto [ri, r_err] = cfg.node.resolve_input(RESET_INPUT_PARAM);
            if (r_err) return {nullptr, r_err};
            reset_idx = ri;
            cfg.state.init_input(
                ri,
                x::mem::make_local_shared<x::telem::Series>(false),
                x::mem::make_local_shared<x::telem::Series>(x::telem::Timestamp(1))
            );
        }

        auto node = std::make_unique<Aggregator>(
            std::move(cfg.state),
            kind,
            op,
            input_idx,
            reset_idx
        );
        return {std::move(node), x::errors::NIL};
    }

private:
    template<typename T>
    static void bind_float(wasmtime::Linker &linker, const std::string &suffix) {
        using W = WasmType<T>::type;
        linker
            .func_wrap(
                MODULE_NAME,
                "pow_" + suffix,
                [](W a, W b) -> W {
                    return static_cast<W>(
                        std::pow(static_cast<T>(a), static_cast<T>(b))
                    );
                }
            )
            .unwrap();
    }

    template<typename T>
    static void bind_int(wasmtime::Linker &linker, const std::string &suffix) {
        using W = WasmType<T>::type;
        linker
            .func_wrap(
                MODULE_NAME,
                "pow_" + suffix,
                [](W a, W b) -> W {
                    return static_cast<W>(
                        int_pow(static_cast<T>(a), static_cast<T>(b))
                    );
                }
            )
            .unwrap();
    }

    template<typename T>
    static void bind_neg(wasmtime::Linker &linker, const std::string &suffix) {
        using W = WasmType<T>::type;
        linker
            .func_wrap(
                MODULE_NAME,
                "neg_" + suffix,
                [](W a) -> W { return static_cast<W>(-static_cast<T>(a)); }
            )
            .unwrap();
    }
};

}
