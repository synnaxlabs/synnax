// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstdint>
#include <map>
#include <memory>
#include <optional>
#include <span>
#include <string>
#include <string_view>
#include <utility>
#include <vector>

#include "absl/log/log.h"
#include "wasmtime.hh"

#include "x/cpp/errors/errors.h"
#include "x/cpp/mem/local_shared.h"
#include "x/cpp/telem/convert.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/telem/telem.h"

#include "arc/cpp/ir/ir.h"
#include "arc/cpp/runtime/node/node.h"
#include "arc/cpp/stl/channels/state.h"
#include "arc/cpp/stl/series/state.h"
#include "arc/cpp/stl/stl.h"
#include "arc/cpp/stl/strings/state.h"
#include "arc/cpp/types/types.h"

namespace arc::stl::channels {

inline constexpr const char *MODULE_NAME = "channels";

/// @brief returns the channels of each group that the compiler merged in prog.
inline std::vector<std::vector<types::ChannelKey>> merged_groups(const ir::IR &prog) {
    std::vector<std::vector<types::ChannelKey>> merged;
    if (!prog.time_groups.has_value()) return merged;
    merged.reserve(prog.time_groups->size());
    for (const auto &g: *prog.time_groups)
        merged.push_back(g.channels);
    return merged;
}

/// @brief marks a node whose channel input is not alias-bound.
inline constexpr size_t NO_CHANNEL = ~size_t{0};

/// @brief returns the channel a node currently targets: the binding edge's
/// latest key when present, otherwise the configured key.
inline types::ChannelKey bound_key(
    const runtime::state::Node &s,
    const size_t channel_idx,
    const types::ChannelKey configured
) {
    if (const auto t = s.ref_input(channel_idx); t != nullptr && !t->empty())
        return t->at<uint32_t>(-1);
    return configured;
}

/// @brief returns the index of the first stamp in time at or after stamp, or
/// time.size() when every stamp is earlier.
inline size_t
first_at_or_after(const ::x::telem::Series &time, const ::x::telem::Timestamp stamp) {
    for (size_t j = 0; j < time.size(); j++)
        if (time.at<::x::telem::Timestamp>(j) >= stamp) return j;
    return time.size();
}

/// @brief returns the trap of a read of the channel of key that failed with err.
inline wasmtime::Trap
read_trap(const State &ch, const types::ChannelKey key, const x::errors::Error &err) {
    return wasmtime::Trap(err.wrap(ch.channel_text(key)).data());
}

/// @brief what a source node emits as its data.
enum class Emits : std::uint8_t {
    /// @brief the samples of the channel, in the data type of the output.
    Data,
    /// @brief the stamps of the samples of the channel.
    Time,
};

/// @brief Source node that reads from a channel and outputs the data in the data type
/// of its output, or the stamps of the data. It fires on each series of the channel
/// once, in the order the program ingested them.
class On : public runtime::node::Node {
    runtime::state::Node state;
    std::shared_ptr<State> channels;
    types::ChannelKey key;
    types::ChannelKey curr_key;
    ::x::telem::DataType data_type;
    Emits emits;
    /// @brief channel_idx is the channel ref input's index; NO_CHANNEL when not
    /// alias-bound.
    size_t channel_idx;
    /// @brief the ingest number after the last series of the bound channel that the
    /// node took or dropped. Only a series at or after it can fire.
    std::uint64_t cursor = 0;
    /// @brief the highest end alignment that the node took or dropped in its current
    /// stretch, the high 32 bits of mark, on mark_clock. A series of that clock in that
    /// stretch can fire only from mark on.
    ::x::telem::Alignment mark{0};
    /// @brief the clock of the series that set the mark. A series of another clock
    /// starts the mark again.
    types::ChannelKey mark_clock = 0;
    /// @brief the writer of the series that set the mark, when it has a group time,
    /// else zero. A series of another writer starts the mark again, as each writer
    /// aligns its groups with no clock on its own.
    std::uint64_t mark_writer = 0;
    /// @brief bounds the stretches of a bound clock that the node holds.
    static constexpr size_t MAX_STRETCHES = 64;
    /// @brief the highest end alignment that the node took or dropped in each of up to
    /// MAX_STRETCHES stretches of a bound clock: the current one and the highest of the
    /// others. Another writer can bring the stamps of an earlier stretch again, and the
    /// mark holds only the current stretch.
    std::map<std::uint32_t, ::x::telem::Alignment> stretches;
    /// @brief the cycle stamp of the last reset. Samples stamped earlier were taken
    /// before the stage was entered and are dropped.
    ::x::telem::Timestamp entry_stamp{0};

