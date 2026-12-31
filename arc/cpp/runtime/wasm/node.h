// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstring>
#include <optional>
#include <stdexcept>
#include <string>
#include <string_view>
#include <type_traits>
#include <utility>
#include <vector>

#include "x/cpp/errors/errors.h"
#include "x/cpp/mem/local_shared.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/telem/telem.h"

#include "arc/cpp/ir/ir.h"
#include "arc/cpp/runtime/errors/errors.h"
#include "arc/cpp/runtime/node/node.h"
#include "arc/cpp/runtime/state/state.h"
#include "arc/cpp/runtime/wasm/module.h"
#include "arc/cpp/stl/channels/state.h"
#include "arc/cpp/stl/series/state.h"
#include "arc/cpp/stl/strings/state.h"

namespace arc::runtime::wasm {
/// @brief reads sample i of a series of one fixed data type.
using SampleReader = x::telem::SampleValue (*)(const x::telem::Series &, size_t);
/// @brief writes a value to sample i of a series of one fixed data type, as
/// x::telem::Series::set does.
using SampleWriter =
    void (*)(x::telem::Series &, size_t, const x::telem::SampleValue &);

/// @brief returns sample i of a series that holds values of type T. Does not check
/// bounds.
template<typename T>
x::telem::SampleValue read_sample(const x::telem::Series &series, const size_t i) {
    T value;
    std::memcpy(&value, series.data() + (i * sizeof(T)), sizeof(T));
    return value;
}

template<>
inline x::telem::SampleValue
read_sample<x::telem::Timestamp>(const x::telem::Series &series, const size_t i) {
    int64_t value = 0;
    std::memcpy(&value, series.data() + (i * sizeof(value)), sizeof(value));
    return x::telem::Timestamp(value);
}

/// @brief returns the reader of a series of data_type, or nullptr when it has none.
inline SampleReader reader_for(const x::telem::DataType &data_type) {
    if (data_type == x::telem::FLOAT64_T) return &read_sample<double>;
    if (data_type == x::telem::FLOAT32_T) return &read_sample<float>;
    if (data_type == x::telem::INT64_T) return &read_sample<int64_t>;
    if (data_type == x::telem::INT32_T) return &read_sample<int32_t>;
    if (data_type == x::telem::INT16_T) return &read_sample<int16_t>;
    if (data_type == x::telem::INT8_T) return &read_sample<int8_t>;
    if (data_type == x::telem::UINT64_T) return &read_sample<uint64_t>;
    if (data_type == x::telem::UINT32_T) return &read_sample<uint32_t>;
    if (data_type == x::telem::UINT16_T) return &read_sample<uint16_t>;
    if (data_type == x::telem::UINT8_T || data_type == x::telem::BOOLEAN_T)
        return &read_sample<uint8_t>;
    if (data_type == x::telem::TIMESTAMP_T) return &read_sample<x::telem::Timestamp>;
    return nullptr;
}

/// @brief writes value to sample i of a series that holds values of type T. Does not
/// check bounds. When Bool is true, writes 1 for any nonzero value.
/// @throws std::runtime_error if value is a string.
template<typename T, bool Bool = false>
void write_sample(
    x::telem::Series &series,
    const size_t i,
    const x::telem::SampleValue &value
) {
    const T out = std::visit(
        []<typename V>(const V &v) -> T {
            if constexpr (std::is_same_v<V, std::string>)
                throw std::runtime_error(
                    "cannot set string value on non-string series"
                );
            else if constexpr (std::is_same_v<V, x::telem::Timestamp>)
                return Bool ? T(v.nanoseconds() != 0) : static_cast<T>(v.nanoseconds());
            else
                return Bool ? T(v != 0) : static_cast<T>(v);
        },
        value
    );
    std::memcpy(series.data() + (i * sizeof(T)), &out, sizeof(T));
}

/// @brief returns the writer of a series of data_type, or nullptr when it has none.
inline SampleWriter writer_for(const x::telem::DataType &data_type) {
    if (data_type == x::telem::FLOAT64_T) return &write_sample<double>;
    if (data_type == x::telem::FLOAT32_T) return &write_sample<float>;
    if (data_type == x::telem::INT64_T || data_type == x::telem::TIMESTAMP_T)
        return &write_sample<int64_t>;
    if (data_type == x::telem::INT32_T) return &write_sample<int32_t>;
    if (data_type == x::telem::INT16_T) return &write_sample<int16_t>;
    if (data_type == x::telem::INT8_T) return &write_sample<int8_t>;
    if (data_type == x::telem::UINT64_T) return &write_sample<uint64_t>;
    if (data_type == x::telem::UINT32_T) return &write_sample<uint32_t>;
    if (data_type == x::telem::UINT16_T) return &write_sample<uint16_t>;
    if (data_type == x::telem::UINT8_T) return &write_sample<uint8_t>;
    if (data_type == x::telem::BOOLEAN_T) return &write_sample<uint8_t, true>;
    return nullptr;
}

class Node : public node::Node {
    ir::Node ir;
    state::Node state;
    Module::Function func;
    std::vector<x::telem::SampleValue> inputs;
    std::vector<Module::Function::Result> results;
    std::vector<int> offsets;
    /// @brief a run writes each output and its time here, and swaps them into the
    /// state only when it ends without a trap. Downstream nodes share the state
    /// outputs, so an output that a run does not write keeps its last value. The
    /// swap gives the old buffers back for the next run.
    std::vector<x::telem::Series> scratch;
    std::vector<x::telem::Series> scratch_time;
    /// @brief marks the inputs that the guest takes as a handle to a str or a series.
    std::vector<bool> handle_inputs;
    /// @brief the data type of the elements of each input that is a series.
    std::vector<std::optional<x::telem::DataType>> elements;
    /// @brief views each sample of each streamed handle input in this cycle.
    std::vector<std::vector<std::string_view>> samples;
    std::vector<bool> chan_inputs;
    std::vector<bool> var_inputs;
    /// @brief marks the outputs that the guest gives as a handle to a str or a series.
    std::vector<bool> handle_outputs;
    std::vector<bool> series_outputs;
    std::vector<SampleReader> readers;
    std::vector<SampleWriter> writers;
    std::shared_ptr<stl::strings::State> str_state;
    std::shared_ptr<stl::series::State> series_state;
    std::shared_ptr<stl::channels::State> channels;
    /// @brief gives the outputs the bounds of the input that stamps them. See
    /// ModuleConfig::inputs_joined.
    bool inputs_joined;
    /// @brief true when the function runs once for each batch of its inputs, and gets
    /// the last sample of each. See ONCE_SUFFIX.
    bool once;
    /// @brief marks a node with no $sel input.
    static constexpr size_t NO_SEL = ~size_t{0};
    size_t sel_idx = NO_SEL;

