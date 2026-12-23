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
/// nullopt for a type that holds no samples. A channel slot holds channel keys, and a
/// series slot holds samples of its element.
std::optional<x::telem::DataType> slot_data_type(const types::Type &t) {
    if (t.kind == types::Kind::Chan) return x::telem::UINT32_T;
    if (t.kind == types::Kind::Series && t.elem.has_value())
        return slot_data_type(*t.elem);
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

std::pair<std::shared_ptr<State>, x::errors::Error>
State::open(const Config &cfg, errors::Handler error_handler) {
    return open(
        cfg,
        std::make_shared<stl::channels::State>(cfg.channels, cfg.groups),
        std::make_shared<stl::strings::State>(),
        std::make_shared<stl::series::State>(),
        std::make_shared<stl::stateful::Variables>(),
        std::move(error_handler)
    );
}

std::pair<std::shared_ptr<State>, x::errors::Error> State::open(
    const Config &cfg,
    std::shared_ptr<stl::channels::State> channel,
    std::shared_ptr<stl::strings::State> strings,
    std::shared_ptr<stl::series::State> series,
    std::shared_ptr<stl::stateful::Variables> vars,
    errors::Handler error_handler
) {
    size_t total = 0;
    for (const auto &node: cfg.ir.nodes)
        total += node.outputs.size();
    std::vector<Value> values;
    values.reserve(total);
    std::unordered_map<ir::Handle, size_t> value_index;
    for (const auto &node: cfg.ir.nodes) {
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
            cfg,
            std::move(values),
            std::move(value_index),
            std::move(channel),
            std::move(strings),
            std::move(series),
            std::move(vars),
            std::move(error_handler)
        )),
        x::errors::NIL
    };
}

State::State(
    Config cfg,
    std::vector<Value> values,
    std::unordered_map<ir::Handle, size_t> value_index,
    std::shared_ptr<stl::channels::State> channel,
    std::shared_ptr<stl::strings::State> strings,
    std::shared_ptr<stl::series::State> series,
    std::shared_ptr<stl::stateful::Variables> vars,
    errors::Handler error_handler
):
    cfg(std::move(cfg)),
    values(std::move(values)),
    value_index(std::move(value_index)),
    channel(std::move(channel)),
    strings(std::move(strings)),
    series(std::move(series)),
    vars(std::move(vars)),
    error_handler(std::move(error_handler)) {}

