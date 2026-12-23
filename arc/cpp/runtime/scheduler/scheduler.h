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
#include <functional>
#include <memory>
#include <optional>
#include <string>
#include <unordered_map>
#include <unordered_set>
#include <utility>
#include <variant>
#include <vector>

#include "absl/log/check.h"
#include "absl/log/log.h"

#include "x/cpp/errors/errors.h"
#include "x/cpp/strings/strings.h"

#include "arc/cpp/ir/ir.h"
#include "arc/cpp/runtime/errors/errors.h"
#include "arc/cpp/runtime/node/node.h"

namespace arc::runtime::scheduler {

/// @brief sentinel value indicating an absent or unresolved index. Used
/// across the scheduler where a node or scope reference may be missing
/// (unresolved IR keys, inactive sequential steps, uninitialized
/// curr_node). Long-lived node and scope references are dense size_t
/// indices into Scheduler::nodes / Scheduler::scopes; the type system
/// does not distinguish them — tests cover the mixups.
static constexpr size_t NO_INDEX = ~size_t{0};

/// @brief the least time between two log lines for one error of one node.
inline const x::telem::TimeSpan ERROR_LOG_INTERVAL = 5 * x::telem::SECOND;

/// @brief the most different errors that one node logs in each ERROR_LOG_INTERVAL.
static constexpr size_t MAX_LOGGED_ERRORS = 10;

/// @brief receives an error raised by a node, along with that node.
using ErrorHandler = std::function<void(const ir::Node &, const x::errors::Error &)>;

/// @brief an ErrorHandler that ignores every error.
inline const ErrorHandler noop_handler = [](const ir::Node &,
                                            const x::errors::Error &) {};

/// @brief a path of an active top-level scope: its label, then the label of each
/// active scope below it. A sequence adds its active step. A stage adds a path for each
/// active scope in it. A scope with no label adds nothing.
using Path = std::vector<std::string>;

/// @brief receives the active paths of a program, as active_paths returns them.
using ScopeHandler = std::function<void(const std::vector<Path> &)>;

namespace detail {
class Builder;
}

/// @brief executes an Arc program by walking the Layer-2 Scope tree attached to
/// the IR's Root. Each cycle the scheduler walks the tree, executes the active
/// members of each reachable scope, evaluates transitions on sequential scopes,
/// and activates gated scopes whose activation handle has fired via
/// mark_changed.
class Scheduler {
    friend class detail::Builder;

    /// @brief pre-resolved form of an ir::Edge cached on the source node.
    struct OutEdge {
        /// @brief destination node's flag-slice index.
        size_t target_idx;
        /// @brief edge only fires when the source output is truthy.
        bool conditional;
    };

    /// @brief a gated scope that an output activates.
    struct Activation {
        /// @brief dense index into Scheduler::scopes.
        size_t scope;
        /// @brief every output activates the scope, not only a truthy one.
        bool continuous;
        /// @brief index of each member from scope down to the one that starts.
        std::vector<size_t> path;
    };

    /// @brief per-output propagation table built at construction and indexed
    /// by the node-local output ordinal. Hot-path access is pure array
    /// indexing.
    struct OutputResolved {
        /// @brief outgoing dataflow edges from this output.
        std::vector<OutEdge> edges;
        /// @brief marked_flags index for transitions sourced from this output, or
        /// NO_INDEX if none.
        size_t mark_handle_idx = NO_INDEX;
        /// @brief gated scope activations whose handle is this output; applied by
        /// mark_changed when the source fires.
        std::vector<Activation> activates;
    };

    /// @brief an error that a node logged, and the elapsed time of its line.
    struct LoggedError {
        x::errors::Error error;
        x::telem::TimeSpan at;
    };

    /// @brief pairs a runtime node with its pre-resolved per-output
    /// propagation table.
    struct Node {
        /// @brief owned runtime node implementation.
        std::unique_ptr<node::Node> node;
        /// @brief IR node key, retained for error reporting.
        std::string key;
        /// @brief position in changed_flags / self_changed_flags.
        size_t idx = 0;
        /// @brief marks a node with no incoming edges and no channel reads.
        /// Entry nodes fire once per activation.
        bool entry = false;
        /// @brief marks an entry node whose fired flag survives scope reset, so it
        /// fires on the first activation only.
        bool once = false;
        /// @brief marked_flags index of the node's ir::done_param pseudo-output,
        /// NO_INDEX when no transition waits on it.
        size_t done = NO_INDEX;
        /// @brief propagation table indexed by output ordinal.
        std::vector<OutputResolved> outputs;
        /// @brief the errors the node logged in the last ERROR_LOG_INTERVAL.
        std::vector<LoggedError> logged;
        /// @brief the count of errors not logged since the last line of the node.
        size_t not_logged = 0;
    };

    /// @brief mirrors an ir::Member: exactly one of node or scope is set.
    /// An unresolved node key leaves both fields set to NO_INDEX and the
    /// member is skipped at execution.
    struct MemberState {
        /// @brief IR member key, used for `=> name` transition lookups.
        std::string key;
        /// @brief dense index into Scheduler::nodes for leaf-node targets;
        /// NO_INDEX for scope members and for unresolved node keys.
        size_t node = NO_INDEX;
        /// @brief dense index into Scheduler::scopes for nested scopes;
        /// NO_INDEX for leaf-node members.
        size_t scope = NO_INDEX;

        [[nodiscard]] bool is_node() const { return scope == NO_INDEX; }
    };

