// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <memory>
#include <numeric>
#include <string>
#include <vector>

#include "gtest/gtest.h"
#include "wasmtime.hh"

#include "x/cpp/mem/indirect.h"
#include "x/cpp/mem/local_shared.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/testutil/testutil.h"

#include "arc/cpp/runtime/state/state.h"
#include "arc/cpp/runtime/testutil/stamps.h"
#include "arc/cpp/stl/channels/channels.h"

namespace arc::stl::channels {

/// @brief returns s with the clock that the Core and the bus stamp it with.
::x::telem::Series clocked(::x::telem::Series s, const std::uint32_t clock) {
    s.clock = clock;
    return s;
}

/// @brief stands in for the cycle stamp a runtime loop passes to flush_into.
constexpr auto FLUSH_NOW = x::telem::TimeStamp(1000LL * 1000 * 1000 * 1000);

runtime::node::Context make_context(bool *changed = nullptr) {
    return runtime::node::Context{
        .cycle = {.elapsed = ::x::telem::SECOND},
        .mark_changed =
            [changed](size_t) {
                if (changed) *changed = true;
            },
        .report_error = [](const x::errors::Error &) {},
        .reserve_stamps = runtime::testutil::reserve_stamps(),
    };
}

TEST(ChannelModuleTest, CreateSourceNode) {
    types::Param output_param;
    output_param.name = ir::default_output_param;
    output_param.type.kind = types::Kind::F32;

    ir::Node ir_node;
    ir_node.key = "source";
    ir_node.type = "on";
    ir_node.outputs.push_back(output_param);

    types::Param channel_config;
    channel_config.name = "channel";
    channel_config.type.kind = types::Kind::U32;
    channel_config.value = static_cast<uint32_t>(10);
    ir_node.inputs.push_back(channel_config);

    ir::IR ir;
    ir.nodes.push_back(ir_node);

    runtime::state::Config cfg{.ir = ir, .channels = {{10, ::x::telem::FLOAT32_T, 11}}};
    const auto s = ASSERT_NIL_P(
        runtime::state::State::open(cfg, runtime::errors::noop_handler)
    );

    channels::Module module(nullptr, nullptr);
    auto state_node = ASSERT_NIL_P(s->node("source"));
    auto node = ASSERT_NIL_P(
        module.create(runtime::node::Config(ir, ir_node, std::move(state_node)))
    );
    EXPECT_NE(node, nullptr);
}

TEST(ChannelModuleTest, CreateSinkNode) {
    types::Param input_param;
    input_param.name = ir::default_input_param;
    input_param.type.kind = types::Kind::F32;

    ir::Node ir_node;
    ir_node.key = "sink";
    ir_node.type = "write";
    ir_node.inputs.push_back(input_param);

    types::Param channel_config;
    channel_config.name = "channel";
    channel_config.type.kind = types::Kind::U32;
    channel_config.value = static_cast<uint32_t>(10);
    ir_node.inputs.push_back(channel_config);

    ir::IR ir;
    ir.nodes.push_back(ir_node);

    runtime::state::Config cfg{.ir = ir, .channels = {}};
    const auto s = ASSERT_NIL_P(
        runtime::state::State::open(cfg, runtime::errors::noop_handler)
    );

    channels::Module module(nullptr, nullptr);
    auto state_node = ASSERT_NIL_P(s->node("sink"));
    auto node = ASSERT_NIL_P(
        module.create(runtime::node::Config(ir, ir_node, std::move(state_node)))
    );
    EXPECT_NE(node, nullptr);
}

TEST(ChannelModuleTest, ReturnsErrorForNullChannelParam) {
    ir::Node ir_node;
    ir_node.key = "source";
    ir_node.type = "on";

    types::Param channel_config;
    channel_config.name = "channel";
    channel_config.type.kind = types::Kind::U32;
    channel_config.value = nullptr;
    ir_node.inputs.push_back(channel_config);

    ir::IR ir;
    ir.nodes.push_back(ir_node);

    runtime::state::Config cfg{.ir = ir, .channels = {}};
    const auto s = ASSERT_NIL_P(
        runtime::state::State::open(cfg, runtime::errors::noop_handler)
    );

    channels::Module module(nullptr, nullptr);
    auto state_node = ASSERT_NIL_P(s->node("source"));
    ASSERT_OCCURRED_AS_P(
        module.create(runtime::node::Config(ir, ir_node, std::move(state_node))),
        x::errors::VALIDATION
    );
}

TEST(ChannelModuleTest, UnknownNodeType) {
    ir::Node ir_node;
    ir_node.key = "unknown";
    ir_node.type = "unknown_type";

    types::Param channel_config;
    channel_config.name = "channel";
    channel_config.type.kind = types::Kind::U32;
    channel_config.value = static_cast<uint32_t>(10);
    ir_node.inputs.push_back(channel_config);

    ir::IR ir;
    ir.nodes.push_back(ir_node);

    runtime::state::Config cfg{.ir = ir, .channels = {}};
    const auto s = ASSERT_NIL_P(
        runtime::state::State::open(cfg, runtime::errors::noop_handler)
    );

    channels::Module module(nullptr, nullptr);
    auto state_node = ASSERT_NIL_P(s->node("unknown"));
    const auto node = ASSERT_OCCURRED_AS_P(
        module.create(runtime::node::Config(ir, ir_node, std::move(state_node))),
        x::errors::NOT_FOUND
    );
    EXPECT_EQ(node, nullptr);
}

TEST(ChannelModuleTest, HandlesOnAndWrite) {
    channels::Module module(nullptr, nullptr);
    EXPECT_TRUE(module.handles("on"));
    EXPECT_TRUE(module.handles("write"));
    EXPECT_FALSE(module.handles("unknown"));
    EXPECT_FALSE(module.handles("constant"));
}

/// @brief it should pair each channel with the time of its own clock when two clocks
/// share an alignment.
TEST(OnTest, PairsEachChannelWithTheTimeOfItsClock) {
    ir::IR ir;
    for (const auto &[key, ch]: std::vector<std::pair<std::string, uint32_t>>{
             {"a", 10},
             {"b", 20},
         }) {
        types::Param output_param;
        output_param.name = ir::default_output_param;
        output_param.type.kind = types::Kind::F32;
        types::Param channel_config;
        channel_config.name = "channel";
        channel_config.type.kind = types::Kind::U32;
        channel_config.value = ch;
        ir::Node ir_node;
        ir_node.key = key;
        ir_node.type = "on";
        ir_node.outputs.push_back(output_param);
        ir_node.inputs.push_back(channel_config);
        ir.nodes.push_back(ir_node);
    }
    runtime::state::Config cfg{
        .ir = ir,
        .channels = {{10, ::x::telem::FLOAT32_T, 11}, {20, ::x::telem::FLOAT32_T, 21}}
    };
    const auto s = ASSERT_NIL_P(
        runtime::state::State::open(cfg, runtime::errors::noop_handler)
    );
    channels::Module module(nullptr, nullptr);
    ::x::telem::Frame frame(4);
    frame.emplace(10, clocked(::x::telem::Series(1.0f), 11));
    frame.emplace(11, clocked(::x::telem::Series(static_cast<int64_t>(100)), 11));
    frame.emplace(20, clocked(::x::telem::Series(2.0f), 21));
    frame.emplace(21, clocked(::x::telem::Series(static_cast<int64_t>(500)), 21));
    s->ingest(frame);
    bool changed = false;
    auto ctx = make_context(&changed);
    for (const auto &[key, time]: std::vector<std::pair<std::string, int64_t>>{
             {"a", 100},
             {"b", 500},
         }) {
        auto node = ASSERT_NIL_P(module.create(
            runtime::node::Config(
                ir,
                ir.nodes[key == "a" ? 0 : 1],
                ASSERT_NIL_P(s->node(key))
            )
        ));
        ASSERT_NIL(node->next(ctx));
        auto checker = ASSERT_NIL_P(s->node(key));
        EXPECT_EQ(checker.output_time(0)->at<int64_t>(0), time);
    }
}

TEST(OnTest, NextReadsChannelData) {
    types::Param output_param;
    output_param.name = ir::default_output_param;
    output_param.type.kind = types::Kind::F32;

    ir::Node ir_node;
    ir_node.key = "source";
    ir_node.type = "on";
    ir_node.outputs.push_back(output_param);

    types::Param channel_config;
    channel_config.name = "channel";
    channel_config.type.kind = types::Kind::U32;
    channel_config.value = static_cast<uint32_t>(10);
    ir_node.inputs.push_back(channel_config);

    ir::IR ir;
    ir.nodes.push_back(ir_node);

    runtime::state::Config cfg{.ir = ir, .channels = {{10, ::x::telem::FLOAT32_T, 11}}};
    const auto s = ASSERT_NIL_P(
        runtime::state::State::open(cfg, runtime::errors::noop_handler)
    );

    channels::Module module(nullptr, nullptr);
    auto state_node = ASSERT_NIL_P(s->node("source"));
    auto node = ASSERT_NIL_P(
        module.create(runtime::node::Config(ir, ir_node, std::move(state_node)))
    );

    ::x::telem::Frame frame(2);
    auto data = ::x::telem::Series(std::vector<float>{1.5f, 2.5f, 3.5f});
    auto time = ::x::telem::Series(std::vector<int64_t>{100, 101, 102});
    frame.emplace(10, clocked(std::move(data), 11));
    frame.emplace(11, clocked(std::move(time), 11));
    s->ingest(frame);

    bool changed = false;
    auto ctx = make_context(&changed);
    ASSERT_NIL(node->next(ctx));

    EXPECT_TRUE(changed);
    auto checker = ASSERT_NIL_P(s->node("source"));
    const auto &output = checker.output(0);
    EXPECT_EQ(output->size(), 3);
    EXPECT_FLOAT_EQ(output->at<float>(0), 1.5f);
    EXPECT_FLOAT_EQ(output->at<float>(1), 2.5f);
    EXPECT_FLOAT_EQ(output->at<float>(2), 3.5f);

    const auto &output_time = checker.output_time(0);
    EXPECT_EQ(output_time->size(), 3);
    EXPECT_EQ(output_time->at<int64_t>(0), 100);
    EXPECT_EQ(output_time->at<int64_t>(1), 101);
    EXPECT_EQ(output_time->at<int64_t>(2), 102);
}

TEST(OnTest, TrimmedBatchKeepsItsTimeRange) {
    types::Param output_param;
    output_param.name = ir::default_output_param;
    output_param.type.kind = types::Kind::F32;

    ir::Node ir_node;
    ir_node.key = "source";
    ir_node.type = "on";
    ir_node.outputs.push_back(output_param);

    types::Param channel_config;
    channel_config.name = "channel";
    channel_config.type.kind = types::Kind::U32;
    channel_config.value = static_cast<uint32_t>(10);
    ir_node.inputs.push_back(channel_config);

    ir::IR ir;
    ir.nodes.push_back(ir_node);

    runtime::state::Config cfg{.ir = ir, .channels = {{10, ::x::telem::FLOAT32_T, 11}}};
    const auto s = ASSERT_NIL_P(
        runtime::state::State::open(cfg, runtime::errors::noop_handler)
    );

    channels::Module module(nullptr, nullptr);
    auto state_node = ASSERT_NIL_P(s->node("source"));
    auto node = ASSERT_NIL_P(
        module.create(runtime::node::Config(ir, ir_node, std::move(state_node)))
    );

    auto ctx = make_context();
    ctx.cycle.now = ::x::telem::TimeStamp(101);
    node->reset(ctx);

    const ::x::telem::TimeRange range(100, 103);
    ::x::telem::Frame frame(2);
    auto data = ::x::telem::Series(std::vector<float>{1.5f, 2.5f, 3.5f});
    data.time_range = range;
    auto time = ::x::telem::Series(std::vector<int64_t>{100, 101, 102});
    time.time_range = range;
    frame.emplace(10, clocked(std::move(data), 11));
    frame.emplace(11, clocked(std::move(time), 11));
    s->ingest(frame);

    ASSERT_NIL(node->next(ctx));
    auto checker = ASSERT_NIL_P(s->node("source"));
    const auto &output = checker.output(0);
    ASSERT_EQ(output->size(), 2);
    EXPECT_FLOAT_EQ(output->at<float>(0), 2.5f);
    EXPECT_EQ(output->time_range, range);
    EXPECT_EQ(checker.output_time(0)->time_range, range);
}

TEST(OnTest, SkipsABatchTakenEntirelyBeforeEntry) {
    types::Param output_param;
    output_param.name = ir::default_output_param;
    output_param.type.kind = types::Kind::F32;

    ir::Node ir_node;
    ir_node.key = "source";
    ir_node.type = "on";
    ir_node.outputs.push_back(output_param);

    types::Param channel_config;
    channel_config.name = "channel";
    channel_config.type.kind = types::Kind::U32;
    channel_config.value = static_cast<uint32_t>(10);
    ir_node.inputs.push_back(channel_config);

    ir::IR ir;
    ir.nodes.push_back(ir_node);

    runtime::state::Config cfg{.ir = ir, .channels = {{10, ::x::telem::FLOAT32_T, 11}}};
    const auto s = ASSERT_NIL_P(
        runtime::state::State::open(cfg, runtime::errors::noop_handler)
    );

    channels::Module module(nullptr, nullptr);
    auto state_node = ASSERT_NIL_P(s->node("source"));
    auto node = ASSERT_NIL_P(
        module.create(runtime::node::Config(ir, ir_node, std::move(state_node)))
    );

    bool changed = false;
    auto ctx = make_context(&changed);
    ctx.cycle.now = ::x::telem::TimeStamp(200);
    node->reset(ctx);

    ::x::telem::Frame frame1(2);
    auto d1 = ::x::telem::Series(std::vector<float>{1.5f, 2.5f});
    d1.alignment = ::x::telem::Alignment(0);
    auto t1 = ::x::telem::Series(std::vector<int64_t>{100, 101});
    t1.alignment = ::x::telem::Alignment(0);
    frame1.emplace(10, clocked(std::move(d1), 11));
    frame1.emplace(11, clocked(std::move(t1), 11));
    s->ingest(frame1);

    ::x::telem::Frame frame2(2);
    auto d2 = ::x::telem::Series(3.5f);
    d2.alignment = ::x::telem::Alignment(2);
    auto t2 = ::x::telem::Series(static_cast<int64_t>(201));
    t2.alignment = ::x::telem::Alignment(2);
    frame2.emplace(10, clocked(std::move(d2), 11));
    frame2.emplace(11, clocked(std::move(t2), 11));
    s->ingest(frame2);

    ASSERT_NIL(node->next(ctx));
    EXPECT_TRUE(changed);
    auto checker = ASSERT_NIL_P(s->node("source"));
    const auto &output = checker.output(0);
    ASSERT_EQ(output->size(), 1);
    EXPECT_FLOAT_EQ(output->at<float>(0), 3.5f);
    EXPECT_EQ(output->alignment, ::x::telem::Alignment(2));
}

TEST(OnTest, TrimsAStringBatchAtEntry) {
    types::Param output_param;
    output_param.name = ir::default_output_param;
    output_param.type.kind = types::Kind::String;

    ir::Node ir_node;
    ir_node.key = "source";
    ir_node.type = "on";
    ir_node.outputs.push_back(output_param);

    types::Param channel_config;
    channel_config.name = "channel";
    channel_config.type.kind = types::Kind::U32;
    channel_config.value = static_cast<uint32_t>(12);
    ir_node.inputs.push_back(channel_config);

    ir::IR ir;
    ir.nodes.push_back(ir_node);

    runtime::state::Config cfg{.ir = ir, .channels = {{12, ::x::telem::STRING_T, 13}}};
    const auto s = ASSERT_NIL_P(
        runtime::state::State::open(cfg, runtime::errors::noop_handler)
    );

    channels::Module module(nullptr, nullptr);
    auto state_node = ASSERT_NIL_P(s->node("source"));
    auto node = ASSERT_NIL_P(
        module.create(runtime::node::Config(ir, ir_node, std::move(state_node)))
    );

    auto ctx = make_context();
    ctx.cycle.now = ::x::telem::TimeStamp(101);
    node->reset(ctx);

    ::x::telem::Frame frame(2);
    frame.emplace(
        12,
        clocked(::x::telem::Series(std::vector<std::string>{"a", "b", "c"}), 13)
    );
    frame.emplace(
        13,
        clocked(::x::telem::Series(std::vector<int64_t>{100, 101, 102}), 13)
    );
    s->ingest(frame);

    ASSERT_NIL(node->next(ctx));
    auto checker = ASSERT_NIL_P(s->node("source"));
    const auto &output = checker.output(0);
    ASSERT_EQ(output->size(), 2);
    EXPECT_EQ(output->at<std::string>(0), "b");
    EXPECT_EQ(output->at<std::string>(1), "c");
    EXPECT_EQ(checker.output_time(0)->at<int64_t>(0), 101);
}

TEST(OnTest, NextHandlesChannelWithoutIndex) {
    types::Param output_param;
    output_param.name = ir::default_output_param;
    output_param.type.kind = types::Kind::I32;

    ir::Node ir_node;
    ir_node.key = "source";
    ir_node.type = "on";
    ir_node.outputs.push_back(output_param);

    types::Param channel_config;
    channel_config.name = "channel";
    channel_config.type.kind = types::Kind::U32;
    channel_config.value = static_cast<uint32_t>(20);
    ir_node.inputs.push_back(channel_config);

    ir::IR ir;
    ir.nodes.push_back(ir_node);

    runtime::state::Config cfg{.ir = ir, .channels = {{20, ::x::telem::INT32_T, 0}}};
    const auto s = ASSERT_NIL_P(
        runtime::state::State::open(cfg, runtime::errors::noop_handler)
    );

    channels::Module module(nullptr, nullptr);
    auto state_node = ASSERT_NIL_P(s->node("source"));
    auto node = ASSERT_NIL_P(
        module.create(runtime::node::Config(ir, ir_node, std::move(state_node)))
    );

    ::x::telem::Frame frame(1);
    auto data = ::x::telem::Series(std::vector<int32_t>{100, 200});
    frame.emplace(20, std::move(data));
    s->ingest(frame);

    bool changed = false;
    auto ctx = make_context(&changed);
    ASSERT_NIL(node->next(ctx));

    EXPECT_TRUE(changed);
    auto checker = ASSERT_NIL_P(s->node("source"));
    const auto &output = checker.output(0);
    EXPECT_EQ(output->size(), 2);
    EXPECT_EQ(output->at<int32_t>(0), 100);
    EXPECT_EQ(output->at<int32_t>(1), 200);

    const auto &output_time = checker.output_time(0);
    EXPECT_EQ(output_time->data_type(), ::x::telem::TIMESTAMP_T);
    EXPECT_EQ(output_time->size(), 2);
}

TEST(OnTest, NextReturnsEarlyOnEmptyChannel) {
    types::Param output_param;
    output_param.name = ir::default_output_param;
    output_param.type.kind = types::Kind::F32;

    ir::Node ir_node;
    ir_node.key = "source";
    ir_node.type = "on";
    ir_node.outputs.push_back(output_param);

    types::Param channel_config;
    channel_config.name = "channel";
    channel_config.type.kind = types::Kind::U32;
    channel_config.value = static_cast<uint32_t>(999);
    ir_node.inputs.push_back(channel_config);

    ir::IR ir;
    ir.nodes.push_back(ir_node);

    runtime::state::Config cfg{.ir = ir, .channels = {{999, ::x::telem::FLOAT32_T, 0}}};
    const auto s = ASSERT_NIL_P(
        runtime::state::State::open(cfg, runtime::errors::noop_handler)
    );

    channels::Module module(nullptr, nullptr);
    auto state_node = ASSERT_NIL_P(s->node("source"));
    auto node = ASSERT_NIL_P(
        module.create(runtime::node::Config(ir, ir_node, std::move(state_node)))
    );

    bool changed = false;
    auto ctx = make_context(&changed);
    ASSERT_NIL(node->next(ctx));

    EXPECT_FALSE(changed);
}

TEST(OnTest, NextHandlesMultipleSeries) {
    types::Param output_param;
    output_param.name = ir::default_output_param;
    output_param.type.kind = types::Kind::F32;

    ir::Node ir_node;
    ir_node.key = "source";
    ir_node.type = "on";
    ir_node.outputs.push_back(output_param);

    types::Param channel_config;
    channel_config.name = "channel";
    channel_config.type.kind = types::Kind::U32;
    channel_config.value = static_cast<uint32_t>(10);
    ir_node.inputs.push_back(channel_config);

    ir::IR ir;
    ir.nodes.push_back(ir_node);

    runtime::state::Config cfg{.ir = ir, .channels = {{10, ::x::telem::FLOAT32_T, 11}}};
    const auto s = ASSERT_NIL_P(
        runtime::state::State::open(cfg, runtime::errors::noop_handler)
    );

    channels::Module module(nullptr, nullptr);
    auto state_node = ASSERT_NIL_P(s->node("source"));
    auto node = ASSERT_NIL_P(
        module.create(runtime::node::Config(ir, ir_node, std::move(state_node)))
    );

    ::x::telem::Frame frame1(2);
    auto d1 = ::x::telem::Series(1.0f);
    d1.alignment = ::x::telem::Alignment(0);
    auto t1 = ::x::telem::Series(static_cast<int64_t>(10));
    t1.alignment = ::x::telem::Alignment(0);
    frame1.emplace(10, clocked(std::move(d1), 11));
    frame1.emplace(11, clocked(std::move(t1), 11));
    s->ingest(frame1);

    ::x::telem::Frame frame2(2);
    auto d2 = ::x::telem::Series(2.0f);
    d2.alignment = ::x::telem::Alignment(1);
    auto t2 = ::x::telem::Series(static_cast<int64_t>(20));
    t2.alignment = ::x::telem::Alignment(1);
    frame2.emplace(10, clocked(std::move(d2), 11));
    frame2.emplace(11, clocked(std::move(t2), 11));
    s->ingest(frame2);

    int call_count = 0;
    auto ctx = runtime::node::Context{
        .cycle = {.elapsed = ::x::telem::SECOND},
        .mark_changed = [&call_count](size_t) { call_count++; },
        .report_error = [](const x::errors::Error &) {},
        .reserve_stamps = runtime::testutil::reserve_stamps(),
    };

    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(call_count, 1);
    auto checker1 = ASSERT_NIL_P(s->node("source"));
    EXPECT_FLOAT_EQ(checker1.output(0)->at<float>(0), 1.0f);

    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(call_count, 2);
    auto checker2 = ASSERT_NIL_P(s->node("source"));
    EXPECT_FLOAT_EQ(checker2.output(0)->at<float>(0), 2.0f);
}

TEST(OnTest, NextSkipsOnIndexCountMismatch) {
    types::Param output_param;
    output_param.name = ir::default_output_param;
    output_param.type.kind = types::Kind::F32;

    ir::Node ir_node;
    ir_node.key = "source";
    ir_node.type = "on";
    ir_node.outputs.push_back(output_param);

    types::Param channel_config;
    channel_config.name = "channel";
    channel_config.type.kind = types::Kind::U32;
    channel_config.value = static_cast<uint32_t>(10);
    ir_node.inputs.push_back(channel_config);

    ir::IR ir;
    ir.nodes.push_back(ir_node);

    runtime::state::Config cfg{.ir = ir, .channels = {{10, ::x::telem::FLOAT32_T, 11}}};
    const auto s = ASSERT_NIL_P(
        runtime::state::State::open(cfg, runtime::errors::noop_handler)
    );

    channels::Module module(nullptr, nullptr);
    auto state_node = ASSERT_NIL_P(s->node("source"));
    auto node = ASSERT_NIL_P(
        module.create(runtime::node::Config(ir, ir_node, std::move(state_node)))
    );

    ::x::telem::Frame frame1(2);
    auto d1 = ::x::telem::Series(1.0f);
    auto t1 = ::x::telem::Series(static_cast<int64_t>(10));
    frame1.emplace(10, clocked(std::move(d1), 11));
    frame1.emplace(11, clocked(std::move(t1), 11));
    s->ingest(frame1);

    ::x::telem::Frame frame2(1);
    auto d2 = ::x::telem::Series(2.0f);
    frame2.emplace(10, clocked(std::move(d2), 11));
    s->ingest(frame2);

    int call_count = 0;
    auto ctx = runtime::node::Context{
        .cycle = {.elapsed = ::x::telem::SECOND},
        .mark_changed = [&call_count](size_t) { call_count++; },
        .report_error = [](const x::errors::Error &) {},
        .reserve_stamps = runtime::testutil::reserve_stamps(),
    };

    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(call_count, 1);
}

TEST(OnTest, NextSkipsOnAlignmentMismatch) {
    types::Param output_param;
    output_param.name = ir::default_output_param;
    output_param.type.kind = types::Kind::F64;

    ir::Node ir_node;
    ir_node.key = "source";
    ir_node.type = "on";
    ir_node.outputs.push_back(output_param);

    types::Param channel_config;
    channel_config.name = "channel";
    channel_config.type.kind = types::Kind::U32;
    channel_config.value = static_cast<uint32_t>(30);
    ir_node.inputs.push_back(channel_config);

    ir::IR ir;
    ir.nodes.push_back(ir_node);

    runtime::state::Config cfg{.ir = ir, .channels = {{30, ::x::telem::FLOAT64_T, 31}}};
    const auto s = ASSERT_NIL_P(
        runtime::state::State::open(cfg, runtime::errors::noop_handler)
    );

    channels::Module module(nullptr, nullptr);
    auto state_node = ASSERT_NIL_P(s->node("source"));
    auto node = ASSERT_NIL_P(
        module.create(runtime::node::Config(ir, ir_node, std::move(state_node)))
    );

    ::x::telem::Frame frame(2);
    auto data = ::x::telem::Series(std::vector<double>{1.0, 2.0});
    data.alignment = ::x::telem::Alignment(100);
    auto time = ::x::telem::Series(std::vector<int64_t>{10, 20});
    time.alignment = ::x::telem::Alignment(200);
    frame.emplace(30, clocked(std::move(data), 31));
    frame.emplace(31, clocked(std::move(time), 31));
    s->ingest(frame);

    int call_count = 0;
    auto ctx = runtime::node::Context{
        .cycle = {.elapsed = ::x::telem::SECOND},
        .mark_changed = [&call_count](size_t) { call_count++; },
        .report_error = [](const x::errors::Error &) {},
        .reserve_stamps = runtime::testutil::reserve_stamps(),
    };

    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(call_count, 0);
}

TEST(OnTest, NextCallsMarkChanged) {
    types::Param output_param;
    output_param.name = ir::default_output_param;
    output_param.type.kind = types::Kind::F32;

    ir::Node ir_node;
    ir_node.key = "source";
    ir_node.type = "on";
    ir_node.outputs.push_back(output_param);

    types::Param channel_config;
    channel_config.name = "channel";
    channel_config.type.kind = types::Kind::U32;
    channel_config.value = static_cast<uint32_t>(10);
    ir_node.inputs.push_back(channel_config);

    ir::IR ir;
    ir.nodes.push_back(ir_node);

    runtime::state::Config cfg{.ir = ir, .channels = {{10, ::x::telem::FLOAT32_T, 11}}};
    const auto s = ASSERT_NIL_P(
        runtime::state::State::open(cfg, runtime::errors::noop_handler)
    );

    channels::Module module(nullptr, nullptr);
    auto state_node = ASSERT_NIL_P(s->node("source"));
    auto node = ASSERT_NIL_P(
        module.create(runtime::node::Config(ir, ir_node, std::move(state_node)))
    );

    ::x::telem::Frame frame(2);
    auto data = ::x::telem::Series(1.0f);
    auto time = ::x::telem::Series(static_cast<int64_t>(10));
    frame.emplace(10, clocked(std::move(data), 11));
    frame.emplace(11, clocked(std::move(time), 11));
    s->ingest(frame);

    std::vector<size_t> marked;
    auto ctx = runtime::node::Context{
        .cycle = {.elapsed = ::x::telem::SECOND},
        .mark_changed = [&](size_t i) { marked.push_back(i); },
        .report_error = [](const x::errors::Error &) {},
        .reserve_stamps = runtime::testutil::reserve_stamps(),
    };

    ASSERT_NIL(node->next(ctx));
    ASSERT_EQ(marked.size(), 1);
    EXPECT_EQ(marked[0], 0);
}

TEST(WriteTest, NextWritesDataWhenInputAvailable) {
    types::Param upstream_output;
    upstream_output.name = ir::default_output_param;
    upstream_output.type.kind = types::Kind::F32;

    ir::Node upstream_node;
    upstream_node.key = "upstream";
    upstream_node.type = "producer";
    upstream_node.outputs.push_back(upstream_output);

    types::Param sink_input;
    sink_input.name = ir::default_input_param;
    sink_input.type.kind = types::Kind::F32;

    types::Param sink_output;
    sink_output.name = ir::default_output_param;
    sink_output.type.kind = types::Kind::U8;

    ir::Node sink_node;
    sink_node.key = "sink";
    sink_node.type = "write";
    sink_node.inputs.push_back(sink_input);
    sink_node.outputs.push_back(sink_output);

    types::Param channel_config;
    channel_config.name = "channel";
    channel_config.type.kind = types::Kind::U32;
    channel_config.value = static_cast<uint32_t>(100);
    sink_node.inputs.push_back(channel_config);

    ir::Edge edge;
    edge.source = ir::Handle("upstream", ir::default_output_param);
    edge.target = ir::Handle("sink", ir::default_input_param);

    ir::IR ir;
    ir.nodes.push_back(upstream_node);
    ir.nodes.push_back(sink_node);
    ir.edges.push_back(edge);

    runtime::state::Config cfg{
        .ir = ir,
        .channels = {{100, ::x::telem::FLOAT32_T, 101}}
    };
    const auto s = ASSERT_NIL_P(
        runtime::state::State::open(cfg, runtime::errors::noop_handler)
    );

    channels::Module module(nullptr, nullptr);
    auto sink_state = ASSERT_NIL_P(s->node("sink"));
    auto sink = ASSERT_NIL_P(
        module.create(runtime::node::Config(ir, sink_node, std::move(sink_state)))
    );

    auto upstream = ASSERT_NIL_P(s->node("upstream"));
    auto input_data = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<float>{7.7f, 8.8f}
    );
    input_data->alignment = ::x::telem::Alignment(42);
    input_data->time_range = ::x::telem::TimeRange(500, 501);
    upstream.output(0) = input_data;
    upstream.output_time(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<int64_t>{500, 501}
    );
    upstream.mark_fresh(0);