    /// @brief returns the alignment after the last sample of s.
    static ::x::telem::Alignment end_of(const ::x::telem::Series &s) {
        return ::x::telem::Alignment(s.alignment.uint64() + s.size());
    }

    /// @brief re-points the source at key. A rebind is not a value:
    /// only values arriving afterward fire
    void rebind_to(const types::ChannelKey key) {
        this->curr_key = key;
        this->mark = ::x::telem::Alignment(0);
        this->mark_clock = 0;
        this->mark_writer = 0;
        this->stretches.clear();
        this->skip_buffered();
    }

    /// @brief moves the cursor and the mark past every buffered series of the bound
    /// channel.
    void skip_buffered() {
        const auto read = this->channels->read_series(this->curr_key);
        this->cursor = read.first + read.data.series.size();
        if (read.data.series.empty()) return;
        this->raise(read.data.series.back(), read.writers.back());
    }

    /// @brief reports whether the mark holds the start of ser, which writer wrote, or,
    /// for a series of a bound clock, whether its own stretch does.
    [[nodiscard]] bool
    marked(const ::x::telem::Series &ser, const std::uint64_t writer) const {
        const auto lower = ser.alignment;
        if (ser.clock == this->curr_key) {
            const auto held = this->stretches.find(lower.domain_index());
            return held != this->stretches.end() &&
                   lower.uint64() < held->second.uint64();
        }
        return ser.clock == this->mark_clock && writer == this->mark_writer &&
               lower.domain_index() == this->mark.domain_index() &&
               lower.uint64() < this->mark.uint64();
    }

    /// @brief moves the mark to the end of ser, which writer wrote, when ser is on
    /// another clock or of another writer, in another stretch, or ends after the mark.
    /// Alignments on two clocks, or of two writers, do not compare.
    void raise(const ::x::telem::Series &ser, const std::uint64_t writer) {
        const auto end = end_of(ser);
        if (ser.clock == this->curr_key) {
            const auto stretch = end.domain_index();
            if (!this->stretches.contains(stretch) &&
                this->stretches.size() == MAX_STRETCHES)
                this->stretches.erase(this->stretches.begin());
            auto &held = this->stretches[stretch];
            if (end.uint64() > held.uint64()) held = end;
            return;
        }
        if (ser.clock != this->mark_clock || writer != this->mark_writer ||
            end.domain_index() != this->mark.domain_index() ||
            end.uint64() > this->mark.uint64()) {
            this->mark = end;
            this->mark_clock = ser.clock;
            this->mark_writer = writer;
        }
    }

    /// @brief returns the data that the node emits for the samples of ser from index
    /// from, whose stamps are time.
    [[nodiscard]] std::pair<::x::telem::Series, x::errors::Error> data_of(
        const ::x::telem::Series &ser,
        const ::x::telem::Series &time,
        const size_t from
    ) const {
        if (from > 0) return this->data_of(tail(ser, from), time, 0);
        // A node of samples skips a series that does not convert, and a function that
        // reads both must get each sample with its own stamp.
        if (this->emits == Emits::Time)
            return {
                time.deep_copy(),
                this->channels->conversion_error(this->curr_key, ser)
            };
        return ::x::telem::convert(ser, this->data_type);
    }

    /// @brief moves the cursor past ser, whose ingest number is number and which
    /// writer wrote, and raises the mark to its end.
    void take(
        const std::uint64_t number,
        const ::x::telem::Series &ser,
        const std::uint64_t writer
    ) {
        this->cursor = number + 1;
        this->raise(ser, writer);
    }

public:
    On(runtime::state::Node &&state,
       std::shared_ptr<State> channels,
       const types::ChannelKey key,
       ::x::telem::DataType data_type,
       const size_t channel_idx,
       const Emits emits = Emits::Data):
        state(std::move(state)),
        channels(std::move(channels)),
        key(key),
        curr_key(key),
        data_type(std::move(data_type)),
        emits(emits),
        channel_idx(channel_idx) {}