    /// @brief runtime mirror of an ir::Scope, holding activation bookkeeping
    /// for one scope.
    struct ScopeState {
        /// @brief static IR scope this state mirrors.
        ir::Scope ir;
        /// @brief gates whether walk descends into this scope.
        bool active = false;
        /// @brief true while a parallel scope runs only the member that a start named.
        bool partial = false;
        /// @brief the pass in which the walk last reached this scope.
        size_t walked = 0;
        /// @brief running sequential step's index, or NO_INDEX when
        /// inactive or in a parallel scope.
        size_t active_step = NO_INDEX;
        /// @brief members flattened in execution order: stratum-major for
        /// parallel scopes; steps then trailing strata variable nodes for
        /// sequential.
        std::vector<MemberState> members;
        /// @brief resolves `=> name` transition targets to member indices.
        std::unordered_map<std::string, size_t> member_by_key;
        /// @brief index of each member down to the one that the scope starts at.
        std::vector<size_t> start;
        /// @brief transition_owner[i] is the step index that owns
        /// transition i's `on`-handle source, or NO_INDEX if the source is
        /// outside this scope. Transitions owned by inactive steps are
        /// skipped each cycle.
        std::vector<size_t> transition_owner;
        /// @brief transitions_for_step[s] holds transition indices to
        /// evaluate when step s is active, in source order. Each entry
        /// is the union of:
        ///   - transitions whose owner is s (sourced inside that step)
        ///   - transitions whose owner is NO_INDEX (sourced outside the
        ///     scope, always evaluated)
        /// Pre-computed once at construction so evaluate_transitions
        /// iterates a short per-step list instead of the full
        /// transitions slice. Reduces sequential-cascade work from O(N²)
        /// to O(N·K) where K is the typical per-step transition count
        /// (almost always 1).
        std::vector<std::vector<size_t>> transitions_for_step;
        /// @brief transition_on_idx[i] is the marked_flags index for
        /// transition i's `on`-handle, or NO_INDEX if unresolved.
        std::vector<size_t> transition_on_idx;
        /// @brief transition_on_node[i] is the Scheduler::nodes index of
        /// transition i's `on`-handle source; NO_INDEX if unresolved.
        std::vector<size_t> transition_on_node;
        /// @brief transition_on_output_idx[i] is the output ordinal on
        /// transition_on_node[i] for transition i's `on`-handle, or
        /// NO_INDEX if unresolved. Paired with transition_on_node[i] so
        /// the truthy check is a direct virtual call.
        std::vector<size_t> transition_on_output_idx;
        /// @brief transition_targets[i] is the Scheduler::scopes index of the
        /// top-level scope that transition i activates after it exits this scope, or
        /// NO_INDEX.
        std::vector<size_t> transition_targets;
    };

    /// @brief owns every runtime Node wrapper. Dense: a size_t index
    /// addresses a slot directly. Sized once at construction.
    std::vector<Node> nodes;
    /// @brief owns every runtime ScopeState. scopes[0] is the program's
    /// always-live root scope; all other scopes are nested members reached
    /// from it. Dense: a size_t index addresses a slot directly. Sized
    /// once at construction.
    std::vector<ScopeState> scopes;
    /// @brief changed_flags[i] is set when node i has a pending upstream
    /// change for the current cycle. Consumed on run or at end of cycle.
    std::vector<uint8_t> changed_flags;
    /// @brief self_changed_flags[i] is set by node i via mark_self_changed
    /// to request replay on the next cycle. Cleared when the replay runs
    /// or when the owning member is deactivated.
    std::vector<uint8_t> self_changed_flags;
    /// @brief fired_flags[i] is set when node i runs and cleared on
    /// (re)activation, except for a once node. An entry node with the flag set
    /// skips the unconditional stratum-0 dispatch.
    std::vector<uint8_t> fired_flags;
    /// @brief marked_flags[i] is set when the (node, output) pair behind transition
    /// handle i fired this cycle. Cleared at end of cycle so transitions fire on fresh
    /// marks, not stale outputs.
    std::vector<uint8_t> marked_flags;
    /// @brief visited_flags[i] is set when node i has had its execution
    /// opportunity in the current pass. Cleared at the start of each pass.
    std::vector<uint8_t> visited_flags;
    /// @brief settled is cleared when a change lands on a node that already
    /// ran this pass; next keeps running settle passes until it stays true.
    bool settled = true;
    /// @brief counts the passes of the walk.
    size_t pass = 0;
    /// @brief receives errors raised by nodes via ctx.report_error.
    ErrorHandler error_handler;
    /// @brief node::Context passed to every node's next; rebound per cycle
    /// with the latest elapsed time and run reason.
    node::Context ctx;
    /// @brief earliest deadline reported by any node during the current
    /// cycle. Reset at the start of every next(); exposed via next_deadline().
    node::Deadline min_deadline;
    /// @brief the stamp the current cycle began at.
    x::telem::Timestamp cycle_now = x::telem::Timestamp(0);
    /// @brief the first stamp reserve_stamps has not handed out this cycle.
    x::telem::Timestamp next_stamp = x::telem::Timestamp(0);
    /// @brief index into nodes of the node whose next is currently
    /// executing, cached so mark_changed / mark_self_changed callbacks
    /// know whom they came from. NO_INDEX between cycles.
    size_t curr_node = NO_INDEX;
    /// @brief owns the IR by value so the ir::Scope * pointers held by
    /// every ScopeState remain valid for the Scheduler's lifetime.
    ir::IR prog;
    /// @brief receives the active paths after a cycle that changed them; null drops
    /// them.
    ScopeHandler scope_handler;
    /// @brief set when a scope starts, changes step, or stops, and cleared at the end
    /// of the cycle.
    bool scopes_changed = false;
    /// @brief the active paths that scope_handler last received.
    std::vector<Path> paths;
    /// @brief true once scope_handler has received paths since construction or reset.
    bool paths_reported = false;
    /// @brief true when the program has a top-level scope.
    bool scoped = false;

public:
    /// @param scope_handler receives the active paths at the end of the first cycle,
    /// and at the end of each cycle that changes them. A cycle that changes no path
    /// does not call it, and a program with no top-level scope never calls it. It runs
    /// on the thread that calls next.
    Scheduler(
        ir::IR prog,
        std::unordered_map<std::string, std::unique_ptr<node::Node>> &node_impls,
        ErrorHandler error_handler = noop_handler,
        ScopeHandler scope_handler = nullptr
    );

    Scheduler(Scheduler &&) = delete;
    Scheduler &operator=(Scheduler &&) = delete;
    Scheduler(const Scheduler &) = delete;
    Scheduler &operator=(const Scheduler &) = delete;