    auto sink_checker = ASSERT_NIL_P(s->node("sink"));
    EXPECT_TRUE(sink_checker.refresh_inputs());

    bool changed = false;
    runtime::node::Context ctx{.mark_changed = [&](size_t) { changed = true; }};
    ASSERT_NIL(sink->next(ctx));
    EXPECT_TRUE(changed);

    auto out_checker = ASSERT_NIL_P(s->node("sink"));
    const auto &out_data = out_checker.output(0);
    EXPECT_EQ(out_data->size(), 1);
    EXPECT_EQ(out_data->at<uint8_t>(0), 1);
    EXPECT_EQ(out_data->alignment, ::x::telem::Alignment(42));
    EXPECT_EQ(out_data->time_range.start, 500);

    const auto &out_time = out_checker.output_time(0);
    EXPECT_EQ(out_time->size(), 1);
    EXPECT_GT(out_time->at<int64_t>(0), 0);
    EXPECT_EQ(out_time->alignment, ::x::telem::Alignment(42));

    x::telem::Frame out;
    s->flush_into(out, FLUSH_NOW);
    EXPECT_FALSE(out.empty());
    ASSERT_TRUE(out.contains(100));
    EXPECT_FLOAT_EQ(out.at<float>(100, 0), 7.7f);
    EXPECT_FLOAT_EQ(out.at<float>(100, 1), 8.8f);
    ASSERT_TRUE(out.contains(101));
    EXPECT_EQ(out.at<int64_t>(101, 0), 500);
    EXPECT_EQ(out.at<int64_t>(101, 1), 501);
}