    /// @brief reports whether any input other than $sel has unconsumed data.
    [[nodiscard]] bool data_fresh() const {
        for (size_t i = 0; i < this->ir.inputs.size(); i++) {
            if (i == this->sel_idx || !this->ir.inputs[i].value.is_null() ||
                this->chan_inputs[i] || this->var_inputs[i])
                continue;
            if (this->state.input_fresh(i)) return true;
        }
        return false;
    }

public:
    Node(
        const ir::IR &prog,
        const ir::Node &node,
        state::Node &&state,
        Module::Function func,
        Module &mod
    ):
        ir(node),
        state(std::move(state)),
        func(std::move(func)),
        str_state(mod.strings()),
        series_state(mod.series()),
        channels(mod.channels()),
        inputs_joined(mod.inputs_joined()),
        once(mod.has_func(node.type + ONCE_SUFFIX)) {
        const auto &func_ir = prog.function(node.type);
        this->inputs.resize(node.inputs.size());
        this->offsets.resize(node.outputs.size());
        this->scratch.reserve(node.outputs.size());
        this->scratch_time.reserve(node.outputs.size());
        for (size_t i = 0; i < node.outputs.size(); i++) {
            this->scratch.emplace_back(x::telem::TIMESTAMP_T, 0);
            this->scratch_time.emplace_back(x::telem::TIMESTAMP_T, 0);
        }
        this->var_inputs.resize(node.inputs.size());
        for (size_t i = 0; i < node.inputs.size(); i++)
            this->var_inputs[i] = node.inputs[i].type.kind == types::Kind::VarRef;
        this->handle_inputs.resize(func_ir.inputs.size());
        this->elements.resize(func_ir.inputs.size());
        this->samples.resize(func_ir.inputs.size());
        this->chan_inputs.resize(func_ir.inputs.size());
        for (size_t i = 0; i < func_ir.inputs.size(); i++) {
            const auto &type = func_ir.inputs[i].type;
            this->handle_inputs[i] = types::is_handle(type);
            if (type.kind == types::Kind::Series && type.elem.has_value())
                this->elements[i] = type.elem->telem();
            this->chan_inputs[i] = type.kind == types::Kind::Chan;
        }
        this->handle_outputs.resize(func_ir.outputs.size());
        this->series_outputs.resize(func_ir.outputs.size());
        for (size_t i = 0; i < func_ir.outputs.size(); i++) {
            const auto &type = func_ir.outputs[i].type;
            this->handle_outputs[i] = types::is_handle(type);
            this->series_outputs[i] = type.kind == types::Kind::Series;
        }
        if (const auto [idx, err] = this->state.resolve_input("$sel"); !err)
            this->sel_idx = idx;
    }