    x::errors::Error next(runtime::node::Context &ctx) override {
        if (const auto k = bound_key(this->state, this->channel_idx, this->key);
            k != this->curr_key) {
            this->rebind_to(k);
            return x::errors::NIL;
        }
        auto read = this->channels->read_series(this->curr_key);
        if (!read.ok) return x::errors::NIL;

        Series given, given_time;
        for (size_t i = 0; i < read.data.series.size(); i++) {
            auto &ser = read.data.series[i];
            const auto number = read.first + i;
            const auto writer = read.writers[i];
            if (number < this->cursor) continue;
            if (given != nullptr && (!this->channels->joins_series() || ser.clock == 0))
                break;
            // The samples of ser that fired before.
            std::uint64_t fired = 0;
            if (this->marked(ser, writer)) {
                // A writer of other data can repeat stamps of the bound clock together
                // with stamps that the clock has not brought yet.
                const auto bound = ser.clock == this->curr_key;
                const auto held = bound
                                    ? this->stretches.at(ser.alignment.domain_index())
                                    : this->mark;
                fired = held.uint64() - ser.alignment.uint64();
                if (!bound || fired >= ser.size()) {
                    this->take(number, ser, writer);
                    continue;
                }
                auto rest = tail(ser, fired);
                rest.alignment = held;
                ser = std::move(rest);
            }
            const auto lower = ser.alignment;

            auto time = this->channels->time_of(this->curr_key, i, ctx.reserve_stamps);
            if (!time.has_value()) {
                // A series on a clock can wait for its time, and the state reports it
                // when the time cannot come.
                if (ser.clock == 0)
                    LOG_FIRST_N(WARNING, 10)
                        << "[arc.channels] channel " << this->curr_key
                        << ": the time of writer " << writer
                        << " does not fit the data at alignment " << lower.uint64();
                continue;
            }
            if (fired > 0) time->series = tail(time->series, fired);
            const size_t from = time->arrival
                                  ? 0
                                  : first_at_or_after(time->series, this->entry_stamp);
            if (from == time->series.size()) {
                this->take(number, ser, writer);
                continue;
            }
            auto out_time = from == 0 ? std::move(time->series)
                                      : tail(time->series, from);
            auto [out_data, convert_err] = this->data_of(ser, out_time, from);
            if (convert_err) {
                ctx.report_error(
                    convert_err.wrap(this->channels->channel_text(this->curr_key))
                );
                this->take(number, ser, writer);
                continue;
            }
            out_data.alignment = ::x::telem::Alignment(lower.uint64() + from);
            out_time.alignment = out_data.alignment;
            const auto data = x::mem::make_local_shared<::x::telem::Series>(
                std::move(out_data)
            );
            const auto stamps = x::mem::make_local_shared<::x::telem::Series>(
                std::move(out_time)
            );
            if (given == nullptr) {
                given = data;
                given_time = stamps;
            } else {
                append_series(given, data);
                append_series(given_time, stamps);
            }
            this->take(number, ser, writer);
        }
        if (given == nullptr) return x::errors::NIL;
        this->state.output(0) = std::move(given);
        this->state.output_time(0) = std::move(given_time);
        this->state.emit(ctx.mark_changed, 0);
        return x::errors::NIL;
    }

    /// @brief moves the cursor past every buffered series and the entry stamp to the
    /// current cycle, so a (re-)activated stage only responds to samples taken and
    /// arriving after activation.
    void reset(runtime::node::Context &ctx) override {
        this->state.reset();
        this->entry_stamp = ctx.cycle.now;
        if (const auto k = bound_key(this->state, this->channel_idx, this->key);
            k != this->curr_key) {
            this->rebind_to(k);
            return;
        }
        this->skip_buffered();
    }

    [[nodiscard]] bool is_output_truthy(size_t output_idx) const override {
        return this->state.is_output_truthy(output_idx);
    }
};

/// @brief Sink node that writes input data to a channel.
class Write : public runtime::node::Node {
    runtime::state::Node state;
    std::shared_ptr<State> channels;
    types::ChannelKey key;
    size_t input_idx;
    /// @brief channel_idx is the channel ref input's index; NO_CHANNEL when not
    /// alias-bound.
    size_t channel_idx;
    /// @brief the data type of the elements when the input carries series, else
    /// nullopt.
    std::optional<x::telem::DataType> element;
    /// @brief views each sample of an input that carries series.
    std::vector<std::string_view> samples;
    /// @brief the bytes of the elements of every series of the cycle.
    std::string elements;

