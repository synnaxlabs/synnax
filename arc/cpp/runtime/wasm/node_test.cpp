// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <optional>
#include <stdexcept>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/telem/convert.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"

#include "arc/cpp/runtime/errors/errors.h"
#include "arc/cpp/runtime/state/state.h"
#include "arc/cpp/runtime/testutil/compile.h"
#include "arc/cpp/runtime/testutil/stamps.h"
#include "arc/cpp/runtime/wasm/factory.h"
#include "arc/cpp/runtime/wasm/module.h"
#include "arc/cpp/runtime/wasm/node.h"
#include "arc/cpp/stl/channels/channels.h"
#include "arc/cpp/stl/channels/state.h"
#include "arc/cpp/stl/error/error.h"
#include "arc/cpp/stl/math/math.h"
#include "arc/cpp/stl/series/series.h"
#include "arc/cpp/stl/stateful/stateful.h"
#include "arc/cpp/stl/strings/strings.h"
#include "arc/cpp/stl/time/time.h"

namespace arc::runtime {
/// @brief Finds the IR node with the given type in the module.
const arc::ir::Node *
find_node_by_type(const arc::program::Program &mod, const std::string &type) {
    for (const auto &node: mod.nodes)
        if (node.type == type) return &node;
    return nullptr;
}

/// @brief Finds the IR node with the given key in the module.
const arc::ir::Node *
find_node_by_key(const arc::program::Program &mod, const std::string &key) {
    for (const auto &node: mod.nodes)
        if (node.key == key) return &node;
    return nullptr;
}

node::Context make_context() {
    return node::Context{
        .cycle = {.elapsed = x::telem::SECOND},
        .mark_changed = [](size_t) {},
        .mark_done = [] {},
        .report_error = [](const x::errors::Error &) {},
        .reserve_stamps = testutil::reserve_stamps(),
    };
}

/// @brief writes data to the first output of node in alignment domain, stamped at the
/// offsets from the epoch, and marks the output fresh.
void write_output(
    const state::Node &node,
    x::telem::Series data,
    const std::vector<x::telem::TimeSpan> &offsets,
    const std::uint32_t domain = 1
) {
    std::vector<x::telem::Timestamp> stamps;
    stamps.reserve(offsets.size());
    for (const auto &offset: offsets)
        stamps.emplace_back(offset);
    auto time = x::telem::Series(stamps);
    data.alignment = x::telem::Alignment(domain, 0);
    time.alignment = x::telem::Alignment(domain, 0);
    node.output(0) = x::mem::make_local_shared<x::telem::Series>(std::move(data));
    node.output_time(0) = x::mem::make_local_shared<x::telem::Series>(std::move(time));
    node.mark_fresh(0);
}

/// @brief creates an index channel and a channel of the data type that it indexes,
/// named from the given prefix.
std::pair<synnax::channel::Channel, synnax::channel::Channel> create_indexed_pair(
    const synnax::Synnax &client,
    const std::string &prefix,
    const x::telem::DataType &data_type = x::telem::INT64_T
) {
    auto idx = ASSERT_NIL_P(client.channels.create(
        make_unique_channel_name(prefix + "_idx"),
        x::telem::TIMESTAMP_T,
        0,
        true
    ));
    auto ch = ASSERT_NIL_P(
        client.channels.create(make_unique_channel_name(prefix), data_type, idx.key)
    );
    return {idx, ch};
}

/// @brief Builds a set of STL modules from the given state.
std::vector<std::shared_ptr<stl::Module>> build_stl_modules(
    const std::shared_ptr<stl::channels::State> &channel_st,
    const std::shared_ptr<stl::strings::State> &str_st,
    const std::shared_ptr<stl::series::State> &series_st,
    const std::shared_ptr<stl::stateful::Variables> &var_st
) {
    return {
        std::make_shared<stl::channels::Module>(channel_st, str_st),
        std::make_shared<stl::stateful::Module>(var_st, series_st, str_st),
        std::make_shared<stl::series::Module>(series_st),
        std::make_shared<stl::strings::Module>(str_st),
        std::make_shared<stl::math::Module>(),
        std::make_shared<stl::time::Module>(
            str_st,
            [](const std::string &, const std::string &) {}
        ),
        std::make_shared<stl::error::Module>(arc::runtime::errors::noop_handler),
    };
}

/// @brief opens the WASM module of program with the STL modules on new state.
std::shared_ptr<wasm::Module> open_with_stl(const arc::program::Program &program) {
    auto str_st = std::make_shared<stl::strings::State>();
    return ASSERT_NIL_P(
        wasm::Module::open({
            .program = program,
            .modules = build_stl_modules(
                std::make_shared<stl::channels::State>(),
                str_st,
                std::make_shared<stl::series::State>(),
                std::make_shared<stl::stateful::Variables>()
            ),
            .strings = str_st,
        })
    );
}

/// @brief compiles a single Arc function definition, calls its exported WASM
/// function directly with the given params, and returns the first output value.
/// A function declaration compiles and exports to WASM on its own, so the
/// definition is compiled as-is with no flow or channel scaffolding.
template<typename T>
T call_func(
    const synnax::Synnax &client,
    const std::string &func_def,
    const std::vector<x::telem::SampleValue> &params = {}
) {
    // Parse function name: first word after "func "
    auto func_pos = func_def.find("func ");
    if (func_pos == std::string::npos)
        throw std::runtime_error("call_func: no 'func ' in definition");
    auto name_start = func_pos + 5;
    auto name_end = func_def.find_first_of("( ", name_start);
    auto func_name = func_def.substr(name_start, name_end - name_start);

    auto mod = testutil::compile_text(client, func_def);
    auto wasm_mod = open_with_stl(mod);

    auto func = ASSERT_NIL_P(wasm_mod->func(func_name));
    std::vector<wasm::Module::Function::Result> results;
    auto err = func.call(params, results);
    if (err) throw std::runtime_error("WASM call failed: " + err.message());
    if (results.empty() || !results[0].changed)
        throw std::runtime_error("No output produced");
    return std::get<T>(results[0].value);
}

/// @brief compiles a program that pipes a new virtual float32 channel into a function
/// that doubles it.
arc::program::Program compile_double(const synnax::Synnax &client) {
    const auto ch = ASSERT_NIL_P(client.channels.create(
        make_unique_channel_name("input"),
        x::telem::FLOAT32_T,
        true
    ));
    return testutil::compile_text(client, R"(
func double() {val f32} f32 {
    return val * 2.0
}
)" + ch.name + " -> double()");
}

/// @brief Factory::handles returns true for functions in the module.
TEST(FactoryTest, HandlesReturnsTrueForExistingFunction) {
    const auto client = new_test_client();
    auto mod = compile_double(client);
    auto wasm_mod = ASSERT_NIL_P(wasm::Module::open({.program = mod}));
    wasm::Factory factory(wasm_mod);

    EXPECT_TRUE(factory.handles("double"));
    EXPECT_FALSE(factory.handles("nonexistent"));
}

/// @brief Factory::create returns NOT_FOUND when function doesn't exist.
TEST(FactoryTest, CreateReturnsErrorWhenFunctionNotFound) {
    const auto client = new_test_client();
    auto mod = compile_double(client);
    auto wasm_mod = ASSERT_NIL_P(wasm::Module::open({.program = mod}));
    wasm::Factory factory(wasm_mod);

    arc::ir::Node fake_node;
    fake_node.key = "fake_node";
    fake_node.type = "nonexistent";

    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{.ir = static_cast<const arc::ir::IR &>(mod), .channels = {}},
            arc::runtime::errors::noop_handler
        )
    );
    auto node_state = ASSERT_NIL_P(state->node(mod.nodes[0].key));

    const arc::ir::IR &prog = mod;
    node::Config cfg(prog, fake_node, std::move(node_state));
    ASSERT_OCCURRED_AS_P(factory.create(std::move(cfg)), x::errors::NOT_FOUND);
}

/// @brief Factory::create succeeds with valid function.
TEST(FactoryTest, CreateSucceedsWithValidConfig) {
    const auto client = new_test_client();
    auto mod = compile_double(client);
    auto wasm_mod = ASSERT_NIL_P(wasm::Module::open({.program = mod}));
    wasm::Factory factory(wasm_mod);

    const auto *func_node = find_node_by_type(mod, "double");
    ASSERT_NE(func_node, nullptr);

    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{.ir = static_cast<const arc::ir::IR &>(mod), .channels = {}},
            arc::runtime::errors::noop_handler
        )
    );
    auto node_state = ASSERT_NIL_P(state->node(func_node->key));

    const arc::ir::IR &prog = mod;
    node::Config cfg(prog, *func_node, std::move(node_state));
    auto node = ASSERT_NIL_P(factory.create(std::move(cfg)));
    ASSERT_NE(node, nullptr);
}

/// @brief Factory::create rejects a node whose params do not match its signature.
TEST(FactoryTest, CreateReturnsErrorWhenParamsMismatchSignature) {
    const auto client = new_test_client();
    auto mod = compile_double(client);
    auto wasm_mod = ASSERT_NIL_P(wasm::Module::open({.program = mod}));
    wasm::Factory factory(wasm_mod);

    const auto *func_node = find_node_by_type(mod, "double");
    ASSERT_NE(func_node, nullptr);

    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{.ir = static_cast<const arc::ir::IR &>(mod), .channels = {}},
            arc::runtime::errors::noop_handler
        )
    );
    auto node_state = ASSERT_NIL_P(state->node(func_node->key));

    const arc::ir::IR &prog = mod;
    auto mismatched = *func_node;
    mismatched.outputs.clear();
    node::Config cfg(prog, mismatched, std::move(node_state));
    ASSERT_OCCURRED_AS_P(factory.create(std::move(cfg)), x::errors::VALIDATION);
}

/// @brief Node::next returns early and doesn't mark outputs when no inputs refreshed.
TEST(NodeTest, NextReturnsEarlyWhenNoInputsRefreshed) {
    const auto client = new_test_client();
    auto mod = compile_double(client);
    auto wasm_mod = ASSERT_NIL_P(wasm::Module::open({.program = mod}));
    const auto *func_node = find_node_by_type(mod, "double");
    ASSERT_NE(func_node, nullptr);

    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{.ir = static_cast<const arc::ir::IR &>(mod), .channels = {}},
            arc::runtime::errors::noop_handler
        )
    );
    auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("double"));

    wasm::Node node(mod, *func_node, std::move(node_state), func, wasm_mod->strings());

    auto ctx = make_context();
    std::vector<std::string> changed_outputs;
    ctx.mark_changed = [&](size_t i) {
        changed_outputs.push_back(func_node->outputs[i].name);
    };

    bool done = false;
    ctx.mark_done = [&] { done = true; };

    ASSERT_NIL(node.next(ctx));
    EXPECT_TRUE(changed_outputs.empty());
    EXPECT_FALSE(done);
}

/// @brief reset() keeps a consumed edge-fed input on stage re-entry.
TEST(NodeTest, ResetKeepsConsumedEdgeFedInput) {
    const auto client = new_test_client();

    const auto [input_idx, input_ch] = create_indexed_pair(
        client,
        "input",
        x::telem::FLOAT32_T
    );
    const auto &input_name = input_ch.name;

    const std::string source = R"(
func double() {val f32} f32 {
    return val * 2.0
}
)" + input_name + " -> double()";

    auto mod = testutil::compile_text(client, source);
    auto wasm_mod = ASSERT_NIL_P(wasm::Module::open({.program = mod}));
    const auto *func_node = find_node_by_type(mod, "double");
    ASSERT_NE(func_node, nullptr);

    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels =
                    {{input_idx.key, x::telem::TIMESTAMP_T, 0},
                     {input_ch.key, x::telem::FLOAT32_T, input_idx.key}}
            },
            arc::runtime::errors::noop_handler
        )
    );

    // Feed the upstream 'on' node so 'double' has an unconsumed input.
    const auto *on_node = find_node_by_type(mod, "on");
    ASSERT_NE(on_node, nullptr);
    auto on_node_state = ASSERT_NIL_P(state->node(on_node->key));
    write_output(
        on_node_state,
        x::telem::Series(std::vector{5.0f, 10.0f, 15.0f}),
        {1 * x::telem::MICROSECOND,
         2 * x::telem::MICROSECOND,
         3 * x::telem::MICROSECOND}
    );

    auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("double"));
    wasm::Node node(mod, *func_node, std::move(node_state), func, wasm_mod->strings());

    auto ctx = make_context();
    int changes = 0;
    ctx.mark_changed = [&](size_t) { changes++; };

    ASSERT_NIL(node.next(ctx));
    EXPECT_EQ(changes, 1);

    // Same upstream data already consumed: no re-run.
    changes = 0;
    ASSERT_NIL(node.next(ctx));
    EXPECT_EQ(changes, 0);

    // Stage re-entry keeps the consumed input, so the node does not re-run.
    node.reset(ctx);
    changes = 0;
    ASSERT_NIL(node.next(ctx));
    EXPECT_EQ(changes, 0);

    // A new upstream value runs it again.
    on_node_state.output(0) = x::mem::make_local_shared<x::telem::Series>(
        std::vector{20.0f}
    );
    on_node_state.output_time(0) = x::mem::make_local_shared<x::telem::Series>(
        std::vector{x::telem::Timestamp(4 * x::telem::MICROSECOND)}
    );
    on_node_state.mark_fresh(0);
    ASSERT_NIL(node.next(ctx));
    EXPECT_EQ(changes, 1);
}

/// @brief Node::next executes WASM function and produces correct output.
TEST(NodeTest, NextExecutesFunctionAndProducesOutput) {
    const auto client = new_test_client();

    const auto [input_idx, input_ch] = create_indexed_pair(
        client,
        "input",
        x::telem::FLOAT32_T
    );
    const auto &input_name = input_ch.name;
    const auto [output_idx, output_ch] = create_indexed_pair(
        client,
        "output",
        x::telem::FLOAT32_T
    );
    const auto &output_name = output_ch.name;

    const std::string source = R"(
func double() {val f32} f32 {
    return val * 2.0
}
)" + input_name + " -> double() -> " +
                               output_name;

    auto mod = testutil::compile_text(client, source);
    auto wasm_mod = ASSERT_NIL_P(wasm::Module::open({.program = mod}));
    const auto *func_node = find_node_by_type(mod, "double");
    ASSERT_NE(func_node, nullptr);

    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels =
                    {{input_idx.key, x::telem::TIMESTAMP_T, 0},
                     {input_ch.key, x::telem::FLOAT32_T, input_idx.key},
                     {output_idx.key, x::telem::TIMESTAMP_T, 0},
                     {output_ch.key, x::telem::FLOAT32_T, output_idx.key}}
            },
            arc::runtime::errors::noop_handler
        )
    );

    // Find the 'on' node that reads from the input channel
    const auto *on_node = find_node_by_type(mod, "on");
    ASSERT_NE(on_node, nullptr);

    // Get the 'on' node's state and set its outputs directly
    // This simulates what on.next() would do after reading from channels
    auto on_node_state = ASSERT_NIL_P(state->node(on_node->key));

    auto on_data = x::telem::Series(std::vector{5.0f, 10.0f, 15.0f});
    on_data.alignment = x::telem::Alignment(1, 0);
    on_node_state.output(0) = x::mem::make_local_shared<x::telem::Series>(
        std::move(on_data)
    );

    auto on_time = x::telem::Series(
        std::vector{
            x::telem::Timestamp(1 * x::telem::MICROSECOND),
            x::telem::Timestamp(2 * x::telem::MICROSECOND),
            x::telem::Timestamp(3 * x::telem::MICROSECOND)
        }
    );
    on_time.alignment = x::telem::Alignment(1, 0);
    on_node_state.output_time(0) = x::mem::make_local_shared<x::telem::Series>(
        std::move(on_time)
    );
    on_node_state.mark_fresh(0);

    // Now set up the double node
    auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("double"));

    wasm::Node node(mod, *func_node, std::move(node_state), func, wasm_mod->strings());

    auto ctx = make_context();
    std::vector<std::string> changed_outputs;
    ctx.mark_changed = [&](size_t i) {
        changed_outputs.push_back(func_node->outputs[i].name);
    };

    bool done = false;
    ctx.mark_done = [&] { done = true; };

    ASSERT_NIL(node.next(ctx));
    ASSERT_EQ(changed_outputs.size(), 1);
    EXPECT_TRUE(done);

    // Verify the double node's output
    auto double_node_state = ASSERT_NIL_P(state->node(func_node->key));
    const auto &output = double_node_state.output(0);
    ASSERT_EQ(output->size(), 3);
    EXPECT_FLOAT_EQ(output->at<float>(0), 10.0f);
    EXPECT_FLOAT_EQ(output->at<float>(1), 20.0f);
    EXPECT_FLOAT_EQ(output->at<float>(2), 30.0f);
}

/// @brief an add node fed by two sources, driven one write at a time. Mirrors the
/// omitted-channel calculator specs in the Core.
struct AddProgram {
    synnax::Synnax client = new_test_client();
    program::Program mod;
    ir::IR ir;
    std::shared_ptr<wasm::Module> wasm_mod;
    std::shared_ptr<state::State> state;
    std::optional<wasm::Node> node;
    std::vector<std::string> changed_outputs;

