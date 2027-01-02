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
#include <stdexcept>
#include <string>
#include <utility>

#include "x/cpp/errors/errors.h"

#include "arc/cpp/runtime/state/state.h"
#include "arc/cpp/types/types.h"

namespace arc::runtime::state {
namespace {
/// @brief returns the data type of the series that a value slot of type t holds, or
/// nullopt for a type that holds no samples. A channel slot holds channel keys. Each
/// sample of a series slot holds one whole series, as the bytes of its elements.
std::optional<x::telem::DataType> slot_data_type(const types::Type &t) {
    if (t.kind == types::Kind::Chan) return x::telem::UINT32_T;
    if (t.kind == types::Kind::Series && t.elem.has_value()) {
        if (!t.elem->telem().has_value()) return std::nullopt;
        return x::telem::BYTES_T;
    }
    return t.telem();
}
}

Series parse_default_value(
    const std::optional<x::telem::SampleValue> &value,
    const types::Type &type
) {
    const auto slot_type = slot_data_type(type);
    if (!slot_type.has_value())
        throw std::runtime_error("arc: type " + type.to_string() + " has no data type");
    const auto &data_type = *slot_type;
    if (value.has_value()) {
        if (type.kind == types::Kind::Bool)
            return x::mem::make_local_shared<x::telem::Series>(
                x::telem::cast<uint8_t>(data_type.cast(*value)) != 0
            );
        return x::mem::make_local_shared<x::telem::Series>(data_type.cast(*value));
    }
    switch (type.kind) {
        case types::Kind::I8:
            return x::mem::make_local_shared<x::telem::Series>(static_cast<int8_t>(0));
        case types::Kind::I16:
            return x::mem::make_local_shared<x::telem::Series>(static_cast<int16_t>(0));
        case types::Kind::I32:
            return x::mem::make_local_shared<x::telem::Series>(static_cast<int32_t>(0));
        case types::Kind::I64:
            return x::mem::make_local_shared<x::telem::Series>(static_cast<int64_t>(0));
        case types::Kind::U8:
            return x::mem::make_local_shared<x::telem::Series>(static_cast<uint8_t>(0));
        case types::Kind::U16:
            return x::mem::make_local_shared<x::telem::Series>(
                static_cast<uint16_t>(0)
            );
        case types::Kind::U32:
            return x::mem::make_local_shared<x::telem::Series>(
                static_cast<uint32_t>(0)
            );
        case types::Kind::U64:
            return x::mem::make_local_shared<x::telem::Series>(
                static_cast<uint64_t>(0)
            );
        case types::Kind::F32:
            return x::mem::make_local_shared<x::telem::Series>(0.0f);
        case types::Kind::F64:
            return x::mem::make_local_shared<x::telem::Series>(0.0);
        case types::Kind::Bool:
            return x::mem::make_local_shared<x::telem::Series>(false);
        default:
            return x::mem::make_local_shared<x::telem::Series>(data_type, 0);
    }
}

std::pair<std::shared_ptr<State>, x::errors::Error> State::open(const ir::IR &prog) {
    return open(
        prog,
        std::make_shared<stl::strings::State>(),
        std::make_shared<stl::series::State>(),
        std::make_shared<stl::stateful::Variables>()
    );
}

std::pair<std::shared_ptr<State>, x::errors::Error> State::open(
    const ir::IR &prog,
    std::shared_ptr<stl::strings::State> strings,
    std::shared_ptr<stl::series::State> series,
    std::shared_ptr<stl::stateful::Variables> vars
) {
    size_t total = 0;
    for (const auto &node: prog.nodes)
        total += node.outputs.size();
    std::vector<Value> values;
    values.reserve(total);
    std::unordered_map<ir::Handle, size_t> value_index;
    for (const auto &node: prog.nodes) {
        for (const auto &output: node.outputs) {
            const auto data_type = slot_data_type(output.type);
            if (!data_type.has_value())
                return {
                    nullptr,
                    x::errors::Error(
                        x::errors::VALIDATION,
                        "node " + node.key + " output " + output.name + " has type " +
                            output.type.to_string() + ", which has no data type"
                    )
                };
            value_index[ir::Handle(node.key, output.name)] = values.size();
            values.emplace_back(
                Value{
                    x::mem::local_shared<x::telem::Series>(*data_type, 0),
                    x::mem::local_shared<x::telem::Series>(x::telem::TIMESTAMP_T, 0)
                }
            );
        }
    }
    return {
        std::shared_ptr<State>(new State(
            prog,
            std::move(values),
            std::move(value_index),
            std::move(strings),
            std::move(series),
            std::move(vars)
        )),
        x::errors::NIL
    };
}

State::State(
    ir::IR prog,
    std::vector<Value> values,
    std::unordered_map<ir::Handle, size_t> value_index,
    std::shared_ptr<stl::strings::State> strings,
    std::shared_ptr<stl::series::State> series,
    std::shared_ptr<stl::stateful::Variables> vars
):
    prog(std::move(prog)),
    values(std::move(values)),
    value_index(std::move(value_index)),
    strings(std::move(strings)),
    series(std::move(series)),
    vars(std::move(vars)) {}

size_t State::source_of(const ir::Handle &handle) const {
    const auto it = this->value_index.find(handle);
    return it == this->value_index.end() ? Node::NO_SOURCE : it->second;
}

bool State::has_edge(const std::string &source, const std::string &target) const {
    return std::ranges::any_of(this->prog.edges, [&](const ir::Edge &e) {
        return e.source.node == source && e.target.node == target;
    });
}

bool State::is_variable(const std::string &key) const {
    const auto *n = ir::find_node(this->prog, key);
    return n != nullptr && (n->type == "variable" || n->type == "stateful_variable");
}

Node::Rearm State::rearm_rule(const std::string &key, const std::string &source) const {
    if (!this->is_variable(source)) return Node::Rearm::Always;
    const auto *src = ir::find_node(this->prog, source);
    if (this->has_edge(key, src->key)) return Node::Rearm::OnReset;
    if (!src->inputs.empty() && src->inputs[0].value.is_null())
        return Node::Rearm::OnArrival;
    return Node::Rearm::OnFresh;
}

Node::Input State::bind_input(const std::string &key, const types::Param &param) {
    Node::Input in;
    in.time = x::mem::make_local_shared<x::telem::Series>(x::telem::TIMESTAMP_T, 0);
    if (param.type.kind == types::Kind::VarRef) {
        // A var input names its variable's node in type.name. It binds that node's
        // output slot directly: no edge, never gates or wakes.
        in.reference = true;
        in.source = this->source_of({param.type.name, ir::default_output_param});
        in.computed = in.source != Node::NO_SOURCE &&
                      !this->is_variable(param.type.name);
        in.rearm = this->rearm_rule(key, param.type.name);
        return in;
    }
    // A channel input is a reference resolved by key in the host functions, not a
    // value stream. It carries no data series and never gates execution.
    in.reference = param.type.kind == types::Kind::Chan;
    if (const auto edge = this->prog.edge_to(ir::Handle(key, param.name))) {
        in.source = this->source_of(edge->source);
        in.rearm = this->rearm_rule(key, edge->source.node);
        if (!in.reference && in.source != Node::NO_SOURCE)
            in.data = x::mem::make_local_shared<x::telem::Series>(
                this->values[in.source].data->data_type(),
                0
            );
        return in;
    }
    if (in.reference) return in;
    in.literal = true;
    in.taken.data = parse_default_value(
        types::to_sample_value(param.value, param.type),
        param.type
    );
    in.taken.time = x::mem::make_local_shared<x::telem::Series>(x::telem::Timestamp(0));
    in.data = in.taken.data;
    in.time = in.taken.time;
    in.source = this->values.size();
    this->values.push_back(in.taken);
    return in;
}

std::pair<Node, x::errors::Error> State::node(const std::string &key) {
    const auto &ir_node = this->prog.node(key);
    std::vector<Node::Input> inputs;
    inputs.reserve(ir_node.inputs.size());
    bool data_fed = false;
    // A node that feeds a register it reads by var ref is an entry one-shot: its
    // trigger entries latch on Reset, matching the edge-fed read latch.
    bool one_shot = false;
    for (const auto &param: ir_node.inputs) {
        const auto &in = inputs.emplace_back(this->bind_input(key, param));
        data_fed = data_fed || (!in.reference && !in.literal);
        one_shot = one_shot || (param.type.kind == types::Kind::VarRef &&
                                this->has_edge(key, param.type.name));
    }

    // A node with no edge-fed data input never re-arms on its own; its trigger
    // edges register as gating-only entries so each fire re-runs it exactly once.
    // SY-4495: registering unconditionally would make multi-trigger nodes await
    // fresh values on every trigger before running.
    if (!data_fed)
        for (const auto &e: this->prog.edges) {
            if (e.target.node != key) continue;
            if (!ir_node.resolve_input(e.target.param).second) continue;
            Node::Input in;
            in.source = this->source_of(e.source);
            in.rearm = one_shot ? Node::Rearm::OnReset
                                : this->rearm_rule(key, e.source.node);
            in.time = x::mem::make_local_shared<x::telem::Series>(
                x::telem::TIMESTAMP_T,
                0
            );
            inputs.push_back(std::move(in));
        }

    std::vector<size_t> output_idx;
    output_idx.reserve(ir_node.outputs.size());
    for (const auto &param: ir_node.outputs)
        output_idx.push_back(this->source_of({key, param.name}));
    return {
        Node(*this, std::move(inputs), std::move(output_idx), ir_node.inputs),
        x::errors::NIL
    };
}

void State::clear_transients() {
    this->series->clear();
    this->strings->clear();
}

bool State::take_unit_overflow() {
    return this->series->take_unit_overflow();
}

void State::reset() {
    this->clear_transients();
    (*this->series).reset();
    (*this->vars).reset();
    this->authority_changes.clear();
}

void State::set_authority(
    std::optional<types::ChannelKey> channel_key,
    const uint8_t authority
) {
    authority_changes.push_back({channel_key, authority});
}

std::vector<AuthorityChange> State::flush_authority_changes() {
    std::vector<AuthorityChange> result;
    result.swap(authority_changes);
    return result;
}

void Node::set_unit_overflow() const {
    this->state.series->set_unit_overflow();
}

void Node::init_input(size_t param_index, const Series &data, const Series &time) {
    if (param_index >= this->inputs.size()) return;
    auto &in = this->inputs[param_index];
    if (in.reference || in.source == NO_SOURCE) return;
    this->state.values[in.source] = {data, time, ++this->state.rev};
    in.taken = {data, time};
    in.consumed = false;
}

void Node::mark_fresh(const size_t param_index) const {
    this->state.values[this->output_idx[param_index]].rev = ++this->state.rev;
}

bool Node::has_time(const size_t param_index) const {
    const auto &in = this->inputs[param_index];
    return !in.reference && !in.literal && in.time != nullptr && !in.time->empty();
}

int Node::time_source_idx() const {
    int best = -1;
    int64_t best_len = 0;
    for (size_t i = 0; i < this->inputs.size(); i++) {
        if (!this->has_time(i)) continue;
        const auto &d = this->inputs[i].data;
        const auto len = d == nullptr ? int64_t{0} : static_cast<int64_t>(d->size());
        if (len > best_len) {
            best = static_cast<int>(i);
            best_len = len;
        }
    }
    return best;
}

void Node::stamp_cycle(const x::telem::Timestamp now, const size_t output_idx) const {
    auto &t = this->output_time(output_idx);
    t->resize(1);
    t->set(0, now);
}

bool Node::refresh_inputs() {
    bool has_data_input = false;
    bool has_unconsumed = false;
    for (auto &in: this->inputs) {
        if (in.reference) continue;
        has_data_input = true;
        const auto *src = in.source == NO_SOURCE ? nullptr
                                                 : &this->state.values[in.source];
        const bool refreshed = src != nullptr && src->rev > in.taken.rev;
        in.stale = !refreshed && in.consumed;
        if (refreshed) {
            in.taken = *src;
            in.consumed = in.consumed && in.rearm == Rearm::OnReset;
        }
        if (in.taken.data == nullptr || in.taken.data->empty()) return false;
        if (!in.consumed) has_unconsumed = true;
    }
    if (!has_data_input) return true;
    if (!has_unconsumed) return false;
    for (auto &in: this->inputs) {
        if (in.reference) continue;
        in.data = in.taken.data;
        in.time = in.taken.time;
        if (in.stale) {
            if (in.data->size() > 1)
                in.data = x::mem::make_local_shared<x::telem::Series>(in.data->last());
            if (in.time != nullptr && in.time->size() > 1)
                in.time = x::mem::make_local_shared<x::telem::Series>(in.time->last());
        }
        in.consumed = true;
    }
    return true;
}

Arguments Node::computed_arguments() const {
    std::vector<size_t> sources;
    for (const auto &in: this->inputs)
        if (in.computed) sources.push_back(in.source);
    return {this->state, std::move(sources)};
}

bool Arguments::ready() const {
    return std::ranges::all_of(this->sources, [&](const size_t source) {
        return !this->state.values[source].data->empty();
    });
}

bool Node::ref_sourced(const size_t param_index) const {
    return param_index < this->inputs.size() && this->inputs[param_index].reference &&
           this->inputs[param_index].source != NO_SOURCE;
}

Series Node::ref_input(const size_t param_index) const {
    if (!this->ref_sourced(param_index)) return {};
    return this->state.values[this->inputs[param_index].source].data;
}

std::string Node::string_input(const std::string &name) const {
    const auto [i, err] = this->resolve_input(name);
    if (err) return "";
    if (const auto s = this->ref_input(i); s != nullptr && !s->empty())
        return x::telem::cast<std::string>(s->at(-1));
    const auto &p = this->params[i];
    if (p.value.is_string()) return p.value.get<std::string>();
    return "";
}

void Node::absorb_inputs() {
    for (size_t i = 0; i < this->inputs.size(); i++)
        this->absorb_input(i);
}

void Node::absorb_input(const size_t i) {
    auto &in = this->inputs[i];
    if (!in.reference && in.source != NO_SOURCE) this->consume(in);
}

bool Node::pending(const Input &in) const {
    if (in.reference || in.source == NO_SOURCE) return false;
    const Value &src = this->state.values[in.source];
    if (src.data == nullptr || src.data->empty()) return false;
    return src.rev > in.taken.rev || !in.consumed;
}

void Node::consume(Input &in) const {
    in.taken = this->state.values[in.source];
    in.consumed = true;
}

std::pair<Series, bool> Node::consume_input(const size_t i) {
    if (!this->input_fresh(i)) return {Series(), false};
    auto &in = this->inputs[i];
    this->consume(in);
    in.data = in.taken.data;
    in.time = in.taken.time;
    return {in.data, true};
}

bool Node::input_fresh(const size_t i) const {
    return i < this->inputs.size() && this->pending(this->inputs[i]);
}

std::pair<Series, bool> Node::last_changed() {
    Input *best = nullptr;
    for (auto &in: this->inputs) {
        if (!this->pending(in)) continue;
        this->consume(in);
        if (best == nullptr || in.taken.rev > best->taken.rev) best = &in;
    }
    if (best == nullptr) return {Series(), false};
    return {best->taken.data, true};
}

std::pair<size_t, x::errors::Error> Node::resolve_input(const std::string &name) const {
    for (size_t i = 0; i < this->params.size(); ++i)
        if (this->params[i].name == name) return {i, x::errors::NIL};
    return {
        0,
        x::errors::Error(x::errors::NOT_FOUND, "node has no input named " + name)
    };
}

const Series &Node::input_time(const size_t param_index) const {
    return this->inputs[param_index].time;
}

Series &Node::output(const size_t param_index) const {
    return this->state.values[this->output_idx[param_index]].data;
}

Series &Node::output_time(const size_t param_index) const {
    return this->state.values[this->output_idx[param_index]].time;
}

bool Node::is_output_truthy(size_t output_idx) const {
    if (output_idx >= this->output_idx.size()) return false;
    const auto *s = this->state.values[this->output_idx[output_idx]].data.get();
    return s != nullptr && Node::is_series_truthy(*s);
}

void Node::set_current_node_key(const std::string &key) {
    this->state.set_current_node_key(key);
}

void Node::clear_node(const std::string &key) {
    this->state.clear_node(key);
}

}