    /// @brief clears all per-cycle state, calls reset on every node, and
    /// re-activates the root scope (scopes[0]). Used by the runtime when
    /// stopping a program so subsequent runs start from a clean state.
    void reset() {
        this->ctx.cycle = node::Cycle{};
        std::ranges::fill(this->changed_flags, 0);
        std::ranges::fill(this->self_changed_flags, 0);
        std::ranges::fill(this->fired_flags, 0);
        std::ranges::fill(this->marked_flags, 0);
        this->curr_node = NO_INDEX;
        this->paths_reported = false;
        for (auto &sc: this->scopes) {
            sc.active = false;
            sc.active_step = NO_INDEX;
        }
        for (auto &n: this->nodes) {
            n.node->reset(this->ctx);
            n.logged.clear();
            n.not_logged = 0;
        }
        this->activate_scope(this->scopes[0]);
    }

    /// @brief executes one cycle of the reactive computation, re-walking
    /// until changes settle. Nodes with pending changes execute in stratum
    /// order; sequential scopes advance via their transitions; gated scopes
    /// activate when their handle fires.
    /// @returns the highest stamp nodes reserved during the cycle, or zero when they
    /// reserved none. The caller's clock must resume above it.
    x::telem::Timestamp next(const node::Cycle &cycle) {
        this->min_deadline = node::Deadline{};
        this->cycle_now = cycle.now;
        this->next_stamp = cycle.now;
        this->ctx.cycle = cycle;

        // Re-pass until no change lands on an already-run node, bounded
        // against cycles.
        for (size_t i = 0; i < this->changed_flags.size() + 1; ++i) {
            this->settled = true;
            ++this->pass;
            std::ranges::fill(this->visited_flags, 0);
            this->walk(this->scopes[0]);
            if (this->settled) break;
        }

        std::ranges::fill(this->changed_flags, 0);
        std::ranges::fill(this->marked_flags, 0);
        this->report_scopes();
        if (this->next_stamp == this->cycle_now) return x::telem::Timestamp(0);
        return this->next_stamp - int64_t{1};
    }

    /// @brief earliest deadline reported by any node during the previous next call. Of
    /// equal deadlines, it holds the shortest span.
    [[nodiscard]] node::Deadline next_deadline() const { return this->min_deadline; }

    /// @brief returns the paths of each active top-level scope, in program order.
    [[nodiscard]] std::vector<Path> active_paths() const {
        std::vector<Path> out;
        Path prefix;
        for (const auto &m: this->scopes[0].members)
            if (m.scope != NO_INDEX && this->scopes[m.scope].active)
                this->paths_below(m.scope, prefix, out);
        return out;
    }

private:
    /// @brief appends to out each path of labels through the scope at index that is
    /// longer than prefix, and returns true when it appends one.
    bool paths_below(const size_t index, Path &prefix, std::vector<Path> &out) const {
        const ScopeState &sc = this->scopes[index];
        const bool labeled = !sc.ir.label.empty();
        if (labeled) prefix.push_back(sc.ir.label);
        bool deeper = false;
        if (sc.ir.mode != ir::ScopeMode::Sequential) {
            for (const auto &m: sc.members)
                if (m.scope != NO_INDEX && this->scopes[m.scope].active)
                    deeper = this->paths_below(m.scope, prefix, out) || deeper;
        } else if (sc.active_step != NO_INDEX) {
            const size_t step = sc.members[sc.active_step].scope;
            if (step != NO_INDEX) deeper = this->paths_below(step, prefix, out);
        }
        if (!deeper && labeled) out.push_back(prefix);
        if (labeled) prefix.pop_back();
        return deeper || labeled;
    }

    /// @brief passes the active paths to scope_handler when a scope changed this cycle
    /// and the paths differ from the last ones it received.
    void report_scopes() {
        if (!this->scopes_changed || this->scope_handler == nullptr || !this->scoped)
            return;
        this->scopes_changed = false;
        auto next = this->active_paths();
        if (this->paths_reported && next == this->paths) return;
        this->paths = std::move(next);
        this->paths_reported = true;
        this->scope_handler(this->paths);
    }

    /// @brief executes one pass over a scope; no-op if inactive.
    void walk(ScopeState &state) {
        state.walked = this->pass;
        if (!state.active) return;
        if (state.ir.mode == ir::ScopeMode::Sequential) {
            this->walk_sequential(state);
            return;
        }
        this->walk_parallel(state);
        this->evaluate_exits(state);
    }

    /// @brief runs every member of a parallel scope in stratum order.
    /// Members are stored stratum-flattened in state.members; state.ir.strata
    /// is read only for the stratum-index argument passed to execute_member.
    void walk_parallel(ScopeState &state) {
        const auto &strata = state.ir.strata;
        size_t flat = 0;
        for (size_t stratum_idx = 0; stratum_idx < strata.size(); ++stratum_idx)
            for (size_t i = 0; i < strata[stratum_idx].size(); ++i)
                this->execute_member(stratum_idx, state.members[flat++]);
    }

    /// @brief executes the active step and loops on its transitions for
    /// same-cycle cascading. Bounded by members+1 so a chain of N steps
    /// can fire N transitions. stratum_idx=0 forces the active step to run
    /// unconditionally, matching stratum-0 parallel semantics.
    void walk_sequential(ScopeState &state) {
        // Strata variable nodes trail the steps and run every pass.
        for (size_t i = state.ir.steps.size(); i < state.members.size(); ++i)
            this->execute_member(0, state.members[i]);
        const size_t budget = state.members.size() + 1;
        for (size_t i = 0; i < budget; ++i) {
            if (state.active_step == NO_INDEX) return;
            this->execute_member(0, state.members[state.active_step]);
            if (!this->evaluate_transitions(state)) return;
            // The next step runs on the settle pass so it observes prior writes.
            if (!this->settled) return;
        }
    }

    /// @brief walks a nested-scope member or runs a leaf-node member. A leaf
    /// runs when stratum_idx==0 (entry nodes: once per activation), on
    /// changed_flags, or on a prior-cycle self-change. Running consumes the flag.
    void execute_member(const size_t stratum_idx, MemberState &m) {
        if (m.scope != NO_INDEX) {
            this->walk(this->scopes[m.scope]);
            return;
        }
        if (m.node == NO_INDEX) return;
        const size_t idx = m.node;
        this->visited_flags[idx] = 1;
        const bool was_self_changed = this->self_changed_flags[idx] != 0;
        if (was_self_changed) this->self_changed_flags[idx] = 0;
        const bool forced = stratum_idx == 0 &&
                            (!this->nodes[idx].entry || this->fired_flags[idx] == 0);
        if (forced || this->changed_flags[idx] || was_self_changed) {
            this->changed_flags[idx] = 0;
            this->fired_flags[idx] = 1;
            this->curr_node = m.node;
            this->nodes[this->curr_node].node->next(this->ctx);
        }
    }

