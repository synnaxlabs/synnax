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
#include <cmath>
#include <cstddef>
#include <cstdint>
#include <functional>
#include <limits>
#include <memory>
#include <optional>
#include <string>
#include <type_traits>
#include <unordered_map>
#include <utility>
#include <vector>

#include "x/cpp/errors/errors.h"
#include "x/cpp/mem/local_shared.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"

#include "arc/cpp/ir/ir.h"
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

class State;

/// @brief multiplies v by up, or divides it by down. A whole factor keeps an integer
/// exact. An integer that does not fit T stops at the bounds of T.
/// @returns the value, and whether it fits.
template<typename T>
std::pair<T, bool> scale_input(const T v, const double up, const double down) {
    using Limits = std::numeric_limits<T>;
    constexpr bool integral = std::is_integral_v<T>;
    // The first power of two above an integer T, which a double holds exactly.
    const double limit = integral ? std::ldexp(1.0, Limits::digits)
                                  : std::numeric_limits<double>::infinity();
    const auto whole = [limit](const double factor) {
        return std::trunc(factor) == factor && factor < limit;
    };
    if (whole(up)) {
        const auto factor = static_cast<T>(up);
        if constexpr (integral) {
            if (v > Limits::max() / factor) return {Limits::max(), false};
            if (v < Limits::min() / factor) return {Limits::min(), false};
        }
        return {static_cast<T>(v * factor), true};
    }
    if (whole(down)) return {static_cast<T>(v / static_cast<T>(down)), true};
    const double product = static_cast<double>(v) * up;
    if constexpr (integral) {
        if (product >= limit) return {Limits::max(), false};
        if (product < static_cast<double>(Limits::min())) return {Limits::min(), false};
    }
    return {static_cast<T>(product), true};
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
/// @returns the value, and whether it fits.
template<typename T>
std::pair<T, bool> convert_input(const T v, const types::Type &type) {
    if (const double factor = types::input_period(type); factor != 0)
        return {period_input(v, factor), true};
    const auto [up, down] = types::input_scale(type);
    return scale_input(v, up, down);
}

/// @brief the arguments of a node that other nodes compute. The State must outlive it.
class Arguments {
    const State &state;
    std::vector<size_t> sources;

public:
    Arguments(const State &state, std::vector<size_t> sources):
        state(state), sources(std::move(sources)) {}

    [[nodiscard]] bool empty() const { return this->sources.empty(); }

    /// @brief reports whether each argument has a value. An argument has none after a
    /// runtime error in the node that computes it.
    [[nodiscard]] bool ready() const;
};

class Node {
    friend class State;
    State &state;

    /// @brief marks an input whose source output is absent from program state.
    static constexpr size_t NO_SOURCE = ~size_t{0};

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

    /// @brief one input: where its values come from, and what the node took.
    struct Input {
        /// @brief index of the source in State::values, or NO_SOURCE.
        size_t source = NO_SOURCE;
        /// @brief marks a channel or variable reference. It carries no data series and
        /// never gates execution.
        bool reference = false;
        /// @brief marks a reference to a node that computes the argument of a call, not
        /// to a variable.
        bool computed = false;
        /// @brief marks an input fed by a configured value rather than an edge. A
        /// configured value has no time of its own.
        bool literal = false;
        /// @brief selects when the input fires again after it is consumed.
        Rearm rearm = Rearm::Always;
        /// @brief the value last taken from the source.
        Value taken;
        /// @brief true once the node ran on taken. It starts false so that an OnReset
        /// input, which fresh data does not re-arm, fires on its first arrival.
        bool consumed = false;
        /// @brief marks an input whose series an earlier run consumed. It holds only
        /// its last sample until new data arrives.
        bool stale = false;
        /// @brief the series that the last run read.
        Series data;
        Series time;
    };

    /// @brief the declared inputs in order, then the trigger edges that gate a node
    /// with no edge-fed input.
    std::vector<Input> inputs;
    std::vector<size_t> output_idx;
    /// @brief true when an edge feeds an input or gates the node. reset leaves the
    /// literals of such a node consumed, so only fresh edge data re-runs it.
    bool edge_fed = false;
    /// @brief params holds the node's input params with their configured values.
    types::Params params;

    Node(
        State &state,
        std::vector<Input> inputs,
        std::vector<size_t> output_idx,
        types::Params params
    ):
        state(state),
        inputs(std::move(inputs)),
        output_idx(std::move(output_idx)),
        edge_fed(
            std::ranges::any_of(
                this->inputs,
                [](const Input &in) { return !in.literal && !in.reference; }
            )
        ),
        params(std::move(params)) {}

    /// @brief reports whether in holds data that the node has not consumed.
    [[nodiscard]] bool pending(const Input &in) const;

    /// @brief takes the current value of the source of in and marks it consumed.
    void consume(Input &in) const;

    /// @brief consumes input i, unless it is a reference or has no source.
    void absorb_input(size_t i);

public:
    Node(const Node &) = delete;
    Node &operator=(const Node &) = delete;
    Node &operator=(Node &&) = delete;
    Node(Node &&) noexcept = default;

    bool refresh_inputs();

    [[nodiscard]] const Series &input(const size_t param_index) const {
        return this->inputs[param_index].data;
    }

    /// @brief reports whether the input at param_index was consumed by an earlier
    /// run.
    [[nodiscard]] bool input_stale(const size_t param_index) const {
        return param_index < this->inputs.size() && this->inputs[param_index].stale;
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

    /// @brief reports whether the cached output at the given 0-based
    /// ordinal is truthy. Out-of-range ordinals report false.
    [[nodiscard]] bool is_output_truthy(size_t output_idx) const;

    /// @brief Checks if a series is truthy by examining its last element.
    /// Empty series are falsy. A series with a last element of zero is falsy. A series
    /// of bytes is falsy, since a value that is a series is never a condition.
    [[nodiscard]] static bool is_series_truthy(const x::telem::Series &series) {
        if (series.empty() || series.data_type() == x::telem::BYTES_T) return false;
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

    /// @brief returns the arguments of this node that other nodes compute.
    [[nodiscard]] Arguments computed_arguments() const;

    /// @brief reports whether the reference input at param_index is edge-fed.
    [[nodiscard]] bool ref_sourced(size_t param_index) const;

    /// @brief returns the current data of an edge-fed reference input, or a null
    /// series when the input has no edge.
    [[nodiscard]] Series ref_input(size_t param_index) const;

    /// @brief returns the named input's current value: the referenced
    /// variable's value when var-bound (its declared initial until first written),
    /// else the configured value.
    [[nodiscard]] std::string string_input(const std::string &name) const;

    /// @brief records that the value of an input stopped at the bounds of its type in
    /// the unit of the input.
    void set_unit_overflow() const;

    /// @brief returns the named input's current value: the referenced
    /// variable's value when var-bound (its declared initial until first written),
    /// else the configured value.
    template<typename T>
    [[nodiscard]] T numeric_input(const std::string &name) const {
        const auto [i, err] = this->resolve_input(name);
        if (err) return 0;
        const auto &p = this->params[i];
        if (const auto s = this->ref_input(i); s != nullptr && !s->empty()) {
            const auto [value, fits] = convert_input(s->at<T>(-1), p.type);
            if (!fits) this->set_unit_overflow();
            return value;
        }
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

    /// @brief returns the series of the most-recently-changed input and marks every
    /// input consumed, so an older write never follows a newer one. ok is false when no
    /// input has new data.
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
        for (size_t i = 0; i < this->inputs.size(); i++) {
            auto &in = this->inputs[i];
            switch (in.rearm) {
                case Rearm::OnFresh:
                    break;
                case Rearm::OnArrival:
                    this->absorb_input(i);
                    break;
                case Rearm::Always:
                    if (!in.literal || this->edge_fed) break;
                    [[fallthrough]];
                case Rearm::OnReset:
                    in.consumed = false;
                    in.taken.rev = 0;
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
    friend class Arguments;
    friend class Node;
    ir::IR prog;
    std::vector<Value> values;
    std::unordered_map<ir::Handle, size_t> value_index;
    /// @brief counts writes across every output in the program. Every cycle
    /// stamps one timestamp, so the stamp cannot tell a consumer that a value is
    /// new; this counter does.
    uint64_t rev = 0;
    /// @brief Per-module state slices.
    std::shared_ptr<stl::strings::State> strings;
    std::shared_ptr<stl::series::State> series;
    std::shared_ptr<stl::stateful::Variables> vars;

    /// @brief Buffered authority changes from set_authority nodes.
    std::vector<AuthorityChange> authority_changes;

    State(
        ir::IR prog,
        std::vector<Value> values,
        std::unordered_map<ir::Handle, size_t> value_index,
        std::shared_ptr<stl::strings::State> strings,
        std::shared_ptr<stl::series::State> series,
        std::shared_ptr<stl::stateful::Variables> vars
    );

    /// @brief returns the index in values of the output at handle, or NO_SOURCE.
    [[nodiscard]] size_t source_of(const ir::Handle &handle) const;
    [[nodiscard]] bool
    has_edge(const std::string &source, const std::string &target) const;
    /// @brief reports whether the node at key holds a variable.
    [[nodiscard]] bool is_variable(const std::string &key) const;
    /// @brief selects the rearm rule of an input of the node at key that source feeds.
    /// Register reads re-arm on fresh values; deref reads on post-entry values;
    /// self-write feeders on Reset only.
    [[nodiscard]] Node::Rearm
    rearm_rule(const std::string &key, const std::string &source) const;
    /// @brief returns the input param of the node at key, wired to its source.
    Node::Input bind_input(const std::string &key, const types::Param &param);

public:
    /// @brief opens the state of prog with new module state slices.
    /// @returns the state, or a VALIDATION error when a node output has a type that
    /// holds no data type, such as the output of a flow over a bytes channel.
    static std::pair<std::shared_ptr<State>, x::errors::Error> open(const ir::IR &prog);
    /// @brief opens the state of prog over the given module state slices.
    /// @returns the state, or a VALIDATION error when a node output has a type that
    /// holds no data type.
    static std::pair<std::shared_ptr<State>, x::errors::Error> open(
        const ir::IR &prog,
        std::shared_ptr<stl::strings::State> strings,
        std::shared_ptr<stl::series::State> series,
        std::shared_ptr<stl::stateful::Variables> vars
    );
    std::pair<Node, x::errors::Error> node(const std::string &key);

    /// @brief drops the strings and series that the function bodies of a cycle made.
    /// Call it after the writes of the cycle are flushed.
    void clear_transients();

    /// @brief returns true one time after a unit conversion of the program stopped at
    /// the bounds of its type.
    [[nodiscard]] bool take_unit_overflow();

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