/// @brief a time input that does not match the data length reports an error and
/// skips the write instead of synthesizing an index.
TEST(WriteTest, NextReportsErrorOnTimeLengthMismatch) {
    types::Param upstream_output;
    upstream_output.name = ir::default_output_param;
    upstream_output.type.kind = types::Kind::F32;

    ir::Node upstream_node;
    upstream_node.key = "upstream";
    upstream_node.type = "producer";
    upstream_node.outputs.push_back(upstream_output);

    types::Param sink_input;
    sink_input.name = ir::default_input_param;
    sink_input.type.kind = types::Kind::F32;

    types::Param sink_output;
    sink_output.name = ir::default_output_param;
    sink_output.type.kind = types::Kind::U8;

    ir::Node sink_node;
    sink_node.key = "sink";
    sink_node.type = "write";
    sink_node.inputs.push_back(sink_input);
    sink_node.outputs.push_back(sink_output);

    types::Param channel_config;
    channel_config.name = "channel";
    channel_config.type.kind = types::Kind::U32;
    channel_config.value = static_cast<uint32_t>(100);
    sink_node.inputs.push_back(channel_config);

    ir::Edge edge;
    edge.source = ir::Handle("upstream", ir::default_output_param);
    edge.target = ir::Handle("sink", ir::default_input_param);

    ir::IR ir;
    ir.nodes.push_back(upstream_node);
    ir.nodes.push_back(sink_node);
    ir.edges.push_back(edge);

    runtime::state::Config cfg{
        .ir = ir,
        .channels = {{100, ::x::telem::FLOAT32_T, 101}}
    };
    const auto s = ASSERT_NIL_P(
        runtime::state::State::open(cfg, runtime::errors::noop_handler)
    );

    channels::Module module(nullptr, nullptr);
    auto sink_state = ASSERT_NIL_P(s->node("sink"));
    auto sink = ASSERT_NIL_P(
        module.create(runtime::node::Config(ir, sink_node, std::move(sink_state)))
    );

    auto upstream = ASSERT_NIL_P(s->node("upstream"));
    upstream.output(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<float>{1.0f, 2.0f}
    );
    upstream.output_time(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<int64_t>{500}
    );
    upstream.mark_fresh(0);

    bool changed = false;
    x::errors::Error captured;
    runtime::node::Context ctx{
        .cycle = {.elapsed = ::x::telem::SECOND},
        .mark_changed = [&](size_t) { changed = true; },
        .report_error = [&](const x::errors::Error &e) { captured = e; },
    };
    ASSERT_NIL(sink->next(ctx));

    EXPECT_TRUE(captured.matches(x::errors::INTERNAL));
    EXPECT_EQ(
        captured.data(),
        "write to channel 100: sample count 2 does not match timestamp count 1"
    );
    EXPECT_FALSE(changed);

    x::telem::Frame out;
    s->flush_into(out, FLUSH_NOW);
    EXPECT_TRUE(out.empty());
}