    /// @brief clears self-changed and fired and calls reset on m's node. A once
    /// node keeps its fired flag. No-op if m is a scope member or an unresolved
    /// node-key.
    void reset_leaf_node(MemberState &m) {
        if (m.is_node() && m.node != NO_INDEX) {
            this->self_changed_flags[m.node] = 0;
            if (!this->nodes[m.node].once) this->fired_flags[m.node] = 0;
            this->nodes[m.node].node->reset(this->ctx);
        }
    }

    /// @brief fires the first transition whose `on` handle was freshly marked by the
    /// active step this cycle, and is truthy unless the transition is continuous.
    /// Inactive-owner transitions and stale outputs without a fresh mark are both
    /// ignored — the latter prevents latched comparisons from driving repeat
    /// transitions. Iterates the pre-filtered transitions_for_step list for the active
    /// step, which interleaves external transitions and the active step's own
    /// transitions in source order. Returns true if a transition fired.
    bool evaluate_transitions(ScopeState &state) {
        if (state.active_step == NO_INDEX ||
            state.active_step >= state.transitions_for_step.size())
            return false;
        const auto &transitions = state.ir.transitions;
        for (const size_t i: state.transitions_for_step[state.active_step]) {
            if (!this->fires(state, i)) continue;
            this->deactivate_member(state.members[state.active_step]);
            this->clear_transition_marks(state);
            const auto *step = std::get_if<ir::StepTarget>(&transitions[i].target);
            if (step == nullptr) {
                this->exit(state, i);
                return true;
            }
            const auto mit = state.member_by_key.find(step->key);
            if (mit == state.member_by_key.end()) return false;
            this->activate_sequential_step(state, mit->second);
            return true;
        }
        return false;
    }

    /// @brief fires the first exit of a parallel scope, in source order, whose `on`
    /// handle was freshly marked this cycle and is truthy unless the exit is
    /// continuous.
    void evaluate_exits(ScopeState &state) {
        for (size_t i = 0; i < state.ir.transitions.size(); ++i)
            if (this->fires(state, i)) {
                this->exit(state, i);
                return;
            }
    }

    /// @brief returns true when transition i of state has a fresh mark and, unless
    /// the transition is continuous, a truthy sample in its output. A firing
    /// transition consumes its mark.
    bool fires(const ScopeState &state, const size_t i) {
        const size_t handle_idx = state.transition_on_idx[i];
        if (handle_idx == NO_INDEX || !this->marked_flags[handle_idx]) return false;
        if (state.ir.transitions[i].kind != ir::EdgeKind::Continuous &&
            !this->nodes[state.transition_on_node[i]].node->has_truthy_sample(
                state.transition_on_output_idx[i]
            ))
            return false;
        this->marked_flags[handle_idx] = 0;
        return true;
    }

    /// @brief deactivates state through transition i, then activates the
    /// transition's target unless it is already active. Activating a target costs a
    /// settle pass, so the target runs this cycle wherever the walk visits it. A
    /// target equal to state restarts it.
    void exit(ScopeState &state, const size_t i) {
        this->deactivate_scope(state);
        const size_t target_idx = state.transition_targets[i];
        if (target_idx == NO_INDEX) return;
        auto &target = this->scopes[target_idx];
        if (target.active) return;
        this->activate_scope(target);
        this->settled = false;
    }

    /// @brief marks a scope active and primes its members. Sequential
    /// scopes reset their strata members and activate step 0; parallel
    /// scopes reset every leaf-node member and cascade-activate always-live
    /// nested scopes. Gated children wait for their Activation handle to
    /// fire via mark_changed; gated children with no handle stay inert
    /// (used for named top-level scopes awaiting an external trigger).
    void activate_scope(ScopeState &state) {
        if (!state.start.empty()) {
            const auto idx = static_cast<size_t>(&state - this->scopes.data());
            this->start_at(idx, state.start);
            return;
        }
        state.active = true;
        this->scopes_changed = true;
        if (state.ir.mode == ir::ScopeMode::Sequential) {
            for (size_t i = state.ir.steps.size(); i < state.members.size(); ++i)
                this->reset_leaf_node(state.members[i]);
            if (!state.ir.steps.empty()) this->activate_sequential_step(state, 0);
            return;
        }
        for (auto &m: state.members) {
            if (m.is_node()) {
                this->reset_leaf_node(m);
                continue;
            }
            if (m.scope == NO_INDEX) continue;
            auto &child = this->scopes[m.scope];
            if (child.ir.liveness == ir::Liveness::Always) this->activate_scope(child);
        }
    }

    /// @brief points the active pointer at idx and resets (or
    /// cascade-activates) that step.
    void activate_sequential_step(ScopeState &state, const size_t idx) {
        state.active_step = idx;
        this->scopes_changed = true;
        auto &m = state.members[idx];
        if (m.is_node()) {
            this->reset_leaf_node(m);
            return;
        }
        if (m.scope != NO_INDEX) this->activate_scope(this->scopes[m.scope]);
    }

    /// @brief deactivates the member's nested scope, or clears self-changed on its
    /// node.
    void deactivate_member(MemberState &m) {
        if (m.scope != NO_INDEX) {
            this->deactivate_scope(this->scopes[m.scope]);
            return;
        }
        if (m.node != NO_INDEX) this->self_changed_flags[m.node] = 0;
    }

    /// @brief drops the pending marks of state's own transitions, so a losing
    /// transition does not act after a sibling fired or after state restarts. Marks
    /// that an enclosing scope's transitions hold stay, because that scope has not
    /// evaluated them.
    void clear_transition_marks(const ScopeState &state) {
        for (const size_t h: state.transition_on_idx)
            if (h != NO_INDEX) this->marked_flags[h] = 0;
    }

    /// @brief marks a scope and every scope nested in it inactive, deactivates their
    /// leaf-node members, and drops the pending marks of each scope's transitions.
    void deactivate_scope(ScopeState &state) {
        if (state.ir.mode == ir::ScopeMode::Sequential) state.active_step = NO_INDEX;
        this->clear_transition_marks(state);
        for (auto &m: state.members)
            this->deactivate_member(m);
        state.active = false;
        state.partial = false;
        this->scopes_changed = true;
    }