    /// @brief runs the function over its fresh inputs, then reports the first body
    /// write that did not convert to its channel's data type.
    x::errors::Error next(node::Context &ctx) override {
        const auto err = this->run(ctx);
        if (const auto write_err = this->channels->take_write_error())
            ctx.report_error(write_err);
        return err;
    }

    void reset(node::Context &) override {
        this->state.reset();
        this->state.clear_node(this->ir.key);
    }

    void deactivate() override { this->channels->clear_node(this->ir.key); }

    [[nodiscard]] bool is_output_truthy(size_t output_idx) const override {
        return state.is_output_truthy(output_idx);
    }

private:
    /// @brief returns the index of the streamed input whose last sample has the latest
    /// timestamp, or -1 when no input is streamed. A fresh input wins a tie.
    [[nodiscard]] int64_t latest_input() const {
        auto latest = x::telem::Timestamp(0);
        int64_t idx = -1;
        for (size_t i = 0; i < this->ir.inputs.size(); i++) {
            if (!this->ir.inputs[i].value.is_null() || this->chan_inputs[i] ||
                this->var_inputs[i])
                continue;
            const auto stamp = this->state.input_time(i)->at<x::telem::Timestamp>(-1);
            if (idx < 0 || stamp > latest ||
                (stamp == latest && !this->state.input_stale(i) &&
                 this->state.input_stale(idx))) {
                latest = stamp;
                idx = static_cast<int64_t>(i);
            }
        }
        return idx;
    }

    /// @brief returns a new handle to the value of handle input i that sample holds. A
    /// series is a copy, so a write to it does not reach another reader of the edge.
    int32_t input_handle(const size_t i, const std::string_view sample) {
        if (const auto &element = this->elements[i]; element.has_value())
            return static_cast<int32_t>(
                this->series_state->store(stl::series::unpack(*element, sample))
            );
        return static_cast<int32_t>(this->str_state->create(std::string(sample)));
    }

    /// @brief returns the series that the handle of a result names, or nullptr.
    [[nodiscard]] const x::telem::Series *
    result_series(const x::telem::SampleValue &value) const {
        return std::as_const(*this->series_state)
            .get(static_cast<uint32_t>(std::get<int32_t>(value)));
    }

    /// @brief reports the error of the call that computes sample i of count.
    void report(
        node::Context &ctx,
        const x::errors::Error &err,
        const int i,
        const int64_t count
    ) const {
        ctx.report_error(
            x::errors::Error(
                err,
                "WASM execution failed in node " + this->ir.key + " at sample " +
                    std::to_string(i) + "/" + std::to_string(count) + ": " + err.data()
            )
        );
    }