    AddProgram() {
        mod = testutil::compile_text(
            client,
            "func add(a f32, b f32) f32 {\n    return a + b\n}"
        );
        auto [opened, err] = wasm::Module::open({.program = mod});
        if (err) throw std::runtime_error(err.message());
        wasm_mod = std::move(opened);
        const auto &fn = mod.function("add");
        ir.functions.push_back(fn);
        arc::types::Param output;
        output.name = "output";
        output.type = arc::types::Type{.kind = arc::types::Kind::F32};
        for (const auto &key: {"a", "b"}) {
            ir::Node source;
            source.key = key;
            source.type = key;
            source.outputs.push_back(output);
            ir.nodes.push_back(source);
            ir.edges.emplace_back(ir::Handle(key, "output"), ir::Handle("add", key));
        }
        ir::Node add;
        add.key = "add";
        add.type = "add";
        add.inputs = fn.inputs;
        add.outputs = fn.outputs;
        ir.nodes.push_back(add);
        auto [opened_state, open_err] = state::State::open(
            state::Config{.ir = ir, .channels = {}},
            arc::runtime::errors::noop_handler
        );
        if (open_err) throw std::runtime_error(open_err.message());
        state = std::move(opened_state);
        auto [node_state, state_err] = state->node("add");
        if (state_err) throw std::runtime_error(state_err.message());
        auto [func, func_err] = wasm_mod->func("add");
        if (func_err) throw std::runtime_error(func_err.message());
        node.emplace(
            ir,
            ir.nodes.back(),
            std::move(node_state),
            func,
            wasm_mod->strings()
        );
    }

    /// @brief publishes one write of values on the named source node.
    void feed(
        const std::string &source,
        const std::uint32_t domain,
        const std::vector<x::telem::Timestamp> &stamps,
        const std::vector<float> &values
    ) const {
        auto [src, err] = state->node(source);
        if (err) throw std::runtime_error(err.message());
        auto data = x::telem::Series(values);
        data.alignment = x::telem::Alignment(domain, 0);
        src.output(0) = x::mem::make_local_shared<x::telem::Series>(std::move(data));
        auto time = x::telem::Series(stamps);
        time.alignment = x::telem::Alignment(domain, 0);
        src.output_time(0) = x::mem::make_local_shared<x::telem::Series>(
            std::move(time)
        );
        src.mark_fresh(0);
    }

    /// @brief runs the add node once and returns whether it emitted.
    bool next() {
        changed_outputs.clear();
        auto ctx = make_context();
        ctx.mark_changed = [&](size_t i) {
            changed_outputs.push_back(ir.nodes.back().outputs[i].name);
        };
        if (const auto err = node.value().next(ctx))
            throw std::runtime_error(err.message());
        return !changed_outputs.empty();
    }

    [[nodiscard]] state::Series output() const {
        auto [n, err] = state->node("add");
        if (err) throw std::runtime_error(err.message());
        return n.output(0);
    }

    [[nodiscard]] state::Series output_time() const {
        auto [n, err] = state->node("add");
        if (err) throw std::runtime_error(err.message());
        return n.output_time(0);
    }
};

std::vector<x::telem::Timestamp> seconds(const std::vector<int64_t> &values) {
    std::vector<x::telem::Timestamp> out;
    out.reserve(values.size());
    for (const auto v: values)
        out.emplace_back(v * x::telem::SECOND);
    return out;
}

/// @brief an omitted channel holds its last sample, stamped from the fresh input.
TEST(NodeTest, OmittedChannelHoldsItsLastSample) {
    AddProgram p;
    p.feed("a", 5, seconds({10, 20, 30}), {15, 25, 35});
    p.feed("b", 5, seconds({10, 20, 30}), {5, 10, 15});
    ASSERT_TRUE(p.next());
    ASSERT_EQ(p.output()->size(), 3);
    EXPECT_FLOAT_EQ(p.output()->at<float>(0), 20.0f);
    EXPECT_FLOAT_EQ(p.output()->at<float>(1), 35.0f);
    EXPECT_FLOAT_EQ(p.output()->at<float>(2), 50.0f);

    p.feed("a", 6, seconds({40}), {45});
    ASSERT_TRUE(p.next());
    ASSERT_EQ(p.output()->size(), 1);
    EXPECT_FLOAT_EQ(p.output()->at<float>(0), 60.0f);
    ASSERT_EQ(p.output_time()->size(), 1);
    EXPECT_EQ(
        p.output_time()->at<x::telem::Timestamp>(0),
        x::telem::Timestamp(40 * x::telem::SECOND)
    );
}

/// @brief an omitted channel with no prior sample yields nothing.
TEST(NodeTest, OmittedChannelWithNoPriorSampleYieldsNothing) {
    AddProgram p;
    p.feed("a", 5, seconds({10}), {15});
    ASSERT_FALSE(p.next());
}

/// @brief an omitted channel holds through two omissions.
TEST(NodeTest, OmittedChannelHoldsThroughTwoOmissions) {
    AddProgram p;
    p.feed("a", 5, seconds({10}), {15});
    p.feed("b", 5, seconds({10}), {5});
    ASSERT_TRUE(p.next());
    ASSERT_EQ(p.output()->size(), 1);
    EXPECT_FLOAT_EQ(p.output()->at<float>(0), 20.0f);

    p.feed("a", 6, seconds({20}), {25});
    ASSERT_TRUE(p.next());
    ASSERT_EQ(p.output()->size(), 1);
    EXPECT_FLOAT_EQ(p.output()->at<float>(0), 30.0f);
    EXPECT_EQ(
        p.output_time()->at<x::telem::Timestamp>(0),
        x::telem::Timestamp(20 * x::telem::SECOND)
    );

    p.feed("a", 7, seconds({30}), {35});
    ASSERT_TRUE(p.next());
    ASSERT_EQ(p.output()->size(), 1);
    EXPECT_FLOAT_EQ(p.output()->at<float>(0), 40.0f);
    EXPECT_EQ(
        p.output_time()->at<x::telem::Timestamp>(0),
        x::telem::Timestamp(30 * x::telem::SECOND)
    );
}

/// @brief Node::next reports errors via context when WASM execution fails.
TEST(NodeTest, NextReportsErrorOnWasmTrap) {
    const auto client = new_test_client();

    auto idx_name = make_unique_channel_name("time");
    auto input_name = make_unique_channel_name("input");
    auto output_name = make_unique_channel_name("output");

    auto index_ch = synnax::channel::Channel{
        .name = idx_name,
        .data_type = x::telem::TIMESTAMP_T,
        .is_index = true,
    };
    ASSERT_NIL(client.channels.create(index_ch));

    auto input_ch = synnax::channel::Channel{
        .name = input_name,
        .data_type = x::telem::INT32_T,
        .index = index_ch.key,
    };
    ASSERT_NIL(client.channels.create(input_ch));
    auto output_ch = synnax::channel::Channel{
        .name = output_name,
        .data_type = x::telem::INT32_T,
        .index = index_ch.key,
    };
    ASSERT_NIL(client.channels.create(output_ch));

    const std::string source = R"(
func divide_by_zero() {val i32} i32 {
    return val / 0
}
)" + input_name + " -> divide_by_zero() -> " +
                               output_name;

    auto mod = testutil::compile_text(client, source);
    auto wasm_mod = ASSERT_NIL_P(wasm::Module::open({.program = mod}));
    const auto *func_node = find_node_by_type(mod, "divide_by_zero");
    ASSERT_NE(func_node, nullptr);

    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels =
                    {{index_ch.key, x::telem::TIMESTAMP_T, 0},
                     {input_ch.key, x::telem::INT32_T, index_ch.key},
                     {output_ch.key, x::telem::INT32_T, index_ch.key}}
            },
            arc::runtime::errors::noop_handler
        )
    );

    // Find the 'on' node and set its outputs
    const auto *on_node = find_node_by_type(mod, "on");
    ASSERT_NE(on_node, nullptr);

    auto on_node_state = ASSERT_NIL_P(state->node(on_node->key));
    write_output(
        on_node_state,
        x::telem::Series(static_cast<int32_t>(42)),
        {1 * x::telem::MICROSECOND}
    );

    auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("divide_by_zero"));

    wasm::Node node(mod, *func_node, std::move(node_state), func, wasm_mod->strings());

    auto ctx = make_context();
    std::vector<x::errors::Error> reported_errors;
    ctx.report_error = [&](const x::errors::Error &err) {
        reported_errors.push_back(err);
    };

    bool done = false;
    ctx.mark_done = [&] { done = true; };

    ASSERT_NIL(node.next(ctx));
    EXPECT_GE(reported_errors.size(), 1);
    EXPECT_FALSE(done);
}

/// @brief it should emit no samples when one sample of a series traps.
TEST(NodeTest, NextDropsCycleOnWasmTrap) {
    const auto client = new_test_client();

    auto index_ch = synnax::channel::Channel{
        .name = make_unique_channel_name("time"),
        .data_type = x::telem::TIMESTAMP_T,
        .is_index = true,
    };
    ASSERT_NIL(client.channels.create(index_ch));
    auto input_ch = synnax::channel::Channel{
        .name = make_unique_channel_name("input"),
        .data_type = x::telem::INT32_T,
        .index = index_ch.key,
    };
    ASSERT_NIL(client.channels.create(input_ch));
    auto output_ch = synnax::channel::Channel{
        .name = make_unique_channel_name("output"),
        .data_type = x::telem::INT32_T,
        .index = index_ch.key,
    };
    ASSERT_NIL(client.channels.create(output_ch));

    const std::string source = R"(
func reciprocal() {val i32} i32 {
    return 10 / val
}
)" + input_ch.name + " -> reciprocal() -> " +
                               output_ch.name;

    auto mod = testutil::compile_text(client, source);
    auto wasm_mod = ASSERT_NIL_P(wasm::Module::open({.program = mod}));
    const auto *func_node = find_node_by_type(mod, "reciprocal");
    ASSERT_NE(func_node, nullptr);

    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels =
                    {{index_ch.key, x::telem::TIMESTAMP_T, 0},
                     {input_ch.key, x::telem::INT32_T, index_ch.key},
                     {output_ch.key, x::telem::INT32_T, index_ch.key}}
            },
            arc::runtime::errors::noop_handler
        )
    );

    const auto *on_node = find_node_by_type(mod, "on");
    ASSERT_NE(on_node, nullptr);

    auto on_node_state = ASSERT_NIL_P(state->node(on_node->key));
    write_output(
        on_node_state,
        x::telem::Series(std::vector<int32_t>{5, 0, 2}),
        {1 * x::telem::MICROSECOND,
         2 * x::telem::MICROSECOND,
         3 * x::telem::MICROSECOND}
    );

    auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("reciprocal"));

    wasm::Node node(mod, *func_node, std::move(node_state), func, wasm_mod->strings());

    auto ctx = make_context();
    std::vector<x::errors::Error> reported_errors;
    ctx.report_error = [&](const x::errors::Error &err) {
        reported_errors.push_back(err);
    };
    size_t changes = 0;
    ctx.mark_changed = [&](size_t) { changes++; };
    bool done = false;
    ctx.mark_done = [&] { done = true; };

    ASSERT_NIL(node.next(ctx));
    ASSERT_EQ(reported_errors.size(), 1);
    EXPECT_TRUE(reported_errors[0].matches(arc::runtime::errors::WASM_TRAP));
    EXPECT_EQ(
        reported_errors[0].data(),
        "WASM execution failed in node " + func_node->key +
            " over 3 samples: integer divide by zero"
    );
    EXPECT_EQ(changes, 0);
    EXPECT_FALSE(done);

    auto result_state = ASSERT_NIL_P(state->node(func_node->key));
    EXPECT_EQ(result_state.output(0)->size(), 0);
}

/// @brief Node::is_output_truthy returns false for nonexistent outputs.
TEST(NodeTest, IsOutputTruthyReturnsFalseForNonexistent) {
    const auto client = new_test_client();
    auto mod = compile_double(client);
    auto wasm_mod = ASSERT_NIL_P(wasm::Module::open({.program = mod}));
    const auto *func_node = find_node_by_type(mod, "double");
    ASSERT_NE(func_node, nullptr);

    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{.ir = static_cast<const arc::ir::IR &>(mod), .channels = {}},
            arc::runtime::errors::noop_handler
        )
    );
    auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("double"));

    wasm::Node node(mod, *func_node, std::move(node_state), func, wasm_mod->strings());
    EXPECT_FALSE(node.is_output_truthy(7));
}

/// @brief Node::is_output_truthy correctly evaluates output values.
TEST(NodeTest, IsOutputTruthyEvaluatesOutputValues) {
    const auto client = new_test_client();

    auto idx_name = make_unique_channel_name("time");
    auto input_name = make_unique_channel_name("input");
    auto output_name = make_unique_channel_name("output");

    auto index_ch = synnax::channel::Channel{
        .name = idx_name,
        .data_type = x::telem::TIMESTAMP_T,
        .is_index = true,
    };
    ASSERT_NIL(client.channels.create(index_ch));

    auto input_ch = synnax::channel::Channel{
        .name = input_name,
        .data_type = x::telem::FLOAT32_T,
        .index = index_ch.key,
    };
    ASSERT_NIL(client.channels.create(input_ch));
    auto output_ch = synnax::channel::Channel{
        .name = output_name,
        .data_type = x::telem::FLOAT32_T,
        .index = index_ch.key,
    };
    ASSERT_NIL(client.channels.create(output_ch));

    const std::string source = R"(
func passthrough() {val f32} f32 {
    return val
}
)" + input_name + " -> passthrough() -> " +
                               output_name;

    auto mod = testutil::compile_text(client, source);
    auto wasm_mod = ASSERT_NIL_P(wasm::Module::open({.program = mod}));
    const auto *func_node = find_node_by_type(mod, "passthrough");
    ASSERT_NE(func_node, nullptr);

    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels =
                    {{index_ch.key, x::telem::TIMESTAMP_T, 0},
                     {input_ch.key, x::telem::FLOAT32_T, index_ch.key},
                     {output_ch.key, x::telem::FLOAT32_T, index_ch.key}}
            },
            arc::runtime::errors::noop_handler
        )
    );

    // Find the 'on' node and set its outputs
    const auto *on_node = find_node_by_type(mod, "on");
    ASSERT_NE(on_node, nullptr);

    auto on_node_state = ASSERT_NIL_P(state->node(on_node->key));
    write_output(on_node_state, x::telem::Series(42.0f), {1 * x::telem::MICROSECOND});

    auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("passthrough"));

    wasm::Node node(mod, *func_node, std::move(node_state), func, wasm_mod->strings());

    auto ctx = make_context();
    ASSERT_NIL(node.next(ctx));

    EXPECT_TRUE(node.is_output_truthy(0));
}

/// @brief nodes with no inputs execute on every call to next().
TEST(NodeTest, NoInputNodeExecutesOnEveryNext) {
    const auto client = new_test_client();

    const auto [output_idx, output_ch] = create_indexed_pair(client, "output");
    const auto &output_name = output_ch.name;

    const std::string source = R"(
func constant() i64 {
    return 42
}
constant() -> )" + output_name;

    auto mod = testutil::compile_text(client, source);
    auto wasm_mod = ASSERT_NIL_P(wasm::Module::open({.program = mod}));
    const auto *func_node = find_node_by_type(mod, "constant");
    ASSERT_NE(func_node, nullptr);
    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels =
                    {{output_idx.key, x::telem::TIMESTAMP_T, 0},
                     {output_ch.key, x::telem::INT64_T, output_idx.key}}
            },
            arc::runtime::errors::noop_handler
        )
    );
    auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("constant"));

    wasm::Node node(mod, *func_node, std::move(node_state), func, wasm_mod->strings());

    auto ctx = make_context();
    std::vector<std::string> changed_outputs;
    ctx.mark_changed = [&](size_t i) {
        changed_outputs.push_back(func_node->outputs[i].name);
    };

    ASSERT_NIL(node.next(ctx));
    EXPECT_EQ(changed_outputs.size(), 1);

    auto output_state = ASSERT_NIL_P(state->node(func_node->key));
    const auto &output = output_state.output(0);
    ASSERT_EQ(output->size(), 1);
    EXPECT_EQ(output->at<int64_t>(0), 42);

    changed_outputs.clear();
    ASSERT_NIL(node.next(ctx));
    EXPECT_EQ(changed_outputs.size(), 1);

    node.reset(ctx);

    changed_outputs.clear();
    ASSERT_NIL(node.next(ctx));
    EXPECT_EQ(changed_outputs.size(), 1);
}