    /// @brief starts the scope or the member that a names and returns true for a start.
    bool start(const Activation &a) {
        auto &state = this->scopes[a.scope];
        if (!a.path.empty()) {
            const bool partial = !state.active &&
                                 state.ir.mode != ir::ScopeMode::Sequential;
            const bool started = this->start_at(a.scope, a.path);
            state.partial = state.partial || partial;
            return started;
        }
        // A scope that runs in full does not start again.
        if (state.active && !state.partial) return false;
        if (state.active) this->deactivate_scope(state);
        this->activate_scope(state);
        return true;
    }

    /// @brief starts the member that path names and returns false if it already runs.
    bool start_at(size_t idx, const std::vector<size_t> &path) {
        for (size_t i = 0; i < path.size(); ++i) {
            auto &state = this->scopes[idx];
            const size_t member = path[i];
            const bool last = i == path.size() - 1;
            const bool sequential = state.ir.mode == ir::ScopeMode::Sequential;
            if (!state.active) {
                state.active = true;
                this->scopes_changed = true;
                const size_t first = sequential ? state.ir.steps.size() : 0;
                for (size_t j = first; j < state.members.size(); ++j)
                    this->reset_leaf_node(state.members[j]);
            }
            idx = state.members[member].scope;
            if (sequential && (last || state.active_step != member)) {
                if (last && state.active_step == member) return false;
                if (state.active_step != NO_INDEX) {
                    this->deactivate_member(state.members[state.active_step]);
                    this->clear_transition_marks(state);
                }
                if (last) {
                    this->activate_sequential_step(state, member);
                    return true;
                }
                state.active_step = member;
                this->scopes_changed = true;
            } else if (!sequential && last) {
                auto &child = this->scopes[idx];
                if (child.active) return false;
                this->activate_scope(child);
                return true;
            }
        }
        return false;
    }

    x::telem::Timestamp reserve_stamps(const size_t n) {
        const auto first = this->next_stamp;
        this->next_stamp = this->next_stamp + static_cast<int64_t>(n);
        return first;
    }

    /// @brief reports whether node can log e now. A node logs each different error one
    /// time in each ERROR_LOG_INTERVAL, and at most MAX_LOGGED_ERRORS different errors.
    bool take_log_line(Node &node, const x::errors::Error &e) const {
        const auto now = this->ctx.cycle.elapsed;
        std::erase_if(node.logged, [&](const LoggedError &l) {
            return now - l.at >= ERROR_LOG_INTERVAL;
        });
        const bool logged = std::ranges::any_of(node.logged, [&](const LoggedError &l) {
            return l.error.type() == e.type() && l.error.data() == e.data();
        });
        if (logged || node.logged.size() >= MAX_LOGGED_ERRORS) {
            node.not_logged++;
            return false;
        }
        node.logged.push_back({e, now});
        return true;
    }

    /// @brief sends e to the error handler along with the node that raised it. Only
    /// callable from inside a node's next().
    void report_error(const x::errors::Error &e) {
        DCHECK(this->curr_node != NO_INDEX);
        const auto &node = this->prog.nodes[this->curr_node];
        if (auto &state = this->nodes[this->curr_node]; this->take_log_line(state, e)) {
            const auto skipped = std::exchange(state.not_logged, 0);
            const auto suffix = skipped == 0
                                  ? std::string()
                                  : " (" + std::to_string(skipped) + " not logged)";
            if (e.matches(errors::WARNING))
                LOG(WARNING) << "[arc.scheduler] node " << node.key
                             << " reported a warning: " << e << suffix;
            else
                LOG(ERROR) << "[arc.scheduler] node " << node.key
                           << " encountered error: " << e << suffix;
        }
        this->error_handler(node, e);
    }

    /// @brief propagates the current node's output to downstream nodes, records a fresh
    /// transition mark, and starts each gated scope that this output activates, unless
    /// it runs. A conditional edge acts when the newest sample is truthy, and a
    /// conditional activation when any sample is. Only callable from inside a node's
    /// next() — curr_node is set by execute_member immediately before the call.
    void mark_changed(const size_t output_idx) {
        DCHECK(this->curr_node != NO_INDEX);
        const auto &n = this->nodes[this->curr_node];
        if (output_idx >= n.outputs.size()) return;
        const auto &out = n.outputs[output_idx];
        const bool truthy = n.node->is_output_truthy(output_idx);
        if (out.mark_handle_idx != NO_INDEX)
            this->marked_flags[out.mark_handle_idx] = 1;
        for (const auto &edge: out.edges)
            if (!edge.conditional || truthy) {
                this->changed_flags[edge.target_idx] = 1;
                // A self-mark never unsettles its own pass; it would loop forever.
                if (edge.target_idx != this->curr_node &&
                    this->visited_flags[edge.target_idx] != 0)
                    this->settled = false;
            }
        for (const auto &a: out.activates) {
            if (!a.continuous && !n.node->has_truthy_sample(output_idx)) continue;
            // A start of a scope that the walk already reached costs a settle pass.
            if (this->start(a) && this->scopes[a.scope].walked == this->pass)
                this->settled = false;
        }
    }

    void mark_self_changed() {
        DCHECK(this->curr_node != NO_INDEX);
        this->self_changed_flags[this->curr_node] = 1;
    }

