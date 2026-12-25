// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cmath>
#include <cstddef>
#include <cstdint>
#include <functional>
#include <limits>
#include <memory>
#include <optional>
#include <span>
#include <string>
#include <type_traits>
#include <unordered_map>
#include <utility>
#include <vector>

#include "x/cpp/errors/errors.h"
#include "x/cpp/mem/local_shared.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"

#include "arc/cpp/ir/ir.h"
#include "arc/cpp/runtime/errors/errors.h"
#include "arc/cpp/stl/channels/state.h"
#include "arc/cpp/stl/series/state.h"
#include "arc/cpp/stl/stateful/state.h"
#include "arc/cpp/stl/strings/state.h"
#include "arc/cpp/types/types.h"

namespace arc::runtime::state {
using Series = x::mem::local_shared<x::telem::Series>;

struct AuthorityChange {
    std::optional<types::ChannelKey> channel_key;
    uint8_t authority = 0;
};

struct Value {
    Series data;
    Series time;
    /// @brief the program-wide revision at which this value was last written.
    /// Zero means never written. Consumers compare it against what they last
    /// consumed; ordering across values is the program's true write order.
    uint64_t rev = 0;
};

using ChannelDigest = stl::channels::Digest;

/// @brief returns the channels of each group that the compiler merged in prog.
inline std::vector<std::vector<types::ChannelKey>> merged_groups(const ir::IR &prog) {
    std::vector<std::vector<types::ChannelKey>> merged;
    if (!prog.time_groups.has_value()) return merged;
    merged.reserve(prog.time_groups->size());
    for (const auto &g: *prog.time_groups)
        merged.push_back(g.channels);
    return merged;
}

struct Config {
    ir::IR ir;
    std::vector<ChannelDigest> channels;
    /// @brief the groups of the outputs of the program.
    std::vector<stl::channels::Group> groups;
};

class State;

/// @brief multiplies v by up, or divides it by down. A whole factor keeps an integer
/// exact.
template<typename T>
T scale_input(const T v, const double up, const double down) {
    const auto whole = [](const double factor) {
        return std::trunc(factor) == factor &&
               factor <= static_cast<double>(std::numeric_limits<T>::max());
    };
    if (whole(up)) return v * static_cast<T>(up);
    if (whole(down)) return v / static_cast<T>(down);
    return static_cast<T>(static_cast<double>(v) * up);
}

/// @brief returns the period of the rate v, which an integer rounds, or 0 for 0.
template<typename T>
T period_input(const T v, const double factor) {
    if (v == 0) return 0;
    const double period = factor / static_cast<double>(v);
    if constexpr (std::is_floating_point_v<T>) return static_cast<T>(period);
    return static_cast<T>(std::nearbyint(period));
}

/// @brief converts v, the value of a variable, to the unit of the input that reads it.
template<typename T>
T convert_input(const T v, const types::Type &type) {
    if (const double factor = types::input_period(type); factor != 0)
        return period_input(v, factor);
    const auto [up, down] = types::input_scale(type);
    return scale_input(v, up, down);
}

class Node {
    friend class State;
    State &state;
    std::vector<ir::Edge> inputs;
    std::vector<ir::Handle> outputs;
    std::vector<size_t> input_source_idx;
    std::vector<size_t> output_idx;

    /// @brief marks an input whose source output is absent from program state.
    static constexpr size_t NO_SOURCE = ~size_t{0};

    struct InputEntry {
        size_t source{NO_SOURCE};
        Series data;
        Series time;
        /// @brief the source value's revision when this entry was taken.
        uint64_t last_rev{0};
        bool consumed{true};
    };

    /// @brief selects when a consumed input re-arms and fires again.
    enum class Rearm : uint8_t {
        /// @brief re-arms on scope Reset and on fresh data.
        Always,
        /// @brief re-arms only on fresh data: reads fire on unseen values.
        OnFresh,
        /// @brief re-arms only on scope Reset: self-writes fire once per entry.
        OnReset,
        /// @brief absorbs pending data on Reset: only post-entry values fire.
        OnArrival,
    };

