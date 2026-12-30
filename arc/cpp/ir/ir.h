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

#include "arc/cpp/ir/format.h"
#include "arc/cpp/ir/json.gen.h"
#include "arc/cpp/ir/proto.gen.h"
#include "arc/cpp/ir/types.gen.h"

namespace arc::ir {
inline const std::string default_output_param = "output";
inline const std::string default_input_param = "input";
inline const std::string lhs_input_param = "a";
inline const std::string rhs_input_param = "b";
/// @brief names the pseudo-output a node marks after its body runs, so a
/// transition on it can complete a step whose node has no outputs.
inline const std::string done_param = "$done";

inline bool operator==(const Handle &lhs, const Handle &rhs) {
    return lhs.node == rhs.node && lhs.param == rhs.param;
}

inline bool operator==(const Edge &lhs, const Edge &rhs) {
    return lhs.source == rhs.source && lhs.target == rhs.target && lhs.kind == rhs.kind;
}

/// @brief searches for a node by key. Returns the node when found, or nullptr
/// otherwise.
inline const Node *find_node(const IR &ir, const std::string &key) {
    for (const auto &n: ir.nodes)
        if (n.key == key) return &n;
    return nullptr;
}

/// @brief reports whether the input param of n names a channel and n reads no channel.
/// An edge into param then gives n the channel to write and never runs n.
inline bool writes_through(const Node &n, const std::string &param) {
    return n.channels.read.empty() &&
           std::ranges::any_of(n.inputs, [&](const types::Param &p) {
               return p.name == param && p.type.kind == types::Kind::Chan;
           });
}

/// @brief reports whether n is an entry node: it reads no channels and has no incoming
/// edges, except the ones that name a channel that it writes. Entry nodes fire once per
/// activation.
inline bool is_entry_node(const IR &ir, const Node &n) {
    if (!n.channels.read.empty()) return false;
    for (const auto &e: ir.edges)
        if (e.target.node == n.key && !writes_through(n, e.target.param)) return false;
    return true;
}

/// @brief reports whether n is the variable node of a channel alias, which holds the
/// key of the channel that the alias names now.
inline bool holds_channel(const Node &n) {
    return n.type == "variable" && !n.outputs.empty() &&
           n.outputs[0].type.kind == types::Kind::Chan;
}

/// @brief reports whether n is an entry node that initializes a stateful
/// variable. A once node fires on the first activation of its scope only.
inline bool is_once_node(const IR &ir, const Node &n) {
    if (!is_entry_node(ir, n)) return false;
    for (const auto &e: ir.edges) {
        if (e.source.node != n.key) continue;
        const auto *target = find_node(ir, e.target.node);
        if (target != nullptr && target->type == "stateful_variable" &&
            !target->inputs.empty() && e.target.param == target->inputs[0].name)
            return true;
    }
    return false;
}

/// @brief builds a leaf Member referencing the node with the given key.
inline Member node_member(std::string key) {
    Member m;
    m.node_key = std::move(key);
    return m;
}

/// @brief builds a Member wrapping the given nested Scope.
inline Member scope_member(Scope s) {
    Member m;
    m.scope = x::mem::indirect<Scope>(std::move(s));
    return m;
}
}

template<>
struct std::hash<arc::ir::Handle> {
    size_t operator()(const arc::ir::Handle &h) const noexcept {
        return std::hash<std::string>{}(h.node + h.param);
    }
};

template<>
struct std::hash<arc::ir::Edge> {
    size_t operator()(const arc::ir::Edge &e) const noexcept {
        return std::hash<arc::ir::Handle>{}(e.source) ^
               std::hash<arc::ir::Handle>{}(e.target) << 1 ^
               std::hash<int>{}(static_cast<int>(e.kind)) << 2;
    }
};
