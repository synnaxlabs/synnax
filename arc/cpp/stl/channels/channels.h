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
#include <memory>
#include <optional>
#include <span>
#include <string>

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
#include "arc/cpp/stl/stl.h"
#include "arc/cpp/stl/strings/state.h"
#include "arc/cpp/types/types.h"

namespace arc::stl::channels {

inline constexpr const char *MODULE_NAME = "channels";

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

/// @brief returns count samples of s from index from.
inline ::x::telem::Series
slice(const ::x::telem::Series &s, const size_t from, const size_t count) {
    const auto &dt = s.data_type();
    ::x::telem::Series out(dt, dt.is_variable() ? s.byte_size() : count);
    out.time_range = s.time_range;
    if (dt.is_variable()) {
        for (size_t j = from; j < from + count; j++)
            out.write(s.at<std::string>(j));
        return out;
    }
    out.write(reinterpret_cast<const uint8_t *>(s.data()) + from * dt.density(), count);
    return out;
}

/// @brief returns the samples of s from index from to the end.
inline ::x::telem::Series tail(const ::x::telem::Series &s, const size_t from) {
    return slice(s, from, s.size() - from);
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

/// @brief Source node that reads from a channel and outputs the data in the data type
/// of its output. It fires on each series of the channel once, in the order the
/// program ingested them.
class On : public runtime::node::Node {
    runtime::state::Node state;
    types::ChannelKey key;
    types::ChannelKey curr_key;
    ::x::telem::DataType data_type;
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
        this->skip_buffered();
    }

    /// @brief moves the cursor and the mark past every buffered series of the bound
    /// channel.
    void skip_buffered() {
        const auto read = this->state.read_series(this->curr_key);
        this->cursor = read.first + read.data.series.size();
        if (read.data.series.empty()) return;
        this->raise(read.data.series.back(), read.writers.back());
    }

    /// @brief reports whether the mark holds the start of ser, which writer wrote.
    [[nodiscard]] bool
    marked(const ::x::telem::Series &ser, const std::uint64_t writer) const {
        const auto lower = ser.alignment;
        return ser.clock == this->mark_clock && writer == this->mark_writer &&
               lower.domain_index() == this->mark.domain_index() &&
               lower.uint64() < this->mark.uint64();
    }

    /// @brief returns the samples of the time series in time that has the clock of ser
    /// and whose alignments contain those of ser, or nullopt when time has none. A time
    /// series with the same alignments as ser comes first, so that a result that holds
    /// fewer samples than its input, such as an average, takes its own time. It moves
    /// that time series out of time.
    static std::optional<::x::telem::Series>
    time_of(const ::x::telem::Series &ser, std::span<::x::telem::Series> time) {
        const auto lower = ser.alignment.uint64();
        const auto upper = end_of(ser).uint64();
        for (auto &t: time)
            if (t.clock == ser.clock && t.alignment.uint64() == lower &&
                t.size() == ser.size())
                return std::move(t);
        for (auto &t: time) {
            const auto t_lower = t.alignment.uint64();
            if (t.clock != ser.clock || t_lower > lower || upper > end_of(t).uint64())
                continue;
            return slice(t, lower - t_lower, ser.size());
        }
        return std::nullopt;
    }

    /// @brief moves the mark to the end of ser, which writer wrote, when ser is on
    /// another clock or of another writer, in another stretch, or ends after the mark.
    /// Alignments on two clocks, or of two writers, do not compare.
    void raise(const ::x::telem::Series &ser, const std::uint64_t writer) {
        const auto end = end_of(ser);
        if (ser.clock != this->mark_clock || writer != this->mark_writer ||
            end.domain_index() != this->mark.domain_index() ||
            end.uint64() > this->mark.uint64()) {
            this->mark = end;
            this->mark_clock = ser.clock;
            this->mark_writer = writer;
        }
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
       const types::ChannelKey key,
       ::x::telem::DataType data_type,
       const size_t channel_idx):
        state(std::move(state)),
        key(key),
        curr_key(key),
        data_type(std::move(data_type)),
        channel_idx(channel_idx) {}

    x::errors::Error next(runtime::node::Context &ctx) override {
        if (const auto k = bound_key(this->state, this->channel_idx, this->key);
            k != this->curr_key) {
            this->rebind_to(k);
            return x::errors::NIL;
        }
        auto read = this->state.read_series(this->curr_key);
        if (!read.ok) return x::errors::NIL;

        for (size_t i = 0; i < read.data.series.size(); i++) {
            auto &ser = read.data.series[i];
            const auto number = read.first + i;
            const auto writer = read.writers[i];
            if (number < this->cursor) continue;
            if (this->marked(ser, writer)) {
                // A writer of other data can repeat stamps of the bound clock together
                // with stamps that the clock has not brought yet.
                const auto held = this->mark.uint64() - ser.alignment.uint64();
                if (ser.clock != this->curr_key || held >= ser.size()) {
                    this->take(number, ser, writer);
                    continue;
                }
                auto rest = tail(ser, held);
                rest.clock = ser.clock;
                rest.alignment = this->mark;
                ser = std::move(rest);
            }
            const auto lower = ser.alignment;

            // A data series pairs with the time series of its clock that contains it,
            // the one from its own frame first, or with the time of its group when it
            // came from the bus with no clock.
            auto &frame_time = read.frame_times[i];
            const bool generate_synthetic = ser.clock == 0 && !frame_time.has_value();
            std::optional<::x::telem::Series> paired;
            if (ser.clock != 0) {
                if (frame_time.has_value()) paired = time_of(ser, {&*frame_time, 1});
                if (!paired.has_value()) paired = time_of(ser, read.time.series);
            } else if (frame_time.has_value() && frame_time->size() == ser.size())
                paired = std::move(frame_time);
            if (!generate_synthetic && !paired.has_value()) {
                LOG_FIRST_N(WARNING, 10)
                    << "[arc.channels] channel " << this->curr_key
                    << ": no time series on clock " << ser.clock << " of writer "
                    << writer << " at data alignment " << lower.uint64();
                continue;
            }

            ::x::telem::Series time_series = generate_synthetic
                                               ? ::x::telem::Series(
                                                     ::x::telem::TIMESTAMP_T,
                                                     ser.size()
                                                 )
                                               : std::move(*paired);

            if (generate_synthetic) {
                const auto stamps = ctx.reserve_stamps(ser.size());
                for (size_t j = 0; j < ser.size(); j++)
                    time_series.write(
                        ::x::telem::Timestamp(
                            stamps.nanoseconds() + static_cast<int64_t>(j)
                        )
                    );
                time_series.alignment = ser.alignment;
            }

            const size_t from = generate_synthetic
                                  ? 0
                                  : first_at_or_after(time_series, this->entry_stamp);
            if (from == time_series.size()) {
                this->take(number, ser, writer);
                continue;
            }
            auto [out_data, convert_err] = from == 0
                                             ? ::x::telem::convert(ser, this->data_type)
                                             : ::x::telem::convert(
                                                   tail(ser, from),
                                                   this->data_type
                                               );
            if (convert_err) {
                ctx.report_error(
                    convert_err.wrap(this->state.channel_text(this->curr_key))
                );
                this->take(number, ser, writer);
                continue;
            }
            auto out_time = from == 0 ? std::move(time_series)
                                      : tail(time_series, from);
            out_data.alignment = ::x::telem::Alignment(lower.uint64() + from);
            out_time.alignment = out_data.alignment;
            this->state.output(0) = x::mem::make_local_shared<::x::telem::Series>(
                std::move(out_data)
            );
            this->state.output_time(0) = x::mem::make_local_shared<::x::telem::Series>(
                std::move(out_time)
            );
            this->take(number, ser, writer);
            this->state.emit(ctx.mark_changed, 0);
            return x::errors::NIL;
        }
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
    types::ChannelKey key;
    size_t input_idx;
    /// @brief channel_idx is the channel ref input's index; NO_CHANNEL when not
    /// alias-bound.
    size_t channel_idx;

public:
    Write(
        runtime::state::Node &&state,
        const types::ChannelKey key,
        size_t input_idx,
        const size_t channel_idx
    ):
        state(std::move(state)),
        key(key),
        input_idx(input_idx),
        channel_idx(channel_idx) {}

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
        if (const auto err = this->state.write_series(k, data, time)) {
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

class Module : public stl::Module {
    std::shared_ptr<State> channel;
    std::shared_ptr<strings::State> str_state;

public:
    Module(std::shared_ptr<State> channel, std::shared_ptr<strings::State> str_state):
        channel(std::move(channel)), str_state(std::move(str_state)) {}

    [[nodiscard]] bool handles(const std::string &node_type) const override {
        return node_type == "on" || node_type == "write";
    }

    std::pair<std::unique_ptr<runtime::node::Node>, x::errors::Error>
    create(runtime::node::Config &&cfg) override {
        if (!this->handles(cfg.node.type)) return {nullptr, x::errors::NOT_FOUND};
        size_t channel_idx = NO_CHANNEL;
        if (const auto [idx, terr] = cfg.state.resolve_input("channel"); !terr)
            channel_idx = idx;
        std::optional<x::telem::SampleValue> ch_sv;
        if (const auto [idx, perr] = cfg.node.resolve_input("channel"); !perr) {
            const auto &ch_param = cfg.node.inputs[idx];
            ch_sv = types::to_sample_value(ch_param.value, ch_param.type);
        }
        // An unbound source or sink requires its channel key as an input value.
        // An alias-bound source or sink takes its key from the binding edge at
        // runtime.
        if (!ch_sv.has_value() && !cfg.state.ref_sourced(channel_idx))
            return {
                nullptr,
                x::errors::Error(
                    x::errors::VALIDATION,
                    "The " + std::string(cfg.node.type) +
                        " node is missing its channel parameter."
                )
            };
        const auto channel_key = ch_sv.has_value()
                                   ? x::telem::cast<types::ChannelKey>(*ch_sv)
                                   : types::ChannelKey(0);
        if (cfg.node.type == "on") {
            const auto data_type = cfg.node.outputs[0].type.telem();
            if (!data_type.has_value())
                return {
                    nullptr,
                    x::errors::Error(
                        x::errors::VALIDATION,
                        "The on node's output type has no data type."
                    )
                };
            return {
                std::make_unique<On>(
                    std::move(cfg.state),
                    channel_key,
                    *data_type,
                    channel_idx
                ),
                x::errors::NIL
            };
        }
        auto [input_idx, in_err] = cfg.node.resolve_input(ir::default_input_param);
        if (in_err) return {nullptr, in_err};
        return {
            std::make_unique<Write>(
                std::move(cfg.state),
                channel_key,
                input_idx,
                channel_idx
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
    template<typename T>
    void bind_ops(
        wasmtime::Linker &linker,
        const std::string &suffix,
        const x::telem::DataType &dt
    ) {
        using W = WasmType<T>::type;
        auto ch = this->channel;
        linker
            .func_wrap(
                MODULE_NAME,
                "read_" + suffix,
                [ch](uint32_t channel_id) -> wasmtime::Result<W, wasmtime::Trap> {
                    auto [multi_series, ok] = ch->read_value(
                        static_cast<types::ChannelKey>(channel_id)
                    );
                    if (!ok || multi_series.series.empty()) return W{};
                    const auto &last = multi_series.series.back();
                    if (last.empty()) return W{};
                    const auto [value, err] = x::telem::value_as<T>(last, -1);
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
        auto ch = this->channel;
        linker
            .func_wrap(
                MODULE_NAME,
                "read_bool",
                [ch](uint32_t channel_id)
                    -> wasmtime::Result<uint32_t, wasmtime::Trap> {
                    auto [multi_series, ok] = ch->read_value(
                        static_cast<types::ChannelKey>(channel_id)
                    );
                    if (!ok || multi_series.series.empty()) return 0U;
                    const auto &last = multi_series.series.back();
                    if (last.empty()) return 0U;
                    const auto [value, err] = x::telem::value_as<bool>(last, -1);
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
        auto ch = this->channel;
        auto ss = this->str_state;
        linker
            .func_wrap(
                MODULE_NAME,
                "read_str",
                [ch, ss](uint32_t channel_id)
                    -> wasmtime::Result<uint32_t, wasmtime::Trap> {
                    auto [multi_series, ok] = ch->read_value(channel_id);
                    if (!ok || multi_series.series.empty()) return 0U;
                    const auto &last = multi_series.series.back();
                    if (last.empty()) return 0U;
                    const auto [text, err] = x::telem::convert(
                        last.sample(-1),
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