std::pair<Node, x::errors::Error> State::node(const std::string &key) {
    const auto &ir_node = this->cfg.ir.node(key);
    const size_t num_inputs = ir_node.inputs.size();
    std::vector<ir::Edge> inputs(num_inputs);
    std::vector<Series> aligned_data(num_inputs);
    std::vector<Series> aligned_time(num_inputs);
    std::vector<Node::InputEntry> accumulated(num_inputs);
    std::vector<size_t> input_source_idx(num_inputs, Node::NO_SOURCE);
    std::vector<bool> is_reference(num_inputs);
    std::vector<bool> literal(num_inputs);

    for (size_t i = 0; i < num_inputs; i++)
        aligned_time[i] = x::mem::make_local_shared<x::telem::Series>(
            x::telem::TIMESTAMP_T,
            0
        );

    bool has_edge_fed = false;
    for (size_t i = 0; i < num_inputs; i++) {
        const auto &param = ir_node.inputs[i];
        // A channel input is a reference resolved by key in the host functions, not
        // a value stream. It carries no data series and never gates execution.
        if (param.type.kind == types::Kind::Chan) {
            is_reference[i] = true;
            if (auto edge = this->cfg.ir.edge_to(ir::Handle(key, param.name))) {
                inputs[i] = *edge;
                if (auto it = this->value_index.find(edge->source);
                    it != this->value_index.end())
                    input_source_idx[i] = it->second;
            }
            continue;
        }
        // A var input names its variable's node in type.name. It binds that
        // node's output slot directly: no edge, never gates or wakes.
        if (param.type.kind == types::Kind::VarRef) {
            is_reference[i] = true;
            ir::Handle src(param.type.name, ir::default_output_param);
            inputs[i] = ir::Edge(src, ir::Handle(key, param.name));
            if (auto it = this->value_index.find(src); it != this->value_index.end())
                input_source_idx[i] = it->second;
            continue;
        }
        ir::Handle target_handle(key, param.name);
        if (auto edge = this->cfg.ir.edge_to(target_handle)) {
            has_edge_fed = true;
            inputs[i] = *edge;
            const auto &source_handle = edge->source;
            auto idx_iter = this->value_index.find(source_handle);
            if (idx_iter != this->value_index.end()) {
                size_t idx = idx_iter->second;
                aligned_data[i] = x::mem::make_local_shared<x::telem::Series>(
                    this->values[idx].data->data_type(),
                    0
                );
                input_source_idx[i] = idx;
                accumulated[i].source = idx;
                accumulated[i].last_rev = 0;
                // Starting armed lets an OnReset input, which preserves this flag,
                // fire on its first arrival.
                accumulated[i].consumed = false;
            }
        } else {
            ir::Handle synthetic_handle("__default_" + key + "_" + param.name, "out");
            inputs[i] = ir::Edge(synthetic_handle, target_handle);

            auto data_series = parse_default_value(
                types::to_sample_value(param.value, param.type),
                param.type
            );
            auto time_series = x::mem::make_local_shared<x::telem::Series>(
                x::telem::Timestamp(0)
            );

            aligned_data[i] = data_series;
            aligned_time[i] = time_series;
            literal[i] = true;

            accumulated[i].data = data_series;
            accumulated[i].time = time_series;
            accumulated[i].last_rev = 0;
            accumulated[i].consumed = false;

            if (!this->value_index.contains(synthetic_handle)) {
                this->value_index[synthetic_handle] = this->values.size();
                this->values.emplace_back(Value{data_series, time_series});
            }
            input_source_idx[i] = this->value_index[synthetic_handle];
            accumulated[i].source = input_source_idx[i];
        }
    }

    // A node with no edge-fed data input never re-arms on its own; its trigger
    // edges register as gating-only entries so each fire re-runs it exactly once.
    // SY-4495: registering unconditionally would make multi-trigger nodes await
    // fresh values on every trigger before running.
    if (!has_edge_fed) {
        for (const auto &e: this->cfg.ir.edges) {
            if (e.target.node != key) continue;
            if (!ir_node.resolve_input(e.target.param).second) continue;
            inputs.push_back(e);
            aligned_data.emplace_back();
            aligned_time.push_back(
                x::mem::make_local_shared<x::telem::Series>(x::telem::TIMESTAMP_T, 0)
            );
            Node::InputEntry entry;
            if (const auto it = this->value_index.find(e.source);
                it != this->value_index.end())
                entry.source = it->second;
            entry.last_rev = 0;
            entry.consumed = false;
            input_source_idx.push_back(entry.source);
            accumulated.push_back(std::move(entry));
            is_reference.push_back(false);
            literal.push_back(false);
        }
    }

    // Register reads re-arm on fresh values; deref reads on post-entry values;
    // self-write feeders on Reset only.
    std::vector<Node::Rearm> rearm(inputs.size(), Node::Rearm::Always);
    for (size_t i = 0; i < inputs.size(); i++) {
        const auto *src_node = ir::find_node(this->cfg.ir, inputs[i].source.node);
        if (src_node == nullptr ||
            (src_node->type != "variable" && src_node->type != "stateful_variable"))
            continue;
        rearm[i] = Node::Rearm::OnFresh;
        if (!src_node->inputs.empty() && src_node->inputs[0].value.is_null())
            rearm[i] = Node::Rearm::OnArrival;
        for (const auto &e: this->cfg.ir.edges)
            if (e.target.node == src_node->key && e.source.node == key) {
                rearm[i] = Node::Rearm::OnReset;
                break;
            }
    }

    // A node that feeds a register it reads by var ref is an entry one-shot:
    // its trigger entries latch on Reset, matching the edge-fed read latch.
    bool self_write = false;
    for (const auto &param: ir_node.inputs) {
        if (param.type.kind != types::Kind::VarRef) continue;
        for (const auto &e: this->cfg.ir.edges)
            if (e.source.node == key && e.target.node == param.type.name) {
                self_write = true;
                break;
            }
    }
    if (self_write)
        for (size_t i = num_inputs; i < inputs.size(); i++)
            rearm[i] = Node::Rearm::OnReset;

    std::vector<ir::Handle> output_handles;
    std::vector<size_t> output_idx;
    for (const auto &output_param: ir_node.outputs) {
        ir::Handle handle(key, output_param.name);
        output_handles.push_back(handle);
        output_idx.push_back(this->value_index[handle]);
    }

    return {
        Node(
            *this,
            std::move(inputs),
            std::move(output_handles),
            std::move(input_source_idx),
            std::move(output_idx),
            std::move(accumulated),
            std::move(aligned_data),
            std::move(aligned_time),
            std::move(is_reference),
            std::move(literal),
            std::move(rearm),
            ir_node.inputs
        ),
        x::errors::NIL
    };
}

void State::ingest(const x::telem::Frame &frame) {
    this->channel->ingest(frame);
}

std::vector<stl::channels::Truncation> State::take_truncations() {
    return this->channel->take_truncations();
}

void State::set_reserved(const x::telem::Timestamp last) {
    this->channel->set_reserved(last);
}