    std::vector<InputEntry> accumulated;
    std::vector<Series> aligned_data;
    std::vector<Series> aligned_time;
    // is_reference marks inputs that are channel references rather than value
    // streams. Reference inputs carry no data series and never gate execution.
    std::vector<bool> is_reference;
    /// @brief marks inputs fed by a configured value rather than an edge. A
    /// configured value has no time of its own.
    std::vector<bool> literal;
    /// @brief true when an edge feeds at least one data input. reset leaves the
    /// literals of such a node consumed, so only fresh edge data re-runs it.
    bool edge_fed = false;
    /// @brief rearm[i] selects when a consumed input i fires again.
    std::vector<Rearm> rearm;
    /// @brief stale[i] marks an input whose series an earlier run consumed. It holds
    /// only its last sample until new data arrives.
    std::vector<bool> stale;
    /// @brief params holds the node's input params with their configured values.
    types::Params params;

    Node(
        State &state,
        std::vector<ir::Edge> inputs,
        std::vector<ir::Handle> outputs,
        std::vector<size_t> input_source_idx,
        std::vector<size_t> output_idx,
        std::vector<InputEntry> accumulated,
        std::vector<Series> aligned_data,
        std::vector<Series> aligned_time,
        std::vector<bool> is_reference,
        std::vector<bool> literal,
        std::vector<Rearm> rearm,
        types::Params params
    ):
        state(state),
        inputs(std::move(inputs)),
        outputs(std::move(outputs)),
        input_source_idx(std::move(input_source_idx)),
        output_idx(std::move(output_idx)),
        accumulated(std::move(accumulated)),
        aligned_data(std::move(aligned_data)),
        aligned_time(std::move(aligned_time)),
        is_reference(std::move(is_reference)),
        literal(std::move(literal)),
        rearm(std::move(rearm)),
        stale(this->inputs.size(), false),
        params(std::move(params)) {
        for (size_t i = 0; i < this->literal.size(); i++)
            if (!this->literal[i] && !this->is_reference[i]) {
                this->edge_fed = true;
                break;
            }
    }

    /// @brief marks input i consumed at its current source revision.
    void absorb_input(size_t i);

public:
    Node(const Node &) = delete;
    Node &operator=(const Node &) = delete;
    Node &operator=(Node &&) = delete;
    Node(Node &&) noexcept = default;

    bool refresh_inputs();

    [[nodiscard]] const Series &input(const size_t param_index) const {
        return this->aligned_data[param_index];
    }

    /// @brief reports whether the input at param_index was consumed by an earlier
    /// run.
    [[nodiscard]] bool input_stale(const size_t param_index) const {
        return param_index < this->stale.size() && this->stale[param_index];
    }

    [[nodiscard]] const Series &input_time(size_t param_index) const;

    [[nodiscard]] Series &output(size_t param_index) const;
    [[nodiscard]] Series &output_time(size_t param_index) const;

    /// @brief publishes the value the node just wrote to the output at
    /// param_index: downstream readers see it as unconsumed, and mark_changed
    /// runs them. Every producer calls it once per write. Pass
    /// node::Context::mark_changed.
    void emit(
        const std::function<void(size_t)> &mark_changed,
        const size_t param_index
    ) const {
        this->mark_fresh(param_index);
        mark_changed(param_index);
    }

    /// @brief makes the output at param_index unconsumed for downstream readers
    /// without waking them. A cycle stamps one timestamp on everything it
    /// produces, so a reader cannot tell a new value from the one it already
    /// consumed; the revision this records is what tells it. Producers writing
    /// during next call emit instead; this is for a write on reset, which has no
    /// running node for the scheduler to propagate from.
    void mark_fresh(size_t param_index) const;