    /// @brief records a fresh mark on the current node's ir::done_param pseudo-output.
    void mark_done() {
        DCHECK(this->curr_node != NO_INDEX);
        const size_t done = this->nodes[this->curr_node].done;
        if (done != NO_INDEX) this->marked_flags[done] = 1;
    }
};

namespace detail {
/// @brief returns the member of scope that is a scope with key, or nullptr.
inline const ir::Scope *member_scope(const ir::Scope &scope, const std::string &key) {
    for (const auto &m: scope.steps)
        if (m.scope && m.scope->key == key) return &*m.scope;
    for (const auto &stratum: scope.strata)
        for (const auto &m: stratum)
            if (m.scope && m.scope->key == key) return &*m.scope;
    return nullptr;
}

/// @brief returns a validation error when scope, or any scope nested under it, has a
/// transition or activation with no kind, a parallel transition with a step target, a
/// transition to a scope missing from top_level, or an activation path to no scope.
inline x::errors::Error
validate(const ir::Scope &scope, const std::unordered_set<std::string> &top_level) {
    const auto invalid = [&](const std::string &msg, const ir::Transition &t) {
        return x::errors::Error(
            x::errors::VALIDATION,
            "scope " + scope.key + " has a transition " + msg + ": " + t.to_string()
        );
    };
    for (const auto &t: scope.transitions) {
        if (t.kind == ir::EdgeKind::Unspecified) return invalid("with no kind", t);
        if (std::holds_alternative<ir::StepTarget>(t.target) &&
            scope.mode == ir::ScopeMode::Parallel)
            return invalid("with a step target it cannot take", t);
        if (const auto *jump = std::get_if<ir::ScopeTarget>(&t.target);
            jump != nullptr && !top_level.contains(jump->key))
            return invalid("to a scope that is not top-level", t);
    }
    if (std::ranges::find(
            scope.activations,
            ir::EdgeKind::Unspecified,
            &ir::Activation::kind
        ) != scope.activations.end())
        return x::errors::Error(
            x::errors::VALIDATION,
            "scope " + scope.key + " has an activation with no kind"
        );
    for (const auto &a: scope.activations) {
        const ir::Scope *at = &scope;
        for (const auto &key: a.path)
            if (at = member_scope(*at, key); at == nullptr)
                return x::errors::Error(
                    x::errors::VALIDATION,
                    "scope " + scope.key +
                        " has an activation with a path to no scope: " +
                        x::strings::join(a.path, ".")
                );
    }
    const ir::Scope *at = &scope;
    for (const auto &key: scope.start)
        if (at = member_scope(*at, key); at == nullptr)
            return x::errors::Error(
                x::errors::VALIDATION,
                "scope " + scope.key + " has a start that names no scope: " +
                    x::strings::join(scope.start, ".")
            );
    for (const auto &stratum: scope.strata)
        for (const auto &m: stratum)
            if (m.scope)
                if (auto err = validate(*m.scope, top_level); err) return err;
    for (const auto &m: scope.steps)
        if (m.scope)
            if (auto err = validate(*m.scope, top_level); err) return err;
    return x::errors::NIL;
}

/// @brief assembles a Scheduler from a compiled IR. Owns every piece of
/// state needed only during wiring — the key → node-index map, the
/// per-node param-to-ordinal maps, and the running marked_flags handle
/// counter — so the resulting Scheduler holds only what the hot path
/// consults. Builder state is destroyed when build returns; the
/// Scheduler's long-lived references into its own vectors are dense
/// size_t indices, which stay valid regardless of vector reallocation.
class Builder {
public:
    void build(
        Scheduler &s,
        std::unordered_map<std::string, std::unique_ptr<node::Node>> &node_impls
    ) {
        this->s = &s;
        this->populate_nodes(node_impls);
        this->wire_edges();
        s.scopes.reserve(count_scopes(s.prog.root));
        const size_t root_idx = this->build_scope_state(s.prog.root);
        this->register_scope(root_idx);
        s.marked_flags.assign(this->next_handle_idx, 0);
        std::unordered_map<std::string, size_t> top_level;
        for (const auto &m: s.scopes[root_idx].members)
            if (m.scope != NO_INDEX) top_level[s.scopes[m.scope].ir.key] = m.scope;
        for (const auto &j: this->jumps)
            if (const auto it = top_level.find(j.key); it != top_level.end())
                s.scopes[j.scope].transition_targets[j.idx] = it->second;
        s.activate_scope(s.scopes[root_idx]);
    }

private:
    /// @brief Scheduler being assembled; held as a raw pointer for the
    /// duration of build.
    Scheduler *s = nullptr;
    /// @brief node key to its dense index into Scheduler::nodes.
    std::unordered_map<std::string, size_t> nodes_by_key;
    /// @brief per-node "output name → ordinal" map used to find or
    /// allocate matching entries in Node::outputs while wiring. Indexed
    /// by Node::idx (dense [0, N)); kept off Scheduler::Node so the
    /// long-lived wrapper stays lean.
    std::vector<std::unordered_map<std::string, size_t>> output_by_param;
    /// @brief next index to assign to a freshly-discovered transition-source
    /// handle. After build, this is the final length of marked_flags.
    size_t next_handle_idx = 0;

    /// @brief transition idx of a scope, which activates the top-level scope key.
    struct Jump {
        size_t scope;
        size_t idx;
        std::string key;
    };

    /// @brief transitions that activate a top-level scope, resolved against the
    /// root's members once the whole scope tree exists.
    std::vector<Jump> jumps;

    /// @brief allocates the flat nodes vector and builds the key → node
    /// index map. Node::idx equals the slot in Scheduler::nodes, so dense
    /// auxiliary structures (output_by_param, hot-path index arrays) can
    /// be indexed by it directly.
    void populate_nodes(
        std::unordered_map<std::string, std::unique_ptr<node::Node>> &node_impls
    ) {
        const size_t n = this->s->prog.nodes.size();
        this->s->nodes.resize(n);
        this->s->changed_flags.assign(n, 0);
        this->s->self_changed_flags.assign(n, 0);
        this->s->fired_flags.assign(n, 0);
        this->s->visited_flags.assign(n, 0);
        this->nodes_by_key.reserve(n);
        this->output_by_param.resize(n);

        for (size_t idx = 0; idx < n; ++idx) {
            const auto &ir_node = this->s->prog.nodes[idx];
            auto &wrapper = this->s->nodes[idx];
            wrapper.key = ir_node.key;
            wrapper.idx = idx;
            wrapper.entry = ir::is_entry_node(this->s->prog, ir_node);
            wrapper.once = ir::is_once_node(this->s->prog, ir_node);
            const auto impl_it = node_impls.find(ir_node.key);
            if (impl_it != node_impls.end()) wrapper.node = std::move(impl_it->second);
            // Pre-seed outputs in the IR's declared order. Node impls
            // hardcode integer ordinals that match positions in this list;
            // wiring passes below use get_or_create_output, which finds
            // these pre-seeded entries by name via the side map.
            wrapper.outputs.reserve(ir_node.outputs.size());
            auto &params = this->output_by_param[idx];
            params.reserve(ir_node.outputs.size());
            for (const auto &p: ir_node.outputs) {
                params[p.name] = wrapper.outputs.size();
                wrapper.outputs.push_back(Scheduler::OutputResolved{});
            }
            this->nodes_by_key[ir_node.key] = idx;
        }
    }