    x::errors::Error run(node::Context &ctx) {
        // A $sel-only change re-points without emitting; the value fires on the
        // next input.
        if (this->sel_idx != NO_SEL && !this->data_fresh()) {
            this->state.refresh_inputs();
            return x::errors::NIL;
        }

        if (!state.refresh_inputs()) return x::errors::NIL;

        // A KindChan param holds the key of the channel the body targets. The key
        // is edge-fed and can rebind at runtime, so re-read the latest each pass.
        for (size_t i = 0; i < this->ir.inputs.size(); i++) {
            if (!this->chan_inputs[i] || !this->ir.inputs[i].value.is_null()) continue;
            const auto t = this->state.ref_input(i);
            if (t == nullptr || t->empty()) return x::errors::NIL;
            this->inputs[i] = t->at<uint32_t>(-1);
        }

        // A var input references a variable's node; re-read the latest each pass.
        for (size_t i = 0; i < this->ir.inputs.size(); i++) {
            if (!this->var_inputs[i]) continue;
            const auto t = this->state.ref_input(i);
            if (t == nullptr || t->empty()) return x::errors::NIL;
            if (this->elements[i].has_value()) {
                // Each sample gets its own handle, so a write to the series does not
                // reach the next sample.
                t->view_samples(this->samples[i]);
                this->samples[i] = {this->samples[i].back()};
            } else if (this->handle_inputs[i])
                this->inputs[i] = this->input_handle(i, t->at<std::string>(-1));
            else
                this->inputs[i] = t->at(-1);
        }

        int64_t max_length = 0;
        int64_t longest_input_idx = -1;
        for (size_t i = 0; i < this->ir.inputs.size(); i++) {
            if (!this->ir.inputs[i].value.is_null() || this->chan_inputs[i] ||
                this->var_inputs[i])
                continue;
            const auto inp = this->state.input(i);
            const auto data_len = static_cast<int64_t>(inp->size());
            // A fresh input wins a tie, so stamps come from new data.
            if (data_len > max_length ||
                (data_len == max_length && !this->state.input_stale(i) &&
                 this->state.input_stale(longest_input_idx))) {
                max_length = data_len;
                longest_input_idx = static_cast<int64_t>(i);
            }
        }

        // With no edge-fed inputs, the node executes once over its literal inputs.
        if (longest_input_idx < 0) max_length = 1;
        if (max_length <= 0) return x::errors::NIL;
        auto stamp_input_idx = longest_input_idx;
        if (this->once) {
            max_length = 1;
            stamp_input_idx = this->latest_input();
        }
        for (auto &offset: this->offsets)
            offset = 0;

        // A handle output has a variable length, so its samples go to an empty buffer.
        // Numeric outputs are pre-sized here so set() can do fixed-stride writes per
        // sample.
        for (size_t i = 0; i < this->ir.outputs.size(); i++) {
            if (this->handle_outputs[i]) {
                const auto &data_type = this->state.output(i)->data_type();
                if (this->scratch[i].data_type() != data_type)
                    this->scratch[i] = x::telem::Series(data_type, 0);
                this->scratch[i].clear();
            } else {
                size_scratch(this->scratch[i], *this->state.output(i), max_length);
            }
            size_scratch(
                this->scratch_time[i],
                *this->state.output_time(i),
                max_length
            );
        }

        // Copy alignment and time range from inputs to outputs. When the inputs are
        // joined, the outputs take the bounds of the input that stamps them. Otherwise
        // the output alignment is the sum of the input alignments. It rises while every
        // input rises, and a change of domain in one input can step it down.
        x::telem::Alignment alignment_sum;
        x::telem::TimeRange time_range{x::telem::Timestamp(0), x::telem::Timestamp(0)};
        if (this->inputs_joined && stamp_input_idx >= 0) {
            const auto &input = this->state.input(stamp_input_idx);
            alignment_sum = input->alignment;
            time_range = input->time_range;
        } else
            for (size_t i = 0; i < this->ir.inputs.size(); i++) {
                if (!this->ir.inputs[i].value.is_null() || this->chan_inputs[i] ||
                    this->var_inputs[i])
                    continue;
                const auto &input = this->state.input(i);
                alignment_sum += input->alignment;
                if (time_range.start == x::telem::Timestamp(0) ||
                    input->time_range.start < time_range.start)
                    time_range.start = input->time_range.start;
                if (input->time_range.end > time_range.end)
                    time_range.end = input->time_range.end;
            }

        state::Series stamp_input_time;
        if (stamp_input_idx >= 0)
            stamp_input_time = this->state.input_time(stamp_input_idx);

        // Dispatcher drivers alternate; no input's time is honest, so stamp the
        // clock.
        const bool clock_stamp = stamp_input_idx < 0 || this->sel_idx != NO_SEL;
        auto clock_first = x::telem::Timestamp(0);
        if (clock_stamp)
            clock_first = ctx.reserve_stamps(static_cast<size_t>(max_length));

        this->state.set_current_node_key(this->ir.key);
        this->channels->set_reserve_stamps(ctx.reserve_stamps);
        this->channels->set_node(this->ir.key);

        bool trapped = false;
        bool batched = false;
        if (auto *batch = this->func.batch();
            batch != nullptr && max_length > 1 && !this->handle_outputs[0]) {
            std::vector<const x::telem::Series *> series(this->ir.inputs.size());
            for (size_t j = 0; j < this->ir.inputs.size(); j++)
                if (this->ir.inputs[j].value.is_null())
                    series[j] = this->state.input(j).get();
            const auto count = static_cast<size_t>(max_length);
            const auto [ran, err] = batch->call(series, count, this->scratch[0]);
            batched = ran;
            if (err.matches(errors::INTERRUPTED)) return x::errors::NIL;
            if (err) {
                ctx.report_error(
                    x::errors::Error(
                        err,
                        "WASM execution failed in node " + this->ir.key + " over " +
                            std::to_string(max_length) + " samples: " + err.data()
                    )
                );
                trapped = true;
            } else if (batched) {
                auto *stamps = reinterpret_cast<int64_t *>(
                    this->scratch_time[0].data()
                );
                for (size_t i = 0; i < count; i++)
                    stamps[i] = clock_stamp
                                  ? (clock_first + static_cast<int64_t>(i))
                                        .nanoseconds()
                                  : stamp_input_time
                                        ->at<x::telem::Timestamp>(static_cast<int>(i))
                                        .nanoseconds();
                this->offsets[0] = static_cast<int>(count);
            }
        }
        if (!batched) {
            this->readers.resize(this->ir.inputs.size());
            for (size_t j = 0; j < this->ir.inputs.size(); j++) {
                if (!this->ir.inputs[j].value.is_null() || this->chan_inputs[j] ||
                    this->var_inputs[j])
                    continue;
                const auto &input = *this->state.input(j);
                // A variable-length series finds a sample by a scan from its start, so
                // the loop must not index it per sample.
                if (this->handle_inputs[j])
                    input.view_samples(this->samples[j]);
                else
                    this->readers[j] = reader_for(input.data_type());
            }
            this->writers.resize(this->ir.outputs.size());
            for (size_t j = 0; j < this->ir.outputs.size(); j++)
                this->writers[j] = writer_for(this->state.output(j)->data_type());
        }
        size_t series_taken = 0;
        size_t series_given = 0;
        for (int i = 0; !batched && i < max_length; i++) {
            const auto mark = this->series_state->mark();
            for (size_t j = 0; j < this->ir.inputs.size(); j++) {
                if (this->var_inputs[j] && this->elements[j].has_value()) {
                    const auto sample = this->samples[j].front();
                    series_taken += sample.size();
                    this->inputs[j] = this->input_handle(j, sample);
                    continue;
                }
                if (!this->ir.inputs[j].value.is_null() || this->chan_inputs[j] ||
                    this->var_inputs[j])
                    continue;
                const auto &input_series = this->state.input(j);
                const auto input_len = static_cast<int>(input_series->size());
                const auto idx = this->once ? input_len - 1 : i % input_len;
                if (this->handle_inputs[j]) {
                    const auto sample = this->samples[j][idx];
                    if (this->elements[j].has_value()) series_taken += sample.size();
                    this->inputs[j] = this->input_handle(j, sample);
                } else {
                    this->inputs[j] = this->readers[j] != nullptr
                                        ? this->readers[j](*input_series, idx)
                                        : input_series->at(idx);
                }
            }

            this->channels->start_run();
            const auto err = this->func.call(this->inputs, this->results);
            if (err.matches(errors::INTERRUPTED)) return x::errors::NIL;
            if (err) {
                this->report(ctx, err, i, max_length);
                trapped = true;
                break;
            }

            x::telem::Timestamp ts{};
            if (clock_stamp)
                ts = clock_first + static_cast<int64_t>(i);
            else
                ts = stamp_input_time->at<x::telem::Timestamp>(this->once ? -1 : i);

            for (size_t j = 0; j < results.size(); j++) {
                const auto &[value, changed] = results[j];
                if (!changed) continue;
                if (this->series_outputs[j]) {
                    const auto *series = this->result_series(value);
                    if (series == nullptr) continue;
                    series_given += series->byte_size();
                    this->scratch[j].write_bytes(
                        {reinterpret_cast<const char *>(series->data()),
                         series->byte_size()}
                    );
                } else if (this->handle_outputs[j]) {
                    // WASM returned an i32 string handle; materialize it
                    // to its actual string value, mirroring the input-side
                    // conversion above.
                    const auto handle = static_cast<uint32_t>(std::get<int32_t>(value));
                    this->scratch[j].write_bytes(this->str_state->get(handle));
                } else if (this->writers[j] != nullptr) {
                    this->writers[j](this->scratch[j], this->offsets[j], value);
                } else {
                    this->scratch[j].set(this->offsets[j], value);
                }
                const auto stamp = ts.nanoseconds();
                std::memcpy(
                    this->scratch_time[j].data() +
                        (static_cast<size_t>(this->offsets[j]) * sizeof(stamp)),
                    &stamp,
                    sizeof(stamp)
                );
                this->offsets[j]++;
            }
            this->series_state->release(mark);
            if (series_given > series_taken + stl::series::MAX_BYTES) {
                const x::errors::Error limit(
                    errors::WASM_TRAP,
                    "program made too many series in one cycle"
                );
                this->report(ctx, limit, i, max_length);
                trapped = true;
                break;
            }
        }

        // A trap drops the cycle, so output never depends on where it landed.
        if (trapped) {
            this->clear_outputs();
            return x::errors::NIL;
        }
        for (size_t j = 0; j < this->ir.outputs.size(); j++) {
            const auto off = this->offsets[j];
            if (off == 0) continue;
            auto &out = this->state.output(j);
            auto &out_time = this->state.output_time(j);
            if (!this->handle_outputs[j]) this->scratch[j].resize(off);
            std::swap(*out, this->scratch[j]);
            this->scratch_time[j].resize(off);
            std::swap(*out_time, this->scratch_time[j]);
            out->alignment = alignment_sum;
            out->time_range = time_range;
            out_time->alignment = alignment_sum;
            out_time->time_range = time_range;
            this->state.emit(ctx.mark_changed, j);
        }
        ctx.mark_done();

        return x::errors::NIL;
    }

    /// @brief gives each output a new empty series, so a call that takes one as an
    /// argument does not run on an old value. A reader that holds the old series keeps
    /// it.
    void clear_outputs() const {
        for (size_t i = 0; i < this->ir.outputs.size(); i++) {
            auto &out = this->state.output(i);
            out = x::mem::make_local_shared<x::telem::Series>(out->data_type(), 0);
            auto &time = this->state.output_time(i);
            time = x::mem::make_local_shared<x::telem::Series>(
                x::telem::TIMESTAMP_T,
                0
            );
        }
    }

    /// @brief sizes scratch to n samples of the data type of out.
    static void
    size_scratch(x::telem::Series &scratch, const x::telem::Series &out, size_t n) {
        if (scratch.data_type() != out.data_type())
            scratch = x::telem::Series(out.data_type(), n);
        scratch.resize(n);
    }
};
}