    /// @brief returns the index of the input a node copies its output timestamps from,
    /// or -1 when no input has time and the node stamps the cycle instead. Among the
    /// inputs that have time it picks the longest, matching how nodes broadcast a
    /// shorter input up to a longer one.
    [[nodiscard]] int time_source_idx() const;

    /// @brief reports whether the input at param_index holds upstream timestamps a node
    /// can copy. Literal and reference inputs never do: a configured value has no time.
    [[nodiscard]] bool has_time(size_t param_index) const;

    /// @brief overwrites the output's time series with a single sample of the cycle
    /// stamp, reusing its buffer. Nodes with no input time to copy use it.
    void stamp_cycle(x::telem::Timestamp now, size_t output_idx) const;

    /// @brief returns the buffered reads of a channel: its data series, the time series
    /// of each clock they carry, and the ingest number of the first data series.
    [[nodiscard]] stl::channels::Read read_series(types::ChannelKey key) const;
    /// @brief reports whether a source gives all of its series in this cycle. See
    /// stl::channels::State::join_series.
    [[nodiscard]] bool joins_series() const;

    /// @brief returns the time of the series of key at position i of its buffered
    /// reads, as stl::channels::State::time_of gives it.
    [[nodiscard]] std::optional<stl::channels::Time> time_of(
        types::ChannelKey key,
        size_t i,
        const stl::channels::ReserveStamps &reserve
    ) const;

    /// @brief sets the function that a body read of the time of a channel makes stamps
    /// of an arrival with.
    void set_reserve_stamps(const stl::channels::ReserveStamps &reserve) const;

    /// Writes data and time series to a channel buffer, with data converted to the
    /// data type of the channel. Returns the error of data that does not convert.
    [[nodiscard]] x::errors::Error
    write_series(types::ChannelKey key, const Series &data, const Series &time) const;

    /// @brief returns and clears the error of the first body write that did not
    /// convert to its channel's data type, or nil when every write converted.
    [[nodiscard]] x::errors::Error take_write_error() const;

    /// @brief returns the channel of key as errors name it.
    [[nodiscard]] std::string channel_text(types::ChannelKey key) const;

    /// @brief returns the error of the conversion of ser to the data type of the
    /// channel of key, as stl::channels::State::conversion_error gives it.
    [[nodiscard]] x::errors::Error
    conversion_error(types::ChannelKey key, const x::telem::Series &ser) const;

    /// @brief reports whether the cached output at the given 0-based
    /// ordinal is truthy. Out-of-range ordinals report false.
    [[nodiscard]] bool is_output_truthy(size_t output_idx) const;

    /// @brief Checks if a series is truthy by examining its last element.
    /// Empty series are falsy. A series with a last element of zero is falsy.
    [[nodiscard]] static bool is_series_truthy(const x::telem::Series &series) {
        if (series.empty()) return false;
        const auto last_value = series.at(-1);
        return std::visit(
            []<typename T0>(const T0 &v) -> bool {
                using T = std::decay_t<T0>;
                if constexpr (std::is_same_v<T, std::string>)
                    return !v.empty();
                else
                    return v != 0;
            },
            last_value
        );
    }

    /// @brief Initializes an input's source with the given data and time series.
    /// Used to seed optional inputs (e.g., reset signals) so that
    /// refresh_inputs does not block on them before they receive real data.
    void init_input(size_t param_index, const Series &data, const Series &time);

    /// @brief reports whether the reference input at param_index is edge-fed.
    [[nodiscard]] bool ref_sourced(size_t param_index) const;

    /// @brief returns the current data of an edge-fed reference input, or a null
    /// series when the input is unedged.
    [[nodiscard]] Series ref_input(size_t param_index) const;

    /// @brief returns the named input's current value: the referenced
    /// variable's value when var-bound (its declared initial until first written),
    /// else the configured value.
    [[nodiscard]] std::string string_input(const std::string &name) const;