    /// @brief buffers data for the channel of k. The elements of a series have no time
    /// of their own, so they get stamps as the writes of a function body do.
    x::errors::Error write(
        const types::ChannelKey k,
        const runtime::state::Series &data,
        const runtime::state::Series &time
    ) {
        if (!this->element.has_value())
            return this->channels->write_value(k, data, time);
        data->view_samples(this->samples);
        // One write converts all of the elements or none.
        this->elements.clear();
        for (const auto sample: this->samples)
            this->elements.append(sample);
        if (this->elements.empty()) return x::errors::NIL;
        this->channels->write_value(
            k,
            x::mem::make_local_shared<x::telem::Series>(
                series::unpack(*this->element, this->elements)
            )
        );
        return this->channels->take_write_error();
    }

public:
    Write(
        runtime::state::Node &&state,
        std::shared_ptr<State> channels,
        const types::ChannelKey key,
        size_t input_idx,
        const size_t channel_idx,
        std::optional<x::telem::DataType> element
    ):
        state(std::move(state)),
        channels(std::move(channels)),
        key(key),
        input_idx(input_idx),
        channel_idx(channel_idx),
        element(std::move(element)) {}

    x::errors::Error next(runtime::node::Context &ctx) override {
        if (!this->state.refresh_inputs()) return x::errors::NIL;
        const auto &data = this->state.input(this->input_idx);
        if (data->empty()) return x::errors::NIL;
        const auto k = bound_key(this->state, this->channel_idx, this->key);
        const auto &time = this->state.input_time(this->input_idx);
        // A length disagreement is an upstream aligner bug. Refuse the write
        // instead of persisting a corrupt index.
        if (time->size() != data->size()) {
            ctx.report_error(
                x::errors::Error(
                    x::errors::INTERNAL,
                    "write to channel " + std::to_string(k) + ": sample count " +
                        std::to_string(data->size()) +
                        " does not match timestamp count " +
                        std::to_string(time->size())
                )
            );
            return x::errors::NIL;
        }
        if (const auto err = this->write(k, data, time)) {
            ctx.report_error(err);
            return x::errors::NIL;
        }
        auto &out = this->state.output(0);
        out->resize(1);
        out->set(0, static_cast<uint8_t>(1));
        out->alignment = data->alignment;
        out->time_range = data->time_range;
        auto &out_time = this->state.output_time(0);
        out_time->resize(1);
        out_time->set(0, time->at<int64_t>(time->size() - 1));
        out_time->alignment = data->alignment;
        out_time->time_range = data->time_range;
        this->state.emit(ctx.mark_changed, 0);
        return x::errors::NIL;
    }

    [[nodiscard]] bool is_output_truthy(size_t output_idx) const override {
        return this->state.is_output_truthy(output_idx);
    }