/// @brief a dispatcher fed a multi-sample batch stamps each sample 1 ns apart.
TEST(NodeTest, DispatcherStampsEachSampleOfABatch) {
    const auto client = new_test_client();
    auto count_idx = synnax::channel::Channel{
        .name = make_unique_channel_name("count_idx"),
        .data_type = x::telem::TIMESTAMP_T,
        .is_index = true,
    };
    ASSERT_NIL(client.channels.create(count_idx));
    auto count_ch = synnax::channel::Channel{
        .name = make_unique_channel_name("count"),
        .data_type = x::telem::INT64_T,
        .index = count_idx.key,
    };
    ASSERT_NIL(client.channels.create(count_ch));

    const std::string source = "sequence main() {\n    r := " + count_ch.name +
                               " + 1\n    r = " + count_ch.name +
                               " + 2\n}\ntrue => main()";
    auto mod = testutil::compile_text(client, source);
    auto str_st = std::make_shared<stl::strings::State>();
    auto channel_st = std::make_shared<stl::channels::State>(
        std::vector<stl::channels::Digest>{
            {count_idx.key, x::telem::TIMESTAMP_T, 0},
            {count_ch.key, x::telem::INT64_T, count_idx.key},
        }
    );
    auto wasm_mod = ASSERT_NIL_P(
        wasm::Module::open({
            .program = mod,
            .modules = build_stl_modules(
                channel_st,
                str_st,
                std::make_shared<stl::series::State>(),
                std::make_shared<stl::stateful::Variables>()
            ),
            .strings = str_st,
        })
    );
    const auto *disp_node = find_node_by_key(mod, "disp_r_0");
    ASSERT_NE(disp_node, nullptr);
    const auto *on_node = find_node_by_type(mod, "on");
    ASSERT_NE(on_node, nullptr);
    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels =
                    {{count_idx.key, x::telem::TIMESTAMP_T, 0},
                     {count_ch.key, x::telem::INT64_T, count_idx.key}}
            },
            arc::runtime::errors::noop_handler
        )
    );

    const auto sec = x::telem::SECOND.nanoseconds();
    auto bind_state = ASSERT_NIL_P(state->node("bind_r_0"));
    bind_state.output(0) = x::mem::make_local_shared<x::telem::Series>(
        std::vector<uint32_t>{0}
    );
    bind_state.output_time(0) = x::mem::make_local_shared<x::telem::Series>(
        std::vector<int64_t>{sec}
    );
    bind_state.mark_fresh(0);
    auto on_state = ASSERT_NIL_P(state->node(on_node->key));
    on_state.output(0) = x::mem::make_local_shared<x::telem::Series>(
        std::vector<int64_t>{10, 20, 30}
    );
    on_state.output_time(0) = x::mem::make_local_shared<x::telem::Series>(
        std::vector<int64_t>{sec, 2 * sec, 3 * sec}
    );
    on_state.mark_fresh(0);

    auto node_state = ASSERT_NIL_P(state->node(disp_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func(disp_node->type, disp_node->inputs));
    wasm::Node node(mod, *disp_node, std::move(node_state), func, wasm_mod->strings());

    const auto now = x::telem::Timestamp(50 * sec);
    auto ctx = make_context();
    ctx.cycle.now = now;
    ctx.reserve_stamps = testutil::reserve_stamps(now);
    ASSERT_NIL(node.next(ctx));

    auto checker = ASSERT_NIL_P(state->node(disp_node->key));
    ASSERT_EQ(checker.output(0)->size(), 3);
    const auto &times = checker.output_time(0);
    ASSERT_EQ(times->size(), 3);
    EXPECT_EQ(times->at<x::telem::Timestamp>(0), now);
    EXPECT_EQ(times->at<x::telem::Timestamp>(1), now + int64_t{1});
    EXPECT_EQ(times->at<x::telem::Timestamp>(2), now + int64_t{2});
}

/// @brief nodes with inputs execute on every call to next().
TEST(NodeTest, NodeWithInputsExecutesNormally) {
    const auto client = new_test_client();

    const auto [input_idx, input_ch] = create_indexed_pair(client, "input");
    const auto &input_name = input_ch.name;
    const auto [output_idx, output_ch] = create_indexed_pair(client, "output");
    const auto &output_name = output_ch.name;

    const std::string source = R"(
func double() {val i64} i64 {
    return val * 2
}
)" + input_name + " -> double() -> " +
                               output_name;

    auto mod = testutil::compile_text(client, source);
    auto wasm_mod = ASSERT_NIL_P(wasm::Module::open({.program = mod}));
    const auto *func_node = find_node_by_type(mod, "double");
    ASSERT_NE(func_node, nullptr);

    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels =
                    {{input_idx.key, x::telem::TIMESTAMP_T, 0},
                     {input_ch.key, x::telem::INT64_T, input_idx.key},
                     {output_idx.key, x::telem::TIMESTAMP_T, 0},
                     {output_ch.key, x::telem::INT64_T, output_idx.key}}
            },
            arc::runtime::errors::noop_handler
        )
    );

    const auto *on_node = find_node_by_type(mod, "on");
    ASSERT_NE(on_node, nullptr);

    auto on_node_state = ASSERT_NIL_P(state->node(on_node->key));
    write_output(
        on_node_state,
        x::telem::Series(static_cast<int64_t>(5)),
        {1 * x::telem::MICROSECOND}
    );

    auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("double"));

    wasm::Node node(mod, *func_node, std::move(node_state), func, wasm_mod->strings());

    auto ctx = make_context();
    std::vector<std::string> changed_outputs;
    ctx.mark_changed = [&](size_t i) {
        changed_outputs.push_back(func_node->outputs[i].name);
    };

    ASSERT_NIL(node.next(ctx));
    EXPECT_EQ(changed_outputs.size(), 1);

    auto on_node_state2 = ASSERT_NIL_P(state->node(on_node->key));
    write_output(
        on_node_state2,
        x::telem::Series(static_cast<int64_t>(10)),
        {2 * x::telem::MICROSECOND},
        2
    );

    changed_outputs.clear();
    ASSERT_NIL(node.next(ctx));
    EXPECT_EQ(changed_outputs.size(), 1);
}

/// @brief runs a counter function as a flow expression three times, resetting the
/// node after the first run when reset is true, and checks the output of each run.
void expect_counter_expression_runs(const bool reset) {
    const auto client = new_test_client();

    const auto [output_idx, output_ch] = create_indexed_pair(client, "output");
    const auto &output_name = output_ch.name;

    const std::string source = R"(
func counter() i64 {
    return 42
}
counter() -> )" + output_name;

    auto mod = testutil::compile_text(client, source);
    auto wasm_mod = ASSERT_NIL_P(wasm::Module::open({.program = mod}));
    const auto *func_node = find_node_by_type(mod, "counter");
    ASSERT_NE(func_node, nullptr);

    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels =
                    {{output_idx.key, x::telem::TIMESTAMP_T, 0},
                     {output_ch.key, x::telem::INT64_T, output_idx.key}}
            },
            arc::runtime::errors::noop_handler
        )
    );

    auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("counter"));

    arc::ir::Node expr_node = *func_node;
    expr_node.key = "expression_0";

    wasm::Node node(mod, expr_node, std::move(node_state), func, wasm_mod->strings());

    auto ctx = make_context();

    ASSERT_NIL(node.next(ctx));
    auto s1 = ASSERT_NIL_P(state->node(func_node->key));
    EXPECT_EQ(s1.output(0)->at<int64_t>(0), 42);

    if (reset) node.reset(ctx);

    ASSERT_NIL(node.next(ctx));
    auto s2 = ASSERT_NIL_P(state->node(func_node->key));
    EXPECT_EQ(s2.output(0)->at<int64_t>(0), 42);

    ASSERT_NIL(node.next(ctx));
    auto s3 = ASSERT_NIL_P(state->node(func_node->key));
    EXPECT_EQ(s3.output(0)->at<int64_t>(0), 42);
}

/// @brief expression_ prefixed nodes bypass the entry-once gate.
TEST(NodeTest, FlowExpressionExecutesEveryTime) {
    expect_counter_expression_runs(false);
}

/// @brief expression nodes re-execute after reset.
TEST(NodeTest, FlowExpressionContinuesAfterReset) {
    expect_counter_expression_runs(true);
}

/// @brief non-expression_ prefixed entry nodes use the execute-once gate.
TEST(NodeTest, NonExpressionNodeNotTreatedAsExpression) {
    const auto client = new_test_client();

    const auto [output_idx, output_ch] = create_indexed_pair(client, "output");
    const auto &output_name = output_ch.name;

    const std::string source = R"(
func counter() i64 {
    return 42
}
counter() -> )" + output_name;

    auto mod = testutil::compile_text(client, source);
    auto wasm_mod = ASSERT_NIL_P(wasm::Module::open({.program = mod}));
    const auto *func_node = find_node_by_type(mod, "counter");
    ASSERT_NE(func_node, nullptr);

    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels =
                    {{output_idx.key, x::telem::TIMESTAMP_T, 0},
                     {output_ch.key, x::telem::INT64_T, output_idx.key}}
            },
            arc::runtime::errors::noop_handler
        )
    );

    auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("counter"));

    arc::ir::Node non_expr_node = *func_node;
    non_expr_node.key = "expr_0";

    wasm::Node
        node(mod, non_expr_node, std::move(node_state), func, wasm_mod->strings());

    auto ctx = make_context();

    ASSERT_NIL(node.next(ctx));
    auto s1 = ASSERT_NIL_P(state->node(func_node->key));
    EXPECT_EQ(s1.output(0)->at<int64_t>(0), 42);

    ASSERT_NIL(node.next(ctx));
    auto s2 = ASSERT_NIL_P(state->node(func_node->key));
    EXPECT_EQ(s2.output(0)->at<int64_t>(0), 42);
}

/// @brief Config parameters are passed to WASM function correctly.
TEST(NodeTest, ConfigParametersPassedToWasm) {
    const auto client = new_test_client();

    const auto [input_idx, input_ch] = create_indexed_pair(
        client,
        "input",
        x::telem::INT32_T
    );
    const auto &input_name = input_ch.name;
    const auto [output_idx, output_ch] = create_indexed_pair(
        client,
        "output",
        x::telem::INT32_T
    );
    const auto &output_name = output_ch.name;

    // Function with config parameter 'x' and input parameter 'y'
    // Use i32 since integer literals default to i32
    const std::string source = R"(
func add_config(x i32){y i32} i32 {
    return x + y
}
)" + input_name + " -> add_config(x=10) -> " +
                               output_name;

    auto mod = testutil::compile_text(client, source);
    auto wasm_mod = ASSERT_NIL_P(wasm::Module::open({.program = mod}));
    const auto *func_node = find_node_by_type(mod, "add_config");
    ASSERT_NE(func_node, nullptr);

    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels =
                    {{input_idx.key, x::telem::TIMESTAMP_T, 0},
                     {input_ch.key, x::telem::INT32_T, input_idx.key},
                     {output_idx.key, x::telem::TIMESTAMP_T, 0},
                     {output_ch.key, x::telem::INT32_T, output_idx.key}}
            },
            arc::runtime::errors::noop_handler
        )
    );

    // Find and set up the 'on' node that reads from the input channel
    const auto *on_node = find_node_by_type(mod, "on");
    ASSERT_NE(on_node, nullptr);

    auto on_node_state = ASSERT_NIL_P(state->node(on_node->key));
    write_output(
        on_node_state,
        x::telem::Series(std::vector<int32_t>{5}),
        {1 * x::telem::MICROSECOND}
    );

    auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("add_config", func_node->inputs));

    wasm::Node node(mod, *func_node, std::move(node_state), func, wasm_mod->strings());

    auto ctx = make_context();
    ASSERT_NIL(node.next(ctx));

    // Verify the output: config x=10 + input y=5 = 15
    auto result_state = ASSERT_NIL_P(state->node(func_node->key));
    const auto &output = result_state.output(0);
    ASSERT_EQ(output->size(), 1);
    EXPECT_EQ(output->at<int32_t>(0), 15);
}

/// @brief Multiple config parameters are passed correctly.
TEST(NodeTest, MultipleConfigParametersPassedToWasm) {
    const auto client = new_test_client();

    const auto [input_idx, input_ch] = create_indexed_pair(
        client,
        "input",
        x::telem::INT32_T
    );
    const auto &input_name = input_ch.name;
    const auto [output_idx, output_ch] = create_indexed_pair(
        client,
        "output",
        x::telem::INT32_T
    );
    const auto &output_name = output_ch.name;

    // Function with two config parameters 'a', 'b' and input parameter 'c'
    const std::string source = R"(
func multi_config(a i32, b i32){c i32} i32 {
    return a + b + c
}
)" + input_name + " -> multi_config(a=5, b=10) -> " +
                               output_name;

    auto mod = testutil::compile_text(client, source);
    auto wasm_mod = ASSERT_NIL_P(wasm::Module::open({.program = mod}));
    const auto *func_node = find_node_by_type(mod, "multi_config");
    ASSERT_NE(func_node, nullptr);

    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels =
                    {{input_idx.key, x::telem::TIMESTAMP_T, 0},
                     {input_ch.key, x::telem::INT32_T, input_idx.key},
                     {output_idx.key, x::telem::TIMESTAMP_T, 0},
                     {output_ch.key, x::telem::INT32_T, output_idx.key}}
            },
            arc::runtime::errors::noop_handler
        )
    );

    const auto *on_node = find_node_by_type(mod, "on");
    ASSERT_NE(on_node, nullptr);

    auto on_node_state = ASSERT_NIL_P(state->node(on_node->key));
    write_output(
        on_node_state,
        x::telem::Series(std::vector<int32_t>{3}),
        {1 * x::telem::MICROSECOND}
    );

    auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("multi_config", func_node->inputs));

    wasm::Node node(mod, *func_node, std::move(node_state), func, wasm_mod->strings());

    auto ctx = make_context();
    ASSERT_NIL(node.next(ctx));

    // Verify the output: a=5 + b=10 + c=3 = 18
    auto result_state = ASSERT_NIL_P(state->node(func_node->key));
    const auto &output = result_state.output(0);
    ASSERT_EQ(output->size(), 1);
    EXPECT_EQ(output->at<int32_t>(0), 18);
}

/// @brief Regression test: Two node instances of the same function type should
/// have independent stateful variable storage.
TEST(NodeTest, StatefulVariablesAreIsolatedBetweenNodeInstances) {
    const auto client = new_test_client();

    auto idx_name = make_unique_channel_name("time");
    auto trigger_name = make_unique_channel_name("trigger");
    auto output_a_name = make_unique_channel_name("output_a");
    auto output_b_name = make_unique_channel_name("output_b");

    auto index_ch = synnax::channel::Channel{
        .name = idx_name,
        .data_type = x::telem::TIMESTAMP_T,
        .is_index = true,
    };
    ASSERT_NIL(client.channels.create(index_ch));

    auto trigger_ch = synnax::channel::Channel{
        .name = trigger_name,
        .data_type = x::telem::INT64_T,
        .index = index_ch.key,
    };
    ASSERT_NIL(client.channels.create(trigger_ch));

    auto output_a_ch = synnax::channel::Channel{
        .name = output_a_name,
        .data_type = x::telem::INT64_T,
        .index = index_ch.key,
    };
    ASSERT_NIL(client.channels.create(output_a_ch));

    auto output_b_ch = synnax::channel::Channel{
        .name = output_b_name,
        .data_type = x::telem::INT64_T,
        .index = index_ch.key,
    };
    ASSERT_NIL(client.channels.create(output_b_ch));

    const std::string source = R"(
func counter() {trigger i64} i64 {
    count i64 $= 0
    count = count + 1
    return count
}
)" + trigger_name + " -> counter() -> " +
                               output_a_name + "\n" + trigger_name +
                               " -> counter() -> " + output_b_name;

    auto mod = testutil::compile_text(client, source);

    auto channel_st = std::make_shared<stl::channels::State>(
        std::vector<state::ChannelDigest>{
            {index_ch.key, x::telem::TIMESTAMP_T, 0},
            {trigger_ch.key, x::telem::INT64_T, index_ch.key},
            {output_a_ch.key, x::telem::INT64_T, index_ch.key},
            {output_b_ch.key, x::telem::INT64_T, index_ch.key}
        }
    );
    auto str_st = std::make_shared<stl::strings::State>();
    auto series_st = std::make_shared<stl::series::State>();
    auto var_st = std::make_shared<stl::stateful::Variables>();
    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels =
                    {{index_ch.key, x::telem::TIMESTAMP_T, 0},
                     {trigger_ch.key, x::telem::INT64_T, index_ch.key},
                     {output_a_ch.key, x::telem::INT64_T, index_ch.key},
                     {output_b_ch.key, x::telem::INT64_T, index_ch.key}}
            },
            channel_st,
            str_st,
            series_st,
            var_st,
            arc::runtime::errors::noop_handler
        )
    );

    auto wasm_mod = ASSERT_NIL_P(
        wasm::Module::open(
            {.program = mod,
             .modules = build_stl_modules(channel_st, str_st, series_st, var_st)}
        )
    );

    // Find the two counter nodes
    std::vector<const arc::ir::Node *> counter_nodes;
    for (const auto &node: mod.nodes)
        if (node.type == "counter") counter_nodes.push_back(&node);
    ASSERT_EQ(counter_nodes.size(), 2);
    const auto *counter_a_node = counter_nodes[0];
    const auto *counter_b_node = counter_nodes[1];

    // Each pipeline has its own on_trigger node. Find and set up all of them.
    for (const auto &node: mod.nodes) {
        if (node.type != "on") continue;
        auto on_node_state = ASSERT_NIL_P(state->node(node.key));
        write_output(
            on_node_state,
            x::telem::Series(std::vector<int64_t>{1}),
            {1 * x::telem::MICROSECOND}
        );
    }

    // Create state and function objects for both counter nodes
    auto node_a_state = ASSERT_NIL_P(state->node(counter_a_node->key));
    auto node_b_state = ASSERT_NIL_P(state->node(counter_b_node->key));
    auto func_a = ASSERT_NIL_P(wasm_mod->func("counter"));
    auto func_b = ASSERT_NIL_P(wasm_mod->func("counter"));

    wasm::Node node_a(
        mod,
        *counter_a_node,
        std::move(node_a_state),
        func_a,
        wasm_mod->strings()
    );
    wasm::Node node_b(
        mod,
        *counter_b_node,
        std::move(node_b_state),
        func_b,
        wasm_mod->strings()
    );

    auto ctx = make_context();

    // Execute counter_a - should return 1
    ASSERT_NIL(node_a.next(ctx));
    auto result_a = ASSERT_NIL_P(state->node(counter_a_node->key));
    ASSERT_EQ(result_a.output(0)->size(), 1);
    EXPECT_EQ(result_a.output(0)->at<int64_t>(0), 1);

    // Execute counter_b - should also return 1 (not 2!), proving isolation
    ASSERT_NIL(node_b.next(ctx));
    auto result_b = ASSERT_NIL_P(state->node(counter_b_node->key));
    ASSERT_EQ(result_b.output(0)->size(), 1);
    EXPECT_EQ(result_b.output(0)->at<int64_t>(0), 1)
        << "counter_b should have its own independent state, returning 1 not 2";
}