    /// @brief single pass over edges (O(N+E)). Resolves each edge's source
    /// param to its local output ordinal and the target node to its dense
    /// flag-slice index so mark_changed needs zero hash lookups per edge.
    void wire_edges() {
        for (const auto &edge: this->s->prog.edges) {
            const size_t src = this->lookup_node(edge.source.node);
            if (src == NO_INDEX) continue;
            const size_t tgt = this->lookup_node(edge.target.node);
            if (tgt == NO_INDEX) continue;
            auto &src_node = this->s->nodes[src];
            const size_t out_idx = this->get_or_create_output(
                src_node,
                edge.source.param
            );
            src_node.outputs[out_idx].edges.push_back(
                Scheduler::OutEdge{tgt, edge.kind == ir::EdgeKind::Conditional}
            );
        }
    }

    /// @brief counts every scope reachable from sc (including sc itself).
    /// Used to size Scheduler::scopes exactly once so the recursive build
    /// doesn't need to reallocate.
    static size_t count_scopes(const ir::Scope &sc) {
        size_t n = 1;
        const auto count_member = [&](const ir::Member &m) {
            if (m.scope) n += count_scopes(*m.scope);
        };
        if (sc.mode == ir::ScopeMode::Parallel) {
            for (const auto &stratum: sc.strata)
                for (const auto &m: stratum)
                    count_member(m);
        } else if (sc.mode == ir::ScopeMode::Sequential) {
            for (const auto &m: sc.steps)
                count_member(m);
            for (const auto &stratum: sc.strata)
                for (const auto &m: stratum)
                    count_member(m);
        }
        return n;
    }

    /// @brief recursively constructs a ScopeState mirror of the IR scope
    /// tree into Scheduler::scopes and returns its index. The returned
    /// state is inert — activation runs only after build completes, via
    /// Scheduler::activate_scope on the root.
    size_t build_scope_state(const ir::Scope &sc) {
        const size_t this_idx{this->s->scopes.size()};
        this->s->scopes.emplace_back();
        this->s->scopes[this_idx].ir = sc;

        const auto append_member = [&](const ir::Member &m) {
            Scheduler::MemberState ms;
            ms.key = m.key();
            if (m.node_key.has_value()) {
                ms.node = this->lookup_node(*m.node_key);
            } else if (m.scope) {
                ms.scope = this->build_scope_state(*m.scope);
            }
            // Re-index rather than holding a reference across the recursion,
            // which may push onto scopes.
            this->s->scopes[this_idx].members.push_back(std::move(ms));
        };

        if (sc.mode == ir::ScopeMode::Parallel) {
            for (const auto &stratum: sc.strata)
                for (const auto &m: stratum)
                    append_member(m);
        } else if (sc.mode == ir::ScopeMode::Sequential) {
            for (const auto &m: sc.steps)
                append_member(m);
            // Strata variable nodes trail the steps so step indices stay stable.
            for (const auto &stratum: sc.strata)
                for (const auto &m: stratum)
                    append_member(m);
        }

        auto &state = this->s->scopes[this_idx];
        state.member_by_key.reserve(state.members.size());
        for (size_t i = 0; i < state.members.size(); ++i)
            state.member_by_key[state.members[i].key] = i;
        return this_idx;
    }

    /// @brief recursively wires each activation of a gated scope (an entry point or
    /// an anonymous body's trigger) onto its source Node, so mark_changed needs zero
    /// scheduler-wide hash lookups, and resolves each scope's transition tables.
    void register_scope(const size_t idx) {
        auto &state = this->s->scopes[idx];
        if (state.ir.liveness == ir::Liveness::Gated)
            for (const auto &a: state.ir.activations) {
                const size_t src = this->lookup_node(a.on.node);
                if (src == NO_INDEX) continue;
                auto path = this->member_path(idx, a.path);
                if (!path.has_value()) continue;
                auto &src_node = this->s->nodes[src];
                const size_t out_idx = this->get_or_create_output(src_node, a.on.param);
                src_node.outputs[out_idx].activates.push_back(
                    Scheduler::Activation{
                        idx,
                        a.kind == ir::EdgeKind::Continuous,
                        std::move(*path)
                    }
                );
            }
        if (auto start = this->member_path(idx, state.ir.start); start.has_value())
            state.start = std::move(*start);
        this->resolve_transitions(idx);
        for (auto &m: state.members)
            if (m.scope != NO_INDEX) this->register_scope(m.scope);
    }

    /// @brief returns the index of each member that keys names, or nullopt on a miss.
    [[nodiscard]] std::optional<std::vector<size_t>>
    member_path(size_t idx, const std::vector<std::string> &keys) const {
        std::vector<size_t> path;
        path.reserve(keys.size());
        for (const auto &key: keys) {
            const auto &members = this->s->scopes[idx].members;
            const auto it = std::ranges::find_if(
                members,
                [&](const Scheduler::MemberState &m) {
                    return m.scope != NO_INDEX && m.key == key;
                }
            );
            if (it == members.end()) return std::nullopt;
            path.push_back(static_cast<size_t>(it - members.begin()));
            idx = it->scope;
        }
        return path;
    }