    void reset(runtime::node::Context &) override { this->state.reset(); }
};

/// @brief the channel that a source or sink node reads or writes.
struct Target {
    /// @brief the configured key of the channel, or zero when alias-bound.
    types::ChannelKey key = 0;
    /// @brief the index of the channel ref input, or NO_CHANNEL when not alias-bound.
    size_t idx = NO_CHANNEL;
};

/// @brief returns the channel that the node of cfg reads or writes: its channel input
/// value, or the binding edge of an alias-bound node.
inline std::pair<Target, x::errors::Error>
resolve_target(const runtime::node::Config &cfg) {
    Target target;
    if (const auto [idx, terr] = cfg.state.resolve_input("channel"); !terr)
        target.idx = idx;
    std::optional<x::telem::SampleValue> ch_sv;
    if (const auto [idx, perr] = cfg.node.resolve_input("channel"); !perr) {
        const auto &ch_param = cfg.node.inputs[idx];
        ch_sv = types::to_sample_value(ch_param.value, ch_param.type);
    }
    // An unbound source or sink requires its channel key as an input value. An
    // alias-bound source or sink takes its key from the binding edge at runtime.
    if (!ch_sv.has_value() && !cfg.state.ref_sourced(target.idx))
        return {
            {},
            x::errors::Error(
                x::errors::VALIDATION,
                "The " + std::string(cfg.node.type) +
                    " node is missing its channel parameter."
            )
        };
    if (ch_sv.has_value()) target.key = x::telem::cast<types::ChannelKey>(*ch_sv);
    return {target, x::errors::NIL};
}

/// @brief creates a source node of the channel of cfg that reads from channels and
/// emits as emits says.
inline std::pair<std::unique_ptr<runtime::node::Node>, x::errors::Error> create_source(
    runtime::node::Config &&cfg,
    std::shared_ptr<State> channels,
    const Emits emits
) {
    auto [target, err] = resolve_target(cfg);
    if (err) return {nullptr, err};
    const auto data_type = cfg.node.outputs[0].type.telem();
    if (!data_type.has_value())
        return {
            nullptr,
            x::errors::Error(
                x::errors::VALIDATION,
                "The " + std::string(cfg.node.type) +
                    " node's output type has no data type."
            )
        };
    return {
        std::make_unique<On>(
            std::move(cfg.state),
            std::move(channels),
            target.key,
            *data_type,
            target.idx,
            emits
        ),
        x::errors::NIL
    };
}

class Module : public stl::Module {
    std::shared_ptr<State> channel;
    std::shared_ptr<series::State> series_state;
    std::shared_ptr<strings::State> str_state;

public:
    Module(
        std::shared_ptr<State> channel,
        std::shared_ptr<series::State> series_state,
        std::shared_ptr<strings::State> str_state
    ):
        channel(std::move(channel)),
        series_state(std::move(series_state)),
        str_state(std::move(str_state)) {}

    [[nodiscard]] bool handles(const std::string &node_type) const override {
        return node_type == "on" || node_type == "write";
    }

    std::pair<std::unique_ptr<runtime::node::Node>, x::errors::Error>
    create(runtime::node::Config &&cfg) override {
        if (!this->handles(cfg.node.type)) return {nullptr, x::errors::NOT_FOUND};
        if (cfg.node.type == "on")
            return create_source(std::move(cfg), this->channel, Emits::Data);
        auto [target, err] = resolve_target(cfg);
        if (err) return {nullptr, err};
        auto [input_idx, in_err] = cfg.node.resolve_input(ir::default_input_param);
        if (in_err) return {nullptr, in_err};
        const auto &type = cfg.node.inputs[input_idx].type;
        std::optional<x::telem::DataType> element;
        if (type.kind == types::Kind::Series && type.elem.has_value())
            element = type.elem->telem();
        return {
            std::make_unique<Write>(
                std::move(cfg.state),
                this->channel,
                target.key,
                input_idx,
                target.idx,
                std::move(element)
            ),
            x::errors::NIL
        };
    }

    void bind_to(wasmtime::Linker &linker, wasmtime::Store::Context cx) override {
        bind_ops<uint8_t>(linker, "u8", x::telem::UINT8_T);
        bind_ops<uint16_t>(linker, "u16", x::telem::UINT16_T);
        bind_ops<uint32_t>(linker, "u32", x::telem::UINT32_T);
        bind_ops<uint64_t>(linker, "u64", x::telem::UINT64_T);
        bind_ops<int8_t>(linker, "i8", x::telem::INT8_T);
        bind_ops<int16_t>(linker, "i16", x::telem::INT16_T);
        bind_ops<int32_t>(linker, "i32", x::telem::INT32_T);
        bind_ops<int64_t>(linker, "i64", x::telem::INT64_T);
        bind_ops<float>(linker, "f32", x::telem::FLOAT32_T);
        bind_ops<double>(linker, "f64", x::telem::FLOAT64_T);
        bind_bool_ops(linker);
        bind_str_ops(linker);
    }

private:
    /// @brief binds the functions that read and write a chan series of dt.
    void bind_series_ops(
        wasmtime::Linker &linker,
        const std::string &suffix,
        const x::telem::DataType &dt
    ) {
        auto ch = this->channel;
        auto ss = this->series_state;
        linker
            .func_wrap(
                MODULE_NAME,
                "read_series_" + suffix,
                [ch, ss, dt](uint32_t channel_id)
                    -> wasmtime::Result<uint32_t, wasmtime::Trap> {
                    auto [samples, err] = ch->read_new(channel_id, dt);
                    if (err) return read_trap(*ch, channel_id, err);
                    return ss->store(std::move(samples));
                }
            )
            .unwrap();
        linker
            .func_wrap(
                MODULE_NAME,
                "write_series_" + suffix,
                [ch, ss](uint32_t channel_id, uint32_t handle) {
                    const auto *samples = ss->get(handle);
                    if (samples == nullptr || samples->empty()) return;
                    ch->write_value(
                        static_cast<types::ChannelKey>(channel_id),
                        x::mem::make_local_shared<x::telem::Series>(
                            samples->shallow_copy()
                        )
                    );
                }
            )
            .unwrap();
    }