/// @brief reset() keeps a consumed edge-fed input on stage re-entry.
TEST(WriteTest, ResetKeepsConsumedEdgeFedInput) {
    types::Param upstream_output;
    upstream_output.name = ir::default_output_param;
    upstream_output.type.kind = types::Kind::F32;

    ir::Node upstream_node;
    upstream_node.key = "upstream";
    upstream_node.type = "producer";
    upstream_node.outputs.push_back(upstream_output);

    types::Param sink_input;
    sink_input.name = ir::default_input_param;
    sink_input.type.kind = types::Kind::F32;

    types::Param sink_output;
    sink_output.name = ir::default_output_param;
    sink_output.type.kind = types::Kind::U8;

    ir::Node sink_node;
    sink_node.key = "sink";
    sink_node.type = "write";
    sink_node.inputs.push_back(sink_input);
    sink_node.outputs.push_back(sink_output);

    types::Param channel_config;
    channel_config.name = "channel";
    // Production IR types a channel param as Chan, which the state treats as a
    // reference: it carries no data and never gates or re-arms.
    channel_config.type.kind = types::Kind::Chan;
    channel_config.value = static_cast<uint32_t>(100);
    sink_node.inputs.push_back(channel_config);

    ir::Edge edge;
    edge.source = ir::Handle("upstream", ir::default_output_param);
    edge.target = ir::Handle("sink", ir::default_input_param);

    ir::IR ir;
    ir.nodes.push_back(upstream_node);
    ir.nodes.push_back(sink_node);
    ir.edges.push_back(edge);

    runtime::state::Config cfg{
        .ir = ir,
        .channels = {{100, ::x::telem::FLOAT32_T, 101}}
    };
    const auto s = ASSERT_NIL_P(
        runtime::state::State::open(cfg, runtime::errors::noop_handler)
    );

    channels::Module module(nullptr, nullptr);
    auto sink_state = ASSERT_NIL_P(s->node("sink"));
    auto sink = ASSERT_NIL_P(
        module.create(runtime::node::Config(ir, sink_node, std::move(sink_state)))
    );

    auto upstream = ASSERT_NIL_P(s->node("upstream"));
    upstream.output(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<float>{7.7f, 8.8f}
    );
    upstream.output_time(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<int64_t>{500, 501}
    );
    upstream.mark_fresh(0);

    int changes = 0;
    runtime::node::Context ctx{.mark_changed = [&](size_t) { changes++; }};

    ASSERT_NIL(sink->next(ctx));
    EXPECT_EQ(changes, 1);

    // Same upstream data already consumed: no re-run.
    changes = 0;
    ASSERT_NIL(sink->next(ctx));
    EXPECT_EQ(changes, 0);

    // Stage re-entry keeps the consumed input, so the sink does not rewrite it.
    sink->reset(ctx);
    changes = 0;
    ASSERT_NIL(sink->next(ctx));
    EXPECT_EQ(changes, 0);

    // A new upstream value runs it again.
    upstream.output(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<float>{9.9f}
    );
    upstream.output_time(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<int64_t>{502}
    );
    upstream.mark_fresh(0);
    ASSERT_NIL(sink->next(ctx));
    EXPECT_EQ(changes, 1);
}

TEST(WriteTest, NextRespectsRefreshInputsGuard) {
    types::Param upstream_output;
    upstream_output.name = ir::default_output_param;
    upstream_output.type.kind = types::Kind::F32;

    ir::Node upstream_node;
    upstream_node.key = "upstream";
    upstream_node.type = "producer";
    upstream_node.outputs.push_back(upstream_output);

    types::Param sink_input;
    sink_input.name = ir::default_input_param;
    sink_input.type.kind = types::Kind::F32;

    types::Param sink_output;
    sink_output.name = ir::default_output_param;
    sink_output.type.kind = types::Kind::U8;

    ir::Node sink_node;
    sink_node.key = "sink";
    sink_node.type = "write";
    sink_node.inputs.push_back(sink_input);
    sink_node.outputs.push_back(sink_output);

    types::Param channel_config;
    channel_config.name = "channel";
    channel_config.type.kind = types::Kind::U32;
    channel_config.value = static_cast<uint32_t>(100);
    sink_node.inputs.push_back(channel_config);

    ir::Edge edge;
    edge.source = ir::Handle("upstream", ir::default_output_param);
    edge.target = ir::Handle("sink", ir::default_input_param);

    ir::IR ir;
    ir.nodes.push_back(upstream_node);
    ir.nodes.push_back(sink_node);
    ir.edges.push_back(edge);

    runtime::state::Config cfg{
        .ir = ir,
        .channels = {{100, ::x::telem::FLOAT32_T, 101}}
    };
    const auto s = ASSERT_NIL_P(
        runtime::state::State::open(cfg, runtime::errors::noop_handler)
    );

    channels::Module module(nullptr, nullptr);
    auto sink_state = ASSERT_NIL_P(s->node("sink"));
    auto sink = ASSERT_NIL_P(
        module.create(runtime::node::Config(ir, sink_node, std::move(sink_state)))
    );

    auto ctx = make_context();
    ASSERT_NIL(sink->next(ctx));

    x::telem::Frame out;
    s->flush_into(out, FLUSH_NOW);
    EXPECT_TRUE(out.empty());
}

TEST(WriteTest, NextSkipsEmptyInput) {
    types::Param upstream_output;
    upstream_output.name = ir::default_output_param;
    upstream_output.type.kind = types::Kind::F32;

    ir::Node upstream_node;
    upstream_node.key = "upstream";
    upstream_node.type = "producer";
    upstream_node.outputs.push_back(upstream_output);

    types::Param sink_input;
    sink_input.name = ir::default_input_param;
    sink_input.type.kind = types::Kind::F32;

    types::Param sink_output;
    sink_output.name = ir::default_output_param;
    sink_output.type.kind = types::Kind::U8;

    ir::Node sink_node;
    sink_node.key = "sink";
    sink_node.type = "write";
    sink_node.inputs.push_back(sink_input);
    sink_node.outputs.push_back(sink_output);

    types::Param channel_config;
    channel_config.name = "channel";
    channel_config.type.kind = types::Kind::U32;
    channel_config.value = static_cast<uint32_t>(100);
    sink_node.inputs.push_back(channel_config);

    ir::Edge edge;
    edge.source = ir::Handle("upstream", ir::default_output_param);
    edge.target = ir::Handle("sink", ir::default_input_param);

    ir::IR ir;
    ir.nodes.push_back(upstream_node);
    ir.nodes.push_back(sink_node);
    ir.edges.push_back(edge);

    runtime::state::Config cfg{
        .ir = ir,
        .channels = {{100, ::x::telem::FLOAT32_T, 101}}
    };
    const auto s = ASSERT_NIL_P(
        runtime::state::State::open(cfg, runtime::errors::noop_handler)
    );

    channels::Module module(nullptr, nullptr);
    auto sink_state = ASSERT_NIL_P(s->node("sink"));
    auto sink = ASSERT_NIL_P(
        module.create(runtime::node::Config(ir, sink_node, std::move(sink_state)))
    );

    auto upstream = ASSERT_NIL_P(s->node("upstream"));
    upstream.output(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<float>{}
    );
    upstream.output_time(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<int64_t>{}
    );
    upstream.mark_fresh(0);

    auto sink_checker = ASSERT_NIL_P(s->node("sink"));
    EXPECT_FALSE(sink_checker.refresh_inputs());

    auto ctx = make_context();
    ASSERT_NIL(sink->next(ctx));

    x::telem::Frame out;
    s->flush_into(out, FLUSH_NOW);
    EXPECT_TRUE(out.empty());
}