x::telem::Timestamp
State::flush_into(x::telem::Frame &out, const x::telem::Timestamp now) {
    this->clear_reads(now);
    return this->flush_writes(out, now);
}

x::telem::Timestamp
State::flush_writes(x::telem::Frame &out, const x::telem::Timestamp now) {
    const auto highest = this->channel->flush_writes(out, now);
    this->series->clear();
    this->strings->clear();
    return highest;
}

void State::clear_reads(const x::telem::Timestamp now) {
    this->channel->clear_reads(now);
}

std::uint64_t State::most_added() const {
    return this->channel->most_added();
}

void State::select_series(const std::uint64_t i) {
    this->channel->select_series(i);
}

void State::reset() {
    (*this->channel).reset();
    this->strings->clear();
    this->series->clear();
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

void Node::init_input(size_t param_index, const Series &data, const Series &time) {
    if (param_index >= this->inputs.size()) return;
    if (this->accumulated[param_index].source == NO_SOURCE) return;
    auto &src = this->state.values[this->accumulated[param_index].source];
    src.data = data;
    src.time = time;
    src.rev = ++this->state.rev;
    this->accumulated[param_index].data = data;
    this->accumulated[param_index].time = time;
    this->accumulated[param_index].last_rev = 0;
    this->accumulated[param_index].consumed = false;
}

void Node::mark_fresh(const size_t param_index) const {
    this->state.values[this->output_idx[param_index]].rev = ++this->state.rev;
}

bool Node::has_time(const size_t param_index) const {
    if (this->is_reference[param_index] || this->literal[param_index]) return false;
    const auto &t = this->aligned_time[param_index];
    return t != nullptr && !t->empty();
}

int Node::time_source_idx() const {
    int best = -1;
    int64_t best_len = 0;
    for (size_t i = 0; i < this->inputs.size(); i++) {
        if (!this->has_time(i)) continue;
        const auto &d = this->aligned_data[i];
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
    for (size_t i = 0; i < this->inputs.size(); i++) {
        if (this->is_reference[i]) continue;
        has_data_input = true;
        bool refreshed = false;
        if (this->accumulated[i].source != NO_SOURCE) {
            const Value &src = this->state.values[this->accumulated[i].source];
            refreshed = src.rev > this->accumulated[i].last_rev;
            if (refreshed) {
                bool consumed = false;
                if (this->rearm[i] == Rearm::OnReset)
                    consumed = this->accumulated[i].consumed;
                this->accumulated[i].data = src.data;
                this->accumulated[i].time = src.time;
                this->accumulated[i].last_rev = src.rev;
                this->accumulated[i].consumed = consumed;
            }
        }
        this->stale[i] = !refreshed && this->accumulated[i].consumed;
        if (this->accumulated[i].data == nullptr || this->accumulated[i].data->empty())
            return false;
        if (!this->accumulated[i].consumed) has_unconsumed = true;
    }
    if (!has_data_input) return true;
    if (!has_unconsumed) return false;
    for (size_t i = 0; i < this->inputs.size(); i++) {
        if (this->is_reference[i]) continue;
        auto data = this->accumulated[i].data;
        auto time = this->accumulated[i].time;
        if (this->stale[i]) {
            if (data->size() > 1)
                data = x::mem::make_local_shared<x::telem::Series>(data->last());
            if (time != nullptr && time->size() > 1)
                time = x::mem::make_local_shared<x::telem::Series>(time->last());
        }
        this->aligned_data[i] = data;
        this->aligned_time[i] = time;
        this->accumulated[i].consumed = true;
    }
    return true;
}

bool Node::ref_sourced(const size_t param_index) const {
    return param_index < this->input_source_idx.size() &&
           this->is_reference[param_index] &&
           this->input_source_idx[param_index] != NO_SOURCE;
}

Series Node::ref_input(const size_t param_index) const {
    if (param_index < this->input_source_idx.size() &&
        this->is_reference[param_index]) {
        if (const auto idx = this->input_source_idx[param_index]; idx != NO_SOURCE)
            return this->state.values[idx].data;
    }
    return {};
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
    if (this->is_reference[i]) return;
    const auto src_idx = this->input_source_idx[i];
    if (src_idx == NO_SOURCE) return;
    const Value &src = this->state.values[src_idx];
    this->accumulated[i].source = src_idx;
    this->accumulated[i].data = src.data;
    this->accumulated[i].time = src.time;
    this->accumulated[i].last_rev = src.rev;
    this->accumulated[i].consumed = true;
}

std::pair<Series, bool> Node::consume_input(const size_t i) {
    if (i >= this->inputs.size() || this->is_reference[i]) return {Series(), false};
    const auto src_idx = this->input_source_idx[i];
    if (src_idx == NO_SOURCE) return {Series(), false};
    const Value &src = this->state.values[src_idx];
    if (src.data == nullptr || src.data->empty()) return {Series(), false};
    if (src.rev <= this->accumulated[i].last_rev && this->accumulated[i].consumed)
        return {Series(), false};
    this->accumulated[i].source = src_idx;
    this->accumulated[i].data = src.data;
    this->accumulated[i].time = src.time;
    this->accumulated[i].last_rev = src.rev;
    this->accumulated[i].consumed = true;
    this->aligned_data[i] = src.data;
    this->aligned_time[i] = src.time;
    return {src.data, true};
}

bool Node::input_fresh(const size_t i) const {
    if (i >= this->inputs.size() || this->is_reference[i]) return false;
    const auto src_idx = this->input_source_idx[i];
    if (src_idx == NO_SOURCE) return false;
    const Value &src = this->state.values[src_idx];
    if (src.data == nullptr || src.data->empty()) return false;
    return src.rev > this->accumulated[i].last_rev || !this->accumulated[i].consumed;
}

std::pair<Series, bool> Node::last_changed() {
    size_t best = 0;
    uint64_t best_rev = 0;
    bool found = false;
    for (size_t i = 0; i < this->inputs.size(); i++) {
        if (this->is_reference[i]) continue;
        const auto src_idx = this->input_source_idx[i];
        if (src_idx == NO_SOURCE) continue;
        const Value &src = this->state.values[src_idx];
        if (src.data == nullptr || src.data->empty()) continue;
        if (src.rev <= this->accumulated[i].last_rev && this->accumulated[i].consumed)
            continue;
        if (!found || src.rev > best_rev) {
            best = i;
            best_rev = src.rev;
            found = true;
        }
    }
    if (!found) return {Series(), false};
    const Value &src = this->state.values[this->input_source_idx[best]];
    this->accumulated[best].source = this->input_source_idx[best];
    this->accumulated[best].data = src.data;
    this->accumulated[best].time = src.time;
    this->accumulated[best].last_rev = best_rev;
    this->accumulated[best].consumed = true;
    return {src.data, true};
}

std::pair<size_t, x::errors::Error> Node::resolve_input(const std::string &name) const {
    for (size_t i = 0; i < this->params.size(); ++i)
        if (this->params[i].name == name) return {i, x::errors::NIL};
    return {
        0,
        x::errors::Error(x::errors::NOT_FOUND, "node has no input named " + name)
    };
}

stl::channels::Read Node::read_series(const types::ChannelKey key) const {
    return this->state.channel->read_series(key);
}

std::optional<stl::channels::Time> Node::time_of(
    const types::ChannelKey key,
    const size_t i,
    const stl::channels::ReserveStamps &reserve
) const {
    return this->state.channel->time_of(key, i, reserve);
}

void Node::set_reserve_stamps(const stl::channels::ReserveStamps &reserve) const {
    this->state.channel->set_reserve_stamps(reserve);
}

x::errors::Error Node::write_series(
    const types::ChannelKey key,
    const Series &data,
    const Series &time
) const {
    return this->state.channel->write_series(key, data, time);
}

x::errors::Error Node::take_write_error() const {
    return this->state.channel->take_write_error();
}

std::string Node::channel_text(const types::ChannelKey key) const {
    return this->state.channel->channel_text(key);
}

x::errors::Error
Node::conversion_error(const types::ChannelKey key, const x::telem::Series &ser) const {
    return this->state.channel->conversion_error(key, ser);
}

const Series &Node::input_time(const size_t param_index) const {
    return this->aligned_time[param_index];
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

namespace {
template<typename T>
bool any_non_zero(const x::telem::Series &s) {
    const auto *v = reinterpret_cast<const T *>(s.data());
    return std::any_of(v, v + s.size(), [](const T x) { return x != 0; });
}
}

bool Node::has_truthy_sample(const size_t output_idx) const {
    if (output_idx >= this->output_idx.size()) return false;
    const auto *s = this->state.values[this->output_idx[output_idx]].data.get();
    if (s == nullptr || s->empty()) return false;
    if (s->data_type() == x::telem::FLOAT64_T) return any_non_zero<double>(*s);
    if (s->data_type() == x::telem::FLOAT32_T) return any_non_zero<float>(*s);
    // A false, a zero integer, and an empty string hold only zero bytes, and any other
    // sample holds one that is not. The compare of each byte with the next one is much
    // faster than a loop.
    const auto *b = s->data();
    return b[0] != std::byte{0} || std::memcmp(b, b + 1, s->byte_size() - 1) != 0;
}

void Node::set_current_node_key(const std::string &key) {
    this->state.set_current_node_key(key);
}

void Node::clear_node(const std::string &key) {
    this->state.clear_node(key);
}

}