/// @brief Regression test for the stage-entry reset contract in
/// arc/docs/spec.md: reset() must discard the node's stateful variables so they
/// re-initialize, rather than carrying their values into the next stage entry.
TEST(NodeTest, StatefulVariablesResetOnNodeReset) {
    const auto client = new_test_client();

    const auto [output_idx, output_ch] = create_indexed_pair(client, "output");
    const auto &output_name = output_ch.name;

    const std::string source = R"(
func counter() i64 {
    count i64 $= 0
    count = count + 1
    return count
}
counter() -> )" + output_name;

    auto mod = testutil::compile_text(client, source);

    auto channel_st = std::make_shared<stl::channels::State>(
        std::vector<state::ChannelDigest>{
            {output_idx.key, x::telem::TIMESTAMP_T, 0},
            {output_ch.key, x::telem::INT64_T, output_idx.key}
        }
    );
    auto str_st = std::make_shared<stl::strings::State>();
    auto series_st = std::make_shared<stl::series::State>();
    auto var_st = std::make_shared<stl::stateful::Variables>();
    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels =
                    {{output_idx.key, x::telem::TIMESTAMP_T, 0},
                     {output_ch.key, x::telem::INT64_T, output_idx.key}}
            },
            channel_st,
            str_st,
            series_st,
            var_st,
            arc::runtime::errors::noop_handler
        )
    );

    auto wasm_mod = ASSERT_NIL_P(
        wasm::Module::open(
            {.program = mod,
             .modules = build_stl_modules(channel_st, str_st, series_st, var_st),
             .strings = str_st}
        )
    );

    const auto *func_node = find_node_by_type(mod, "counter");
    ASSERT_NE(func_node, nullptr);

    auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("counter"));

    wasm::Node node(mod, *func_node, std::move(node_state), func, wasm_mod->strings());
    auto ctx = make_context();
    size_t executions = 0;
    ctx.mark_changed = [&](size_t) { executions++; };

    // The entry gate runs the node once per arming; reset() re-arms it, so each
    // post-reset next() re-executes with freshly-initialized stateful variables.
    for (size_t cycle = 1; cycle <= 3; cycle++) {
        ASSERT_NIL(node.next(ctx));
        EXPECT_EQ(executions, cycle);
        auto s = ASSERT_NIL_P(state->node(func_node->key));
        EXPECT_EQ(s.output(0)->at<int64_t>(0), 1)
            << "stateful variable must re-initialize after reset";
        node.reset(ctx);
    }
}

/// @brief reset() must clear only the resetting node's stateful variables. A
/// sibling call site of the same function keeps its own value.
TEST(NodeTest, NodeResetLeavesOtherNodesStatefulVariablesIntact) {
    const auto client = new_test_client();

    auto output_idx_name = make_unique_channel_name("output_idx");
    auto output_a_name = make_unique_channel_name("output_a");
    auto output_b_name = make_unique_channel_name("output_b");

    auto output_idx = synnax::channel::Channel{
        .name = output_idx_name,
        .data_type = x::telem::TIMESTAMP_T,
        .is_index = true,
    };
    ASSERT_NIL(client.channels.create(output_idx));
    auto output_a_ch = synnax::channel::Channel{
        .name = output_a_name,
        .data_type = x::telem::INT64_T,
        .index = output_idx.key,
    };
    ASSERT_NIL(client.channels.create(output_a_ch));
    auto output_b_ch = synnax::channel::Channel{
        .name = output_b_name,
        .data_type = x::telem::INT64_T,
        .index = output_idx.key,
    };
    ASSERT_NIL(client.channels.create(output_b_ch));

    const std::string source = R"(
func counter() i64 {
    count i64 $= 0
    count = count + 1
    return count
}
counter() -> )" + output_a_name +
                               "\ncounter() -> " + output_b_name;

    auto mod = testutil::compile_text(client, source);

    const std::vector<state::ChannelDigest> digests{
        {output_idx.key, x::telem::TIMESTAMP_T, 0},
        {output_a_ch.key, x::telem::INT64_T, output_idx.key},
        {output_b_ch.key, x::telem::INT64_T, output_idx.key}
    };
    auto channel_st = std::make_shared<stl::channels::State>(digests);
    auto str_st = std::make_shared<stl::strings::State>();
    auto series_st = std::make_shared<stl::series::State>();
    auto var_st = std::make_shared<stl::stateful::Variables>();
    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels = digests
            },
            channel_st,
            str_st,
            series_st,
            var_st,
            arc::runtime::errors::noop_handler
        )
    );

    auto wasm_mod = ASSERT_NIL_P(
        wasm::Module::open(
            {.program = mod,
             .modules = build_stl_modules(channel_st, str_st, series_st, var_st),
             .strings = str_st}
        )
    );

    std::vector<const arc::ir::Node *> counter_nodes;
    for (const auto &n: mod.nodes)
        if (n.type == "counter") counter_nodes.push_back(&n);
    ASSERT_EQ(counter_nodes.size(), 2);

    auto state_a = ASSERT_NIL_P(state->node(counter_nodes[0]->key));
    auto state_b = ASSERT_NIL_P(state->node(counter_nodes[1]->key));
    auto func_a = ASSERT_NIL_P(wasm_mod->func("counter"));
    auto func_b = ASSERT_NIL_P(wasm_mod->func("counter"));

    wasm::Node
        node_a(mod, *counter_nodes[0], std::move(state_a), func_a, wasm_mod->strings());
    wasm::Node
        node_b(mod, *counter_nodes[1], std::move(state_b), func_b, wasm_mod->strings());
    auto ctx = make_context();

    ASSERT_NIL(node_a.next(ctx));
    ASSERT_NIL(node_b.next(ctx));
    var_st->set_current_node_key(counter_nodes[1]->key);
    ASSERT_EQ(var_st->load_i64(0, -1), 1);

    node_a.reset(ctx);

    ASSERT_NIL(node_a.next(ctx));
    auto result_a = ASSERT_NIL_P(state->node(counter_nodes[0]->key));
    EXPECT_EQ(result_a.output(0)->at<int64_t>(0), 1)
        << "the reset node's stateful variable must re-initialize";

    var_st->set_current_node_key(counter_nodes[1]->key);
    EXPECT_EQ(var_st->load_i64(0, -1), 1)
        << "resetting node_a must not disturb node_b's stateful variable";
}

/// @brief Regression test: channel-typed config params should correctly read
/// channel data via the WASM channel_read host function.
TEST(NodeTest, ChannelConfigParamReadsChannelData) {
    const auto client = new_test_client();

    const auto [trigger_idx, trigger_ch] = create_indexed_pair(
        client,
        "trigger",
        x::telem::UINT8_T
    );
    const auto &trigger_name = trigger_ch.name;
    const auto [data_idx, data_ch] = create_indexed_pair(
        client,
        "data",
        x::telem::FLOAT32_T
    );
    const auto &data_name = data_ch.name;
    const auto [output_idx, output_ch] = create_indexed_pair(
        client,
        "output",
        x::telem::FLOAT32_T
    );
    const auto &output_name = output_ch.name;

    // Function with a channel-typed config param.
    // 'ch + f32(0.0)' forces a channel read (rather than a channel alias).
    const std::string source = R"(
func read_chan(ch chan f32){trigger u8} f32 {
    return ch + f32(0.0)
}
)" + trigger_name +
                               " -> read_chan(ch=" + data_name + ") -> " + output_name;

    auto mod = testutil::compile_text(client, source);

    // Verify the node's channels.read includes the config param channel.
    const auto *func_node = find_node_by_type(mod, "read_chan");
    ASSERT_NE(func_node, nullptr);
    EXPECT_TRUE(func_node->channels.read.contains(data_ch.key))
        << "Node channels.read should include the config param channel (key="
        << data_ch.key << "). IR:\n"
        << mod.to_json().dump();

    const arc::types::Param *ch_input = nullptr;
    for (const auto &p: func_node->inputs)
        if (p.name == "ch") ch_input = &p;
    ASSERT_NE(ch_input, nullptr);
    ASSERT_FALSE(ch_input->value.is_null());
    EXPECT_EQ(
        static_cast<int32_t>(ch_input->value.get<double>()),
        static_cast<int32_t>(data_ch.key)
    ) << "Channel config param value should be the channel ID";

    auto channel_st = std::make_shared<stl::channels::State>(
        std::vector<state::ChannelDigest>{
            {trigger_idx.key, x::telem::TIMESTAMP_T, 0},
            {trigger_ch.key, x::telem::UINT8_T, trigger_idx.key},
            {data_idx.key, x::telem::TIMESTAMP_T, 0},
            {data_ch.key, x::telem::FLOAT32_T, data_idx.key},
            {output_idx.key, x::telem::TIMESTAMP_T, 0},
            {output_ch.key, x::telem::FLOAT32_T, output_idx.key}
        }
    );
    auto str_st = std::make_shared<stl::strings::State>();
    auto series_st = std::make_shared<stl::series::State>();
    auto var_st = std::make_shared<stl::stateful::Variables>();
    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels =
                    {{trigger_idx.key, x::telem::TIMESTAMP_T, 0},
                     {trigger_ch.key, x::telem::UINT8_T, trigger_idx.key},
                     {data_idx.key, x::telem::TIMESTAMP_T, 0},
                     {data_ch.key, x::telem::FLOAT32_T, data_idx.key},
                     {output_idx.key, x::telem::TIMESTAMP_T, 0},
                     {output_ch.key, x::telem::FLOAT32_T, output_idx.key}}
            },
            channel_st,
            str_st,
            series_st,
            var_st,
            arc::runtime::errors::noop_handler
        )
    );

    auto wasm_mod = ASSERT_NIL_P(
        wasm::Module::open(
            {.program = mod,
             .modules = build_stl_modules(channel_st, str_st, series_st, var_st)}
        )
    );

    // Ingest data for the config param channel so channel_read_f32 can find it.
    auto data_series = x::telem::Series(std::vector{42.5f});
    state->ingest(x::telem::Frame(data_ch.key, std::move(data_series)));

    // Set up the 'on' node that reads the trigger channel.
    const auto *on_node = find_node_by_type(mod, "on");
    ASSERT_NE(on_node, nullptr);

    auto on_node_state = ASSERT_NIL_P(state->node(on_node->key));
    write_output(
        on_node_state,
        x::telem::Series(std::vector<uint8_t>{1}),
        {1 * x::telem::MICROSECOND}
    );

    // Set up the function node with config param.
    auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("read_chan", func_node->inputs));

    wasm::Node node(mod, *func_node, std::move(node_state), func, wasm_mod->strings());

    auto ctx = make_context();
    std::vector<std::string> changed_outputs;
    ctx.mark_changed = [&](size_t i) {
        changed_outputs.push_back(func_node->outputs[i].name);
    };

    ASSERT_NIL(node.next(ctx));
    ASSERT_EQ(changed_outputs.size(), 1);

    // Verify the output reads the channel value (42.5 + 0.0 = 42.5).
    auto result_state = ASSERT_NIL_P(state->node(func_node->key));
    const auto &output = result_state.output(0);
    ASSERT_EQ(output->size(), 1);
    EXPECT_FLOAT_EQ(output->at<float>(0), 42.5f)
        << "Channel config param should read the channel value, not the channel ID";
}

/// @brief Node converts string channel input data to i32 handles for WASM.
TEST(NodeTest, StringChannelInputConvertedToHandles) {
    const auto client = new_test_client();

    auto idx_name = make_unique_channel_name("time");
    auto input_name = make_unique_channel_name("str_input");

    auto index_ch = synnax::channel::Channel{
        .name = idx_name,
        .data_type = x::telem::TIMESTAMP_T,
        .is_index = true,
    };
    ASSERT_NIL(client.channels.create(index_ch));

    auto input_ch = synnax::channel::Channel{
        .name = input_name,
        .data_type = x::telem::STRING_T,
        .is_virtual = true,
    };
    ASSERT_NIL(client.channels.create(input_ch));

    const auto [output_idx, output_ch] = create_indexed_pair(client, "len_output");
    const auto &output_name = output_ch.name;

    const std::string source = R"(
func str_len() {s str} i64 {
    return len(s)
}
)" + input_name + " -> str_len() -> " +
                               output_name;

    auto mod = testutil::compile_text(client, source);
    auto wasm_mod = open_with_stl(mod);

    const auto *func_node = find_node_by_type(mod, "str_len");
    ASSERT_NE(func_node, nullptr);

    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels =
                    {{index_ch.key, x::telem::TIMESTAMP_T, 0},
                     {input_ch.key, x::telem::STRING_T, index_ch.key},
                     {output_idx.key, x::telem::TIMESTAMP_T, 0},
                     {output_ch.key, x::telem::INT64_T, output_idx.key}}
            },
            arc::runtime::errors::noop_handler
        )
    );

    // Set up the 'on' node with string input data
    const auto *on_node = find_node_by_type(mod, "on");
    ASSERT_NE(on_node, nullptr);

    auto on_node_state = ASSERT_NIL_P(state->node(on_node->key));
    write_output(
        on_node_state,
        x::telem::Series(std::vector<std::string>{"hello", "world!", ""}),
        {1 * x::telem::SECOND, 2 * x::telem::SECOND, 3 * x::telem::SECOND}
    );

    auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("str_len"));

    wasm::Node node(mod, *func_node, std::move(node_state), func, wasm_mod->strings());

    auto ctx = make_context();
    std::vector<std::string> changed_outputs;
    ctx.mark_changed = [&](size_t i) {
        changed_outputs.push_back(func_node->outputs[i].name);
    };

    ASSERT_NIL(node.next(ctx));
    ASSERT_EQ(changed_outputs.size(), 1);

    auto result_state = ASSERT_NIL_P(state->node(func_node->key));
    const auto &output = result_state.output(0);
    ASSERT_EQ(output->size(), 3);
    EXPECT_EQ(output->at<int64_t>(0), 5); // "hello"
    EXPECT_EQ(output->at<int64_t>(1), 6); // "world!"
    EXPECT_EQ(output->at<int64_t>(2), 0); // ""
}