TEST(WriteTest, NextHandlesSequentialWrites) {
    types::Param upstream_output;
    upstream_output.name = ir::default_output_param;
    upstream_output.type.kind = types::Kind::F32;

    ir::Node upstream_node;
    upstream_node.key = "upstream";
    upstream_node.type = "producer";
    upstream_node.outputs.push_back(upstream_output);

    types::Param sink_input;
    sink_input.name = ir::default_input_param;
    sink_input.type.kind = types::Kind::F32;

    types::Param sink_output;
    sink_output.name = ir::default_output_param;
    sink_output.type.kind = types::Kind::U8;

    ir::Node sink_node;
    sink_node.key = "sink";
    sink_node.type = "write";
    sink_node.inputs.push_back(sink_input);
    sink_node.outputs.push_back(sink_output);

    types::Param channel_config;
    channel_config.name = "channel";
    channel_config.type.kind = types::Kind::U32;
    channel_config.value = static_cast<uint32_t>(100);
    sink_node.inputs.push_back(channel_config);

    ir::Edge edge;
    edge.source = ir::Handle("upstream", ir::default_output_param);
    edge.target = ir::Handle("sink", ir::default_input_param);

    ir::IR ir;
    ir.nodes.push_back(upstream_node);
    ir.nodes.push_back(sink_node);
    ir.edges.push_back(edge);

    runtime::state::Config cfg{
        .ir = ir,
        .channels = {{100, ::x::telem::FLOAT32_T, 101}}
    };
    const auto s = ASSERT_NIL_P(
        runtime::state::State::open(cfg, runtime::errors::noop_handler)
    );

    channels::Module module(nullptr, nullptr);
    auto sink_state = ASSERT_NIL_P(s->node("sink"));
    auto sink = ASSERT_NIL_P(
        module.create(runtime::node::Config(ir, sink_node, std::move(sink_state)))
    );

    auto ctx = make_context();

    auto upstream1 = ASSERT_NIL_P(s->node("upstream"));
    upstream1.output(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<float>{1.0f}
    );
    upstream1.output_time(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<int64_t>{10}
    );
    upstream1.mark_fresh(0);

    auto sink_checker1 = ASSERT_NIL_P(s->node("sink"));
    EXPECT_TRUE(sink_checker1.refresh_inputs());
    ASSERT_NIL(sink->next(ctx));

    x::telem::Frame out1;
    s->flush_into(out1, FLUSH_NOW);
    EXPECT_FALSE(out1.empty());
    ASSERT_TRUE(out1.contains(100));
    EXPECT_FLOAT_EQ(out1.at<float>(100, 0), 1.0f);

    auto upstream2 = ASSERT_NIL_P(s->node("upstream"));
    upstream2.output(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<float>{2.0f}
    );
    upstream2.output_time(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<int64_t>{20}
    );
    upstream2.mark_fresh(0);

    auto sink_checker2 = ASSERT_NIL_P(s->node("sink"));
    EXPECT_TRUE(sink_checker2.refresh_inputs());
    ASSERT_NIL(sink->next(ctx));

    x::telem::Frame out2;
    s->flush_into(out2, FLUSH_NOW);
    EXPECT_FALSE(out2.empty());
    ASSERT_TRUE(out2.contains(100));
    EXPECT_FLOAT_EQ(out2.at<float>(100, 0), 2.0f);
}

TEST(IntegrationTest, SourceToSinkFlow) {
    types::Param read_output;
    read_output.name = ir::default_output_param;
    read_output.type.kind = types::Kind::I32;

    ir::Node read_node;
    read_node.key = "read";
    read_node.type = "on";
    read_node.outputs.push_back(read_output);

    types::Param read_channel;
    read_channel.name = "channel";
    read_channel.type.kind = types::Kind::U32;
    read_channel.value = static_cast<uint32_t>(1);
    read_node.inputs.push_back(read_channel);

    types::Param write_input;
    write_input.name = ir::default_input_param;
    write_input.type.kind = types::Kind::I32;

    types::Param write_output;
    write_output.name = ir::default_output_param;
    write_output.type.kind = types::Kind::U8;

    ir::Node write_node;
    write_node.key = "write";
    write_node.type = "write";
    write_node.inputs.push_back(write_input);
    write_node.outputs.push_back(write_output);

    types::Param write_channel;
    write_channel.name = "channel";
    write_channel.type.kind = types::Kind::U32;
    write_channel.value = static_cast<uint32_t>(3);
    write_node.inputs.push_back(write_channel);

    ir::Edge edge;
    edge.source = ir::Handle("read", ir::default_output_param);
    edge.target = ir::Handle("write", ir::default_input_param);

    ir::IR ir;
    ir.nodes.push_back(read_node);
    ir.nodes.push_back(write_node);
    ir.edges.push_back(edge);

    runtime::state::Config cfg{
        .ir = ir,
        .channels = {{1, ::x::telem::INT32_T, 2}, {3, ::x::telem::INT32_T, 4}}
    };
    const auto s = ASSERT_NIL_P(
        runtime::state::State::open(cfg, runtime::errors::noop_handler)
    );

    channels::Module module(nullptr, nullptr);

    auto read_state = ASSERT_NIL_P(s->node("read"));
    auto source = ASSERT_NIL_P(
        module.create(runtime::node::Config(ir, read_node, std::move(read_state)))
    );

    auto write_state = ASSERT_NIL_P(s->node("write"));
    auto sink = ASSERT_NIL_P(
        module.create(runtime::node::Config(ir, write_node, std::move(write_state)))
    );

    ::x::telem::Frame ingest_frame(2);
    auto data = ::x::telem::Series(std::vector<int32_t>{42, 99});
    auto time = ::x::telem::Series(std::vector<int64_t>{10, 20});
    ingest_frame.emplace(1, clocked(std::move(data), 2));
    ingest_frame.emplace(2, clocked(std::move(time), 2));
    s->ingest(ingest_frame);

    auto ctx = make_context();
    ASSERT_NIL(source->next(ctx));

    auto write_checker = ASSERT_NIL_P(s->node("write"));
    EXPECT_TRUE(write_checker.refresh_inputs());

    ASSERT_NIL(sink->next(ctx));

    x::telem::Frame out;
    s->flush_into(out, FLUSH_NOW);
    EXPECT_FALSE(out.empty());
    ASSERT_TRUE(out.contains(3));
    EXPECT_EQ(out.at<int32_t>(3, 0), 42);
    EXPECT_EQ(out.at<int32_t>(3, 1), 99);
}

TEST(ChannelStateTest, WriteValue_AccumulatesSameChannelIntoSingleSeries) {
    State channel_state(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 2}}
    );

    auto data1 = ::x::mem::make_local_shared<::x::telem::Series>(1.0f);
    auto time1 = ::x::mem::make_local_shared<::x::telem::Series>(
        ::x::telem::TimeStamp(1 * ::x::telem::SECOND)
    );
    channel_state.write_value(1, data1, time1);

    auto data2 = ::x::mem::make_local_shared<::x::telem::Series>(2.0f);
    auto time2 = ::x::mem::make_local_shared<::x::telem::Series>(
        ::x::telem::TimeStamp(2 * ::x::telem::SECOND)
    );
    channel_state.write_value(1, data2, time2);

    x::telem::Frame out;
    channel_state.flush_into(out, FLUSH_NOW);

    ASSERT_TRUE(out.contains(1));
    EXPECT_EQ(out.at<float>(1, 0), 1.0f);
    EXPECT_EQ(out.at<float>(1, 1), 2.0f);

    ASSERT_TRUE(out.contains(2));
}

TEST(ChannelStateTest, WriteChannelTyped_IndexedWritesTimestamp) {
    State channel_state(
        std::vector<Digest>{{.key = 5, .data_type = ::x::telem::INT32_T, .index = 6}}
    );

    channel_state.write_channel_i32(5, 10);
    channel_state.write_channel_i32(5, 20);

    x::telem::Frame out;
    channel_state.flush_into(out, FLUSH_NOW);

    ASSERT_TRUE(out.contains(5));
    EXPECT_EQ(out.at<int32_t>(5, 0), 10);
    EXPECT_EQ(out.at<int32_t>(5, 1), 20);

    ASSERT_TRUE(out.contains(6));
}

TEST(ChannelStateTest, WriteChannelTyped_NoIndexWritesOnlyData) {
    State channel_state(
        std::vector<Digest>{{.key = 7, .data_type = ::x::telem::FLOAT64_T, .index = 0}}
    );

    channel_state.write_channel_f64(7, 1.5);
    channel_state.write_channel_f64(7, 2.5);

    x::telem::Frame out;
    channel_state.flush_into(out, FLUSH_NOW);
    ASSERT_EQ(out.size(), 1);
    ASSERT_TRUE(out.contains(7));
    EXPECT_DOUBLE_EQ(out.at<double>(7, 0), 1.5);
    EXPECT_DOUBLE_EQ(out.at<double>(7, 1), 2.5);
}

TEST(ChannelStateTest, WriteValue_MultipleWritesSameKeyPreservedInFlush) {
    State channel_state;

    auto data1 = ::x::mem::make_local_shared<::x::telem::Series>(1.0f);
    auto time1 = ::x::mem::make_local_shared<::x::telem::Series>(
        ::x::telem::TimeStamp(::x::telem::MICROSECOND)
    );
    auto data2 = ::x::mem::make_local_shared<::x::telem::Series>(2.0f);
    auto time2 = ::x::mem::make_local_shared<::x::telem::Series>(
        ::x::telem::TimeStamp(::x::telem::MICROSECOND * 2)
    );
    channel_state.write_value(10, data1, time1);
    channel_state.write_value(10, data2, time2);

    x::telem::Frame out;
    channel_state.flush_into(out, FLUSH_NOW);
    ASSERT_EQ(out.size(), 1);
    ASSERT_TRUE(out.contains(10));
    EXPECT_EQ(out.at<float>(10, 0), 1.0f);
    EXPECT_EQ(out.at<float>(10, 1), 2.0f);
}