    /// @brief populates the parallel transition slices on state from the
    /// IR's transition list. Each transition's on-handle is resolved to a
    /// (node-index, output ordinal) pair so the hot-path truthy check is a
    /// direct virtual call. The handle is also assigned a dense
    /// marked_flags index for the fresh-mark check, and the source node
    /// is mapped back to its owning member so transitions originating in
    /// inactive siblings can be skipped. Transitions whose on-node is
    /// unknown get NO_INDEX/NO_INDEX throughout and are silently skipped
    /// at evaluation time.
    void resolve_transitions(const size_t scope_idx) {
        auto &state = this->s->scopes[scope_idx];
        // Key: node index (dense [0, N)); value: owning member index.
        std::unordered_map<size_t, size_t> node_to_member;
        // Only steps own transitions; trailing strata variable nodes stay
        // external.
        for (size_t i = 0; i < state.ir.steps.size(); ++i)
            collect_member_nodes(state.members[i], i, node_to_member);

        const auto &transitions = state.ir.transitions;
        state.transition_owner.assign(transitions.size(), NO_INDEX);
        state.transition_on_idx.assign(transitions.size(), NO_INDEX);
        state.transition_on_node.assign(transitions.size(), NO_INDEX);
        state.transition_on_output_idx.assign(transitions.size(), NO_INDEX);
        state.transition_targets.assign(transitions.size(), NO_INDEX);
        for (size_t i = 0; i < transitions.size(); ++i) {
            if (const auto *jump = std::get_if<ir::ScopeTarget>(&transitions[i].target))
                this->jumps.push_back({scope_idx, i, jump->key});
            const size_t on = this->lookup_node(transitions[i].on.node);
            if (on == NO_INDEX) continue;
            auto &on_node = this->s->nodes[on];
            const size_t out_idx = this->get_or_create_output(
                on_node,
                transitions[i].on.param
            );
            auto &out = on_node.outputs[out_idx];
            if (out.mark_handle_idx == NO_INDEX)
                out.mark_handle_idx = this->next_handle_idx++;
            if (transitions[i].on.param == ir::done_param)
                on_node.done = out.mark_handle_idx;
            state.transition_on_node[i] = on;
            state.transition_on_output_idx[i] = out_idx;
            state.transition_on_idx[i] = out.mark_handle_idx;
            if (const auto it = node_to_member.find(on); it != node_to_member.end())
                state.transition_owner[i] = it->second;
        }
        // Pre-filter transitions per step so evaluate_transitions can
        // iterate a short list instead of scanning all N transitions per
        // cascade step. Each step's list contains transitions owned by
        // that step plus every external transition (owner == NO_INDEX),
        // in source order. A parallel scope evaluates its exits directly.
        if (state.ir.mode != ir::ScopeMode::Sequential) return;
        state.transitions_for_step.assign(state.members.size(), {});
        for (size_t m = 0; m < state.members.size(); ++m) {
            auto &list = state.transitions_for_step[m];
            for (size_t i = 0; i < transitions.size(); ++i) {
                const size_t owner = state.transition_owner[i];
                if (owner == NO_INDEX || owner == m) list.push_back(i);
            }
        }
    }

    /// @brief returns the node-local output index for the given param,
    /// allocating a fresh entry in Node::outputs if the param is not yet
    /// known. Used by every wiring pass — edges, transition sources, and
    /// activation sources — onto the owning Node.
    size_t get_or_create_output(Scheduler::Node &n, const std::string &param) {
        auto &params = this->output_by_param[n.idx];
        const auto it = params.find(param);
        if (it != params.end()) return it->second;
        const size_t idx = n.outputs.size();
        n.outputs.push_back(Scheduler::OutputResolved{});
        params[param] = idx;
        return idx;
    }

    /// @brief returns the Scheduler::nodes index for the given node key,
    /// or NO_INDEX when the key is unknown.
    size_t lookup_node(const std::string &key) {
        const auto it = this->nodes_by_key.find(key);
        return it == this->nodes_by_key.end() ? NO_INDEX : it->second;
    }

    /// @brief adds every node owned (directly or transitively) by m to out,
    /// tagged with the member index. A leaf-node member owns one node; a
    /// nested-scope member owns every node reachable through its scope
    /// tree. Unresolved node keys are skipped. Keyed by node index.
    void collect_member_nodes(
        Scheduler::MemberState &m,
        const size_t idx,
        std::unordered_map<size_t, size_t> &out
    ) const {
        if (m.is_node()) {
            if (m.node != NO_INDEX) out[m.node] = idx;
            return;
        }
        if (m.scope != NO_INDEX)
            collect_scope_nodes(this->s->scopes[m.scope], idx, out);
    }

    void collect_scope_nodes(
        Scheduler::ScopeState &sc,
        const size_t idx,
        std::unordered_map<size_t, size_t> &out
    ) const {
        for (auto &inner: sc.members) {
            if (inner.is_node()) {
                if (inner.node != NO_INDEX) out[inner.node] = idx;
            } else if (inner.scope != NO_INDEX)
                collect_scope_nodes(this->s->scopes[inner.scope], idx, out);
        }
    }
};

}

/// @brief returns a validation error when a transition or activation in root, or in
/// any scope nested under it, has an unspecified kind, when a transition has a target
/// its scope cannot reach, or when the path of an activation names no scope. A Core
/// that predates the kind field emits an IR with no kind.
inline x::errors::Error validate(const ir::Scope &root) {
    std::unordered_set<std::string> top_level;
    for (const auto &stratum: root.strata)
        for (const auto &m: stratum)
            if (m.scope) top_level.insert(m.scope->key);
    return detail::validate(root, top_level);
}

inline Scheduler::Scheduler(
    ir::IR prog,
    std::unordered_map<std::string, std::unique_ptr<node::Node>> &node_impls,
    ErrorHandler error_handler,
    ScopeHandler scope_handler
):
    error_handler(std::move(error_handler)),
    prog(std::move(prog)),
    scope_handler(std::move(scope_handler)),
    scoped(std::ranges::any_of(this->prog.root.strata, [](const ir::Members &stratum) {
        return std::ranges::any_of(stratum, [](const ir::Member &m) {
            return static_cast<bool>(m.scope);
        });
    })) {
    this->ctx.mark_changed = std::bind_front(&Scheduler::mark_changed, this);
    this->ctx.mark_self_changed = std::bind_front(&Scheduler::mark_self_changed, this);
    this->ctx.mark_done = std::bind_front(&Scheduler::mark_done, this);
    this->ctx.set_deadline =
        [this](const x::telem::TimeSpan at, const x::telem::TimeSpan span) {
            auto &min = this->min_deadline;
            if (at < min.at || (at == min.at && span < min.span)) min = {at, span};
        };
    this->ctx.report_error = std::bind_front(&Scheduler::report_error, this);
    // A lambda that holds only this fits in the local buffer of std::function, so the
    // copy that each WASM node takes before it calls the program does not allocate.
    this->ctx.reserve_stamps = [this](const size_t n) {
        return this->reserve_stamps(n);
    };
    detail::Builder().build(*this, node_impls);
}

}