/// @brief Node handles string-typed named outputs without panicking on Density().
TEST(NodeTest, NamedStringOutputMemoryLayout) {
    const auto client = new_test_client();

    auto idx_name = make_unique_channel_name("time");
    auto input_name = make_unique_channel_name("input");
    auto label_out_name = make_unique_channel_name("label_out");
    auto value_out_name = make_unique_channel_name("value_out");

    auto index_ch = synnax::channel::Channel{
        .name = idx_name,
        .data_type = x::telem::TIMESTAMP_T,
        .is_index = true,
    };
    ASSERT_NIL(client.channels.create(index_ch));

    auto input_ch = synnax::channel::Channel{
        .name = input_name,
        .data_type = x::telem::INT64_T,
        .index = index_ch.key,
    };
    ASSERT_NIL(client.channels.create(input_ch));

    auto out_idx = synnax::channel::Channel{
        .name = make_unique_channel_name("out_idx"),
        .data_type = x::telem::TIMESTAMP_T,
        .is_index = true,
    };
    ASSERT_NIL(client.channels.create(out_idx));

    auto label_ch = synnax::channel::Channel{
        .name = label_out_name,
        .data_type = x::telem::STRING_T,
        .is_virtual = true,
    };
    ASSERT_NIL(client.channels.create(label_ch));

    auto value_ch = synnax::channel::Channel{
        .name = value_out_name,
        .data_type = x::telem::INT64_T,
        .index = out_idx.key,
    };
    ASSERT_NIL(client.channels.create(value_ch));

    const std::string source =
        R"arc(
func labeler() {x i64} (label str, value i64) {
    label = "ok"
    value = x * 2
}
)arc" + input_name +
        " -> labeler() -> {label: " + label_out_name + ", value: " + value_out_name +
        "}";

    auto mod = testutil::compile_text(client, source);
    auto wasm_mod = open_with_stl(mod);

    const auto *func_node = find_node_by_type(mod, "labeler");
    ASSERT_NE(func_node, nullptr);

    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels =
                    {{index_ch.key, x::telem::TIMESTAMP_T, 0},
                     {input_ch.key, x::telem::INT64_T, index_ch.key},
                     {out_idx.key, x::telem::TIMESTAMP_T, 0},
                     {label_ch.key, x::telem::STRING_T, out_idx.key},
                     {value_ch.key, x::telem::INT64_T, out_idx.key}}
            },
            arc::runtime::errors::noop_handler
        )
    );

    const auto *on_node = find_node_by_type(mod, "on");
    ASSERT_NE(on_node, nullptr);

    auto on_node_state = ASSERT_NIL_P(state->node(on_node->key));
    write_output(
        on_node_state,
        x::telem::Series(static_cast<int64_t>(5)),
        {1 * x::telem::SECOND}
    );

    auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("labeler"));

    wasm::Node node(mod, *func_node, std::move(node_state), func, wasm_mod->strings());

    auto ctx = make_context();
    std::vector<std::string> changed_outputs;
    ctx.mark_changed = [&](size_t i) {
        changed_outputs.push_back(func_node->outputs[i].name);
    };

    // This must not crash — the key assertion is that string-typed named
    // outputs use 4-byte (i32 handle) offsets instead of Density() which
    // returns 0 for strings.
    ASSERT_NIL(node.next(ctx));
    EXPECT_GE(changed_outputs.size(), 1);

    // Verify the numeric output is correct (5 * 2 = 10)
    auto result_state = ASSERT_NIL_P(state->node(func_node->key));
    for (size_t i = 0; i < func_node->outputs.size(); i++) {
        if (func_node->outputs[i].name == "value") {
            const auto &output = result_state.output(i);
            ASSERT_EQ(output->size(), 1);
            EXPECT_EQ(output->at<int64_t>(0), 10);
        }
    }
}

/// @brief Node converts string channel input to handles for len().
TEST(NodeTest, StringChannelInputWithQualifiedStringLen) {
    const auto client = new_test_client();

    auto idx_name = make_unique_channel_name("time");
    auto input_name = make_unique_channel_name("str_input");

    auto index_ch = synnax::channel::Channel{
        .name = idx_name,
        .data_type = x::telem::TIMESTAMP_T,
        .is_index = true,
    };
    ASSERT_NIL(client.channels.create(index_ch));

    auto input_ch = synnax::channel::Channel{
        .name = input_name,
        .data_type = x::telem::STRING_T,
        .is_virtual = true,
    };
    ASSERT_NIL(client.channels.create(input_ch));

    const auto [output_idx, output_ch] = create_indexed_pair(client, "len_output");
    const auto &output_name = output_ch.name;

    const std::string source = R"(
func qstr_len() {s str} i64 {
    return len(s)
}
)" + input_name + " -> qstr_len() -> " +
                               output_name;

    auto mod = testutil::compile_text(client, source);
    auto wasm_mod = open_with_stl(mod);

    const auto *func_node = find_node_by_type(mod, "qstr_len");
    ASSERT_NE(func_node, nullptr);

    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels =
                    {{index_ch.key, x::telem::TIMESTAMP_T, 0},
                     {input_ch.key, x::telem::STRING_T, index_ch.key},
                     {output_idx.key, x::telem::TIMESTAMP_T, 0},
                     {output_ch.key, x::telem::INT64_T, output_idx.key}}
            },
            arc::runtime::errors::noop_handler
        )
    );

    const auto *on_node = find_node_by_type(mod, "on");
    ASSERT_NE(on_node, nullptr);

    auto on_node_state = ASSERT_NIL_P(state->node(on_node->key));
    write_output(
        on_node_state,
        x::telem::Series(std::vector<std::string>{"hello", "world!", ""}),
        {1 * x::telem::SECOND, 2 * x::telem::SECOND, 3 * x::telem::SECOND}
    );

    auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("qstr_len"));

    wasm::Node node(mod, *func_node, std::move(node_state), func, wasm_mod->strings());

    auto ctx = make_context();
    std::vector<std::string> changed_outputs;
    ctx.mark_changed = [&](size_t i) {
        changed_outputs.push_back(func_node->outputs[i].name);
    };

    ASSERT_NIL(node.next(ctx));
    ASSERT_EQ(changed_outputs.size(), 1);

    auto result_state = ASSERT_NIL_P(state->node(func_node->key));
    const auto &output = result_state.output(0);
    ASSERT_EQ(output->size(), 3);
    EXPECT_EQ(output->at<int64_t>(0), 5); // "hello"
    EXPECT_EQ(output->at<int64_t>(1), 6); // "world!"
    EXPECT_EQ(output->at<int64_t>(2), 0); // ""
}

/// @brief compiles a flow from a function that returns expr to a string channel, runs
/// it once as a flow expression, and checks that its default output holds expected.
void expect_string_default_output(
    const std::string &expr,
    const std::string &expected
) {
    const auto client = new_test_client();

    auto output_name = make_unique_channel_name("str_output");
    auto output_ch = synnax::channel::Channel{
        .name = output_name,
        .data_type = x::telem::STRING_T,
        .is_virtual = true,
    };
    ASSERT_NIL(client.channels.create(output_ch));

    const std::string source = R"(
func produce_str() str {
    return )" + expr + R"(
}
produce_str() -> )" + output_name;

    auto mod = testutil::compile_text(client, source);
    auto wasm_mod = open_with_stl(mod);

    const auto *func_node = find_node_by_type(mod, "produce_str");
    ASSERT_NE(func_node, nullptr);

    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels = {{output_ch.key, x::telem::STRING_T, 0}}
            },
            arc::runtime::errors::noop_handler
        )
    );

    auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("produce_str"));

    arc::ir::Node expr_node = *func_node;
    expr_node.key = "expression_0";

    wasm::Node node(mod, expr_node, std::move(node_state), func, wasm_mod->strings());

    auto ctx = make_context();
    std::vector<std::string> changed_outputs;
    ctx.mark_changed = [&](size_t i) {
        changed_outputs.push_back(func_node->outputs[i].name);
    };

    ASSERT_NIL(node.next(ctx));
    ASSERT_EQ(changed_outputs.size(), 1);

    auto result_state = ASSERT_NIL_P(state->node(func_node->key));
    const auto &output = result_state.output(0);
    ASSERT_EQ(output->size(), 1);
    EXPECT_EQ(output->at<std::string>(0), expected);
}

/// @brief Flow expressions returning a string single default output materialize the
/// handle returned on the WASM stack (base == 0 path) instead of dropping it.
TEST(NodeTest, FlowExpressionStringDefaultOutput) {
    expect_string_default_output("str(42)", "42");
}

/// @brief Flow expressions returning a concatenated string default output preserve the
/// resulting handle through the WASM stack (base == 0 path), mirroring the integration
/// test pattern: trigger -> "value=" + str(42) + " items" -> str_chan.
TEST(NodeTest, FlowExpressionStringConcatDefaultOutput) {
    expect_string_default_output(R"("value=" + str(42) + " items")", "value=42 items");
}

/// @brief Node converts string channel inputs to handles for + operator.
TEST(NodeTest, DISABLED_StringConcatWithChannelData) {
    const auto client = new_test_client();

    auto idx_name = make_unique_channel_name("time");
    auto input_a_name = make_unique_channel_name("str_a");
    auto input_b_name = make_unique_channel_name("str_b");

    auto index_ch = synnax::channel::Channel{
        .name = idx_name,
        .data_type = x::telem::TIMESTAMP_T,
        .is_index = true,
    };
    ASSERT_NIL(client.channels.create(index_ch));
    auto input_a_ch = synnax::channel::Channel{
        .name = input_a_name,
        .data_type = x::telem::STRING_T,
        .is_virtual = true,
    };
    ASSERT_NIL(client.channels.create(input_a_ch));
    auto input_b_ch = synnax::channel::Channel{
        .name = input_b_name,
        .data_type = x::telem::STRING_T,
        .is_virtual = true,
    };
    ASSERT_NIL(client.channels.create(input_b_ch));
    const auto [output_idx, output_ch] = create_indexed_pair(client, "len_output");
    const auto &output_name = output_ch.name;

    const std::string source = R"(
func concat_len() {a str, b str} i64 {
    return len(a + b)
}
)" + input_a_name + ", " + input_b_name +
                               " -> concat_len() -> " + output_name;

    auto mod = testutil::compile_text(client, source);
    auto wasm_mod = open_with_stl(mod);

    const auto *func_node = find_node_by_type(mod, "concat_len");
    ASSERT_NE(func_node, nullptr);

    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels =
                    {{index_ch.key, x::telem::TIMESTAMP_T, 0},
                     {input_a_ch.key, x::telem::STRING_T, index_ch.key},
                     {input_b_ch.key, x::telem::STRING_T, index_ch.key},
                     {output_idx.key, x::telem::TIMESTAMP_T, 0},
                     {output_ch.key, x::telem::INT64_T, output_idx.key}}
            },
            arc::runtime::errors::noop_handler
        )
    );

    std::vector<std::string> on_keys;
    for (const auto &n: mod.nodes)
        if (n.type == "on") on_keys.push_back(n.key);
    ASSERT_GE(on_keys.size(), 2);

    auto on_a_state = ASSERT_NIL_P(state->node(on_keys[0]));
    write_output(
        on_a_state,
        x::telem::Series(std::vector<std::string>{"hello"}),
        {1 * x::telem::SECOND}
    );

    auto on_b_state = ASSERT_NIL_P(state->node(on_keys[1]));
    write_output(
        on_b_state,
        x::telem::Series(std::vector<std::string>{" world"}),
        {1 * x::telem::SECOND}
    );

    auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("concat_len"));
    wasm::Node node(mod, *func_node, std::move(node_state), func, wasm_mod->strings());

    auto ctx = make_context();
    std::vector<std::string> changed_outputs;
    ctx.mark_changed = [&](size_t i) {
        changed_outputs.push_back(func_node->outputs[i].name);
    };

    ASSERT_NIL(node.next(ctx));
    ASSERT_EQ(changed_outputs.size(), 1);

    auto result_state = ASSERT_NIL_P(state->node(func_node->key));
    const auto &output = result_state.output(0);
    ASSERT_EQ(output->size(), 1);
    EXPECT_EQ(output->at<int64_t>(0), 11);
}

/// @brief len() with string literal.
TEST(QualifiedCallTest, StringLenLiteral) {
    const auto client = new_test_client();
    const auto v = call_func<int64_t>(client, R"arc(
func str_len() i64 { return len("hello") })arc");
    EXPECT_EQ(v, 5);
}

/// @brief ^ operator (const, const) with i64 literals.
TEST(BinaryOpTest, PowConstConstI64) {
    const auto client = new_test_client();
    const auto v = call_func<int64_t>(client, R"arc(
func pow_ii() i64 { return 2 ^ 10 })arc");
    EXPECT_EQ(v, 1024);
}

/// @brief ^ operator (const, const) with f64 literals.
TEST(BinaryOpTest, PowConstConstF64) {
    const auto client = new_test_client();
    const auto v = call_func<double>(client, R"arc(
func pow_ff() f64 { return 2.0 ^ 3.0 })arc");
    EXPECT_DOUBLE_EQ(v, 8.0);
}

/// @brief ^ operator (chan, const) with f64 channel base.
TEST(BinaryOpTest, PowChanConstF64) {
    const auto client = new_test_client();
    const auto v = call_func<double>(
        client,
        R"arc(func squared(x f64) f64 { return x ^ 2 })arc",
        {3.0}
    );
    EXPECT_DOUBLE_EQ(v, 9.0);
}

/// @brief ^ operator (chan, const) with i64 channel base.
TEST(BinaryOpTest, PowChanConstI64) {
    const auto client = new_test_client();
    const auto v = call_func<int64_t>(
        client,
        R"arc(func cubed(x i64) i64 { return x ^ 3 })arc",
        {static_cast<int64_t>(5)}
    );
    EXPECT_EQ(v, 125);
}

/// @brief ^ operator (const, chan) with f64 channel exponent.
TEST(BinaryOpTest, PowConstChanF64) {
    const auto client = new_test_client();
    const auto v = call_func<double>(
        client,
        R"arc(func base3(exp f64) f64 { return 3.0 ^ exp })arc",
        {2.0}
    );
    EXPECT_DOUBLE_EQ(v, 9.0);
}

/// @brief ^ operator (const, chan) with i64 channel exponent.
TEST(BinaryOpTest, PowConstChanI64) {
    const auto client = new_test_client();
    const auto v = call_func<int64_t>(
        client,
        R"arc(func base2(exp i64) i64 { return 2 ^ exp })arc",
        {static_cast<int64_t>(4)}
    );
    EXPECT_EQ(v, 16);
}

/// @brief ^ operator (chan, chan) with f64 channels.
TEST(BinaryOpTest, PowChanChanF64) {
    const auto client = new_test_client();
    const auto v = call_func<double>(
        client,
        R"arc(func pow_ff(base f64, exp f64) f64 { return base ^ exp })arc",
        {4.0, 0.5}
    );
    EXPECT_DOUBLE_EQ(v, 2.0);
}

/// @brief ^ operator (chan, chan) with i64 channels.
TEST(BinaryOpTest, PowChanChanI64) {
    const auto client = new_test_client();
    const auto v = call_func<int64_t>(
        client,
        R"arc(func pow_ii(base i64, exp i64) i64 { return base ^ exp })arc",
        {static_cast<int64_t>(2), static_cast<int64_t>(10)}
    );
    EXPECT_EQ(v, 1024);
}

/// @brief a bool function returns a bool literal as 1.
TEST(BoolFuncTest, ReturnsTrueLiteral) {
    const auto client = new_test_client();
    const auto v = call_func<uint8_t>(client, R"arc(
func btrue() bool { return true })arc");
    EXPECT_EQ(v, 1);
}

/// @brief not negates a bool parameter.
TEST(BoolFuncTest, NegatesBoolParam) {
    const auto client = new_test_client();
    const auto v = call_func<uint8_t>(
        client,
        R"arc(func bneg(x bool) bool { return not x })arc",
        {static_cast<uint8_t>(1)}
    );
    EXPECT_EQ(v, 0);
}

/// @brief a comparison yields a bool result.
TEST(BoolFuncTest, ComparisonReturnsBool) {
    const auto client = new_test_client();
    const auto v = call_func<uint8_t>(client, R"arc(
func cmp() bool { return 3 > 2 })arc");
    EXPECT_EQ(v, 1);
}

/// @brief a series comparison yields a bool series with readable elements.
TEST(BoolFuncTest, SeriesComparisonYieldsBoolSeries) {
    const auto client = new_test_client();
    const auto v = call_func<uint8_t>(client, R"arc(
func series_lt() bool {
    a series f64 := [1.0, 5.0, 3.0]
    b series f64 := [2.0, 4.0, 3.0]
    c := a < b
    return c[0]
})arc");
    EXPECT_EQ(v, 1);
}

/// @brief for i := range(5) sums 0..4.
TEST(ForLoopTest, Range1Arg) {
    const auto c = new_test_client();
    const auto v = call_func<int64_t>(c, R"arc(
func range1() i64 { sum i64 := 0
 for i := range(5) { sum = sum + i }
 return sum })arc");
    EXPECT_EQ(v, 10);
}

/// @brief for i := range(5, 10) sums 5..9.
TEST(ForLoopTest, Range2Arg) {
    const auto c = new_test_client();
    const auto v = call_func<int64_t>(c, R"arc(
func range2() i64 { sum i64 := 0
 for i := range(5, 10) { sum = sum + i }
 return sum })arc");
    EXPECT_EQ(v, 35);
}

/// @brief for i := range(0, 10, 2) sums even numbers.
TEST(ForLoopTest, Range3ArgWithStep) {
    const auto c = new_test_client();
    const auto v = call_func<int64_t>(c, R"arc(
func range3() i64 { sum i64 := 0
 for i := range(0, 10, 2) { sum = sum + i }
 return sum })arc");
    EXPECT_EQ(v, 20);
}

/// @brief range(0) produces zero iterations.
TEST(ForLoopTest, EmptyRange) {
    const auto c = new_test_client();
    const auto v = call_func<int64_t>(c, R"arc(
func range_empty() i64 { sum i64 := 99
 for i := range(0) { sum = sum + i }
 return sum })arc");
    EXPECT_EQ(v, 99);
}

/// @brief range(10, 5) with no step produces zero iterations.
TEST(ForLoopTest, ReversedBounds) {
    const auto c = new_test_client();
    const auto v = call_func<int64_t>(c, R"arc(
func range_rev() i64 { sum i64 := 99
 for i := range(10, 5) { sum = sum + i }
 return sum })arc");
    EXPECT_EQ(v, 99);
}

/// @brief range(0, 10, 3) steps by 3.
TEST(ForLoopTest, StepOf3) {
    const auto c = new_test_client();
    const auto v = call_func<int64_t>(c, R"arc(
func range_step3() i64 { sum i64 := 0
 for i := range(0, 10, 3) { sum = sum + i }
 return sum })arc");
    EXPECT_EQ(v, 18);
}