/// @brief it should give each flushed write the alignment of its first sample, also
/// after an earlier flush.
TEST(ChannelStateTest, WriteValue_KeepsAlignmentAfterFlush) {
    State channel_state;
    for (const uint64_t alignment: {3, 4}) {
        auto data = ::x::mem::make_local_shared<::x::telem::Series>(1.0f);
        data->alignment = ::x::telem::Alignment(alignment);
        auto time = ::x::mem::make_local_shared<::x::telem::Series>(
            ::x::telem::TimeStamp(static_cast<int64_t>(alignment))
        );
        channel_state.write_value(10, data, time);
        x::telem::Frame out;
        channel_state.flush_into(out, FLUSH_NOW);
        ASSERT_EQ(out.series->at(0).alignment, ::x::telem::Alignment(alignment));
    }
}

TEST(ChannelStateTest, ReadSeries_ReturnsDataAndTimeForIndexedChannel) {
    State channel_state(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 2}}
    );

    auto data = ::x::telem::Series(std::vector<float>{1.0f, 2.0f});
    auto time = ::x::telem::Series(std::vector<int64_t>{100, 200});
    channel_state.ingest(::x::telem::Frame(1, clocked(std::move(data), 2)));
    channel_state.ingest(::x::telem::Frame(2, clocked(std::move(time), 2)));

    auto [result_data, result_time, ok] = channel_state.read_series(1);
    ASSERT_TRUE(ok);
    ASSERT_EQ(result_data.series.size(), 1);
    EXPECT_EQ(result_data.series[0].at<float>(0), 1.0f);
    EXPECT_EQ(result_data.series[0].at<float>(1), 2.0f);
    ASSERT_EQ(result_time.series.size(), 1);
    EXPECT_EQ(result_time.series[0].at<int64_t>(0), 100);
    EXPECT_EQ(result_time.series[0].at<int64_t>(1), 200);
}

TEST(ChannelStateTest, ReadSeries_ReturnsDataOnlyForNonIndexedChannel) {
    State channel_state(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 0}}
    );

    auto data = ::x::telem::Series(std::vector<float>{3.0f, 4.0f});
    channel_state.ingest(::x::telem::Frame(1, std::move(data)));

    auto [result_data, result_time, ok] = channel_state.read_series(1);
    ASSERT_TRUE(ok);
    ASSERT_EQ(result_data.series.size(), 1);
    EXPECT_EQ(result_data.series[0].at<float>(0), 3.0f);
    EXPECT_EQ(result_data.series[0].at<float>(1), 4.0f);
    EXPECT_TRUE(result_time.series.empty());
}

TEST(ChannelStateTest, ReadSeries_ReturnsFalseForUnknownChannel) {
    State channel_state;
    auto [result_data, result_time, ok] = channel_state.read_series(99);
    ASSERT_FALSE(ok);
    EXPECT_TRUE(result_data.series.empty());
    EXPECT_TRUE(result_time.series.empty());
}

TEST(ChannelStateTest, ReadSeries_ReturnsFalseWhenTimeMissing) {
    State channel_state(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 2}}
    );

    auto data = ::x::telem::Series(std::vector<float>{1.0f});
    channel_state.ingest(::x::telem::Frame(1, clocked(std::move(data), 2)));

    auto [result_data, result_time, ok] = channel_state.read_series(1);
    ASSERT_FALSE(ok);
}

TEST(ChannelStateTest, WriteSeries_RoundTripsViaReadSeries) {
    State channel_state(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 2}}
    );

    auto data = ::x::mem::make_local_shared<::x::telem::Series>(
        std::vector<float>{5.0f, 6.0f}
    );
    auto time = ::x::mem::make_local_shared<::x::telem::Series>(
        std::vector<int64_t>{300, 400}
    );
    channel_state.write_series(1, data, time);

    x::telem::Frame out;
    channel_state.flush_into(out, FLUSH_NOW);
    ASSERT_TRUE(out.contains(1));
    EXPECT_EQ(out.at<float>(1, 0), 5.0f);
    EXPECT_EQ(out.at<float>(1, 1), 6.0f);
    ASSERT_TRUE(out.contains(2));
    EXPECT_EQ(out.at<int64_t>(2, 0), 300);
    EXPECT_EQ(out.at<int64_t>(2, 1), 400);
}

TEST(ChannelStateTest, StampIndexes_OneSamplePerDataSample) {
    State channel_state(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 2}}
    );
    channel_state.write_channel_f32(1, 1.0f);
    channel_state.write_channel_f32(1, 2.0f);
    channel_state.write_channel_f32(1, 3.0f);

    x::telem::Frame out;
    const auto highest = channel_state.flush_into(out, FLUSH_NOW);

    ASSERT_TRUE(out.contains(2));
    EXPECT_EQ(out.at<int64_t>(2, 0), FLUSH_NOW.nanoseconds());
    EXPECT_EQ(out.at<int64_t>(2, 1), FLUSH_NOW.nanoseconds() + 1);
    EXPECT_EQ(out.at<int64_t>(2, 2), FLUSH_NOW.nanoseconds() + 2);
    EXPECT_EQ(highest.nanoseconds(), FLUSH_NOW.nanoseconds() + 2);
}

TEST(ChannelStateTest, StampIndexes_GroupMembersStartTogether) {
    State channel_state(
        std::vector<Digest>{
            {.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 2},
            {.key = 3, .data_type = ::x::telem::FLOAT32_T, .index = 2}
        }
    );
    channel_state.write_channel_f32(1, 1.0f);
    channel_state.write_channel_f32(1, 2.0f);
    channel_state.write_channel_f32(3, 3.0f);
    channel_state.write_channel_f32(3, 4.0f);

    x::telem::Frame out;
    channel_state.flush_into(out, FLUSH_NOW);

    ASSERT_TRUE(out.contains(2));
    // Two data series plus one index series: the shared index is stamped once.
    ASSERT_EQ(out.size(), 3);
    EXPECT_EQ(out.at<int64_t>(2, 0), FLUSH_NOW.nanoseconds());
    EXPECT_EQ(out.at<int64_t>(2, 1), FLUSH_NOW.nanoseconds() + 1);
}

TEST(ChannelStateTest, StampIndexes_KeepsSuppliedTimestamps) {
    State channel_state(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 2}}
    );
    const auto data = ::x::mem::make_local_shared<::x::telem::Series>(
        std::vector<float>{5.0f, 6.0f}
    );
    const auto time = ::x::mem::make_local_shared<::x::telem::Series>(
        std::vector<int64_t>{300, 400}
    );
    channel_state.write_series(1, data, time);

    x::telem::Frame out;
    const auto highest = channel_state.flush_into(out, FLUSH_NOW);

    ASSERT_TRUE(out.contains(2));
    EXPECT_EQ(out.at<int64_t>(2, 0), 300);
    EXPECT_EQ(out.at<int64_t>(2, 1), 400);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

TEST(ChannelStateTest, StampIndexes_SkipsChannelWithNoIndex) {
    State channel_state(
        std::vector<Digest>{{.key = 7, .data_type = ::x::telem::FLOAT64_T, .index = 0}}
    );
    channel_state.write_channel_f64(7, 1.5);

    x::telem::Frame out;
    const auto highest = channel_state.flush_into(out, FLUSH_NOW);

    ASSERT_EQ(out.size(), 1);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

namespace {
/// @brief buffers one value with a supplied timestamp, as a sink does.
void write_stamped(State &state, types::ChannelKey key, float value, int64_t stamp) {
    state.write_value(
        key,
        x::mem::make_local_shared<x::telem::Series>(std::vector<float>{value}),
        x::mem::make_local_shared<x::telem::Series>(
            std::vector<x::telem::TimeStamp>{x::telem::TimeStamp(stamp)}
        )
    );
}

/// @brief a state with one FLOAT32 channel (1) alone on its index (2).
State alone_on_index() {
    return State(
        std::vector<Digest>{
            {.key = 1, .data_type = x::telem::FLOAT32_T, .index = 2},
        }
    );
}

/// @brief returns the series the frame holds for key.
const x::telem::Series &series_of(const x::telem::Frame &frame, types::ChannelKey key) {
    for (size_t i = 0; i < frame.size(); i++)
        if (frame.channels->at(i) == key) return frame.series->at(i);
    throw std::runtime_error("channel not in frame");
}

const int64_t SUPPLIED = FLUSH_NOW.nanoseconds() - 5 * x::telem::SECOND.nanoseconds();
const int64_t LATER = FLUSH_NOW.nanoseconds() + 5 * x::telem::SECOND.nanoseconds();
}

TEST(ChannelStateTest, MixedWrites_FlowWriteFirst) {
    auto state = alone_on_index();
    write_stamped(state, 1, 1.0f, SUPPLIED);
    state.write_channel_f32(1, 2.0f);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<float>(1, 0), 1.0f);
    EXPECT_EQ(out.at<float>(1, 1), 2.0f);
    EXPECT_EQ(out.at<int64_t>(2, 0), SUPPLIED);
    EXPECT_EQ(out.at<int64_t>(2, 1), FLUSH_NOW.nanoseconds());
    EXPECT_EQ(highest.nanoseconds(), FLUSH_NOW.nanoseconds());
}

TEST(ChannelStateTest, MixedWrites_BodyWriteFirst) {
    auto state = alone_on_index();
    state.write_channel_f32(1, 2.0f);
    write_stamped(state, 1, 1.0f, SUPPLIED);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<float>(1, 0), 1.0f);
    EXPECT_EQ(out.at<float>(1, 1), 2.0f);
    EXPECT_EQ(out.at<int64_t>(2, 0), SUPPLIED);
    EXPECT_EQ(out.at<int64_t>(2, 1), FLUSH_NOW.nanoseconds());
    EXPECT_EQ(highest.nanoseconds(), FLUSH_NOW.nanoseconds());
}

TEST(ChannelStateTest, MixedWrites_BodyBeforeSuppliedStampLaterThanNow) {
    auto state = alone_on_index();
    write_stamped(state, 1, 1.0f, LATER);
    state.write_channel_f32(1, 2.0f);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<float>(1, 0), 2.0f);
    EXPECT_EQ(out.at<float>(1, 1), 1.0f);
    EXPECT_EQ(out.at<int64_t>(2, 0), FLUSH_NOW.nanoseconds());
    EXPECT_EQ(out.at<int64_t>(2, 1), LATER);
    EXPECT_EQ(highest.nanoseconds(), FLUSH_NOW.nanoseconds());
}

TEST(ChannelStateTest, MixedWrites_KeepsWriteOrderAtNow_BodyWriteFirst) {
    auto state = alone_on_index();
    state.write_channel_f32(1, 0.7f);
    write_stamped(state, 1, 0.0f, FLUSH_NOW.nanoseconds());
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<float>(1, 0), 0.7f);
    EXPECT_EQ(out.at<float>(1, 1), 0.0f);
    EXPECT_EQ(out.at<int64_t>(2, 0), FLUSH_NOW.nanoseconds());
    EXPECT_EQ(out.at<int64_t>(2, 1), FLUSH_NOW.nanoseconds() + 1);
    EXPECT_EQ(highest.nanoseconds(), FLUSH_NOW.nanoseconds() + 1);
}