    /// @brief returns the named input's current value: the referenced
    /// variable's value when var-bound (its declared initial until first written),
    /// else the configured value.
    template<typename T>
    [[nodiscard]] T numeric_input(const std::string &name) const {
        const auto [i, err] = this->resolve_input(name);
        if (err) return 0;
        const auto &p = this->params[i];
        if (const auto s = this->ref_input(i); s != nullptr && !s->empty())
            return convert_input(s->at<T>(-1), p.type);
        if (const auto v = types::to_sample_value(p.value, p.type))
            return x::telem::cast<T>(*v);
        return 0;
    }

    /// @brief marks every data input consumed at its current source revision,
    /// so only writes after this call re-fire the node.
    void absorb_inputs();

    /// @brief returns input i's unconsumed data, marking it consumed, and makes it
    /// input i and its time input_time i. ok is false when input i is a reference or
    /// has no new data.
    [[nodiscard]] std::pair<Series, bool> consume_input(size_t i);

    /// @brief reports whether input i has unconsumed data, without consuming it.
    [[nodiscard]] bool input_fresh(size_t i) const;

    /// @brief returns the series of the most-recently-changed input, marking it
    /// consumed for last-write-wins. ok is false when no input has new data.
    [[nodiscard]] std::pair<Series, bool> last_changed();

    /// @brief returns the position of the named input, or a NOT_FOUND error if
    /// the node has no such param. Resolve at construction so wiring mistakes fail
    /// at load.
    [[nodiscard]] std::pair<size_t, x::errors::Error>
    resolve_input(const std::string &name) const;

    /// @brief re-arms the node's inputs when its stage is (re)activated, so a
    /// node whose inputs are all literal-valued re-runs instead of staying
    /// consumed. An edge-fed input keeps what it consumed: re-arming one makes
    /// the node re-emit a value it already emitted, which duplicates writes
    /// downstream.
    void reset() {
        for (size_t i = 0; i < this->accumulated.size(); i++) {
            switch (this->rearm[i]) {
                case Rearm::OnFresh:
                    break;
                case Rearm::OnArrival:
                    this->absorb_input(i);
                    break;
                case Rearm::Always:
                    if (!this->literal[i] || this->edge_fed) break;
                    this->accumulated[i].consumed = false;
                    this->accumulated[i].last_rev = 0;
                    break;
                case Rearm::OnReset:
                    this->accumulated[i].consumed = false;
                    this->accumulated[i].last_rev = 0;
                    break;
            }
        }
    }

    /// @brief Sets the current node key on the parent state for stateful variable
    /// isolation.
    void set_current_node_key(const std::string &key);

    void clear_node(const std::string &key);
};

class State {
    friend class Node;
    Config cfg;
    std::vector<Value> values;
    std::unordered_map<ir::Handle, size_t> value_index;
    /// @brief counts writes across every output in the program. Every cycle
    /// stamps one timestamp, so the stamp cannot tell a consumer that a value is
    /// new; this counter does.
    uint64_t rev = 0;
    /// @brief Per-module state slices.
    std::shared_ptr<stl::channels::State> channel;
    std::shared_ptr<stl::strings::State> strings;
    std::shared_ptr<stl::series::State> series;
    std::shared_ptr<stl::stateful::Variables> vars;

    /// @brief Callback for reporting warnings (e.g., data drops).
    errors::Handler error_handler;

    /// @brief Buffered authority changes from set_authority nodes.
    std::vector<AuthorityChange> authority_changes;

