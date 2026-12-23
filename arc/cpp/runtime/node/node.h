// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstddef>
#include <functional>

#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

namespace arc::runtime::node {

/// @brief Indicates what triggered the current scheduler run.
enum class RunReason {
    /// @brief Scheduler run triggered by timer expiration.
    TimerTick,
    /// @brief Scheduler run triggered by input data arrival.
    ChannelInput,
};

/// @brief carries the timing shared by every producer in one scheduler pass.
/// The runtime loop reads the clock once, builds a Cycle, and hands it to
/// Scheduler::next; nothing downstream reads a clock of its own.
struct Cycle {
    /// @brief the wall clock sampled once at the top of the pass. Producers
    /// that have no upstream timestamp to carry forward stamp their output from
    /// it, so everything one pass writes shares a single reference.
    x::telem::Timestamp now;
    /// @brief the time elapsed since the runtime started. Used by time-based
    /// nodes (interval, wait) to track timing.
    x::telem::TimeSpan elapsed;
    /// @brief Indicates what triggered this scheduler run.
    /// Time-based nodes should only fire when reason is TimerTick.
    RunReason reason;
    /// @brief true in the first cycle of a step.
    bool first = true;
    /// @brief true when a later cycle of the same step can give more of its input. A
    /// node that pairs samples of several inputs waits for the last one.
    bool more = false;
};

/// @brief a time at which a timer node must run.
struct Deadline {
    /// @brief the elapsed time at which the node must run.
    x::telem::TimeSpan at = x::telem::TimeSpan::max();
    /// @brief the period of the timer that set the deadline.
    x::telem::TimeSpan span = x::telem::TimeSpan::max();
};

struct Context {
    /// @brief the timing of the scheduler pass the node runs in.
    Cycle cycle;
    /// @brief records that one of the current node's outputs has a new
    /// value for the current cycle. The ordinal is the output's 0-based
    /// position in the owning ir::Node's outputs slice. Zero hash
    /// lookups on the hot path.
    std::function<void(size_t output_idx)> mark_changed;
    /// @brief records that the node performed its work this cycle. A step whose
    /// node has no outputs completes on it.
    std::function<void()> mark_done;
    std::function<void()> mark_self_changed;
    /// @brief requests a run at the elapsed time at, for a timer with the period span.
    std::function<void(x::telem::TimeSpan at, x::telem::TimeSpan span)> set_deadline;
    std::function<void(const x::errors::Error &)> report_error;
    /// @brief takes n distinct timestamps from the cycle and returns the first; the
    /// rest follow 1 ns apart. Reservations in one pass never overlap, and the
    /// runtime's clock resumes above the last stamp reserved.
    std::function<x::telem::Timestamp(size_t n)> reserve_stamps;
};

class Node {
public:
    virtual ~Node() = default;

    virtual x::errors::Error next(Context &ctx) = 0;

    /// Reset is called when a stage containing this node is activated. Nodes
    /// can override to reset their internal state (e.g., timers, counters).
    /// Activation happens inside a cycle, so ctx carries that cycle's timing; a
    /// node that stamps an output on reset uses ctx.cycle.now like it would in next.
    /// Default implementation does nothing.
    virtual void reset(Context &) {}

    /// @brief reports whether the output at the given 0-based ordinal is truthy. Used
    /// by the scheduler to evaluate conditional edges and sequential-scope
    /// transitions — both fire only when the source output is truthy (non-zero for
    /// numeric types). A node that holds a state::Node can return
    /// state.is_output_truthy, which reads the output cache with no string lookup.
    [[nodiscard]] virtual bool is_output_truthy(size_t output_idx) const = 0;

    /// @brief reports whether any sample of the output at the given 0-based ordinal is
    /// truthy. The scheduler starts a scope on it, so that a start does not miss a
    /// sample that others follow in its series. A node that holds a state::Node can
    /// return state.has_truthy_sample.
    [[nodiscard]] virtual bool has_truthy_sample(size_t output_idx) const = 0;
};
}