TEST(ChannelStateTest, MixedWrites_KeepsWriteOrderAtNow_SuppliedWriteFirst) {
    auto state = alone_on_index();
    write_stamped(state, 1, 0.0f, FLUSH_NOW.nanoseconds());
    state.write_channel_f32(1, 0.7f);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<float>(1, 0), 0.0f);
    EXPECT_EQ(out.at<float>(1, 1), 0.7f);
    EXPECT_EQ(out.at<int64_t>(2, 0), FLUSH_NOW.nanoseconds());
    EXPECT_EQ(out.at<int64_t>(2, 1), FLUSH_NOW.nanoseconds() + 1);
    EXPECT_EQ(highest.nanoseconds(), FLUSH_NOW.nanoseconds() + 1);
}

TEST(ChannelStateTest, MixedWrites_MovesEqualSuppliedStampsApart) {
    auto state = alone_on_index();
    write_stamped(state, 1, 1.0f, FLUSH_NOW.nanoseconds());
    write_stamped(state, 1, 2.0f, FLUSH_NOW.nanoseconds());
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<float>(1, 0), 1.0f);
    EXPECT_EQ(out.at<float>(1, 1), 2.0f);
    EXPECT_EQ(out.at<int64_t>(2, 0), FLUSH_NOW.nanoseconds());
    EXPECT_EQ(out.at<int64_t>(2, 1), FLUSH_NOW.nanoseconds() + 1);
    EXPECT_EQ(highest.nanoseconds(), FLUSH_NOW.nanoseconds() + 1);
}

TEST(ChannelStateTest, MixedWrites_OrdersSuppliedStampsByTime) {
    auto state = alone_on_index();
    write_stamped(state, 1, 1.0f, 20);
    write_stamped(state, 1, 2.0f, 10);
    x::telem::Frame out;
    state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<float>(1, 0), 2.0f);
    EXPECT_EQ(out.at<float>(1, 1), 1.0f);
    EXPECT_EQ(out.at<int64_t>(2, 0), 10);
    EXPECT_EQ(out.at<int64_t>(2, 1), 20);
}

TEST(ChannelStateTest, MixedWrites_BodyAfterPreviousFramesLastStamp) {
    auto state = alone_on_index();
    write_stamped(state, 1, 1.0f, LATER);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    state.write_channel_f32(1, 2.0f);
    x::telem::Frame out;
    state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<int64_t>(2, 0), LATER + 1);
}

TEST(ChannelStateTest, MixedWrites_OrdersStringChannelByTimeThenWriteOrder) {
    State state(
        std::vector<Digest>{
            {.key = 7, .data_type = x::telem::STRING_T, .index = 8},
        }
    );
    const auto write_string = [&state](const std::string &value, int64_t stamp) {
        state.write_value(
            7,
            x::mem::make_local_shared<x::telem::Series>(value),
            x::mem::make_local_shared<x::telem::Series>(
                std::vector<x::telem::TimeStamp>{x::telem::TimeStamp(stamp)}
            )
        );
    };
    write_string("late", 20);
    write_string("early", 10);
    state.write_value(
        7,
        x::mem::make_local_shared<x::telem::Series>(std::string("body"))
    );
    write_string("tie", FLUSH_NOW.nanoseconds());
    x::telem::Frame out;
    state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<std::string>(7, 0), "early");
    EXPECT_EQ(out.at<std::string>(7, 1), "late");
    EXPECT_EQ(out.at<std::string>(7, 2), "body");
    EXPECT_EQ(out.at<std::string>(7, 3), "tie");
    EXPECT_EQ(out.at<int64_t>(8, 0), 10);
    EXPECT_EQ(out.at<int64_t>(8, 1), 20);
    EXPECT_EQ(out.at<int64_t>(8, 2), FLUSH_NOW.nanoseconds());
    EXPECT_EQ(out.at<int64_t>(8, 3), FLUSH_NOW.nanoseconds() + 1);
}

/// @brief Every order of one to four writes mixes body writes (b) with supplied writes
/// stamped behind now (l), at now (n), and ahead of now (a). Samples must come out in
/// time order, then in write order, each 1ns after the one before when they tie. A
/// second cycle, 1ns later, makes one body write.
TEST(ChannelStateTest, StampInvariants_TimeThenWriteOrder) {
    std::vector<std::string> orders{""}, all;
    for (int len = 0; len < 4; len++) {
        std::vector<std::string> next;
        for (const auto &order: orders)
            for (const char op: {'b', 'l', 'n', 'a'})
                next.push_back(order + op);
        orders = next;
        all.insert(all.end(), orders.begin(), orders.end());
    }
    constexpr int64_t now = 1000;
    for (const auto &order: all) {
        SCOPED_TRACE(order);
        auto state = alone_on_index();
        std::vector<std::pair<int64_t, float>> written;
        std::vector<bool> synthesized;
        int64_t behind = now - 100, ahead = now + 100;
        for (size_t i = 0; i < order.size(); i++) {
            const auto value = static_cast<float>(i + 1);
            auto stamp = now;
            if (order[i] == 'l') stamp = behind++;
            if (order[i] == 'a') stamp = ahead++;
            if (order[i] == 'b')
                state.write_channel_f32(1, value);
            else
                write_stamped(state, 1, value, stamp);
            written.emplace_back(stamp, value);
            synthesized.push_back(order[i] == 'b');
        }
        std::vector<size_t> positions(written.size());
        // NOLINTNEXTLINE(modernize-use-ranges): macOS libc++ has no std::ranges::iota.
        std::iota(positions.begin(), positions.end(), 0);
        std::ranges::stable_sort(positions, [&](size_t a, size_t b) {
            return written[a].first < written[b].first;
        });
        std::vector<std::pair<int64_t, float>> expected;
        int64_t highest = 0;
        for (const auto p: positions) {
            auto want = written[p];
            if (!expected.empty() && want.first <= expected.back().first) {
                want.first = expected.back().first + 1;
                synthesized[p] = true;
            }
            if (synthesized[p]) highest = want.first;
            expected.push_back(want);
        }
        x::telem::Frame out;
        const auto actual_highest = state.flush_into(out, x::telem::TimeStamp(now));
        const auto &values = series_of(out, 1);
        const auto &index = series_of(out, 2);
        ASSERT_EQ(index.size(), order.size());
        ASSERT_EQ(values.size(), index.size());
        for (size_t i = 0; i < expected.size(); i++)
            ASSERT_EQ(
                std::make_pair(
                    index.at<int64_t>(static_cast<int>(i)),
                    values.at<float>(static_cast<int>(i))
                ),
                expected[i]
            );
        ASSERT_EQ(actual_highest.nanoseconds(), highest);
        const auto last = expected.back().first;
        state.write_channel_f32(1, 0);
        x::telem::Frame next;
        state.flush_into(next, x::telem::TimeStamp(now + 1));
        ASSERT_EQ(series_of(next, 2).at<int64_t>(0), std::max(now + 1, last + 1));
    }
}

/// @brief A write node carrying its channel config but missing the data input
/// must fail at construction.
TEST(ChannelWriteConstructionTest, ErrorsWhenInputMissing) {
    types::Param channel;
    channel.name = "channel";
    channel.type = types::Type{.kind = types::Kind::U32};
    channel.value = static_cast<uint32_t>(10);
    types::Param out;
    out.name = ir::default_output_param;
    out.type = types::Type{.kind = types::Kind::U8};
    ir::Node n;
    n.key = "write";
    n.type = "write";
    n.inputs.push_back(channel);
    n.outputs.push_back(out);
    ir::IR ir;
    ir.nodes.push_back(n);
    const auto state = ASSERT_NIL_P(
        runtime::state::State::open(
            runtime::state::Config{.ir = ir, .channels = {}},
            runtime::errors::noop_handler
        )
    );
    auto state_node = ASSERT_NIL_P(state->node("write"));
    channels::Module module(nullptr, nullptr);
    ASSERT_OCCURRED_AS_P(
        module.create(runtime::node::Config(ir, ir.nodes[0], std::move(state_node))),
        x::errors::NOT_FOUND
    );
}

TEST(ChannelModuleTest, ErrorsWhenSinkHasNeitherChannelKeyNorBindingEdge) {
    ir::Node n;
    n.key = "sink";
    n.type = "write";
    ir::IR ir;
    ir.nodes.push_back(n);
    const auto state = ASSERT_NIL_P(
        runtime::state::State::open(
            runtime::state::Config{.ir = ir, .channels = {}},
            runtime::errors::noop_handler
        )
    );
    auto state_node = ASSERT_NIL_P(state->node("sink"));
    channels::Module module(nullptr, nullptr);
    ASSERT_OCCURRED_AS_P(
        module.create(runtime::node::Config(ir, ir.nodes[0], std::move(state_node))),
        x::errors::VALIDATION
    );
}

/// @brief owns an IR and the state built from it, plus a source node whose channel
/// input is fed by the "bind" variable. Both outlive the node, so it must stay put
/// for the test's duration.
class SourceRebind {
    ir::IR prog;
    std::shared_ptr<runtime::state::State> state;

public:
    std::unique_ptr<runtime::node::Node> source;

    SourceRebind():
        prog(build_ir()),
        state(ASSERT_NIL_P(
            runtime::state::State::open(
                runtime::state::Config{
                    .ir = prog,
                    .channels =
                        {{10, ::x::telem::FLOAT32_T, 0}, {20, ::x::telem::FLOAT32_T, 0}}
                },
                runtime::errors::noop_handler
            )
        )) {
        channels::Module module(nullptr, nullptr);
        auto state_node = ASSERT_NIL_P(this->state->node("source"));
        this->source = ASSERT_NIL_P(module.create(
            runtime::node::Config(
                this->prog,
                this->prog.nodes[1],
                std::move(state_node)
            )
        ));
    }

    SourceRebind(const SourceRebind &) = delete;
    SourceRebind &operator=(const SourceRebind &) = delete;

    runtime::state::Node node(const std::string &key) {
        return ASSERT_NIL_P(this->state->node(key));
    }

    void ingest(const types::ChannelKey key, const uint32_t offset, const float v) {
        auto d = ::x::telem::Series(std::vector<float>{v});
        d.alignment = ::x::telem::Alignment(1, offset);
        ::x::telem::Frame frame(1);
        frame.emplace(key, std::move(d));
        this->state->ingest(frame);
    }