    template<typename T>
    void bind_ops(
        wasmtime::Linker &linker,
        const std::string &suffix,
        const x::telem::DataType &dt
    ) {
        using W = WasmType<T>::type;
        this->bind_series_ops(linker, suffix, dt);
        auto ch = this->channel;
        linker
            .func_wrap(
                MODULE_NAME,
                "read_" + suffix,
                [ch](uint32_t channel_id) -> wasmtime::Result<W, wasmtime::Trap> {
                    const auto *last = ch->newest(channel_id);
                    if (last == nullptr || last->empty()) return W{};
                    const auto [value, err] = x::telem::value_as<T>(*last, -1);
                    if (err) return read_trap(*ch, channel_id, err);
                    return static_cast<W>(value);
                }
            )
            .unwrap();
        linker
            .func_wrap(
                MODULE_NAME,
                "write_" + suffix,
                [ch, dt](uint32_t channel_id, W value) {
                    ch->write_channel_typed(
                        static_cast<types::ChannelKey>(channel_id),
                        dt,
                        static_cast<T>(value)
                    );
                }
            )
            .unwrap();
    }

    void bind_bool_ops(wasmtime::Linker &linker) {
        this->bind_series_ops(linker, "bool", x::telem::BOOLEAN_T);
        auto ch = this->channel;
        linker
            .func_wrap(
                MODULE_NAME,
                "read_bool",
                [ch](uint32_t channel_id)
                    -> wasmtime::Result<uint32_t, wasmtime::Trap> {
                    const auto *last = ch->newest(channel_id);
                    if (last == nullptr || last->empty()) return 0U;
                    const auto [value, err] = x::telem::value_as<bool>(*last, -1);
                    if (err) return read_trap(*ch, channel_id, err);
                    return value ? 1U : 0U;
                }
            )
            .unwrap();
        linker
            .func_wrap(
                MODULE_NAME,
                "write_bool",
                [ch](uint32_t channel_id, uint32_t value) {
                    ch->write_channel_typed(
                        static_cast<types::ChannelKey>(channel_id),
                        x::telem::BOOLEAN_T,
                        static_cast<bool>(value != 0)
                    );
                }
            )
            .unwrap();
    }

    void bind_str_ops(wasmtime::Linker &linker) {
        this->bind_series_ops(linker, "str", x::telem::STRING_T);
        auto ch = this->channel;
        auto ss = this->str_state;
        linker
            .func_wrap(
                MODULE_NAME,
                "read_str",
                [ch, ss](uint32_t channel_id)
                    -> wasmtime::Result<uint32_t, wasmtime::Trap> {
                    const auto *last = ch->newest(channel_id);
                    if (last == nullptr || last->empty()) return 0U;
                    const auto [text, err] = x::telem::convert(
                        last->sample(-1),
                        x::telem::STRING_T
                    );
                    if (err) return read_trap(*ch, channel_id, err);
                    return ss->create(text.at<std::string>(-1));
                }
            )
            .unwrap();
        linker
            .func_wrap(
                MODULE_NAME,
                "write_str",
                [ch, ss](uint32_t channel_id, uint32_t str_handle) {
                    if (!ss->exists(str_handle)) return;
                    std::string str_value = ss->get(str_handle);
                    const auto data = x::mem::make_local_shared<x::telem::Series>(
                        str_value
                    );
                    ch->write_value(static_cast<types::ChannelKey>(channel_id), data);
                }
            )
            .unwrap();
    }
};

}