/// @brief range(0, 5, 10) step exceeds range, zero iterations.
TEST(ForLoopTest, StepLargerThanRange) {
    const auto c = new_test_client();
    const auto v = call_func<int64_t>(c, R"arc(
func range_big_step() i64 { sum i64 := 0
 for i := range(0, 5, 10) { sum = sum + i }
 return sum })arc");
    EXPECT_EQ(v, 0);
}

/// @brief range(10, 0, -2) descends by 2.
TEST(ForLoopTest, NegativeStep) {
    const auto c = new_test_client();
    const auto v = call_func<int64_t>(c, R"arc(
func range_neg_step() i64 { sum i64 := 0
 for i := range(10, 0, -2) { sum = sum + i }
 return sum })arc");
    EXPECT_EQ(v, 30);
}

/// @brief range(10, 0, -1) descends by 1.
TEST(ForLoopTest, NegativeStepOf1) {
    const auto c = new_test_client();
    const auto v = call_func<int64_t>(c, R"arc(
func range_neg1() i64 { sum i64 := 0
 for i := range(10, 0, -1) { sum = sum + i }
 return sum })arc");
    EXPECT_EQ(v, 55);
}

/// @brief range(0, 10, -1) negative step with ascending bounds, zero iterations.
TEST(ForLoopTest, NegativeStepEmpty) {
    const auto c = new_test_client();
    const auto v = call_func<int64_t>(c, R"arc(
func range_neg_empty() i64 { sum i64 := 99
 for i := range(0, 10, -1) { sum = sum + i }
 return sum })arc");
    EXPECT_EQ(v, 99);
}

/// @brief range(-5, 5) crosses zero.
TEST(ForLoopTest, NegativeStartPositiveEnd) {
    const auto c = new_test_client();
    const auto v = call_func<int64_t>(c, R"arc(
func range_neg_start() i64 { sum i64 := 0
 for i := range(-5, 5) { sum = sum + i }
 return sum })arc");
    EXPECT_EQ(v, -5);
}

/// @brief range(-5, -1) both bounds negative.
TEST(ForLoopTest, BothBoundsNegative) {
    const auto c = new_test_client();
    const auto v = call_func<int64_t>(c, R"arc(
func range_neg_both() i64 { sum i64 := 0
 for i := range(-5, -1) { sum = sum + i }
 return sum })arc");
    EXPECT_EQ(v, -14);
}

/// @brief range(3, -3, -1) descends across zero.
TEST(ForLoopTest, PositiveToNegativeDescending) {
    const auto c = new_test_client();
    const auto v = call_func<int64_t>(c, R"arc(
func range_pos_to_neg() i64 { sum i64 := 0
 for i := range(3, -3, -1) { sum = sum + i }
 return sum })arc");
    EXPECT_EQ(v, 3);
}

/// @brief for x := data sums series elements.
TEST(ForLoopTest, SeriesSumSingleIdent) {
    const auto c = new_test_client();
    const auto v = call_func<int32_t>(c, R"arc(
func series_sum() i32 {
    data series i32 := [1, 2, 3, 4, 5]
    sum i32 := 0
    for x := data { sum = sum + x }
    return sum
})arc");
    EXPECT_EQ(v, 15);
}

/// @brief for i, x := data computes weighted sum with index.
TEST(ForLoopTest, SeriesWeightedSumTwoIdent) {
    const auto c = new_test_client();
    const auto v = call_func<int32_t>(c, R"arc(
func series_weighted() i32 {
    data series i32 := [10, 20, 30]
    sum i32 := 0
    for i, x := data { sum = sum + x * (i + 1) }
    return sum
})arc");
    EXPECT_EQ(v, 140);
}

/// @brief iterating an empty series produces zero iterations.
TEST(ForLoopTest, EmptySeriesZeroIterations) {
    const auto c = new_test_client();
    const auto v = call_func<int32_t>(c, R"arc(
func series_empty() i32 {
    data series i32 := []
    sum i32 := 99
    for x := data { sum = sum + x }
    return sum
})arc");
    EXPECT_EQ(v, 99);
}

/// @brief break exits series iteration when threshold exceeded.
TEST(ForLoopTest, BreakOnThreshold) {
    const auto c = new_test_client();
    const auto v = call_func<int32_t>(c, R"arc(
func break_thresh() i32 {
    data series i32 := [1, 2, 3, 100, 5]
    sum i32 := 0
    for x := data { if x > 50 { break }
 sum = sum + x }
    return sum
})arc");
    EXPECT_EQ(v, 6);
}

/// @brief continue skips odd indices in range loop.
TEST(ForLoopTest, ContinueSkipOddIndices) {
    const auto c = new_test_client();
    const auto v = call_func<int32_t>(c, R"arc(
func cont_skip() i32 {
    sum i32 := 0
    for i := range(i32(6)) { if i % 2 != 0 { continue }
 sum = sum + i }
    return sum
})arc");
    EXPECT_EQ(v, 6);
}

/// @brief continue skips negative elements in series iteration.
TEST(ForLoopTest, ContinueSkipSeriesElements) {
    const auto c = new_test_client();
    const auto v = call_func<int32_t>(c, R"arc(
func cont_series() i32 {
    data series i32 := [10, -1, 20, -1, 30]
    sum i32 := 0
    for x := data { if x < 0 { continue }
 sum = sum + x }
    return sum
})arc");
    EXPECT_EQ(v, 60);
}

/// @brief continue in nested loop only affects inner loop.
TEST(ForLoopTest, ContinueInnerLoopOnly) {
    const auto c = new_test_client();
    const auto v = call_func<int64_t>(c, R"arc(
func cont_nested() i64 {
    sum i64 := 0
    for i := range(3) { for j := range(4) { if j == 2 { continue }
 sum = sum + 1 } }
    return sum
})arc");
    EXPECT_EQ(v, 9);
}

/// @brief break in nested loop only exits inner loop.
TEST(ForLoopTest, BreakInnerLoopOnly) {
    const auto c = new_test_client();
    const auto v = call_func<int64_t>(c, R"arc(
func break_inner_only() i64 {
    sum i64 := 0
    for i := range(3) {
        for j := range(10) { if j >= 2 { break }
 sum = sum + 1 }
        sum = sum + 100
    }
    return sum
})arc");
    EXPECT_EQ(v, 306);
}

/// @brief conditional for loop counts down while n > 0.
TEST(ForLoopTest, WhileStyleCountdown) {
    const auto c = new_test_client();
    const auto v = call_func<int32_t>(c, R"arc(
func while_count() i32 {
    n i32 := 5
    sum i32 := 0
    for n > 0 { sum = sum + n
 n = n - 1 }
    return sum
})arc");
    EXPECT_EQ(v, 15);
}

/// @brief infinite for loop exits via break.
TEST(ForLoopTest, InfiniteLoopWithBreak) {
    const auto c = new_test_client();
    const auto v = call_func<int32_t>(c, R"arc(
func inf_break() i32 {
    val i32 := 1
    for { val = val * 2
 if val > 100 { break } }
    return val
})arc");
    EXPECT_EQ(v, 128);
}

/// @brief nested range loops compute 3x4 matrix iteration count.
TEST(ForLoopTest, NestedMatrixCount) {
    const auto c = new_test_client();
    const auto v = call_func<int64_t>(c, R"arc(
func nested_count() i64 {
    count i64 := 0
    for i := range(3) { for j := range(4) { count = count + 1 } }
    return count
})arc");
    EXPECT_EQ(v, 12);
}

/// @brief inner break with outer loop running all iterations.
TEST(ForLoopTest, InnerBreakOuterRunsFully) {
    const auto c = new_test_client();
    const auto v = call_func<int64_t>(c, R"arc(
func inner_break() i64 {
    count i64 := 0
    for i := range(3) { for j := range(4) { if j > 1 { break }
 count = count + 1 } }
    return count
})arc");
    EXPECT_EQ(v, 6);
}

/// @brief 3-deep nested range loops compute 2x3x4 count.
TEST(ForLoopTest, ThreeDeepNested) {
    const auto c = new_test_client();
    const auto v = call_func<int64_t>(c, R"arc(
func nested_3deep() i64 {
    count i64 := 0
    for i := range(2) { for j := range(3) { for k := range(4) { count = count + 1 } } }
    return count
})arc");
    EXPECT_EQ(v, 24);
}

/// @brief range loop nested inside series iteration.
TEST(ForLoopTest, RangeNestedInsideSeriesIteration) {
    const auto c = new_test_client();
    const auto v = call_func<int32_t>(c, R"arc(
func series_range_nested() i32 {
    data series i32 := [10, 20, 30]
    sum i32 := 0
    for x := data { for j := range(i32(x / 10)) { sum = sum + 1 } }
    return sum
})arc");
    EXPECT_EQ(v, 6);
}

/// @brief range with u8 bounds.
TEST(ForLoopTest, U8RangeBounds) {
    const auto c = new_test_client();
    const auto v = call_func<uint8_t>(c, R"arc(
func range_u8_only() u8 {
    sum u8 := 0
    for i := range(u8(5)) { sum = sum + i }
    return sum
})arc");
    EXPECT_EQ(v, 10);
}

/// @brief range with i8 bounds.
TEST(ForLoopTest, I8RangeBounds) {
    const auto c = new_test_client();
    const auto v = call_func<int8_t>(c, R"arc(
func range_i8_only() i8 {
    sum i8 := 0
    for i := range(i8(1), i8(5)) { sum = sum + i }
    return sum
})arc");
    EXPECT_EQ(v, 10);
}

/// @brief range with u16 bounds.
TEST(ForLoopTest, U16RangeBounds) {
    const auto c = new_test_client();
    const auto v = call_func<uint16_t>(c, R"arc(
func range_u16_only() u16 {
    sum u16 := 0
    for i := range(u16(10)) { sum = sum + i }
    return sum
})arc");
    EXPECT_EQ(v, 45);
}

/// @brief range with i16 bounds.
TEST(ForLoopTest, I16RangeBounds) {
    const auto c = new_test_client();
    const auto v = call_func<int16_t>(c, R"arc(
func range_i16_only() i16 {
    sum i16 := 0
    for i := range(i16(1), i16(6)) { sum = sum + i }
    return sum
})arc");
    EXPECT_EQ(v, 15);
}

/// @brief stateful variable ($=) in a for loop accumulates across reactive executions.
TEST(ForLoopTest, DISABLED_StatefulAccumulationAcrossCalls) {
    const auto client = new_test_client();

    auto idx_name = make_unique_channel_name("time");
    auto trigger_name = make_unique_channel_name("trigger");

    auto index_ch = synnax::channel::Channel{
        .name = idx_name,
        .data_type = x::telem::TIMESTAMP_T,
        .is_index = true,
    };
    ASSERT_NIL(client.channels.create(index_ch));
    auto trigger_ch = synnax::channel::Channel{
        .name = trigger_name,
        .data_type = x::telem::INT64_T,
        .index = index_ch.key,
    };
    ASSERT_NIL(client.channels.create(trigger_ch));
    const auto [output_idx, output_ch] = create_indexed_pair(client, "output");
    const auto &output_name = output_ch.name;

    const std::string source = R"(
func loop_state() {trigger i64} i64 {
    total i64 $= 0
    for i := range(3) {
        total = total + 1
    }
    return total
}
)" + trigger_name + " -> loop_state() -> " +
                               output_name;

    auto channel_st = std::make_shared<stl::channels::State>(
        std::vector<state::ChannelDigest>{
            {index_ch.key, x::telem::TIMESTAMP_T, 0},
            {trigger_ch.key, x::telem::INT64_T, index_ch.key},
            {output_idx.key, x::telem::TIMESTAMP_T, 0},
            {output_ch.key, x::telem::INT64_T, output_idx.key}
        }
    );
    auto str_st = std::make_shared<stl::strings::State>();
    auto series_st = std::make_shared<stl::series::State>();
    auto var_st = std::make_shared<stl::stateful::Variables>();
    auto stl_modules = build_stl_modules(channel_st, str_st, series_st, var_st);

    auto mod = testutil::compile_text(client, source);
    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels =
                    {{index_ch.key, x::telem::TIMESTAMP_T, 0},
                     {trigger_ch.key, x::telem::INT64_T, index_ch.key},
                     {output_idx.key, x::telem::TIMESTAMP_T, 0},
                     {output_ch.key, x::telem::INT64_T, output_idx.key}}
            },
            channel_st,
            str_st,
            series_st,
            var_st,
            arc::runtime::errors::noop_handler
        )
    );

    auto wasm_mod = ASSERT_NIL_P(
        wasm::Module::open({
            .program = mod,
            .modules = stl_modules,
            .strings = str_st,
        })
    );

    const auto *func_node = find_node_by_type(mod, "loop_state");
    ASSERT_NE(func_node, nullptr);

    for (const auto &n: mod.nodes) {
        if (n.type != "on") continue;
        auto on_state = ASSERT_NIL_P(state->node(n.key));
        write_output(
            on_state,
            x::telem::Series(std::vector<int64_t>{1}),
            {1 * x::telem::MICROSECOND}
        );
    }

    auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("loop_state"));
    wasm::Node node(mod, *func_node, std::move(node_state), func, wasm_mod->strings());

    auto ctx = make_context();

    auto set_trigger = [&](uint64_t alignment) {
        for (const auto &n: mod.nodes) {
            if (n.type != "on") continue;
            auto on_st = ASSERT_NIL_P(state->node(n.key));
            write_output(
                on_st,
                x::telem::Series(std::vector<int64_t>{1}),
                {1 * x::telem::MICROSECOND},
                alignment
            );
        }
    };

    set_trigger(1);
    ASSERT_NIL(node.next(ctx));
    auto r1 = ASSERT_NIL_P(state->node(func_node->key));
    ASSERT_EQ(r1.output(0)->size(), 1);
    EXPECT_EQ(r1.output(0)->at<int64_t>(0), 3);

    node.reset(ctx);
    set_trigger(2);
    ASSERT_NIL(node.next(ctx));
    auto r2 = ASSERT_NIL_P(state->node(func_node->key));
    ASSERT_EQ(r2.output(0)->size(), 1);
    EXPECT_EQ(r2.output(0)->at<int64_t>(0), 6);

    node.reset(ctx);
    set_trigger(3);
    ASSERT_NIL(node.next(ctx));
    auto r3 = ASSERT_NIL_P(state->node(func_node->key));
    ASSERT_EQ(r3.output(0)->size(), 1);
    EXPECT_EQ(r3.output(0)->at<int64_t>(0), 9);
}

/// @brief Module::func returns VALIDATION error for unresolved output types.
TEST(ModuleFuncTest, ReturnsErrorForUnresolvedOutputType) {
    const auto client = new_test_client();
    auto mod = compile_double(client);

    // Corrupt the output type to simulate an unresolved type
    for (auto &fn: mod.functions)
        if (fn.key == "double" && !fn.outputs.empty())
            fn.outputs[0].type = arc::types::Type{};

    auto wasm_mod = ASSERT_NIL_P(wasm::Module::open({.program = mod}));
    auto [func, err] = wasm_mod->func("double");
    ASSERT_TRUE(err.matches(x::errors::VALIDATION));
    EXPECT_NE(err.message().find("unresolved type"), std::string::npos);
}

/// @brief Locks the Module::func slot-mapping contract: a nil-value input is edge-fed
/// (streamed), a non-nil value is literal (set once), and a literal ordered before an
/// edge-fed input must still be honored.
TEST(NodeEdgeFedTest, EdgeFedHonorsLiteralInputBeforeEdgeFedInput) {
    const auto client = new_test_client();
    const std::string func_def = R"(
func sum2() {x i32, y i32} i32 {
    return x + y
}
)";
    auto mod = testutil::compile_text(client, func_def);
    auto wasm_mod = open_with_stl(mod);

    arc::types::Param x;
    x.name = "x";
    x.type = arc::types::Type{.kind = arc::types::Kind::I32};
    x.value = 10;
    arc::types::Param y;
    y.name = "y";
    y.type = arc::types::Type{.kind = arc::types::Kind::I32};
    arc::types::Params node_inputs;
    node_inputs.push_back(x);
    node_inputs.push_back(y);

    auto func = ASSERT_NIL_P(wasm_mod->func("sum2", node_inputs));
    std::vector<x::telem::SampleValue> params{
        static_cast<int32_t>(0),
        static_cast<int32_t>(5)
    };
    std::vector<wasm::Module::Function::Result> results;
    ASSERT_NIL(func.call(params, results));
    ASSERT_FALSE(results.empty());
    EXPECT_EQ(std::get<int32_t>(results[0].value), 15);
}

/// @brief returns the given series as a list of frames.
template<typename... Series>
std::vector<x::telem::Series> frames_of(Series &&...series) {
    std::vector<x::telem::Series> frames;
    (frames.push_back(std::forward<Series>(series)), ...);
    return frames;
}

/// @brief the outputs and errors of a single-input node over a run of frames.
struct UnaryRun {
    std::vector<x::telem::Series> data;
    std::vector<x::telem::Series> time;
    std::vector<x::errors::Error> errors;
};