    /// @brief drops every read series but the latest on each channel.
    void clear_reads() {
        ::x::telem::Frame out;
        this->state->flush_into(out, FLUSH_NOW);
    }

private:
    static ir::IR build_ir() {
        types::Param f0;
        f0.name = "f0";
        f0.type = types::Type{.kind = types::Kind::U32};
        f0.value = static_cast<uint32_t>(10);
        types::Param bind_out;
        bind_out.name = ir::default_output_param;
        bind_out.type = types::Type{
            .kind = types::Kind::Chan,
            .elem = x::mem::indirect<types::Type>(types::Type{.kind = types::Kind::F32})
        };
        ir::Node bind;
        bind.key = "bind";
        bind.type = "variable";
        bind.inputs.push_back(f0);
        bind.outputs.push_back(bind_out);

        types::Param channel;
        channel.name = "channel";
        channel.type = types::Type{
            .kind = types::Kind::Chan,
            .elem = x::mem::indirect<types::Type>(types::Type{.kind = types::Kind::F32})
        };
        channel.value = static_cast<uint32_t>(10);
        types::Param source_out;
        source_out.name = ir::default_output_param;
        source_out.type = types::Type{.kind = types::Kind::F32};
        ir::Node source;
        source.key = "source";
        source.type = "on";
        source.inputs.push_back(channel);
        source.outputs.push_back(source_out);

        ir::IR ir;
        ir.nodes.push_back(bind);
        ir.nodes.push_back(source);
        ir.edges.emplace_back(
            ir::Handle("bind", ir::default_output_param),
            ir::Handle("source", "channel"),
            ir::EdgeKind::Continuous
        );
        return ir;
    }
};

TEST(SourceRebindTest, RePointsAtTheKeyOnTheBindingEdgeAndSkipsBufferedData) {
    SourceRebind t;
    t.ingest(10, 0, 1.5f);
    bool changed = false;
    auto ctx = make_context(&changed);
    ASSERT_NIL(t.source->next(ctx));
    EXPECT_TRUE(changed);

    *t.node("bind").output(0) = ::x::telem::Series(static_cast<uint32_t>(20));
    t.clear_reads();
    t.ingest(20, 0, 9.9f);
    changed = false;
    ASSERT_NIL(t.source->next(ctx));
    EXPECT_FALSE(changed) << "data buffered before the rebind must not fire";

    t.clear_reads();
    t.ingest(20, 1, 7.7f);
    changed = false;
    ASSERT_NIL(t.source->next(ctx));
    EXPECT_TRUE(changed);
    const auto out = t.node("source").output(0);
    EXPECT_FLOAT_EQ(out->at<float>(-1), 7.7f);
}

TEST(SourceRebindTest, RebindsOnResetAndAbsorbsDataBufferedOnTheNewChannel) {
    SourceRebind t;
    *t.node("bind").output(0) = ::x::telem::Series(static_cast<uint32_t>(20));
    t.ingest(20, 0, 9.9f);
    bool changed = false;
    auto ctx = make_context(&changed);
    t.source->reset(ctx);
    ASSERT_NIL(t.source->next(ctx));
    EXPECT_FALSE(changed) << "pre-rebind data must be absorbed by Reset";

    t.clear_reads();
    t.ingest(20, 1, 7.7f);
    ASSERT_NIL(t.source->next(ctx));
    EXPECT_TRUE(changed);
}

const std::string_view BOOL_CHANNEL_WAT = R"wat(
(module
  (import "channels" "read_bool" (func $read_bool (param i32) (result i32)))
  (import "channels" "write_bool" (func $write_bool (param i32 i32)))

  (func (export "read_bool") (param i32) (result i32)
    (call $read_bool (local.get 0)))
  (func (export "write_bool") (param i32 i32)
    (call $write_bool (local.get 0) (local.get 1)))
)
)wat";

struct WasmFixture {
    std::shared_ptr<State> state;
    std::shared_ptr<strings::State> str_state;
    Module mod;
    wasmtime::Engine engine;
    wasmtime::Store store;
    wasmtime::Linker linker;
    wasmtime::Instance instance;

    WasmFixture(const std::string &wat, const std::vector<Digest> &digests):
        state(std::make_shared<State>(digests)),
        str_state(std::make_shared<strings::State>()),
        mod(state, str_state),
        store(engine),
        linker(engine),
        instance(setup(wat)) {}

    wasmtime::Func get(const std::string &name) {
        return std::get<wasmtime::Func>(instance.get(store, name).value());
    }

    void write_bool(int32_t channel, int32_t value) {
        (void) this->get("write_bool")
            .call(this->store, {wasmtime::Val(channel), wasmtime::Val(value)})
            .unwrap();
    }

    int32_t read_bool(int32_t channel) {
        return this->get("read_bool")
            .call(this->store, {wasmtime::Val(channel)})
            .unwrap()[0]
            .i32();
    }

    void flush_and_ingest() const {
        ::x::telem::Frame frame(1);
        this->state->flush_into(frame, FLUSH_NOW);
        this->state->ingest(frame);
    }

private:
    wasmtime::Instance setup(const std::string &wat) {
        mod.bind_to(linker, store);
        auto wasm_mod = wasmtime::Module::compile(engine, wat).unwrap();
        return linker.instantiate(store, wasm_mod).unwrap();
    }
};

TEST(BoolChannelTest, WritesAndReadsBackTrue) {
    WasmFixture f(std::string(BOOL_CHANNEL_WAT), {{4, ::x::telem::BOOLEAN_T, 0}});
    f.write_bool(4, 1);
    f.flush_and_ingest();
    EXPECT_EQ(f.read_bool(4), 1);
}

TEST(BoolChannelTest, WritesAndReadsBackFalse) {
    WasmFixture f(std::string(BOOL_CHANNEL_WAT), {{4, ::x::telem::BOOLEAN_T, 0}});
    f.write_bool(4, 0);
    f.flush_and_ingest();
    EXPECT_EQ(f.read_bool(4), 0);
}

TEST(BoolChannelTest, NormalizesNonzeroWriteToOne) {
    WasmFixture f(std::string(BOOL_CHANNEL_WAT), {{4, ::x::telem::BOOLEAN_T, 0}});
    f.write_bool(4, 42);
    f.flush_and_ingest();
    EXPECT_EQ(f.read_bool(4), 1);
}

/// @brief builds an on node over channel ch, read from state s.
class OnUnderTest {
public:
    ir::IR ir;
    std::shared_ptr<runtime::state::State> s;
    std::unique_ptr<runtime::node::Node> node;

    OnUnderTest(
        const uint32_t ch,
        const std::vector<runtime::state::ChannelDigest> &channels,
        const types::Kind kind = types::Kind::F32
    ) {
        types::Param output_param;
        output_param.name = ir::default_output_param;
        output_param.type.kind = kind;
        types::Param channel_config;
        channel_config.name = "channel";
        channel_config.type.kind = types::Kind::U32;
        channel_config.value = ch;
        ir::Node ir_node;
        ir_node.key = "source";
        ir_node.type = "on";
        ir_node.outputs.push_back(output_param);
        ir_node.inputs.push_back(channel_config);
        this->ir.nodes.push_back(ir_node);
        runtime::state::Config cfg{.ir = this->ir, .channels = channels};
        this->s = ASSERT_NIL_P(
            runtime::state::State::open(cfg, runtime::errors::noop_handler)
        );
        channels::Module module(nullptr, nullptr);
        this->node = ASSERT_NIL_P(module.create(
            runtime::node::Config(
                this->ir,
                this->ir.nodes[0],
                ASSERT_NIL_P(this->s->node("source"))
            )
        ));
    }

    /// @brief returns the sizes of the output data and time after one next.
    std::pair<size_t, size_t> next(bool &changed) const {
        changed = false;
        auto ctx = make_context(&changed);
        EXPECT_NIL(this->node->next(ctx));
        auto checker = ASSERT_NIL_P(this->s->node("source"));
        if (!changed) return {0, 0};
        return {checker.output(0)->size(), checker.output_time(0)->size()};
    }
};

::x::telem::Series aligned_at(::x::telem::Series s, const uint64_t a) {
    s.alignment = ::x::telem::Alignment(a);
    return s;
}

/// @brief it should pair each series of a channel with the time of its own clock when
/// two clocks hold time at the alignment of a series.
TEST(OnTest, PairsEachSeriesWithTheTimeOfItsOwnClock) {
    OnUnderTest on(10, {{10, ::x::telem::FLOAT32_T, 11}});
    ::x::telem::Frame frame(5);
    frame.emplace(10, clocked(aligned_at(::x::telem::Series(1.0f), 0), 21));
    frame.emplace(
        21,
        clocked(aligned_at(::x::telem::Series(static_cast<int64_t>(100)), 0), 21)
    );
    frame.emplace(
        21,
        clocked(aligned_at(::x::telem::Series(static_cast<int64_t>(999)), 5), 21)
    );
    frame.emplace(10, clocked(aligned_at(::x::telem::Series(2.0f), 5), 11));
    frame.emplace(
        11,
        clocked(aligned_at(::x::telem::Series(static_cast<int64_t>(500)), 5), 11)
    );
    on.s->ingest(frame);
    bool changed = false;
    auto ctx = make_context(&changed);
    for (const int64_t time: {100, 500}) {
        ASSERT_NIL(on.node->next(ctx));
        auto checker = ASSERT_NIL_P(on.s->node("source"));
        EXPECT_EQ(checker.output_time(0)->at<int64_t>(0), time);
    }
}

/// @brief it should give a series with no clock synthetic time when another series of
/// the channel is on a clock with time.
TEST(OnClockTest, StampsASeriesWithNoClockBesideAClockedSeries) {
    OnUnderTest on(10, {{10, ::x::telem::FLOAT32_T, 11}});
    ::x::telem::Frame frame(3);
    frame.emplace(
        11,
        clocked(aligned_at(::x::telem::Series(std::vector<int64_t>{100}), 0), 11)
    );
    frame.emplace(
        10,
        clocked(aligned_at(::x::telem::Series(std::vector<float>{1}), 0), 11)
    );
    frame.emplace(10, aligned_at(::x::telem::Series(std::vector<float>{2}), 1));
    on.s->ingest(frame);
    bool changed = false;
    const auto [d1, t1] = on.next(changed);
    ASSERT_TRUE(changed);
    EXPECT_EQ(d1, 1);
    EXPECT_EQ(t1, 1);
    const auto [d2, t2] = on.next(changed);
    ASSERT_TRUE(changed);
    EXPECT_EQ(d2, 1);
    EXPECT_EQ(t2, 1);
}
}