    State(
        Config cfg,
        std::vector<Value> values,
        std::unordered_map<ir::Handle, size_t> value_index,
        std::shared_ptr<stl::channels::State> channel,
        std::shared_ptr<stl::strings::State> strings,
        std::shared_ptr<stl::series::State> series,
        std::shared_ptr<stl::stateful::Variables> vars,
        errors::Handler error_handler
    );

public:
    /// @brief opens the state of the program in cfg with new module state slices.
    /// error_handler receives warnings, such as data drops.
    /// @returns the state, or a VALIDATION error when a node output has a type that
    /// holds no data type, such as the output of a flow over a bytes channel.
    static std::pair<std::shared_ptr<State>, x::errors::Error>
    open(const Config &cfg, errors::Handler error_handler = errors::noop_handler);
    /// @brief opens the state of the program in cfg over the given module state slices.
    /// @returns the state, or a VALIDATION error when a node output has a type that
    /// holds no data type.
    static std::pair<std::shared_ptr<State>, x::errors::Error> open(
        const Config &cfg,
        std::shared_ptr<stl::channels::State> channel,
        std::shared_ptr<stl::strings::State> strings,
        std::shared_ptr<stl::series::State> series,
        std::shared_ptr<stl::stateful::Variables> vars,
        errors::Handler error_handler = errors::noop_handler
    );
    std::pair<Node, x::errors::Error> node(const std::string &key);
    void ingest(const x::telem::Frame &frame);
    /// @brief returns and clears the truncations that ingest recorded, at most one for
    /// each channel until a reset.
    [[nodiscard]] std::vector<stl::channels::Truncation> take_truncations();
    /// @brief returns and clears the channels whose samples lost their times, at most
    /// one for each channel until a reset.
    [[nodiscard]] std::vector<stl::channels::Skip> take_skips();
    /// @brief sets the last timestamp that the clock of this cycle gave to a node, or
    /// zero when it gave none. Call it after each scheduler cycle, before flush_into.
    /// flush_into does not count the timestamps from now through last as supplied.
    void set_reserved(x::telem::Timestamp last);
    /// @brief flushes channel state directly into the provided frame, avoiding
    /// intermediate allocations. A written group whose outputs supplied no timestamps
    /// is stamped from the later of now and 1ns after its last timestamp. See
    /// stl::channels::State::flush_into.
    /// @returns the highest timestamp it synthesized, or zero when it synthesized none.
    x::telem::Timestamp flush_into(x::telem::Frame &out, x::telem::Timestamp now);
    /// @brief flushes the writes of a cycle and keeps the reads. See
    /// stl::channels::State::flush_writes.
    /// @returns the highest timestamp it synthesized, or zero when it synthesized none.
    x::telem::Timestamp flush_writes(x::telem::Frame &out, x::telem::Timestamp now);
    /// @brief drops the reads that no later cycle needs. See
    /// stl::channels::State::clear_reads.
    void clear_reads(x::telem::Timestamp now);
    /// @brief makes each source give all of its series at once until the reads are
    /// cleared. See stl::channels::State::join_series.
    void join_series();
    /// @brief returns the most series that ingest added to one channel since the reads
    /// were cleared.
    [[nodiscard]] std::uint64_t most_added() const;
    /// @brief keeps the times of frame for samples that come later. See
    /// stl::channels::State::hold.
    void hold(const x::telem::Frame &frame);
    /// @brief finds the times that the newest series of the channels can use. See
    /// stl::channels::State::use_times.
    [[nodiscard]] bool use_times(
        const std::vector<x::telem::GroupTime> &times,
        std::span<const std::size_t> by_clock,
        std::vector<std::size_t> &used
    ) const;

    /// @brief Buffers an authority change request for later flushing.
    /// If channel_key is nullopt, the change applies to all write channels.
    void set_authority(std::optional<types::ChannelKey> channel_key, uint8_t authority);

    /// @brief Returns and clears all buffered authority changes.
    std::vector<AuthorityChange> flush_authority_changes();

    /// @brief Clears all persistent state, resetting the runtime to initial conditions.
    void reset();

    /// @brief Sets the current node key for stateful variable isolation.
    /// Must be called before each WASM function invocation.
    void set_current_node_key(const std::string &key) {
        this->vars->set_current_node_key(key);
    }

    void clear_node(const std::string &key) { this->vars->clear_node(key); }
};
}