/// @brief compiles source, which routes a channel of in_type through the function fn
/// to a channel of out_type, then runs fn's node once per frame in frames. Each frame
/// is stamped from start in microseconds.
UnaryRun run_unary(
    const std::string &fn,
    const std::string &body,
    const x::telem::DataType &in_type,
    const x::telem::DataType &out_type,
    const std::vector<x::telem::Series> &frames
) {
    const auto client = new_test_client();
    auto index_ch = synnax::channel::Channel{
        .name = make_unique_channel_name("time"),
        .data_type = x::telem::TIMESTAMP_T,
        .is_index = true,
    };
    EXPECT_NIL(client.channels.create(index_ch));
    auto input_ch = synnax::channel::Channel{
        .name = make_unique_channel_name("input"),
        .data_type = in_type,
        .index = index_ch.key,
    };
    EXPECT_NIL(client.channels.create(input_ch));
    auto output_ch = synnax::channel::Channel{
        .name = make_unique_channel_name("output"),
        .data_type = out_type,
        .index = index_ch.key,
    };
    EXPECT_NIL(client.channels.create(output_ch));
    const auto mod = testutil::compile_text(
        client,
        body + "\n" + input_ch.name + " -> " + fn + " -> " + output_ch.name
    );
    const std::vector<state::ChannelDigest> digests{
        {index_ch.key, x::telem::TIMESTAMP_T, 0},
        {input_ch.key, in_type, index_ch.key},
        {output_ch.key, out_type, index_ch.key}
    };
    auto channel_st = std::make_shared<stl::channels::State>(digests);
    auto str_st = std::make_shared<stl::strings::State>();
    auto series_st = std::make_shared<stl::series::State>();
    auto var_st = std::make_shared<stl::stateful::Variables>();
    const auto wasm_mod = ASSERT_NIL_P(
        wasm::Module::open(
            {.program = mod,
             .modules = build_stl_modules(channel_st, str_st, series_st, var_st)}
        )
    );
    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels = digests,
            },
            channel_st,
            str_st,
            series_st,
            var_st,
            arc::runtime::errors::noop_handler
        )
    );
    const auto *on_node = find_node_by_type(mod, "on");
    const auto *fn_node = find_node_by_type(mod, fn.substr(0, fn.find('(')));
    auto on_state = ASSERT_NIL_P(state->node(on_node->key));
    const auto func = ASSERT_NIL_P(wasm_mod->func(fn_node->type, fn_node->inputs));
    wasm::Node node(
        mod,
        *fn_node,
        ASSERT_NIL_P(state->node(fn_node->key)),
        func,
        wasm_mod->strings()
    );
    UnaryRun run;
    auto ctx = make_context();
    ctx.report_error = [&](const x::errors::Error &err) { run.errors.push_back(err); };
    int64_t stamp = 1;
    for (const auto &frame: frames) {
        std::vector<x::telem::Timestamp> stamps;
        stamps.reserve(frame.size());
        for (size_t i = 0; i < frame.size(); i++)
            stamps.emplace_back(stamp++ * x::telem::MICROSECOND);
        on_state.output(0) = x::mem::make_local_shared<x::telem::Series>(
            frame.deep_copy()
        );
        on_state.output_time(0) = x::mem::make_local_shared<x::telem::Series>(stamps);
        on_state.mark_fresh(0);
        EXPECT_NIL(node.next(ctx));
        auto out = state->node(fn_node->key).first;
        run.data.push_back(out.output(0)->deep_copy());
        run.time.push_back(out.output_time(0)->deep_copy());
    }
    return run;
}

/// @brief returns each sample of series as a frame of its own.
std::vector<x::telem::Series> split(const x::telem::Series &series) {
    std::vector<x::telem::Series> frames;
    for (size_t i = 0; i < series.size(); i++) {
        auto one = x::telem::Series(series.data_type(), 1);
        one.write(series.at(static_cast<int>(i)));
        frames.push_back(std::move(one));
    }
    return frames;
}

/// @brief expects a batched run of one frame to give the samples and stamps of a run
/// that takes one sample at a time.
void expect_batch_matches_samples(
    const std::string &fn,
    const std::string &body,
    const x::telem::DataType &out_type,
    const x::telem::Series &data
) {
    const auto batched = run_unary(
        fn,
        body,
        data.data_type(),
        out_type,
        frames_of(data.deep_copy())
    );
    const auto single = run_unary(fn, body, data.data_type(), out_type, split(data));
    ASSERT_TRUE(batched.errors.empty());
    ASSERT_TRUE(single.errors.empty());
    ASSERT_EQ(batched.data[0].size(), data.size());
    for (size_t i = 0; i < data.size(); i++) {
        EXPECT_EQ(batched.data[0].at(static_cast<int>(i)), single.data[i].at(0));
        EXPECT_EQ(batched.time[0].at(static_cast<int>(i)), single.time[i].at(0));
    }
}

/// @brief it should give the samples of a node that runs sample by sample.
TEST(BatchTest, MatchesSampleBySampleForF64) {
    expect_batch_matches_samples(
        "scale()",
        "func scale() {v f64} f64 { return v * 2.5 - 1.0 }",
        x::telem::FLOAT64_T,
        x::telem::Series(std::vector<double>{1.5, -2.0, 0.0, 1e9, -7.25})
    );
}

/// @brief it should widen a narrow signed input with its sign.
TEST(BatchTest, MatchesSampleBySampleForI8) {
    expect_batch_matches_samples(
        "neg()",
        "func neg() {v i8} i8 { return 0 - v }",
        x::telem::INT8_T,
        x::telem::Series(std::vector<int8_t>{-128, -5, 0, 7, 127})
    );
}

/// @brief it should repeat a literal input across every sample.
TEST(BatchTest, MatchesSampleBySampleWithALiteralInput) {
    expect_batch_matches_samples(
        "offset(k=3)",
        "func offset(k i32) {v i32} i32 { return v + k }",
        x::telem::INT32_T,
        x::telem::Series(std::vector<int32_t>{1, 2, 3, -4})
    );
}

/// @brief it should write 1 for any true bool, as it does sample by sample.
TEST(BatchTest, MatchesSampleBySampleForABoolOutput) {
    expect_batch_matches_samples(
        "pass()",
        "func pass() {v bool} bool { return v }",
        x::telem::BOOLEAN_T,
        x::telem::Series(std::vector<uint8_t>{0, 1, 2, 255}, x::telem::BOOLEAN_T)
    );
}

/// @brief it should carry a stateful variable across the samples of a batch and across
/// cycles, as it does sample by sample.
TEST(BatchTest, MatchesSampleBySampleWithAStatefulVariable) {
    const std::string body = R"(
func total() {v i64} i64 {
    sum i64 $= 0
    sum = sum + v
    return sum
}
)";
    const auto first = x::telem::Series(std::vector<int64_t>{1, 2, 3, 4});
    const auto second = x::telem::Series(std::vector<int64_t>{5, 6, 7});
    const auto batched = run_unary(
        "total()",
        body,
        x::telem::INT64_T,
        x::telem::INT64_T,
        frames_of(first.deep_copy(), second.deep_copy())
    );
    auto frames = split(first);
    auto rest = split(second);
    frames.insert(
        frames.end(),
        std::make_move_iterator(rest.begin()),
        std::make_move_iterator(rest.end())
    );
    const auto single = run_unary(
        "total()",
        body,
        x::telem::INT64_T,
        x::telem::INT64_T,
        frames
    );
    ASSERT_TRUE(batched.errors.empty());
    ASSERT_TRUE(single.errors.empty());
    std::vector<int64_t> per_sample;
    per_sample.reserve(single.data.size());
    for (const auto &out: single.data)
        per_sample.push_back(out.at<int64_t>(0));
    EXPECT_EQ(per_sample, (std::vector<int64_t>{1, 3, 6, 10, 15, 21, 28}));
    EXPECT_EQ(batched.data[0].values<int64_t>(), (std::vector<int64_t>{1, 3, 6, 10}));
    EXPECT_EQ(batched.data[1].values<int64_t>(), (std::vector<int64_t>{15, 21, 28}));
}

/// @brief it should drop the cycle's output when the batch traps.
TEST(BatchTest, TrapDropsTheCycle) {
    const auto run = run_unary(
        "reciprocal()",
        "func reciprocal() {v i32} i32 { return 10 / v }",
        x::telem::INT32_T,
        x::telem::INT32_T,
        frames_of(x::telem::Series(std::vector<int32_t>{5, 0, 2}))
    );
    ASSERT_EQ(run.errors.size(), 1);
    EXPECT_TRUE(run.errors[0].matches(errors::WASM_TRAP));
    EXPECT_EQ(run.data[0].size(), 0);
}

/// @brief it should mix frames of one sample with batched frames.
TEST(BatchTest, SingleSampleFramesMixWithBatches) {
    const auto run = run_unary(
        "twice()",
        "func twice() {v i64} i64 { return v * 2 }",
        x::telem::INT64_T,
        x::telem::INT64_T,
        frames_of(
            x::telem::Series(static_cast<int64_t>(4)),
            x::telem::Series(std::vector<int64_t>{5, 6}),
            x::telem::Series(static_cast<int64_t>(7))
        )
    );
    ASSERT_TRUE(run.errors.empty());
    EXPECT_EQ(run.data[0].values<int64_t>(), std::vector<int64_t>{8});
    EXPECT_EQ(run.data[1].values<int64_t>(), (std::vector<int64_t>{10, 12}));
    EXPECT_EQ(run.data[2].values<int64_t>(), std::vector<int64_t>{14});
}

/// @brief every fixed-width data type that a typed reader or writer handles.
const std::vector<x::telem::DataType> FIXED_TYPES = {
    x::telem::FLOAT64_T,
    x::telem::FLOAT32_T,
    x::telem::INT64_T,
    x::telem::INT32_T,
    x::telem::INT16_T,
    x::telem::INT8_T,
    x::telem::UINT64_T,
    x::telem::UINT32_T,
    x::telem::UINT16_T,
    x::telem::UINT8_T,
    x::telem::BOOLEAN_T,
    x::telem::TIMESTAMP_T,
};

/// @brief one value of each sample type a guest call can return.
const std::vector<x::telem::SampleValue> SAMPLE_VALUES = {
    -2.5,
    3.5F,
    int64_t{-7},
    int32_t{5},
    int16_t{-3},
    int8_t{-1},
    uint64_t{9},
    uint32_t{200},
    uint16_t{300},
    uint8_t{255},
    x::telem::Timestamp(42),
};

/// @brief it should read each sample of every fixed-width type as Series::at does.
TEST(SampleReaderTest, MatchesSeriesAtForEveryType) {
    for (const auto &data_type: FIXED_TYPES) {
        auto series = x::telem::Series(data_type, 4);
        series.resize(4);
        const std::vector<double> values{-2, 0, 3, 200};
        for (size_t i = 0; i < values.size(); i++)
            series.set(static_cast<int>(i), x::telem::SampleValue(values[i]));
        const auto read = wasm::reader_for(data_type);
        ASSERT_NE(read, nullptr) << data_type.name();
        for (size_t i = 0; i < values.size(); i++)
            EXPECT_TRUE(read(series, i) == series.at(static_cast<int>(i)))
                << data_type.name();
    }
}

/// @brief it should write every sample type to every fixed-width type as Series::set
/// does.
TEST(SampleWriterTest, MatchesSeriesSetForEveryType) {
    for (const auto &data_type: FIXED_TYPES) {
        const auto write = wasm::writer_for(data_type);
        ASSERT_NE(write, nullptr) << data_type.name();
        for (const auto &value: SAMPLE_VALUES) {
            auto typed = x::telem::Series(data_type, 1);
            typed.resize(1);
            auto generic = x::telem::Series(data_type, 1);
            generic.resize(1);
            write(typed, 0, value);
            generic.set(0, value);
            EXPECT_TRUE(typed.at(0) == generic.at(0)) << data_type.name();
        }
    }
}

/// @brief it should refuse a string, as Series::set does.
TEST(SampleWriterTest, RefusesAString) {
    auto series = x::telem::Series(x::telem::INT32_T, 1);
    series.resize(1);
    const auto write = wasm::writer_for(x::telem::INT32_T);
    EXPECT_THROW(
        write(series, 0, x::telem::SampleValue(std::string("a"))),
        std::runtime_error
    );
}

/// @brief it should have no typed reader or writer for a variable-width type.
TEST(SampleReaderTest, HasNoneForAVariableType) {
    EXPECT_EQ(wasm::reader_for(x::telem::STRING_T), nullptr);
    EXPECT_EQ(wasm::writer_for(x::telem::STRING_T), nullptr);
}

/// @brief it should report a channel write in a function body that no longer converts
/// to the data type of its channel, as after the type of the channel changes, and keep
/// running.
TEST(NodeTest, NextReportsBodyWriteThatDoesNotConvert) {
    const auto client = new_test_client();
    auto index_ch = synnax::channel::Channel{
        .name = make_unique_channel_name("time"),
        .data_type = x::telem::TIMESTAMP_T,
        .is_index = true,
    };
    ASSERT_NIL(client.channels.create(index_ch));
    auto trigger_ch = synnax::channel::Channel{
        .name = make_unique_channel_name("trigger"),
        .data_type = x::telem::INT64_T,
        .index = index_ch.key,
    };
    ASSERT_NIL(client.channels.create(trigger_ch));
    auto valve_ch = synnax::channel::Channel{
        .name = make_unique_channel_name("valve"),
        .data_type = x::telem::INT64_T,
        .index = index_ch.key,
    };
    ASSERT_NIL(client.channels.create(valve_ch));
    const std::string source = "func set_valve() {val i64} {\n    " + valve_ch.name +
                               " = val\n}\n" + trigger_ch.name + " -> set_valve()";
    auto mod = testutil::compile_text(client, source);
    const std::vector<state::ChannelDigest> digests{
        {index_ch.key, x::telem::TIMESTAMP_T, 0},
        {trigger_ch.key, x::telem::INT64_T, index_ch.key},
        {valve_ch.key, x::telem::UINT8_T, index_ch.key, valve_ch.name},
    };
    auto channel_st = std::make_shared<stl::channels::State>(digests);
    auto str_st = std::make_shared<stl::strings::State>();
    auto series_st = std::make_shared<stl::series::State>();
    auto var_st = std::make_shared<stl::stateful::Variables>();
    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels = digests,
            },
            channel_st,
            str_st,
            series_st,
            var_st
        )
    );
    auto wasm_mod = ASSERT_NIL_P(
        wasm::Module::open(
            {.program = mod,
             .modules = build_stl_modules(channel_st, str_st, series_st, var_st)}
        )
    );
    const auto *on_node = find_node_by_type(mod, "on");
    ASSERT_NE(on_node, nullptr);
    auto on_state = ASSERT_NIL_P(state->node(on_node->key));
    write_output(
        on_state,
        x::telem::Series(std::vector<int64_t>{300}),
        {1 * x::telem::MICROSECOND}
    );
    const auto *func_node = find_node_by_type(mod, "set_valve");
    ASSERT_NE(func_node, nullptr);
    wasm::Node node(
        mod,
        *func_node,
        ASSERT_NIL_P(state->node(func_node->key)),
        ASSERT_NIL_P(wasm_mod->func("set_valve")),
        wasm_mod->strings()
    );
    auto ctx = make_context();
    std::vector<x::errors::Error> errors;
    ctx.report_error = [&](const x::errors::Error &err) { errors.push_back(err); };
    ASSERT_NIL(node.next(ctx));
    ASSERT_EQ(errors.size(), 1);
    ASSERT_OCCURRED_AS(errors[0], x::telem::OUT_OF_RANGE);
    EXPECT_EQ(
        errors[0].data(),
        "write to channel " + valve_ch.name + " (" + std::to_string(valve_ch.key) +
            "): value 300 of an int64 series is out of range of uint8"
    );
    x::telem::Frame out;
    state->flush_into(out, x::telem::Timestamp(1000LL * 1000 * 1000 * 1000));
    EXPECT_FALSE(out.contains(valve_ch.key));
}

/// @brief it should keep the last value of an output that a call does not write, for
/// downstream nodes that read it.
TEST(NodeTest, UnwrittenOutputKeepsItsLastValue) {
    const auto client = new_test_client();
    auto [index_ch, input_ch] = create_indexed_pair(client, "input");
    auto [high_idx, high_ch] = create_indexed_pair(client, "high");
    auto [low_idx, low_ch] = create_indexed_pair(client, "low");
    const std::string source = R"(
func split() {x i64} (high i64, low i64) {
    if x > 5 {
        high = x
    } else {
        low = x
    }
}
)" + input_ch.name +
                               " -> split() -> {high: " + high_ch.name +
                               ", low: " + low_ch.name + "}";
    auto mod = testutil::compile_text(client, source);
    auto wasm_mod = ASSERT_NIL_P(wasm::Module::open({.program = mod}));
    const auto *func_node = find_node_by_type(mod, "split");
    ASSERT_NE(func_node, nullptr);
    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels =
                    {{index_ch.key, x::telem::TIMESTAMP_T, 0},
                     {input_ch.key, x::telem::INT64_T, index_ch.key},
                     {high_idx.key, x::telem::TIMESTAMP_T, 0},
                     {high_ch.key, x::telem::INT64_T, high_idx.key},
                     {low_idx.key, x::telem::TIMESTAMP_T, 0},
                     {low_ch.key, x::telem::INT64_T, low_idx.key}}
            },
            arc::runtime::errors::noop_handler
        )
    );
    const auto *on_node = find_node_by_type(mod, "on");
    ASSERT_NE(on_node, nullptr);
    const auto on_state = ASSERT_NIL_P(state->node(on_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("split", func_node->inputs));
    wasm::Node node(
        mod,
        *func_node,
        ASSERT_NIL_P(state->node(func_node->key)),
        func,
        wasm_mod->strings()
    );
    size_t high = 0;
    for (size_t i = 0; i < func_node->outputs.size(); i++)
        if (func_node->outputs[i].name == "high") high = i;
    const auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto ctx = make_context();

    write_output(on_state, x::telem::Series(int64_t{7}), {x::telem::SECOND});
    ASSERT_NIL(node.next(ctx));
    // A downstream node holds the series it last read.
    // NOLINTNEXTLINE(performance-unnecessary-copy-initialization): shares ownership.
    const auto held = node_state.output(high);
    // NOLINTNEXTLINE(performance-unnecessary-copy-initialization): shares ownership.
    const auto held_time = node_state.output_time(high);
    ASSERT_EQ(held->size(), 1);

    write_output(on_state, x::telem::Series(int64_t{2}), {2 * x::telem::SECOND});
    ASSERT_NIL(node.next(ctx));
    ASSERT_EQ(held->size(), 1);
    EXPECT_EQ(held->at<int64_t>(0), 7);
    ASSERT_EQ(held_time->size(), 1);
    EXPECT_EQ(
        held_time->at<x::telem::Timestamp>(0),
        x::telem::Timestamp(x::telem::SECOND)
    );
}

/// @brief it should keep the last value of an output when a call traps on its first
/// sample.
TEST(NodeTest, TrapOnFirstSampleKeepsOutputLastValue) {
    const auto client = new_test_client();
    auto [index_ch, input_ch] = create_indexed_pair(client, "input");
    auto [out_idx, out_ch] = create_indexed_pair(client, "output");
    const std::string source = R"(
func reciprocal() {x i64} i64 {
    return 10 / x
}
)" + input_ch.name + " -> reciprocal() -> " +
                               out_ch.name;
    auto mod = testutil::compile_text(client, source);
    auto wasm_mod = ASSERT_NIL_P(wasm::Module::open({.program = mod}));
    const auto *func_node = find_node_by_type(mod, "reciprocal");
    ASSERT_NE(func_node, nullptr);
    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels =
                    {{index_ch.key, x::telem::TIMESTAMP_T, 0},
                     {input_ch.key, x::telem::INT64_T, index_ch.key},
                     {out_idx.key, x::telem::TIMESTAMP_T, 0},
                     {out_ch.key, x::telem::INT64_T, out_idx.key}}
            },
            arc::runtime::errors::noop_handler
        )
    );
    const auto *on_node = find_node_by_type(mod, "on");
    ASSERT_NE(on_node, nullptr);
    const auto on_state = ASSERT_NIL_P(state->node(on_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("reciprocal"));
    wasm::Node node(
        mod,
        *func_node,
        ASSERT_NIL_P(state->node(func_node->key)),
        func,
        wasm_mod->strings()
    );
    const auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto ctx = make_context();
    std::vector<x::errors::Error> errors;
    ctx.report_error = [&](const x::errors::Error &err) { errors.push_back(err); };

    write_output(on_state, x::telem::Series(int64_t{5}), {x::telem::SECOND});
    ASSERT_NIL(node.next(ctx));
    // NOLINTNEXTLINE(performance-unnecessary-copy-initialization): shares ownership.
    const auto held = node_state.output(0);
    // NOLINTNEXTLINE(performance-unnecessary-copy-initialization): shares ownership.
    const auto held_time = node_state.output_time(0);
    ASSERT_EQ(held->size(), 1);

    write_output(on_state, x::telem::Series(int64_t{0}), {2 * x::telem::SECOND});
    ASSERT_NIL(node.next(ctx));
    ASSERT_EQ(errors.size(), 1);
    ASSERT_EQ(held->size(), 1);
    EXPECT_EQ(held->at<int64_t>(0), 2);
    ASSERT_EQ(held_time->size(), 1);
    EXPECT_EQ(
        held_time->at<x::telem::Timestamp>(0),
        x::telem::Timestamp(x::telem::SECOND)
    );
}

/// @brief it should keep the last value of an output when the first slice of a batch
/// traps.
TEST(NodeTest, BatchTrapInFirstSliceKeepsOutputLastValue) {
    const auto client = new_test_client();
    auto [index_ch, input_ch] = create_indexed_pair(client, "input");
    auto [out_idx, out_ch] = create_indexed_pair(client, "output");
    const std::string source = R"(
func reciprocal() {x i64} i64 {
    return 10 / x
}
)" + input_ch.name + " -> reciprocal() -> " +
                               out_ch.name;
    auto mod = testutil::compile_text(client, source);
    auto wasm_mod = ASSERT_NIL_P(wasm::Module::open({.program = mod}));
    const auto *func_node = find_node_by_type(mod, "reciprocal");
    ASSERT_NE(func_node, nullptr);
    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels =
                    {{index_ch.key, x::telem::TIMESTAMP_T, 0},
                     {input_ch.key, x::telem::INT64_T, index_ch.key},
                     {out_idx.key, x::telem::TIMESTAMP_T, 0},
                     {out_ch.key, x::telem::INT64_T, out_idx.key}}
            },
            arc::runtime::errors::noop_handler
        )
    );
    const auto *on_node = find_node_by_type(mod, "on");
    ASSERT_NE(on_node, nullptr);
    const auto on_state = ASSERT_NIL_P(state->node(on_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("reciprocal"));
    ASSERT_NE(func.batch(), nullptr);
    wasm::Node node(
        mod,
        *func_node,
        ASSERT_NIL_P(state->node(func_node->key)),
        func,
        wasm_mod->strings()
    );
    const auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto ctx = make_context();
    std::vector<x::errors::Error> errors;
    ctx.report_error = [&](const x::errors::Error &err) { errors.push_back(err); };

    write_output(
        on_state,
        x::telem::Series(std::vector<int64_t>{5, 2}),
        {x::telem::SECOND, 2 * x::telem::SECOND}
    );
    ASSERT_NIL(node.next(ctx));
    // NOLINTNEXTLINE(performance-unnecessary-copy-initialization): shares ownership.
    const auto held = node_state.output(0);
    // NOLINTNEXTLINE(performance-unnecessary-copy-initialization): shares ownership.
    const auto held_time = node_state.output_time(0);
    ASSERT_EQ(held->size(), 2);

    write_output(
        on_state,
        x::telem::Series(std::vector<int64_t>{0, 5}),
        {3 * x::telem::SECOND, 4 * x::telem::SECOND}
    );
    ASSERT_NIL(node.next(ctx));
    ASSERT_EQ(errors.size(), 1);
    EXPECT_EQ(held->values<int64_t>(), (std::vector<int64_t>{2, 5}));
    ASSERT_EQ(held_time->size(), 2);
    EXPECT_EQ(
        held_time->at<x::telem::Timestamp>(1),
        x::telem::Timestamp(2 * x::telem::SECOND)
    );
}

/// @brief it should keep the last value of a string output that a call does not
/// write.
TEST(NodeTest, UnwrittenStringOutputKeepsItsLastValue) {
    const auto client = new_test_client();
    auto [index_ch, input_ch] = create_indexed_pair(client, "input");
    auto [out_idx, value_ch] = create_indexed_pair(client, "value");
    auto label_ch = synnax::channel::Channel{
        .name = make_unique_channel_name("label"),
        .data_type = x::telem::STRING_T,
        .is_virtual = true,
    };
    ASSERT_NIL(client.channels.create(label_ch));
    const std::string source = R"arc(
func labeler() {x i64} (label str, value i64) {
    if x > 5 {
        label = "high"
    } else {
        value = x
    }
}
)arc" + input_ch.name +
                               " -> labeler() -> {label: " + label_ch.name +
                               ", value: " + value_ch.name + "}";
    auto mod = testutil::compile_text(client, source);
    auto wasm_mod = open_with_stl(mod);
    const auto *func_node = find_node_by_type(mod, "labeler");
    ASSERT_NE(func_node, nullptr);
    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels =
                    {{index_ch.key, x::telem::TIMESTAMP_T, 0},
                     {input_ch.key, x::telem::INT64_T, index_ch.key},
                     {out_idx.key, x::telem::TIMESTAMP_T, 0},
                     {label_ch.key, x::telem::STRING_T, 0},
                     {value_ch.key, x::telem::INT64_T, out_idx.key}}
            },
            arc::runtime::errors::noop_handler
        )
    );
    const auto *on_node = find_node_by_type(mod, "on");
    ASSERT_NE(on_node, nullptr);
    const auto on_state = ASSERT_NIL_P(state->node(on_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("labeler"));
    wasm::Node node(
        mod,
        *func_node,
        ASSERT_NIL_P(state->node(func_node->key)),
        func,
        wasm_mod->strings()
    );
    size_t label = 0;
    for (size_t i = 0; i < func_node->outputs.size(); i++)
        if (func_node->outputs[i].name == "label") label = i;
    const auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto ctx = make_context();

    write_output(on_state, x::telem::Series(int64_t{7}), {x::telem::SECOND});
    ASSERT_NIL(node.next(ctx));
    // NOLINTNEXTLINE(performance-unnecessary-copy-initialization): shares ownership.
    const auto held = node_state.output(label);
    // NOLINTNEXTLINE(performance-unnecessary-copy-initialization): shares ownership.
    const auto held_time = node_state.output_time(label);
    ASSERT_EQ(held->size(), 1);

    write_output(on_state, x::telem::Series(int64_t{2}), {2 * x::telem::SECOND});
    ASSERT_NIL(node.next(ctx));
    ASSERT_EQ(held->size(), 1);
    EXPECT_EQ(held->at<std::string>(0), "high");
    ASSERT_EQ(held_time->size(), 1);
}

/// @brief it should keep the values and stamps of each output when a call traps on a
/// sample after the first.
TEST(NodeTest, TrapAfterFirstSampleKeepsOutputs) {
    const auto client = new_test_client();
    auto [index_ch, input_ch] = create_indexed_pair(client, "input");
    auto [high_idx, high_ch] = create_indexed_pair(client, "high");
    auto [low_idx, low_ch] = create_indexed_pair(client, "low");
    const std::string source = R"(
func split() {x i64} (high i64, low i64) {
    high = 10 / x
    low = x
}
)" + input_ch.name +
                               " -> split() -> {high: " + high_ch.name +
                               ", low: " + low_ch.name + "}";
    auto mod = testutil::compile_text(client, source);
    auto wasm_mod = ASSERT_NIL_P(wasm::Module::open({.program = mod}));
    const auto *func_node = find_node_by_type(mod, "split");
    ASSERT_NE(func_node, nullptr);
    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels =
                    {{index_ch.key, x::telem::TIMESTAMP_T, 0},
                     {input_ch.key, x::telem::INT64_T, index_ch.key},
                     {high_idx.key, x::telem::TIMESTAMP_T, 0},
                     {high_ch.key, x::telem::INT64_T, high_idx.key},
                     {low_idx.key, x::telem::TIMESTAMP_T, 0},
                     {low_ch.key, x::telem::INT64_T, low_idx.key}}
            },
            arc::runtime::errors::noop_handler
        )
    );
    const auto *on_node = find_node_by_type(mod, "on");
    ASSERT_NE(on_node, nullptr);
    const auto on_state = ASSERT_NIL_P(state->node(on_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("split", func_node->inputs));
    wasm::Node node(
        mod,
        *func_node,
        ASSERT_NIL_P(state->node(func_node->key)),
        func,
        wasm_mod->strings()
    );
    size_t high = 0;
    size_t low = 0;
    for (size_t i = 0; i < func_node->outputs.size(); i++) {
        if (func_node->outputs[i].name == "high") high = i;
        if (func_node->outputs[i].name == "low") low = i;
    }
    const auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto ctx = make_context();
    std::vector<x::errors::Error> errors;
    ctx.report_error = [&](const x::errors::Error &err) { errors.push_back(err); };

    write_output(
        on_state,
        x::telem::Series(std::vector<int64_t>{1, 2}),
        {x::telem::SECOND, 2 * x::telem::SECOND}
    );
    ASSERT_NIL(node.next(ctx));
    // NOLINTNEXTLINE(performance-unnecessary-copy-initialization): shares ownership.
    const auto held_high = node_state.output(high);
    // NOLINTNEXTLINE(performance-unnecessary-copy-initialization): shares ownership.
    const auto held_low = node_state.output(low);
    // NOLINTNEXTLINE(performance-unnecessary-copy-initialization): shares ownership.
    const auto held_time = node_state.output_time(high);
    EXPECT_EQ(held_high->values<int64_t>(), (std::vector<int64_t>{10, 5}));

    write_output(
        on_state,
        x::telem::Series(std::vector<int64_t>{5, 0}),
        {3 * x::telem::SECOND, 4 * x::telem::SECOND}
    );
    ASSERT_NIL(node.next(ctx));
    ASSERT_EQ(errors.size(), 1);
    EXPECT_NE(errors[0].message().find("at sample 1/2"), std::string::npos);
    EXPECT_EQ(held_high->values<int64_t>(), (std::vector<int64_t>{10, 5}));
    EXPECT_EQ(held_low->values<int64_t>(), (std::vector<int64_t>{1, 2}));
    EXPECT_EQ(
        held_time->values<int64_t>(),
        (std::vector<int64_t>{
            x::telem::SECOND.nanoseconds(),
            (2 * x::telem::SECOND).nanoseconds()
        })
    );
}

/// @brief it should keep the values and stamps of an output when a batch traps in a
/// slice after the first.
TEST(NodeTest, BatchTrapAfterFirstSliceKeepsOutput) {
    const auto client = new_test_client();
    auto [index_ch, input_ch] = create_indexed_pair(client, "input");
    auto [out_idx, out_ch] = create_indexed_pair(client, "output");
    const std::string source = R"(
func reciprocal() {x i64} i64 {
    return 10 / x
}
)" + input_ch.name + " -> reciprocal() -> " +
                               out_ch.name;
    auto mod = testutil::compile_text(client, source);
    // Holds two samples of one i64 input and one i64 output, so a batch runs in
    // slices of two.
    auto wasm_mod = ASSERT_NIL_P(
        wasm::Module::open({.program = mod, .batch_capacity = 48})
    );
    const auto *func_node = find_node_by_type(mod, "reciprocal");
    ASSERT_NE(func_node, nullptr);
    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = static_cast<const arc::ir::IR &>(mod),
                .channels =
                    {{index_ch.key, x::telem::TIMESTAMP_T, 0},
                     {input_ch.key, x::telem::INT64_T, index_ch.key},
                     {out_idx.key, x::telem::TIMESTAMP_T, 0},
                     {out_ch.key, x::telem::INT64_T, out_idx.key}}
            },
            arc::runtime::errors::noop_handler
        )
    );
    const auto *on_node = find_node_by_type(mod, "on");
    ASSERT_NE(on_node, nullptr);
    const auto on_state = ASSERT_NIL_P(state->node(on_node->key));
    auto func = ASSERT_NIL_P(wasm_mod->func("reciprocal"));
    ASSERT_NE(func.batch(), nullptr);
    wasm::Node node(
        mod,
        *func_node,
        ASSERT_NIL_P(state->node(func_node->key)),
        func,
        wasm_mod->strings()
    );
    const auto node_state = ASSERT_NIL_P(state->node(func_node->key));
    auto ctx = make_context();
    std::vector<x::errors::Error> errors;
    ctx.report_error = [&](const x::errors::Error &err) { errors.push_back(err); };

    write_output(
        on_state,
        x::telem::Series(std::vector<int64_t>{1, 2}),
        {x::telem::SECOND, 2 * x::telem::SECOND}
    );
    ASSERT_NIL(node.next(ctx));
    // NOLINTNEXTLINE(performance-unnecessary-copy-initialization): shares ownership.
    const auto held = node_state.output(0);
    // NOLINTNEXTLINE(performance-unnecessary-copy-initialization): shares ownership.
    const auto held_time = node_state.output_time(0);
    EXPECT_EQ(held->values<int64_t>(), (std::vector<int64_t>{10, 5}));

    write_output(
        on_state,
        x::telem::Series(std::vector<int64_t>{5, 2, 0, 5}),
        {3 * x::telem::SECOND,
         4 * x::telem::SECOND,
         5 * x::telem::SECOND,
         6 * x::telem::SECOND}
    );
    ASSERT_NIL(node.next(ctx));
    ASSERT_EQ(errors.size(), 1);
    EXPECT_NE(errors[0].message().find("over 4 samples"), std::string::npos);
    EXPECT_EQ(held->values<int64_t>(), (std::vector<int64_t>{10, 5}));
    EXPECT_EQ(
        held_time->values<int64_t>(),
        (std::vector<int64_t>{
            x::telem::SECOND.nanoseconds(),
            (2 * x::telem::SECOND).nanoseconds()
        })
    );
}
}
