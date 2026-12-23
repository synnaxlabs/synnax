// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <array>
#include <cstdint>
#include <memory>
#include <numeric>
#include <optional>
#include <string>
#include <vector>

#include "gtest/gtest.h"
#include "wasmtime.hh"

#include "x/cpp/mem/indirect.h"
#include "x/cpp/mem/local_shared.h"
#include "x/cpp/telem/convert.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "arc/cpp/runtime/state/state.h"
#include "arc/cpp/runtime/testutil/stamps.h"
#include "arc/cpp/stl/channels/channels.h"
#include "arc/cpp/stl/testutil/testutil.h"

namespace arc::stl::channels {

/// @brief returns s with the clock that the Core and the bus stamp it with.
::x::telem::Series clocked(::x::telem::Series s, const std::uint32_t clock) {
    s.clock = clock;
    return s;
}

/// @brief returns a state over digests, with each channel an output.
State state_of(const std::vector<Digest> &digests) {
    return {digests, testutil::groups_of(digests)};
}

/// @brief returns the config of a state over ir and channels, with each channel an
/// output.
runtime::state::Config config_of(ir::IR ir, std::vector<Digest> channels) {
    auto groups = testutil::groups_of(channels);
    return {.ir = std::move(ir), .channels = std::move(channels), .groups = groups};
}

/// @brief stands in for the cycle stamp a runtime loop passes to flush_into.
constexpr auto FLUSH_NOW = x::telem::Timestamp(1000LL * 1000 * 1000 * 1000);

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
        const auto cfg = config_of(this->ir, channels);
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

TEST(ChannelModuleTest, CreateSourceNode) {
    OnUnderTest source(10, {{10, ::x::telem::FLOAT32_T, 11}});
    const auto &node = source.node;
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

    const auto s = testutil::open_state(ir);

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

    const auto s = testutil::open_state(ir);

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

    const auto s = testutil::open_state(ir);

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
    const auto cfg = config_of(
        ir,
        {{10, ::x::telem::FLOAT32_T, 11}, {20, ::x::telem::FLOAT32_T, 21}}
    );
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
    OnUnderTest source(10, {{10, ::x::telem::FLOAT32_T, 11}});
    const auto &s = source.s;
    const auto &node = source.node;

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
    OnUnderTest source(10, {{10, ::x::telem::FLOAT32_T, 11}});
    const auto &s = source.s;
    const auto &node = source.node;

    auto ctx = make_context();
    ctx.cycle.now = ::x::telem::Timestamp(101);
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
    OnUnderTest source(10, {{10, ::x::telem::FLOAT32_T, 11}});
    const auto &s = source.s;
    const auto &node = source.node;

    bool changed = false;
    auto ctx = make_context(&changed);
    ctx.cycle.now = ::x::telem::Timestamp(200);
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
    OnUnderTest source(12, {{12, ::x::telem::STRING_T, 13}}, types::Kind::String);
    const auto &s = source.s;
    const auto &node = source.node;

    auto ctx = make_context();
    ctx.cycle.now = ::x::telem::Timestamp(101);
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
    OnUnderTest source(20, {{20, ::x::telem::INT32_T, 0}}, types::Kind::I32);
    const auto &s = source.s;
    const auto &node = source.node;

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
    OnUnderTest source(999, {{999, ::x::telem::FLOAT32_T, 0}});
    const auto &node = source.node;

    bool changed = false;
    auto ctx = make_context(&changed);
    ASSERT_NIL(node->next(ctx));

    EXPECT_FALSE(changed);
}

TEST(OnTest, NextHandlesMultipleSeries) {
    OnUnderTest source(10, {{10, ::x::telem::FLOAT32_T, 11}});
    const auto &s = source.s;
    const auto &node = source.node;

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

/// @brief it should fire once on each stamp of a clock when a repeat brings new ones.
TEST(OnTest, NextKeepsTheNewStampsOfARepeat) {
    OnUnderTest source(11, {{11, ::x::telem::TIMESTAMP_T, 11}});
    const auto &s = source.s;
    const auto &node = source.node;
    const auto write = [&](const std::uint32_t from,
                           const std::vector<int64_t> &stamps) {
        auto time = ::x::telem::Series(::x::telem::TIMESTAMP_T, stamps.size());
        for (const auto stamp: stamps)
            time.write(::x::telem::Timestamp(stamp));
        time.alignment = ::x::telem::Alignment(3, from);
        s->ingest(::x::telem::Frame(11, clocked(std::move(time), 11)));
    };
    const auto next = [&] {
        bool changed = false;
        auto ctx = make_context(&changed);
        EXPECT_NIL(node->next(ctx));
        return changed;
    };

    write(0, {100, 101});
    EXPECT_TRUE(next());

    // The writer of other data repeats 101 and brings 102 and 103.
    write(1, {101, 102, 103});
    ASSERT_TRUE(next());
    auto checker = ASSERT_NIL_P(s->node("source"));
    const auto &time = checker.output_time(0);
    ASSERT_EQ(time->size(), 2);
    EXPECT_EQ(time->at<int64_t>(0), 102);
    EXPECT_EQ(time->at<int64_t>(1), 103);
    EXPECT_EQ(time->alignment, ::x::telem::Alignment(3, 2));
    EXPECT_EQ(checker.output(0)->size(), 2);

    // The clock brings 102 and 103 itself, and then a new stamp.
    write(2, {102, 103});
    EXPECT_FALSE(next());
    write(4, {104});
    EXPECT_TRUE(next());
}

TEST(OnTest, NextSkipsOnIndexCountMismatch) {
    OnUnderTest source(10, {{10, ::x::telem::FLOAT32_T, 11}});
    const auto &s = source.s;
    const auto &node = source.node;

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
    OnUnderTest source(30, {{30, ::x::telem::FLOAT64_T, 31}}, types::Kind::F64);
    const auto &s = source.s;
    const auto &node = source.node;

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
    OnUnderTest source(10, {{10, ::x::telem::FLOAT32_T, 11}});
    const auto &s = source.s;
    const auto &node = source.node;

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

/// @brief builds a write node over channel 100 fed by an upstream producer node, and
/// opens the state they run on.
class WriteUnderTest {
public:
    ir::IR ir;
    std::shared_ptr<runtime::state::State> s;
    std::unique_ptr<runtime::node::Node> sink;

    explicit WriteUnderTest(
        const types::Kind channel_kind = types::Kind::U32,
        const ::x::telem::DataType &channel_type = ::x::telem::FLOAT32_T
    ) {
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
        types::Param channel_config;
        channel_config.name = "channel";
        channel_config.type.kind = channel_kind;
        channel_config.value = static_cast<uint32_t>(100);
        ir::Node sink_node;
        sink_node.key = "sink";
        sink_node.type = "write";
        sink_node.inputs.push_back(sink_input);
        sink_node.outputs.push_back(sink_output);
        sink_node.inputs.push_back(channel_config);

        ir::Edge edge;
        edge.source = ir::Handle("upstream", ir::default_output_param);
        edge.target = ir::Handle("sink", ir::default_input_param);

        this->ir.nodes.push_back(upstream_node);
        this->ir.nodes.push_back(sink_node);
        this->ir.edges.push_back(edge);

        const auto cfg = config_of(this->ir, {{100, channel_type, 101}});
        this->s = ASSERT_NIL_P(
            runtime::state::State::open(cfg, runtime::errors::noop_handler)
        );
        channels::Module module(nullptr, nullptr);
        this->sink = ASSERT_NIL_P(module.create(
            runtime::node::Config(
                this->ir,
                this->ir.nodes[1],
                ASSERT_NIL_P(this->s->node("sink"))
            )
        ));
    }
};

TEST(WriteTest, NextWritesDataWhenInputAvailable) {
    WriteUnderTest w;

    auto upstream = ASSERT_NIL_P(w.s->node("upstream"));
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

    auto sink_checker = ASSERT_NIL_P(w.s->node("sink"));
    EXPECT_TRUE(sink_checker.refresh_inputs());

    bool changed = false;
    runtime::node::Context ctx{.mark_changed = [&](size_t) { changed = true; }};
    ASSERT_NIL(w.sink->next(ctx));
    EXPECT_TRUE(changed);

    auto out_checker = ASSERT_NIL_P(w.s->node("sink"));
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
    w.s->flush_into(out, FLUSH_NOW);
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
    WriteUnderTest w;

    auto upstream = ASSERT_NIL_P(w.s->node("upstream"));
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
    ASSERT_NIL(w.sink->next(ctx));

    EXPECT_TRUE(captured.matches(x::errors::INTERNAL));
    EXPECT_EQ(
        captured.data(),
        "write to channel 100: sample count 2 does not match timestamp count 1"
    );
    EXPECT_FALSE(changed);

    x::telem::Frame out;
    w.s->flush_into(out, FLUSH_NOW);
    EXPECT_TRUE(out.empty());
}

/// @brief reset() keeps a consumed edge-fed input on stage re-entry.
TEST(WriteTest, ResetKeepsConsumedEdgeFedInput) {
    // Production IR types a channel param as Chan, which the state treats as a
    // reference: it carries no data and never gates or re-arms.
    WriteUnderTest w(types::Kind::Chan);

    auto upstream = ASSERT_NIL_P(w.s->node("upstream"));
    upstream.output(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<float>{7.7f, 8.8f}
    );
    upstream.output_time(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<int64_t>{500, 501}
    );
    upstream.mark_fresh(0);

    int changes = 0;
    runtime::node::Context ctx{.mark_changed = [&](size_t) { changes++; }};

    ASSERT_NIL(w.sink->next(ctx));
    EXPECT_EQ(changes, 1);

    // Same upstream data already consumed: no re-run.
    changes = 0;
    ASSERT_NIL(w.sink->next(ctx));
    EXPECT_EQ(changes, 0);

    // Stage re-entry keeps the consumed input, so the sink does not rewrite it.
    w.sink->reset(ctx);
    changes = 0;
    ASSERT_NIL(w.sink->next(ctx));
    EXPECT_EQ(changes, 0);

    // A new upstream value runs it again.
    upstream.output(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<float>{9.9f}
    );
    upstream.output_time(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<int64_t>{502}
    );
    upstream.mark_fresh(0);
    ASSERT_NIL(w.sink->next(ctx));
    EXPECT_EQ(changes, 1);
}

TEST(WriteTest, NextRespectsRefreshInputsGuard) {
    WriteUnderTest w;

    auto ctx = make_context();
    ASSERT_NIL(w.sink->next(ctx));

    x::telem::Frame out;
    w.s->flush_into(out, FLUSH_NOW);
    EXPECT_TRUE(out.empty());
}

TEST(WriteTest, NextSkipsEmptyInput) {
    WriteUnderTest w;

    auto upstream = ASSERT_NIL_P(w.s->node("upstream"));
    upstream.output(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<float>{}
    );
    upstream.output_time(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<int64_t>{}
    );
    upstream.mark_fresh(0);

    auto sink_checker = ASSERT_NIL_P(w.s->node("sink"));
    EXPECT_FALSE(sink_checker.refresh_inputs());

    auto ctx = make_context();
    ASSERT_NIL(w.sink->next(ctx));

    x::telem::Frame out;
    w.s->flush_into(out, FLUSH_NOW);
    EXPECT_TRUE(out.empty());
}

TEST(WriteTest, NextHandlesSequentialWrites) {
    WriteUnderTest w;

    auto ctx = make_context();

    auto upstream1 = ASSERT_NIL_P(w.s->node("upstream"));
    upstream1.output(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<float>{1.0f}
    );
    upstream1.output_time(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<int64_t>{10}
    );
    upstream1.mark_fresh(0);

    auto sink_checker1 = ASSERT_NIL_P(w.s->node("sink"));
    EXPECT_TRUE(sink_checker1.refresh_inputs());
    ASSERT_NIL(w.sink->next(ctx));

    x::telem::Frame out1;
    w.s->flush_into(out1, FLUSH_NOW);
    EXPECT_FALSE(out1.empty());
    ASSERT_TRUE(out1.contains(100));
    EXPECT_FLOAT_EQ(out1.at<float>(100, 0), 1.0f);

    auto upstream2 = ASSERT_NIL_P(w.s->node("upstream"));
    upstream2.output(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<float>{2.0f}
    );
    upstream2.output_time(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<int64_t>{20}
    );
    upstream2.mark_fresh(0);

    auto sink_checker2 = ASSERT_NIL_P(w.s->node("sink"));
    EXPECT_TRUE(sink_checker2.refresh_inputs());
    ASSERT_NIL(w.sink->next(ctx));

    x::telem::Frame out2;
    w.s->flush_into(out2, FLUSH_NOW);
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

    const auto cfg = config_of(
        ir,
        {{1, ::x::telem::INT32_T, 2}, {3, ::x::telem::INT32_T, 4}}
    );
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
    auto channel_state = state_of(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 2}}
    );

    auto data1 = ::x::mem::make_local_shared<::x::telem::Series>(1.0f);
    auto time1 = ::x::mem::make_local_shared<::x::telem::Series>(
        ::x::telem::Timestamp(1 * ::x::telem::SECOND)
    );
    ASSERT_NIL(channel_state.write_value(1, data1, time1));

    auto data2 = ::x::mem::make_local_shared<::x::telem::Series>(2.0f);
    auto time2 = ::x::mem::make_local_shared<::x::telem::Series>(
        ::x::telem::Timestamp(2 * ::x::telem::SECOND)
    );
    ASSERT_NIL(channel_state.write_value(1, data2, time2));

    x::telem::Frame out;
    channel_state.flush_into(out, FLUSH_NOW);

    ASSERT_TRUE(out.contains(1));
    EXPECT_EQ(out.at<float>(1, 0), 1.0f);
    EXPECT_EQ(out.at<float>(1, 1), 2.0f);

    ASSERT_TRUE(out.contains(2));
}

TEST(ChannelStateTest, WriteChannelTyped_IndexedWritesTimestamp) {
    auto channel_state = state_of(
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
    auto channel_state = state_of(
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
    auto channel_state = state_of(
        std::vector<Digest>{{.key = 10, .data_type = ::x::telem::FLOAT32_T}}
    );

    auto data1 = ::x::mem::make_local_shared<::x::telem::Series>(1.0f);
    auto time1 = ::x::mem::make_local_shared<::x::telem::Series>(
        ::x::telem::Timestamp(::x::telem::MICROSECOND)
    );
    auto data2 = ::x::mem::make_local_shared<::x::telem::Series>(2.0f);
    auto time2 = ::x::mem::make_local_shared<::x::telem::Series>(
        ::x::telem::Timestamp(::x::telem::MICROSECOND * 2)
    );
    ASSERT_NIL(channel_state.write_value(10, data1, time1));
    ASSERT_NIL(channel_state.write_value(10, data2, time2));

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
    auto channel_state = state_of(
        std::vector<Digest>{{.key = 10, .data_type = ::x::telem::FLOAT32_T}}
    );
    for (const uint64_t alignment: {3, 4}) {
        auto data = ::x::mem::make_local_shared<::x::telem::Series>(1.0f);
        data->alignment = ::x::telem::Alignment(alignment);
        auto time = ::x::mem::make_local_shared<::x::telem::Series>(
            ::x::telem::Timestamp(static_cast<int64_t>(alignment))
        );
        ASSERT_NIL(channel_state.write_value(10, data, time));
        x::telem::Frame out;
        channel_state.flush_into(out, FLUSH_NOW);
        ASSERT_EQ(out.series->at(0).alignment, ::x::telem::Alignment(alignment));
    }
}

TEST(ChannelStateTest, ReadSeries_ReturnsDataAndTimeForIndexedChannel) {
    auto channel_state = state_of(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 2}}
    );

    auto data = ::x::telem::Series(std::vector<float>{1.0f, 2.0f});
    auto time = ::x::telem::Series(std::vector<int64_t>{100, 200});
    channel_state.ingest(::x::telem::Frame(1, clocked(std::move(data), 2)));
    channel_state.ingest(::x::telem::Frame(2, clocked(std::move(time), 2)));

    auto [result_data, first, ok, writers] = channel_state.read_series(1);
    ASSERT_TRUE(ok);
    EXPECT_EQ(first, 0);
    ASSERT_EQ(result_data.series.size(), 1);
    EXPECT_EQ(result_data.series[0].at<float>(0), 1.0f);
    EXPECT_EQ(result_data.series[0].at<float>(1), 2.0f);
    const auto stamps = channel_state.time_of(1, 0, {});
    ASSERT_TRUE(stamps.has_value());
    EXPECT_FALSE(stamps.value().arrival);
    ASSERT_EQ(stamps.value().series.size(), 2);
    EXPECT_EQ(stamps.value().series.at<int64_t>(0), 100);
    EXPECT_EQ(stamps.value().series.at<int64_t>(1), 200);
}

TEST(ChannelStateTest, ReadSeries_ReturnsDataOnlyForNonIndexedChannel) {
    auto channel_state = state_of(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 0}}
    );

    auto data = ::x::telem::Series(std::vector<float>{3.0f, 4.0f});
    channel_state.ingest(::x::telem::Frame(1, std::move(data)));

    auto [result_data, first, ok, writers] = channel_state.read_series(1);
    ASSERT_TRUE(ok);
    EXPECT_EQ(first, 0);
    ASSERT_EQ(result_data.series.size(), 1);
    EXPECT_EQ(result_data.series[0].at<float>(0), 3.0f);
    EXPECT_EQ(result_data.series[0].at<float>(1), 4.0f);
    EXPECT_FALSE(channel_state.time_of(1, 0, {}).has_value())
        << "a series with no clock and no group has only stamps of its arrival";
    EXPECT_EQ(writers, std::vector<std::uint64_t>{0});
}

TEST(ChannelStateTest, ReadSeries_ReturnsFalseForUnknownChannel) {
    State channel_state;
    auto [result_data, first, ok, writers] = channel_state.read_series(99);
    ASSERT_FALSE(ok);
    EXPECT_EQ(first, 0);
    EXPECT_TRUE(result_data.series.empty());
    EXPECT_TRUE(writers.empty());
}

/// @brief it should give the data of a series whose clock has no buffered time, with no
/// time.
TEST(ChannelStateTest, ReadSeries_GivesNoTimeWhenTheClockHasNone) {
    auto channel_state = state_of(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 2}}
    );

    auto data = ::x::telem::Series(std::vector<float>{1.0f});
    channel_state.ingest(::x::telem::Frame(1, clocked(std::move(data), 2)));

    auto [result_data, first, ok, writers] = channel_state.read_series(1);
    ASSERT_TRUE(ok);
    EXPECT_EQ(first, 0);
    ASSERT_EQ(result_data.series.size(), 1) << "data stays readable without its time";
    EXPECT_EQ(result_data.series[0].at<float>(0), 1.0f);
    EXPECT_FALSE(channel_state.time_of(1, 0, {}).has_value());
}

/// @brief it should drop a clock that the program does not name once no channel has its
/// newest series on the clock.
TEST(ChannelStateTest, FlushInto_DropsAClockThatEveryChannelLeft) {
    auto channel_state = state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = ::x::telem::FLOAT32_T},
            {.key = 2, .data_type = ::x::telem::FLOAT32_T},
        }
    );
    const auto write = [&](const std::uint32_t clock,
                           const std::vector<std::uint32_t> &keys) {
        ::x::telem::Frame frame(
            clock,
            clocked(::x::telem::Series(static_cast<int64_t>(100)), clock)
        );
        for (const auto key: keys)
            frame.emplace(key, clocked(::x::telem::Series(1.0f), clock));
        channel_state.ingest(frame);
        ::x::telem::Frame out;
        channel_state.flush_into(out, FLUSH_NOW);
    };
    write(8, {1, 2});
    write(9, {1});
    EXPECT_TRUE(channel_state.read_value(8).second)
        << "channel 2 has its newest series on the clock";
    EXPECT_TRUE(channel_state.time_of(2, 0, {}).has_value());
    write(9, {2});
    EXPECT_FALSE(channel_state.read_value(8).second);
    EXPECT_TRUE(channel_state.read_value(9).second);
}

/// @brief it should keep a clock that a digest or a group names while no channel is on
/// it.
TEST(ChannelStateTest, FlushInto_KeepsAClockThatTheProgramNames) {
    const auto expect_kept = [](State channel_state) {
        channel_state.ingest(
            ::x::telem::Frame(
                2,
                clocked(::x::telem::Series(static_cast<int64_t>(100)), 2)
            )
        );
        ::x::telem::Frame out;
        channel_state.flush_into(out, FLUSH_NOW);
        EXPECT_TRUE(channel_state.read_value(2).second);
    };
    expect_kept(state_of(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 2}}
    ));
    expect_kept(State(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T}},
        std::vector<Group>{{.channels = {1}, .clock = 2}}
    ));
}

/// @brief it should number the buffered series of a channel in the order the program
/// ingested them, through a flush and a reset.
TEST(ChannelStateTest, ReadSeries_GivesTheIngestNumberOfTheFirstBufferedSeries) {
    auto channel_state = state_of(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 0}}
    );
    for (const float v: {1.0f, 2.0f, 3.0f})
        channel_state.ingest(::x::telem::Frame(1, ::x::telem::Series(v)));
    EXPECT_EQ(channel_state.read_series(1).first, 0);
    ::x::telem::Frame out;
    channel_state.flush_into(out, FLUSH_NOW);
    const auto flushed = channel_state.read_series(1);
    EXPECT_EQ(flushed.first, 2);
    ASSERT_EQ(flushed.data.series.size(), 1);
    EXPECT_EQ(flushed.data.series[0].at<float>(0), 3.0f);
    channel_state.reset();
    const auto cleared = channel_state.read_series(1);
    EXPECT_FALSE(cleared.ok);
    EXPECT_EQ(cleared.first, 3);
    channel_state.ingest(::x::telem::Frame(1, ::x::telem::Series(4.0f)));
    EXPECT_EQ(channel_state.read_series(1).first, 3);
}

/// @brief it should count the most series that one channel got since the reads were
/// cleared, and keep each of them through a flush of the writes alone.
TEST(ChannelStateTest, MostAdded_CountsUntilTheReadsAreCleared) {
    auto channel_state = state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 0},
            {.key = 2, .data_type = ::x::telem::FLOAT32_T, .index = 0}
        }
    );
    EXPECT_EQ(channel_state.most_added(), 0);
    // The program does not name channel 3.
    for (const types::ChannelKey key: {3, 3, 3, 3, 1, 2, 1, 1})
        channel_state.ingest(::x::telem::Frame(key, ::x::telem::Series(1.0f)));
    EXPECT_EQ(channel_state.most_added(), 3);
    ::x::telem::Frame out;
    channel_state.flush_writes(out, FLUSH_NOW);
    EXPECT_EQ(channel_state.most_added(), 3);
    EXPECT_EQ(channel_state.read_series(1).data.series.size(), 3);
    channel_state.clear_reads(FLUSH_NOW);
    EXPECT_EQ(channel_state.most_added(), 0);
    EXPECT_EQ(channel_state.read_series(1).data.series.size(), 1);
    channel_state.ingest(::x::telem::Frame(1, ::x::telem::Series(2.0f)));
    EXPECT_EQ(channel_state.most_added(), 1);
    channel_state.reset();
    EXPECT_EQ(channel_state.most_added(), 0);
}

/// @brief it should give a series the part of a longer time series of its clock that
/// holds its alignments.
TEST(ChannelStateTest, TimeOf_SlicesTheTimeSeriesThatHoldsTheSeries) {
    auto channel_state = state_of(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 2}}
    );
    auto data = clocked(::x::telem::Series(std::vector<float>{1.0f, 2.0f}), 2);
    data.alignment = ::x::telem::Alignment(1);
    channel_state.ingest(::x::telem::Frame(1, std::move(data)));
    channel_state.ingest(
        ::x::telem::Frame(
            2,
            clocked(::x::telem::Series(std::vector<int64_t>{10, 20, 30, 40}), 2)
        )
    );
    const auto time = channel_state.time_of(1, 0, {});
    ASSERT_TRUE(time.has_value());
    EXPECT_EQ(time.value().series.values<int64_t>(), (std::vector<int64_t>{20, 30}));
    EXPECT_EQ(time.value().series.alignment, ::x::telem::Alignment(1));
}

/// @brief it should give a sample that no cycle asked about the stamp of the cycle that
/// ingested it, and a newer sample its own.
TEST(ChannelStateTest, ReadStamp_GivesTheCycleOfTheArrival) {
    auto channel_state = state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = ::x::telem::FLOAT32_T, .is_virtual = true}
        }
    );
    const auto flush = [&channel_state](const std::int64_t now) {
        ::x::telem::Frame out;
        channel_state.flush_into(out, ::x::telem::Timestamp(now));
    };
    channel_state.set_reserve_stamps(
        runtime::testutil::reserve_stamps(::x::telem::Timestamp(900))
    );
    channel_state.ingest(
        ::x::telem::Frame(1, ::x::telem::Series(std::vector<float>{1.0f, 2.0f}))
    );
    flush(100);
    flush(200);
    EXPECT_EQ(channel_state.read_stamp(1), ::x::telem::Timestamp(100));
    flush(300);
    EXPECT_EQ(channel_state.read_stamp(1), ::x::telem::Timestamp(100));
    channel_state.ingest(
        ::x::telem::Frame(1, ::x::telem::Series(std::vector<float>{3.0f}))
    );
    flush(400);
    EXPECT_EQ(channel_state.read_stamp(1), ::x::telem::Timestamp(400));
    channel_state.ingest(
        ::x::telem::Frame(1, ::x::telem::Series(std::vector<float>{4.0f}))
    );
    EXPECT_EQ(channel_state.read_stamp(1), ::x::telem::Timestamp(900));
    flush(950);
    EXPECT_EQ(channel_state.read_stamp(1), ::x::telem::Timestamp(900));
}

/// @brief it should make the arrival stamps of a series once and give the same ones on
/// each ask, until a reset drops the series.
TEST(ChannelStateTest, TimeOf_MakesArrivalStampsOnce) {
    auto channel_state = state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = ::x::telem::FLOAT32_T, .is_virtual = true}
        }
    );
    channel_state.ingest(
        ::x::telem::Frame(1, ::x::telem::Series(std::vector<float>{1.0f, 2.0f}))
    );
    const auto first = channel_state.time_of(
        1,
        0,
        runtime::testutil::reserve_stamps(::x::telem::Timestamp(50))
    );
    ASSERT_TRUE(first.has_value());
    EXPECT_TRUE(first.value().arrival);
    EXPECT_EQ(first.value().series.values<int64_t>(), (std::vector<int64_t>{50, 51}));
    const auto again = channel_state.time_of(
        1,
        0,
        runtime::testutil::reserve_stamps(::x::telem::Timestamp(90))
    );
    ASSERT_TRUE(again.has_value());
    EXPECT_EQ(again.value().series.values<int64_t>(), (std::vector<int64_t>{50, 51}));
    channel_state.set_reserve_stamps(
        runtime::testutil::reserve_stamps(::x::telem::Timestamp(90))
    );
    EXPECT_EQ(channel_state.read_stamp(1), ::x::telem::Timestamp(51));
    channel_state.reset();
    EXPECT_FALSE(channel_state.time_of(1, 0, {}).has_value());
    EXPECT_EQ(channel_state.read_stamp(1), ::x::telem::Timestamp(0));
}

/// @brief it should give no time for a position past the buffered series.
TEST(ChannelStateTest, TimeOf_GivesNoTimePastTheBufferedSeries) {
    auto channel_state = state_of(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 2}}
    );
    EXPECT_FALSE(channel_state.time_of(1, 0, {}).has_value());
    channel_state.ingest(::x::telem::Frame(1, clocked(::x::telem::Series(1.0f), 2)));
    EXPECT_FALSE(channel_state.time_of(1, 1, {}).has_value());
}

TEST(ChannelStateTest, WriteSeries_RoundTripsViaReadSeries) {
    auto channel_state = state_of(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 2}}
    );

    auto data = ::x::mem::make_local_shared<::x::telem::Series>(
        std::vector<float>{5.0f, 6.0f}
    );
    auto time = ::x::mem::make_local_shared<::x::telem::Series>(
        std::vector<int64_t>{300, 400}
    );
    ASSERT_NIL(channel_state.write_series(1, data, time));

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
    auto channel_state = state_of(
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

/// @brief it should stamp a first body write at a now below zero.
TEST(ChannelStateTest, StampIndexes_FirstBodyWriteAtANowBelowZero) {
    auto state = state_of(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 2}}
    );
    state.write_channel_f32(1, 1.0f);
    x::telem::Frame out;
    state.flush_into(out, x::telem::Timestamp(-100));
    EXPECT_EQ(out.at<int64_t>(2, 0), -100);
}

TEST(ChannelStateTest, StampIndexes_GroupMembersStartTogether) {
    auto channel_state = state_of(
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
    auto channel_state = state_of(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 2}}
    );
    const auto data = ::x::mem::make_local_shared<::x::telem::Series>(
        std::vector<float>{5.0f, 6.0f}
    );
    const auto time = ::x::mem::make_local_shared<::x::telem::Series>(
        std::vector<int64_t>{300, 400}
    );
    ASSERT_NIL(channel_state.write_series(1, data, time));

    x::telem::Frame out;
    const auto highest = channel_state.flush_into(out, FLUSH_NOW);

    ASSERT_TRUE(out.contains(2));
    EXPECT_EQ(out.at<int64_t>(2, 0), 300);
    EXPECT_EQ(out.at<int64_t>(2, 1), 400);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

TEST(ChannelStateTest, StampIndexes_SkipsVirtualChannelWithNoIndex) {
    auto channel_state = state_of(
        std::vector<Digest>{
            {.key = 7,
             .data_type = ::x::telem::FLOAT64_T,
             .index = 0,
             .is_virtual = true}
        }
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
    ASSERT_NIL(state.write_value(
        key,
        x::mem::make_local_shared<x::telem::Series>(std::vector<float>{value}),
        x::mem::make_local_shared<x::telem::Series>(
            std::vector<x::telem::Timestamp>{x::telem::Timestamp(stamp)}
        )
    ));
}

/// @brief a state with one FLOAT32 channel (1) alone on its index (2).
State alone_on_index() {
    return state_of(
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

/// @brief it should stamp a sample with the time that a function writes to the index,
/// later than now.
TEST(ChannelStateTest, IndexWrite_StampsSampleWithTheWrittenTime) {
    auto state = state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = x::telem::FLOAT64_T, .index = 2},
            {.key = 2, .data_type = x::telem::TIMESTAMP_T, .index = 2},
        }
    );
    state.write_channel_i64(2, LATER);
    state.write_channel_f64(1, 1.5);
    x::telem::Frame out;
    state.flush_into(out, FLUSH_NOW);
    ASSERT_EQ(series_of(out, 1).size(), 1);
    EXPECT_EQ(out.at<double>(1, 0), 1.5);
    ASSERT_EQ(series_of(out, 2).size(), 1);
    EXPECT_EQ(out.at<int64_t>(2, 0), LATER);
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

/// @brief it should start a group after the last timestamp of the shared index.
TEST(ChannelStateTest, MixedWrites_GroupStartsAfterLastStampOfIndex) {
    auto state = state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 2},
            {.key = 3, .data_type = ::x::telem::FLOAT32_T, .index = 2}
        }
    );
    write_stamped(state, 1, 1.0f, LATER);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    state.write_channel_f32(1, 2.0f);
    state.write_channel_f32(1, 3.0f);
    state.write_channel_f32(3, 4.0f);
    state.write_channel_f32(3, 5.0f);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<int64_t>(2, 0), LATER + 1);
    EXPECT_EQ(out.at<int64_t>(2, 1), LATER + 2);
    EXPECT_EQ(highest.nanoseconds(), LATER + 2);
}

/// @brief it should start a group after the timestamps an earlier group supplied.
TEST(ChannelStateTest, MixedWrites_GroupStartsAfterSuppliedGroupStamps) {
    auto state = state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 2},
            {.key = 3, .data_type = ::x::telem::FLOAT32_T, .index = 2}
        }
    );
    write_stamped(state, 1, 1.0f, LATER);
    write_stamped(state, 3, 2.0f, LATER);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    state.write_channel_f32(1, 3.0f);
    state.write_channel_f32(3, 4.0f);
    x::telem::Frame out;
    state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<int64_t>(2, 0), LATER + 1);
}

/// @brief it should stamp a channel alone after the timestamps a group supplied.
TEST(ChannelStateTest, MixedWrites_AloneStartsAfterSuppliedGroupStamps) {
    auto state = state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 2},
            {.key = 3, .data_type = ::x::telem::FLOAT32_T, .index = 2}
        }
    );
    write_stamped(state, 1, 1.0f, LATER);
    write_stamped(state, 3, 2.0f, LATER);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    state.write_channel_f32(1, 3.0f);
    x::telem::Frame out;
    state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<int64_t>(2, 0), LATER + 1);
}

TEST(ChannelStateTest, MixedWrites_OrdersStringChannelByTimeThenWriteOrder) {
    auto state = state_of(
        std::vector<Digest>{
            {.key = 7, .data_type = x::telem::STRING_T, .index = 8},
        }
    );
    const auto write_string = [&state](const std::string &value, int64_t stamp) {
        ASSERT_NIL(state.write_value(
            7,
            x::mem::make_local_shared<x::telem::Series>(value),
            x::mem::make_local_shared<x::telem::Series>(
                std::vector<x::telem::Timestamp>{x::telem::Timestamp(stamp)}
            )
        ));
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

/// @brief it should move each repeat in a later cycle 1ns after the one before.
TEST(ChannelStateTest, RepeatedStamps_MovesEachRepeatInALaterCycle) {
    auto state = alone_on_index();
    for (int64_t i = 0; i < 3; i++) {
        write_stamped(state, 1, 1.0f, SUPPLIED);
        x::telem::Frame out;
        const auto highest = state.flush_into(out, FLUSH_NOW);
        EXPECT_EQ(out.at<int64_t>(2, 0), SUPPLIED + i);
        EXPECT_EQ(highest.nanoseconds(), 0);
    }
}

/// @brief it should keep a stamp that falls below the last one.
TEST(ChannelStateTest, RepeatedStamps_KeepsAStampThatFalls) {
    auto state = alone_on_index();
    for (int i = 0; i < 2; i++) {
        write_stamped(state, 1, 1.0f, SUPPLIED);
        x::telem::Frame frame;
        state.flush_into(frame, FLUSH_NOW);
    }
    write_stamped(state, 1, 2.0f, SUPPLIED - 1);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<int64_t>(2, 0), SUPPLIED - 1);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

/// @brief it should move a new stamp that the moved ones reached.
TEST(ChannelStateTest, RepeatedStamps_MovesANewStampThatTheMovedOnesReached) {
    auto state = alone_on_index();
    for (int i = 0; i < 2; i++) {
        write_stamped(state, 1, 1.0f, SUPPLIED);
        x::telem::Frame frame;
        state.flush_into(frame, FLUSH_NOW);
    }
    write_stamped(state, 1, 2.0f, SUPPLIED + 1);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<int64_t>(2, 0), SUPPLIED + 2);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

/// @brief it should keep a stamp that passes the last one.
TEST(ChannelStateTest, RepeatedStamps_KeepsAStampThatPassesTheLastOne) {
    auto state = alone_on_index();
    write_stamped(state, 1, 1.0f, SUPPLIED);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    write_stamped(state, 1, 2.0f, SUPPLIED + 1);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<int64_t>(2, 0), SUPPLIED + 1);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

/// @brief it should move only the samples that repeat.
TEST(ChannelStateTest, RepeatedStamps_MovesOnlyTheSamplesThatRepeat) {
    auto state = alone_on_index();
    write_stamped(state, 1, 0.0f, SUPPLIED);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    write_stamped(state, 1, 1.0f, SUPPLIED);
    write_stamped(state, 1, 2.0f, SUPPLIED);
    write_stamped(state, 1, 3.0f, SUPPLIED + 10);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<float>(1, 0), 1.0f);
    EXPECT_EQ(out.at<float>(1, 1), 2.0f);
    EXPECT_EQ(out.at<float>(1, 2), 3.0f);
    EXPECT_EQ(out.at<int64_t>(2, 0), SUPPLIED + 1);
    EXPECT_EQ(out.at<int64_t>(2, 1), SUPPLIED + 2);
    EXPECT_EQ(out.at<int64_t>(2, 2), SUPPLIED + 10);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

/// @brief it should stamp a body write after a stamp it moved.
TEST(ChannelStateTest, RepeatedStamps_BodyWriteGoesAfterAMovedStamp) {
    auto state = alone_on_index();
    for (int i = 0; i < 2; i++) {
        write_stamped(state, 1, 1.0f, FLUSH_NOW.nanoseconds());
        x::telem::Frame frame;
        state.flush_into(frame, FLUSH_NOW);
    }
    state.write_channel_f32(1, 2.0f);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<int64_t>(2, 0), FLUSH_NOW.nanoseconds() + 2);
    EXPECT_EQ(highest.nanoseconds(), FLUSH_NOW.nanoseconds() + 2);
}

/// @brief it should move a stamp below the time of an earlier body write.
TEST(ChannelStateTest, RepeatedStamps_MovesAStampBelowAnEarlierBodyWrite) {
    const auto now = FLUSH_NOW.nanoseconds();
    auto state = alone_on_index();
    const auto cycle = [&](const int64_t supplied) {
        write_stamped(state, 1, 1.0f, supplied);
        x::telem::Frame out;
        state.flush_into(out, FLUSH_NOW);
        return out.at<int64_t>(2, 0);
    };
    cycle(SUPPLIED);
    state.write_channel_f32(1, 2.0f);
    x::telem::Frame frame;
    state.flush_into(frame, FLUSH_NOW);
    EXPECT_EQ(cycle(SUPPLIED), now + 1);
    EXPECT_EQ(cycle(now - 5), now + 2);
    EXPECT_EQ(cycle(now + 10), now + 10);
}

/// @brief it should keep a stamp below one supplied before a body write.
TEST(ChannelStateTest, RepeatedStamps_KeepsAFallAcrossABodyWrite) {
    auto state = alone_on_index();
    write_stamped(state, 1, 1.0f, SUPPLIED);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    state.write_channel_f32(1, 2.0f);
    x::telem::Frame second;
    state.flush_into(second, FLUSH_NOW);
    write_stamped(state, 1, 3.0f, SUPPLIED - 1);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<int64_t>(2, 0), SUPPLIED - 1);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

/// @brief it should move a stamp below the body writes of a mixed cycle.
TEST(ChannelStateTest, RepeatedStamps_MovesAStampBelowAMixedCycle) {
    const auto now = FLUSH_NOW.nanoseconds();
    auto state = alone_on_index();
    state.write_channel_f32(1, 1.0f);
    state.write_channel_f32(1, 2.0f);
    write_stamped(state, 1, 3.0f, SUPPLIED);
    x::telem::Frame mixed;
    const auto highest = state.flush_into(mixed, FLUSH_NOW);
    EXPECT_EQ(mixed.at<int64_t>(2, 0), SUPPLIED);
    EXPECT_EQ(mixed.at<int64_t>(2, 1), now);
    EXPECT_EQ(mixed.at<int64_t>(2, 2), now + 1);
    EXPECT_EQ(highest.nanoseconds(), now + 1);
    write_stamped(state, 1, 4.0f, SUPPLIED);
    x::telem::Frame out;
    state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<int64_t>(2, 0), now + 2);
}

/// @brief it should keep a first stamp of zero.
TEST(ChannelStateTest, RepeatedStamps_KeepsAFirstStampOfZero) {
    auto state = alone_on_index();
    for (int64_t i = 0; i < 2; i++) {
        write_stamped(state, 1, 1.0f, 0);
        x::telem::Frame out;
        const auto highest = state.flush_into(out, FLUSH_NOW);
        EXPECT_EQ(out.at<int64_t>(2, 0), i);
        EXPECT_EQ(highest.nanoseconds(), 0);
    }
}

/// @brief it should keep a first stamp of zero beside a body write.
TEST(ChannelStateTest, RepeatedStamps_KeepsAFirstStampOfZeroBesideABodyWrite) {
    auto state = alone_on_index();
    write_stamped(state, 1, 1.0f, 0);
    state.write_channel_f32(1, 2.0f);
    x::telem::Frame out;
    state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<int64_t>(2, 0), 0);
    EXPECT_EQ(out.at<int64_t>(2, 1), FLUSH_NOW.nanoseconds());
}

/// @brief it should keep a fall below a supplied stamp of zero.
TEST(ChannelStateTest, RepeatedStamps_KeepsAFallBelowASuppliedZero) {
    auto state = alone_on_index();
    for (const int64_t stamp: {-10, 0}) {
        write_stamped(state, 1, 1.0f, stamp);
        x::telem::Frame out;
        state.flush_into(out, FLUSH_NOW);
        EXPECT_EQ(out.at<int64_t>(2, 0), stamp);
    }
    write_stamped(state, 1, 2.0f, -5);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<int64_t>(2, 0), -5);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

/// @brief it should move a first supplied stamp below a body write to 1ns after it.
TEST(ChannelStateTest, RepeatedStamps_MovesAFirstSuppliedStampBelowABodyWrite) {
    const auto now = FLUSH_NOW.nanoseconds();
    auto state = alone_on_index();
    state.write_channel_f32(1, 1.0f);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    EXPECT_EQ(first.at<int64_t>(2, 0), now);
    write_stamped(state, 1, 2.0f, -5);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<int64_t>(2, 0), now + 1);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

/// @brief it should not count a stamp that Arc made at zero as supplied.
TEST(ChannelStateTest, RepeatedStamps_DoesNotCountAStampMadeAtZeroAsSupplied) {
    const auto zero = x::telem::Timestamp(0);
    auto state = alone_on_index();
    state.write_channel_f32(1, 1.0f);
    x::telem::Frame first;
    state.flush_into(first, zero);
    EXPECT_EQ(first.at<int64_t>(2, 0), 0);
    write_stamped(state, 1, 2.0f, -5);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, zero);
    EXPECT_EQ(out.at<int64_t>(2, 0), 1);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

/// @brief it should not return a repeat of a device whose clock is ahead, so a body
/// write to another index keeps the time of its cycle.
TEST(ChannelStateTest, RepeatedStamps_DoesNotReturnARepeatAheadOfNow) {
    const auto ahead = (FLUSH_NOW + 5 * x::telem::SECOND).nanoseconds();
    auto state = state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 2},
            {.key = 3, .data_type = ::x::telem::FLOAT32_T, .index = 4}
        }
    );
    for (int64_t i = 0; i < 2; i++) {
        const auto now = FLUSH_NOW + i * x::telem::SECOND;
        write_stamped(state, 1, 1.0f, ahead);
        state.write_channel_f32(3, 2.0f);
        x::telem::Frame out;
        const auto highest = state.flush_into(out, now);
        EXPECT_EQ(out.at<int64_t>(2, 0), ahead + i);
        EXPECT_EQ(out.at<int64_t>(4, 0), now.nanoseconds());
        EXPECT_EQ(highest, now);
    }
}

/// @brief it should not count a stamp at now as supplied.
TEST(ChannelStateTest, RepeatedStamps_DoesNotCountAStampAtNowAsSupplied) {
    const auto now = FLUSH_NOW.nanoseconds();
    auto state = alone_on_index();
    write_stamped(state, 1, 1.0f, now);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    write_stamped(state, 1, 2.0f, now - 5);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<int64_t>(2, 0), now + 1);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

/// @brief it should move a stamp at now past those of a device whose clock is ahead.
TEST(ChannelStateTest, RepeatedStamps_MovesAStampAtNowPastAClockAhead) {
    const auto ahead = (FLUSH_NOW + 5 * x::telem::SECOND).nanoseconds();
    auto state = alone_on_index();
    write_stamped(state, 1, 1.0f, ahead);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    write_stamped(state, 1, 2.0f, FLUSH_NOW.nanoseconds());
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<int64_t>(2, 0), ahead + 1);
    EXPECT_EQ(highest.nanoseconds(), ahead + 1);
}

/// @brief it should move a stamp below one that the clock of an earlier cycle gave to a
/// node.
TEST(ChannelStateTest, RepeatedStamps_MovesAStampBelowAReservedOne) {
    const auto now = FLUSH_NOW.nanoseconds();
    auto state = alone_on_index();
    state.set_reserved(x::telem::Timestamp(now + 2));
    write_stamped(state, 1, 1.0f, now + 2);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    EXPECT_EQ(first.at<int64_t>(2, 0), now + 2);
    state.set_reserved(x::telem::Timestamp(0));
    write_stamped(state, 1, 2.0f, SUPPLIED);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<int64_t>(2, 0), now + 3);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

/// @brief it should keep a stamp below one after the last that a cycle reserved.
TEST(ChannelStateTest, RepeatedStamps_KeepsAFallBelowAStampAfterTheReservedOnes) {
    const auto now = FLUSH_NOW.nanoseconds();
    auto state = alone_on_index();
    state.set_reserved(x::telem::Timestamp(now + 2));
    write_stamped(state, 1, 1.0f, now + 3);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    write_stamped(state, 1, 2.0f, SUPPLIED);
    x::telem::Frame out;
    state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<int64_t>(2, 0), SUPPLIED);
}

/// @brief it should forget the last stamp on a reset.
TEST(ChannelStateTest, RepeatedStamps_ResetForgetsTheLastStamp) {
    auto state = alone_on_index();
    for (int i = 0; i < 2; i++) {
        write_stamped(state, 1, 1.0f, SUPPLIED);
        x::telem::Frame out;
        state.flush_into(out, FLUSH_NOW);
        EXPECT_EQ(out.at<int64_t>(2, 0), SUPPLIED);
        state.reset();
    }
}

/// @brief it should keep a fall below a supplied stamp of zero on a shared index.
TEST(ChannelStateTest, RepeatedStamps_KeepsAFallBelowASuppliedZeroOnASharedIndex) {
    auto state = state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 2},
            {.key = 3, .data_type = ::x::telem::FLOAT32_T, .index = 2}
        }
    );
    write_stamped(state, 1, 1.0f, -10);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    write_stamped(state, 1, 2.0f, 0);
    state.write_channel_f32(3, 9.0f);
    x::telem::Frame second;
    state.flush_into(second, FLUSH_NOW);
    EXPECT_EQ(second.at<int64_t>(2, 0), 0);
    write_stamped(state, 1, 3.0f, -5);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<int64_t>(2, 0), -5);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

/// @brief it should move a repeat on an index that two channels share.
TEST(ChannelStateTest, RepeatedStamps_MovesARepeatOnASharedIndex) {
    auto state = state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 2},
            {.key = 3, .data_type = ::x::telem::FLOAT32_T, .index = 2}
        }
    );
    write_stamped(state, 1, 1.0f, SUPPLIED);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    write_stamped(state, 3, 2.0f, SUPPLIED);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<int64_t>(2, 0), SUPPLIED + 1);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

/// @brief it should move a stamp below an earlier body write on a shared index.
TEST(ChannelStateTest, RepeatedStamps_MovesAStampBelowABodyWriteOnASharedIndex) {
    const auto now = FLUSH_NOW.nanoseconds();
    auto state = state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 2},
            {.key = 3, .data_type = ::x::telem::FLOAT32_T, .index = 2}
        }
    );
    for (const types::ChannelKey key: {1, 3}) {
        state.write_channel_f32(key, 1.0f);
        state.write_channel_f32(key, 2.0f);
    }
    x::telem::Frame first;
    const auto highest = state.flush_into(first, FLUSH_NOW);
    EXPECT_EQ(first.at<int64_t>(2, 0), now);
    EXPECT_EQ(first.at<int64_t>(2, 1), now + 1);
    EXPECT_EQ(highest.nanoseconds(), now + 1);
    write_stamped(state, 1, 3.0f, SUPPLIED);
    x::telem::Frame out;
    state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<int64_t>(2, 0), now + 2);
}

/// @brief it should move repeats on a shared index in one cycle and across cycles.
TEST(ChannelStateTest, RepeatedStamps_MovesRepeatsOnASharedIndexInOneCycle) {
    auto state = state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = ::x::telem::FLOAT32_T, .index = 2},
            {.key = 3, .data_type = ::x::telem::FLOAT32_T, .index = 2}
        }
    );
    for (int64_t i = 0; i < 2; i++) {
        state.write_channel_f32(3, 3.0f);
        state.write_channel_f32(3, 4.0f);
        write_stamped(state, 1, 1.0f, SUPPLIED);
        write_stamped(state, 1, 2.0f, SUPPLIED);
        x::telem::Frame out;
        state.flush_into(out, FLUSH_NOW);
        ASSERT_EQ(series_of(out, 1).size(), 2);
        ASSERT_EQ(series_of(out, 3).size(), 2);
        ASSERT_EQ(series_of(out, 2).size(), 2);
        EXPECT_EQ(out.at<int64_t>(2, 0), SUPPLIED + 2 * i);
        EXPECT_EQ(out.at<int64_t>(2, 1), SUPPLIED + 2 * i + 1);
    }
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
        const auto actual_highest = state.flush_into(out, x::telem::Timestamp(now));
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
        state.flush_into(next, x::telem::Timestamp(now + 1));
        ASSERT_EQ(series_of(next, 2).at<int64_t>(0), std::max(now + 1, last + 1));
    }
}

/// @brief A write node carrying its channel config but missing the data input
/// must fail at construction.
TEST(ChannelWriteConstructionTest, ErrorsWhenInputMissing) {
    const auto f = testutil::fixture_of(
        testutil::make_node(
            "write",
            "write",
            {testutil::param("channel", types::Kind::U32, static_cast<uint32_t>(10))},
            {testutil::param(ir::default_output_param, types::Kind::U8)}
        )
    );
    channels::Module module(nullptr, nullptr);
    ASSERT_OCCURRED_AS_P(module.create(f.make_config()), x::errors::NOT_FOUND);
}

TEST(ChannelModuleTest, ErrorsWhenSinkHasNeitherChannelKeyNorBindingEdge) {
    const auto f = testutil::fixture_of(testutil::make_node("sink", "write", {}, {}));
    channels::Module module(nullptr, nullptr);
    ASSERT_OCCURRED_AS_P(module.create(f.make_config()), x::errors::VALIDATION);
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
        state(std::make_shared<State>(state_of(digests))),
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

const std::string_view CONVERT_WAT = R"wat(
(module
  (import "channels" "read_f32" (func $read_f32 (param i32) (result f32)))
  (import "channels" "read_u8" (func $read_u8 (param i32) (result i32)))
  (import "channels" "read_str" (func $read_str (param i32) (result i32)))
  (import "channels" "write_i64" (func $write_i64 (param i32 i64)))

  (func (export "read_f32") (param i32) (result f32)
    (call $read_f32 (local.get 0)))
  (func (export "read_u8") (param i32) (result i32)
    (call $read_u8 (local.get 0)))
  (func (export "read_str") (param i32) (result i32)
    (call $read_str (local.get 0)))
  (func (export "write_i64") (param i32 i64)
    (call $write_i64 (local.get 0) (local.get 1)))
)
)wat";

/// @brief returns a frame that holds s for channel key.
::x::telem::Frame frame_of(const types::ChannelKey key, ::x::telem::Series s) {
    ::x::telem::Frame frame(1);
    frame.emplace(key, std::move(s));
    return frame;
}

/// @brief it should read the last sample of a series of another type as the type of
/// the read.
TEST(ChannelReadTest, ReadsSampleOfAnotherType) {
    WasmFixture f(
        std::string(CONVERT_WAT),
        {{5, ::x::telem::FLOAT32_T, 0, false, "level"}}
    );
    f.state->ingest(frame_of(5, ::x::telem::Series(std::vector<int64_t>{3, 9})));
    const auto
        result = f.get("read_f32").call(f.store, {wasmtime::Val(int32_t{5})}).unwrap();
    EXPECT_FLOAT_EQ(result[0].f32(), 9.0F);
}

/// @brief it should read a uuid series as the canonical text of its last value.
TEST(ChannelReadTest, ReadsUUIDAsText) {
    WasmFixture f(
        std::string(CONVERT_WAT),
        {{6, ::x::telem::UUID_T, 0, false, "run_id"}}
    );
    const auto id = ::x::uuid::create();
    ::x::telem::Series ids(::x::telem::UUID_T, 2);
    ids.write(::x::uuid::create().data(), 1);
    ids.write(id.data(), 1);
    f.state->ingest(frame_of(6, std::move(ids)));
    const auto
        result = f.get("read_str").call(f.store, {wasmtime::Val(int32_t{6})}).unwrap();
    EXPECT_EQ(f.str_state->get(static_cast<uint32_t>(result[0].i32())), id.to_string());
}

/// @brief it should trap a read of a sample out of the range of the type of the read,
/// and name the channel.
TEST(ChannelReadTest, TrapsOutOfRangeRead) {
    WasmFixture f(
        std::string(CONVERT_WAT),
        {{5, ::x::telem::INT64_T, 0, false, "level"}}
    );
    f.state->ingest(frame_of(5, ::x::telem::Series(static_cast<int64_t>(300))));
    const auto result = f.get("read_u8").call(f.store, {wasmtime::Val(int32_t{5})});
    ASSERT_FALSE(static_cast<bool>(result));
    const auto message = result.err_ref().message();
    EXPECT_NE(
        message.find(
            "channel level (5): value 300 of an int64 series is out of range of uint8"
        ),
        std::string::npos
    ) << message;
}

/// @brief it should read the last sample of a number series as a bool that is true
/// unless the sample is 0.
TEST(ChannelReadTest, ReadsNumberAsBool) {
    WasmFixture f(
        std::string(BOOL_CHANNEL_WAT),
        {{9, ::x::telem::FLOAT64_T, 0, false, "flow"}}
    );
    f.state->ingest(frame_of(9, ::x::telem::Series(std::vector<double>{0.0, 2.5})));
    EXPECT_EQ(f.read_bool(9), 1);
    f.state->ingest(frame_of(9, ::x::telem::Series(std::vector<double>{2.5, 0.0})));
    EXPECT_EQ(f.read_bool(9), 0);
}

/// @brief it should trap a bool read of a text series, and name the channel.
TEST(ChannelReadTest, TrapsBoolReadOfText) {
    WasmFixture f(
        std::string(BOOL_CHANNEL_WAT),
        {{9, ::x::telem::STRING_T, 0, false, "note"}}
    );
    f.state->ingest(frame_of(9, ::x::telem::Series(std::vector<std::string>{"open"})));
    const auto result = f.get("read_bool").call(f.store, {wasmtime::Val(int32_t{9})});
    ASSERT_FALSE(static_cast<bool>(result));
    const auto message = result.err_ref().message();
    EXPECT_NE(
        message.find("channel note (9): cannot convert a string series to boolean"),
        std::string::npos
    ) << message;
}

/// @brief it should return a channel once when its samples lose their fraction, and
/// again after a reset.
TEST(ChannelTruncationTest, ReturnsAChannelOnce) {
    WasmFixture f(
        std::string(CONVERT_WAT),
        {{7, ::x::telem::INT64_T, 0, false, "valve"}}
    );
    const auto ingest = [&](::x::telem::Series s) {
        f.state->ingest(frame_of(7, std::move(s)));
    };
    ingest(::x::telem::Series(std::vector<std::int64_t>{1}));
    EXPECT_TRUE(f.state->take_truncations().empty());
    ingest(::x::telem::Series(std::vector<float>{2.5F}));
    ingest(::x::telem::Series(std::vector<float>{2.5F}));
    const auto truncations = f.state->take_truncations();
    ASSERT_EQ(truncations.size(), 1);
    EXPECT_EQ(truncations[0].channel, "channel valve (7)");
    EXPECT_EQ(truncations[0].from, ::x::telem::FLOAT32_T);
    EXPECT_EQ(truncations[0].to, ::x::telem::INT64_T);
    ingest(::x::telem::Series(std::vector<float>{2.5F}));
    EXPECT_TRUE(f.state->take_truncations().empty());
    (*f.state).reset();
    ingest(::x::telem::Series(std::vector<float>{2.5F}));
    EXPECT_EQ(f.state->take_truncations().size(), 1);
}

/// @brief it should skip a float channel and a channel in no digest.
TEST(ChannelTruncationTest, SkipsAFloatAndAnUnknownChannel) {
    WasmFixture f(
        std::string(CONVERT_WAT),
        {{7, ::x::telem::FLOAT32_T, 0, false, "valve"}}
    );
    f.state->ingest(frame_of(7, ::x::telem::Series(std::vector<double>{2.5})));
    f.state->ingest(frame_of(9, ::x::telem::Series(std::vector<double>{2.5})));
    EXPECT_TRUE(f.state->take_truncations().empty());
}

/// @brief it should convert a write to the data type of its channel.
TEST(ChannelWriteTest, ConvertsToTheTypeOfTheChannel) {
    WasmFixture f(
        std::string(CONVERT_WAT),
        {{7, ::x::telem::FLOAT32_T, 0, false, "valve"}}
    );
    (void) f.get("write_i64")
        .call(f.store, {wasmtime::Val(int32_t{7}), wasmtime::Val(int64_t{5})})
        .unwrap();
    ::x::telem::Frame out;
    f.state->flush_into(out, FLUSH_NOW);
    ASSERT_TRUE(out.contains(7));
    EXPECT_EQ(out.series->at(0).data_type(), ::x::telem::FLOAT32_T);
    EXPECT_FLOAT_EQ(out.at<float>(7, 0), 5.0F);
    ASSERT_NIL(f.state->take_write_error());
}

/// @brief it should drop a write out of the range of the type of its channel, and
/// hold the error until it is taken.
TEST(ChannelWriteTest, DropsOutOfRangeWrite) {
    WasmFixture f(
        std::string(CONVERT_WAT),
        {{8, ::x::telem::UINT8_T, 0, false, "valve"}}
    );
    (void) f.get("write_i64")
        .call(f.store, {wasmtime::Val(int32_t{8}), wasmtime::Val(int64_t{300})})
        .unwrap();
    ::x::telem::Frame out;
    f.state->flush_into(out, FLUSH_NOW);
    EXPECT_FALSE(out.contains(8));
    const auto err = f.state->take_write_error();
    ASSERT_OCCURRED_AS(err, ::x::telem::OUT_OF_RANGE);
    EXPECT_EQ(
        err.data(),
        "write to channel valve (8): value 300 of an int64 series is out of range of "
        "uint8"
    );
    ASSERT_NIL(f.state->take_write_error());
}

/// @brief it should convert each batch to the type of the output of the on node when
/// the channel changes type between batches.
TEST(OnTest, ConvertsEachBatchToTheOutputType) {
    OnUnderTest on(10, {{10, ::x::telem::FLOAT32_T, 11}});
    ::x::telem::Frame first(2);
    first.emplace(10, clocked(::x::telem::Series(std::vector<float>{1.5F}), 11));
    first.emplace(11, clocked(::x::telem::Series(std::vector<int64_t>{100}), 11));
    on.s->ingest(first);
    bool changed = false;
    EXPECT_EQ(on.next(changed).first, 1);
    auto data = clocked(::x::telem::Series(std::vector<int64_t>{4, 5}), 11);
    data.alignment = ::x::telem::Alignment(1);
    auto time = clocked(::x::telem::Series(std::vector<int64_t>{101, 102}), 11);
    time.alignment = ::x::telem::Alignment(1);
    ::x::telem::Frame second(2);
    second.emplace(10, std::move(data));
    second.emplace(11, std::move(time));
    on.s->ingest(second);
    EXPECT_EQ(on.next(changed).first, 2);
    const auto checker = ASSERT_NIL_P(on.s->node("source"));
    const auto &output = checker.output(0);
    EXPECT_EQ(output->data_type(), ::x::telem::FLOAT32_T);
    EXPECT_FLOAT_EQ(output->at<float>(0), 4.0F);
    EXPECT_FLOAT_EQ(output->at<float>(1), 5.0F);
}

/// @brief it should report a batch out of the range of the output type, skip it, and
/// read the next batch.
TEST(OnTest, ReportsOutOfRangeBatchAndReadsTheNext) {
    OnUnderTest on(
        10,
        {{10, ::x::telem::INT64_T, 11, false, "level"}},
        types::Kind::U8
    );
    ::x::telem::Frame first(2);
    first.emplace(10, clocked(::x::telem::Series(std::vector<int64_t>{7, 300}), 11));
    first.emplace(11, clocked(::x::telem::Series(std::vector<int64_t>{100, 101}), 11));
    on.s->ingest(first);
    std::vector<x::errors::Error> errors;
    bool changed = false;
    auto ctx = make_context(&changed);
    ctx.report_error = [&](const x::errors::Error &err) { errors.push_back(err); };
    ASSERT_NIL(on.node->next(ctx));
    EXPECT_FALSE(changed);
    ASSERT_EQ(errors.size(), 1);
    ASSERT_OCCURRED_AS(errors[0], ::x::telem::OUT_OF_RANGE);
    EXPECT_EQ(
        errors[0].data(),
        "channel level (10): value 300 of an int64 series is out of range of uint8"
    );
    auto data = clocked(::x::telem::Series(std::vector<int64_t>{8}), 11);
    data.alignment = ::x::telem::Alignment(2);
    auto time = clocked(::x::telem::Series(std::vector<int64_t>{102}), 11);
    time.alignment = ::x::telem::Alignment(2);
    ::x::telem::Frame second(2);
    second.emplace(10, std::move(data));
    second.emplace(11, std::move(time));
    on.s->ingest(second);
    ASSERT_NIL(on.node->next(ctx));
    EXPECT_TRUE(changed);
    EXPECT_EQ(errors.size(), 1);
    const auto checker = ASSERT_NIL_P(on.s->node("source"));
    ASSERT_EQ(checker.output(0)->size(), 1);
    EXPECT_EQ(checker.output(0)->at<uint8_t>(0), 8);
}

/// @brief it should report a text batch of a channel that changed to string, name the
/// channel, and read the next number batch.
TEST(OnTest, ReportsTextBatchAndReadsTheNext) {
    OnUnderTest on(10, {{10, ::x::telem::FLOAT32_T, 11, false, "flow"}});
    ::x::telem::Frame first(2);
    first.emplace(10, clocked(::x::telem::Series(std::vector<std::string>{"hot"}), 11));
    first.emplace(11, clocked(::x::telem::Series(std::vector<int64_t>{100}), 11));
    on.s->ingest(first);
    std::vector<x::errors::Error> errors;
    bool changed = false;
    auto ctx = make_context(&changed);
    ctx.report_error = [&](const x::errors::Error &err) { errors.push_back(err); };
    ASSERT_NIL(on.node->next(ctx));
    EXPECT_FALSE(changed);
    ASSERT_EQ(errors.size(), 1);
    ASSERT_OCCURRED_AS(errors[0], ::x::telem::CONVERSION_ERROR);
    EXPECT_EQ(
        errors[0].data(),
        "channel flow (10): cannot convert a string series to float32"
    );
    auto data = clocked(::x::telem::Series(std::vector<double>{2.5}), 11);
    data.alignment = ::x::telem::Alignment(1);
    auto time = clocked(::x::telem::Series(std::vector<int64_t>{101}), 11);
    time.alignment = ::x::telem::Alignment(1);
    ::x::telem::Frame second(2);
    second.emplace(10, std::move(data));
    second.emplace(11, std::move(time));
    on.s->ingest(second);
    ASSERT_NIL(on.node->next(ctx));
    EXPECT_TRUE(changed);
    EXPECT_EQ(errors.size(), 1);
    const auto checker = ASSERT_NIL_P(on.s->node("source"));
    ASSERT_EQ(checker.output(0)->size(), 1);
    EXPECT_FLOAT_EQ(checker.output(0)->at<float>(0), 2.5F);
}

/// @brief it should report a write node's batch that does not convert to the type of
/// its channel, and write nothing.
TEST(WriteTest, ReportsBatchThatDoesNotConvert) {
    WriteUnderTest w;
    auto upstream = ASSERT_NIL_P(w.s->node("upstream"));
    upstream.output(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<double>{1e300}
    );
    upstream.output_time(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<int64_t>{500}
    );
    upstream.mark_fresh(0);
    auto sink_checker = ASSERT_NIL_P(w.s->node("sink"));
    EXPECT_TRUE(sink_checker.refresh_inputs());
    std::vector<x::errors::Error> errors;
    runtime::node::Context ctx{
        .mark_changed = [](size_t) {},
        .report_error = [&](const x::errors::Error &err) { errors.push_back(err); },
    };
    ASSERT_NIL(w.sink->next(ctx));
    ASSERT_EQ(errors.size(), 1);
    ASSERT_OCCURRED_AS(errors[0], ::x::telem::OUT_OF_RANGE);
    x::telem::Frame out;
    w.s->flush_into(out, FLUSH_NOW);
    EXPECT_FALSE(out.contains(100));
}

/// @brief it should write a text batch to a uuid channel as the uuid that each text
/// names, so that a uuid flow writes the uuids it reads.
TEST(WriteTest, WritesTextToUUIDChannel) {
    WriteUnderTest w(types::Kind::U32, ::x::telem::UUID_T);
    const auto id = ::x::uuid::create();
    auto upstream = ASSERT_NIL_P(w.s->node("upstream"));
    upstream.output(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<std::string>{id.to_string()}
    );
    upstream.output_time(0) = x::mem::make_local_shared<::x::telem::Series>(
        std::vector<int64_t>{500}
    );
    upstream.mark_fresh(0);
    auto sink_checker = ASSERT_NIL_P(w.s->node("sink"));
    EXPECT_TRUE(sink_checker.refresh_inputs());
    std::vector<x::errors::Error> errors;
    runtime::node::Context ctx{
        .mark_changed = [](size_t) {},
        .report_error = [&](const x::errors::Error &err) { errors.push_back(err); },
    };
    ASSERT_NIL(w.sink->next(ctx));
    EXPECT_TRUE(errors.empty());
    x::telem::Frame out;
    w.s->flush_into(out, FLUSH_NOW);
    ASSERT_TRUE(out.contains(100));
    EXPECT_EQ(out.at<::x::uuid::UUID>(100, 0), id);
}

const std::string_view STR_CHANNEL_WAT = R"wat(
(module
  (import "channels" "write_str" (func $write_str (param i32 i32)))
  (func (export "write_str") (param i32 i32)
    (call $write_str (local.get 0) (local.get 1)))
)
)wat";

/// @brief it should write an empty string, which the program passes as handle 0.
TEST(StrChannelTest, WritesAnEmptyString) {
    WasmFixture f(std::string(STR_CHANNEL_WAT), {{4, ::x::telem::STRING_T, 0}});
    (void) f.get("write_str")
        .call(f.store, {wasmtime::Val(int32_t{4}), wasmtime::Val(int32_t{0})})
        .unwrap();
    ::x::telem::Frame frame(1);
    f.state->flush_into(frame, FLUSH_NOW);
    ASSERT_EQ(frame.size(), 1);
    EXPECT_EQ(frame.at<std::string>(4, 0), "");
}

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

/// @brief it should keep the clock of the stamps that it cuts from a longer series.
TEST(OnTest, KeepsTheClockOfTheStampsThatItCuts) {
    OnUnderTest on(10, {{10, ::x::telem::FLOAT32_T, 11}});
    ::x::telem::Frame frame(2);
    frame.emplace(10, clocked(aligned_at(::x::telem::Series(2.0f), 6), 11));
    frame.emplace(
        11,
        clocked(
            aligned_at(::x::telem::Series(std::vector<int64_t>{100, 200, 300}), 5),
            11
        )
    );
    on.s->ingest(frame);
    bool changed = false;
    auto ctx = make_context(&changed);
    ASSERT_NIL(on.node->next(ctx));
    auto checker = ASSERT_NIL_P(on.s->node("source"));
    EXPECT_EQ(checker.output_time(0)->values<int64_t>(), std::vector<int64_t>{200});
    EXPECT_EQ(checker.output_time(0)->clock, 11U);
    EXPECT_EQ(checker.output(0)->clock, 11U);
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

/// @brief the first stretch of alignments for streamed data that is not yet stored.
/// Stored data takes the stretches below it.
constexpr std::uint32_t LEADING = 1U << 31;

/// @brief an on node over a float32 channel, with helpers that buffer its reads.
class Stretches {
public:
    OnUnderTest on;

    Stretches(
        const types::ChannelKey ch,
        const std::vector<runtime::state::ChannelDigest> &channels
    ):
        on(ch, channels) {}

    /// @brief buffers value on ch and stamp on index, both at alignment a.
    void write(
        const types::ChannelKey ch,
        const types::ChannelKey index,
        const float value,
        const int64_t stamp,
        const ::x::telem::Alignment a
    ) const {
        ::x::telem::Frame frame(2);
        frame.emplace(
            ch,
            clocked(aligned_at(::x::telem::Series(value), a.uint64()), index)
        );
        frame.emplace(
            index,
            clocked(aligned_at(::x::telem::Series(stamp), a.uint64()), index)
        );
        this->on.s->ingest(frame);
    }

    /// @brief buffers value on ch at alignment a, with no time on index.
    void write_data(
        const types::ChannelKey ch,
        const types::ChannelKey index,
        const float value,
        const ::x::telem::Alignment a
    ) const {
        ::x::telem::Frame frame(1);
        frame.emplace(
            ch,
            clocked(aligned_at(::x::telem::Series(value), a.uint64()), index)
        );
        this->on.s->ingest(frame);
    }

    /// @brief buffers stamp on index at alignment a, with no data.
    void write_time(
        const types::ChannelKey index,
        const int64_t stamp,
        const ::x::telem::Alignment a
    ) const {
        ::x::telem::Frame frame(1);
        frame.emplace(
            index,
            clocked(aligned_at(::x::telem::Series(stamp), a.uint64()), index)
        );
        this->on.s->ingest(frame);
    }

    /// @brief drops every read series but the latest on each channel, as a flush does.
    void clear_reads() const {
        ::x::telem::Frame out;
        this->on.s->flush_into(out, FLUSH_NOW);
    }

    /// @brief resets the node as a stage entry at now does.
    void reset(const int64_t now) const {
        auto ctx = make_context();
        ctx.cycle.now = ::x::telem::Timestamp(now);
        this->on.node->reset(ctx);
    }

    /// @brief runs one next, and returns the value and the stamp of the first sample
    /// the node fired on, or nullopt when it did not fire.
    [[nodiscard]] std::optional<std::pair<float, int64_t>> fire() const {
        bool changed = false;
        auto ctx = make_context(&changed);
        EXPECT_NIL(this->on.node->next(ctx));
        if (!changed) return std::nullopt;
        auto checker = ASSERT_NIL_P(this->on.s->node("source"));
        return std::pair{
            checker.output(0)->at<float>(0),
            checker.output_time(0)->at<int64_t>(0)
        };
    }

    /// @brief expects one next to fire on value.
    void expect_fire(const float value) const {
        const auto fired = this->fire();
        ASSERT_TRUE(fired.has_value()) << value << " must fire";
        EXPECT_FLOAT_EQ(fired.value().first, value);
    }
};

/// @brief it should fire on each sample of a stored session after a session that was
/// only streamed, whose stretch is higher.
TEST(OnStretchTest, FiresOnEachSampleOfAStoredSessionAfterAStreamOnlySession) {
    const Stretches t(30, {{30, ::x::telem::FLOAT32_T, 31}});
    t.write(30, 31, 1, 1000, ::x::telem::Alignment(LEADING, 0));
    t.expect_fire(1);
    for (std::uint32_t i = 0; i < 3; i++) {
        t.clear_reads();
        const auto value = static_cast<float>(2 + i);
        t.write(30, 31, value, 2000 + i, ::x::telem::Alignment(5, i));
        t.expect_fire(value);
    }
}

/// @brief it should fire on live data after a backfill with a higher stretch.
TEST(OnStretchTest, FiresOnLiveDataAfterABackfillWithAHigherStretch) {
    const Stretches t(30, {{30, ::x::telem::FLOAT32_T, 31}});
    t.write(30, 31, 1, 3000, ::x::telem::Alignment(3, 0));
    t.expect_fire(1);
    t.clear_reads();
    t.write(30, 31, 2, 1000, ::x::telem::Alignment(7, 0));
    t.expect_fire(2);
    t.clear_reads();
    t.write(30, 31, 3, 3001, ::x::telem::Alignment(3, 1));
    t.expect_fire(3);
}

/// @brief it should fire on unstored data of a lower stretch, which a Core whose clock
/// went back gives after it starts again, but not twice on one place.
TEST(OnStretchTest, FiresOnUnstoredDataOfALowerStretchOnce) {
    const Stretches t(30, {{30, ::x::telem::FLOAT32_T, 0}});
    t.write_data(30, 0, 1, ::x::telem::Alignment(LEADING + 100, 0));
    t.expect_fire(1);
    t.clear_reads();
    t.write_data(30, 0, 2, ::x::telem::Alignment(LEADING + 40, 0));
    t.expect_fire(2);
    t.clear_reads();
    t.write_data(30, 0, 2, ::x::telem::Alignment(LEADING + 40, 0));
    EXPECT_FALSE(t.fire().has_value());
}

/// @brief it should fire on each series of a buffer that holds two stretches, one on
/// each pass.
TEST(OnStretchTest, FiresOnEachSeriesOfABufferOfTwoStretchesOnTwoPasses) {
    const Stretches t(30, {{30, ::x::telem::FLOAT32_T, 31}});
    t.write(30, 31, 7, 1000, ::x::telem::Alignment(7, 0));
    t.write(30, 31, 3, 2000, ::x::telem::Alignment(3, 0));
    t.expect_fire(7);
    t.expect_fire(3);
    EXPECT_FALSE(t.fire().has_value());
}

/// @brief it should pair a stored session with the time of its own stretch after a
/// session that only another channel on the index wrote.
TEST(OnStretchTest, PairsAStoredSessionWithItsOwnStretchAfterASkippedSession) {
    const Stretches t(
        10,
        {{10, ::x::telem::FLOAT32_T, 99}, {12, ::x::telem::FLOAT32_T, 99}}
    );
    t.write(10, 99, 1, 100, ::x::telem::Alignment(3, 0));
    t.expect_fire(1);
    t.clear_reads();
    t.write(12, 99, 9, 200, ::x::telem::Alignment(4, 0));
    t.write(10, 99, 2, 300, ::x::telem::Alignment(LEADING, 0));
    t.expect_fire(2);
    for (std::uint32_t i = 0; i < 2; i++) {
        t.write(
            10,
            99,
            static_cast<float>(3 + i),
            400 + i,
            ::x::telem::Alignment(5, i)
        );
        const auto fired = t.fire();
        ASSERT_TRUE(fired.has_value());
        EXPECT_FLOAT_EQ(fired.value().first, static_cast<float>(3 + i));
        EXPECT_EQ(fired.value().second, 400 + i);
    }
}

/// @brief it should fire on a later series of a lower stretch after a reset.
TEST(OnStretchTest, FiresOnALaterSeriesOfALowerStretchAfterAReset) {
    const Stretches t(30, {{30, ::x::telem::FLOAT32_T, 31}});
    t.write(30, 31, 3, 900, ::x::telem::Alignment(3, 0));
    t.write(30, 31, 7, 1000, ::x::telem::Alignment(7, 0));
    t.reset(1500);
    EXPECT_FALSE(t.fire().has_value())
        << "no series buffered before the reset may fire";
    t.clear_reads();
    t.write(30, 31, 1, 1400, ::x::telem::Alignment(3, 1));
    EXPECT_FALSE(t.fire().has_value())
        << "a sample stamped before the entry must not fire";
    t.clear_reads();
    t.write(30, 31, 3, 2000, ::x::telem::Alignment(3, 2));
    t.expect_fire(3);
}

/// @brief it should fire on no series buffered before a reset, even one stamped after
/// the entry.
TEST(OnStretchTest, FiresOnNoSeriesBufferedBeforeAResetEvenOneStampedAfterTheEntry) {
    const Stretches t(30, {{30, ::x::telem::FLOAT32_T, 31}});
    t.write(30, 31, 7, 2000, ::x::telem::Alignment(7, 0));
    t.write(30, 31, 3, 2100, ::x::telem::Alignment(3, 0));
    t.reset(1500);
    EXPECT_FALSE(t.fire().has_value());
    t.clear_reads();
    t.write(30, 31, 5, 2200, ::x::telem::Alignment(3, 1));
    t.expect_fire(5);
}

/// @brief it should fire on each series of two stretches once.
TEST(OnStretchTest, FiresOnEachSeriesOfTwoStretchesOnce) {
    const Stretches t(30, {{30, ::x::telem::FLOAT32_T, 31}});
    t.write(30, 31, 7, 1000, ::x::telem::Alignment(7, 0));
    t.expect_fire(7);
    EXPECT_FALSE(t.fire().has_value());
    t.clear_reads();
    t.write(30, 31, 3, 2000, ::x::telem::Alignment(3, 0));
    t.expect_fire(3);
    EXPECT_FALSE(t.fire().has_value());
    t.clear_reads();
    EXPECT_FALSE(t.fire().has_value());
}

/// @brief it should ignore data buffered before a reset whose index arrives after it.
TEST(OnStretchTest, IgnoresDataBufferedBeforeAResetWhoseIndexArrivesAfterIt) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T, 99}});
    t.write_data(10, 99, 1, ::x::telem::Alignment(0, 0));
    t.reset(100);
    t.write_time(99, 200, ::x::telem::Alignment(0, 0));
    EXPECT_FALSE(t.fire().has_value());
    t.clear_reads();
    t.write(10, 99, 2, 300, ::x::telem::Alignment(0, 1));
    t.expect_fire(2);
}

/// @brief it should keep the mark of a stretch through a stale series that it drops.
TEST(OnStretchTest, KeepsTheMarkThroughADroppedStaleSeries) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T, 99}});
    t.write(10, 99, 1, 100, ::x::telem::Alignment(0, 5));
    t.expect_fire(1);
    t.clear_reads();
    t.write(10, 99, 2, 90, ::x::telem::Alignment(0, 2));
    EXPECT_FALSE(t.fire().has_value());
    t.clear_reads();
    t.write(10, 99, 3, 95, ::x::telem::Alignment(0, 4));
    EXPECT_FALSE(t.fire().has_value()) << "a stale series must not move the mark back";
}

/// @brief it should pass over a series whose time has not come and fire on a later
/// series that has its time.
TEST(OnStretchTest, FiresOnALaterSeriesPastAnEarlierOneWithNoTime) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T, 99}});
    t.write_data(10, 99, 1, ::x::telem::Alignment(0, 0));
    t.write(10, 99, 2, 200, ::x::telem::Alignment(0, 1));
    const auto later = t.fire();
    ASSERT_TRUE(later.has_value()) << "a series with no time must not hold the next";
    EXPECT_FLOAT_EQ(later.value().first, 2);
    EXPECT_EQ(later.value().second, 200);
    t.write_time(99, 100, ::x::telem::Alignment(0, 0));
    EXPECT_FALSE(t.fire().has_value()) << "the earlier series is behind the mark";
}

/// @brief it should drop a stale series of a lower stretch after it fires on that
/// stretch.
TEST(OnStretchTest, DropsAStaleSeriesOfALowerStretchAfterItFires) {
    const Stretches t(30, {{30, ::x::telem::FLOAT32_T, 31}});
    t.write(30, 31, 7, 1000, ::x::telem::Alignment(7, 0));
    t.expect_fire(7);
    t.clear_reads();
    t.write(30, 31, 3, 2000, ::x::telem::Alignment(3, 5));
    t.expect_fire(3);
    t.clear_reads();
    t.write(30, 31, 2, 2100, ::x::telem::Alignment(3, 2));
    EXPECT_FALSE(t.fire().has_value()) << "the mark must move to the lower stretch";
}

/// @brief it should drop a stale series of a stretch that the node skipped at a reset.
TEST(OnStretchTest, DropsAStaleSeriesOfAStretchBufferedBeforeAReset) {
    const Stretches t(30, {{30, ::x::telem::FLOAT32_T, 31}});
    t.write(30, 31, 1, 2000, ::x::telem::Alignment(3, 5));
    t.reset(1500);
    t.write(30, 31, 2, 2100, ::x::telem::Alignment(3, 2));
    EXPECT_FALSE(t.fire().has_value()) << "a reset must move the mark";
    t.clear_reads();
    t.write(30, 31, 3, 2200, ::x::telem::Alignment(3, 6));
    t.expect_fire(3);
}

/// @brief it should fire on the new key below the mark of the old key after a rebind.
TEST(SourceRebindTest, FiresOnTheNewKeyBelowTheOldKeysMarkAfterARebind) {
    SourceRebind t;
    t.ingest(10, 5, 1.5f);
    bool changed = false;
    auto ctx = make_context(&changed);
    ASSERT_NIL(t.source->next(ctx));
    EXPECT_TRUE(changed);
    *t.node("bind").output(0) = ::x::telem::Series(static_cast<uint32_t>(20));
    t.clear_reads();
    t.ingest(20, 0, 9.9f);
    changed = false;
    ASSERT_NIL(t.source->next(ctx));
    EXPECT_FALSE(changed) << "a rebind is not a value";
    t.clear_reads();
    t.ingest(20, 1, 7.7f);
    ASSERT_NIL(t.source->next(ctx));
    EXPECT_TRUE(changed);
}

namespace {
/// @brief a state with one channel (1) of type dt on a TIMESTAMP_T index (2).
State on_index(const x::telem::DataType &dt) {
    return state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = dt, .index = 2},
            {.key = 2, .data_type = x::telem::TIMESTAMP_T, .index = 2},
        }
    );
}
}

/// @brief it should stamp every type's sample with the time written to the index.
TEST(NamedIndexWrite, EveryTypeTakesTheWrittenTime) {
    {
        auto s = on_index(x::telem::UINT8_T);
        s.write_channel_i64(2, LATER);
        s.write_channel_u8(1, 7);
        x::telem::Frame out;
        s.flush_into(out, FLUSH_NOW);
        ASSERT_EQ(series_of(out, 1).size(), 1);
        EXPECT_EQ(out.at<uint8_t>(1, 0), 7);
        ASSERT_EQ(series_of(out, 2).size(), 1);
        EXPECT_EQ(out.at<int64_t>(2, 0), LATER);
    }
    {
        auto s = on_index(x::telem::INT16_T);
        s.write_channel_i64(2, LATER);
        s.write_channel_i16(1, -700);
        x::telem::Frame out;
        s.flush_into(out, FLUSH_NOW);
        ASSERT_EQ(series_of(out, 1).size(), 1);
        EXPECT_EQ(out.at<int16_t>(1, 0), -700);
        ASSERT_EQ(series_of(out, 2).size(), 1);
        EXPECT_EQ(out.at<int64_t>(2, 0), LATER);
    }
    {
        auto s = on_index(x::telem::INT32_T);
        s.write_channel_i64(2, LATER);
        s.write_channel_i32(1, -70000);
        x::telem::Frame out;
        s.flush_into(out, FLUSH_NOW);
        ASSERT_EQ(series_of(out, 1).size(), 1);
        EXPECT_EQ(out.at<int32_t>(1, 0), -70000);
        ASSERT_EQ(series_of(out, 2).size(), 1);
        EXPECT_EQ(out.at<int64_t>(2, 0), LATER);
    }
    {
        auto s = on_index(x::telem::UINT64_T);
        s.write_channel_i64(2, LATER);
        s.write_channel_u64(1, 1ULL << 40);
        x::telem::Frame out;
        s.flush_into(out, FLUSH_NOW);
        ASSERT_EQ(series_of(out, 1).size(), 1);
        EXPECT_EQ(out.at<uint64_t>(1, 0), 1ULL << 40);
        ASSERT_EQ(series_of(out, 2).size(), 1);
        EXPECT_EQ(out.at<int64_t>(2, 0), LATER);
    }
    {
        auto s = on_index(x::telem::FLOAT32_T);
        s.write_channel_i64(2, LATER);
        s.write_channel_f32(1, 1.5f);
        x::telem::Frame out;
        s.flush_into(out, FLUSH_NOW);
        ASSERT_EQ(series_of(out, 1).size(), 1);
        EXPECT_EQ(out.at<float>(1, 0), 1.5f);
        ASSERT_EQ(series_of(out, 2).size(), 1);
        EXPECT_EQ(out.at<int64_t>(2, 0), LATER);
    }
    {
        auto s = on_index(x::telem::UINT8_T);
        s.write_channel_i64(2, LATER);
        s.write_channel_bool(1, true);
        x::telem::Frame out;
        s.flush_into(out, FLUSH_NOW);
        ASSERT_EQ(series_of(out, 1).size(), 1);
        EXPECT_EQ(out.at<uint8_t>(1, 0), 1);
        ASSERT_EQ(series_of(out, 2).size(), 1);
        EXPECT_EQ(out.at<int64_t>(2, 0), LATER);
    }
    {
        auto s = on_index(x::telem::STRING_T);
        s.write_channel_i64(2, LATER);
        s.write_value(1, x::mem::make_local_shared<x::telem::Series>(std::string("a")));
        x::telem::Frame out;
        s.flush_into(out, FLUSH_NOW);
        ASSERT_EQ(series_of(out, 1).size(), 1);
        EXPECT_EQ(series_of(out, 1).strings()[0], "a");
        ASSERT_EQ(series_of(out, 2).size(), 1);
        EXPECT_EQ(out.at<int64_t>(2, 0), LATER);
    }
}

/// @brief it should store each written sample when a flow write and a named write
/// share a cycle.
TEST(NamedIndexWrite, FlowThenNamedThenBody) {
    auto s = on_index(x::telem::FLOAT64_T);
    write_stamped(s, 1, 1.0f, SUPPLIED);
    s.write_channel_i64(2, LATER);
    s.write_channel_f64(1, 2.0);
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    ASSERT_EQ(series_of(out, 1).size(), 2);
    ASSERT_EQ(series_of(out, 2).size(), 2);
    EXPECT_EQ(out.at<double>(1, 0), 1.0);
    EXPECT_EQ(out.at<double>(1, 1), 2.0);
    EXPECT_EQ(out.at<int64_t>(2, 0), SUPPLIED);
    EXPECT_EQ(out.at<int64_t>(2, 1), LATER);
}

/// @brief it should stamp a flow sample with a named write that has no body write.
TEST(NamedIndexWrite, FlowThenNamed) {
    auto s = on_index(x::telem::FLOAT64_T);
    write_stamped(s, 1, 1.0f, SUPPLIED);
    s.write_channel_i64(2, LATER);
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    ASSERT_EQ(series_of(out, 1).size(), 1);
    ASSERT_EQ(series_of(out, 2).size(), 1);
    EXPECT_EQ(out.at<int64_t>(2, 0), LATER);
}

/// @brief it should store each written sample when a named write comes before a flow
/// write and a body write.
TEST(NamedIndexWrite, NamedThenFlowThenBody) {
    auto s = on_index(x::telem::FLOAT64_T);
    s.write_channel_i64(2, LATER);
    write_stamped(s, 1, 1.0f, SUPPLIED);
    s.write_channel_f64(1, 2.0);
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    ASSERT_EQ(series_of(out, 1).size(), 2);
    EXPECT_EQ(out.at<double>(1, 0), 1.0);
    EXPECT_EQ(out.at<double>(1, 1), 2.0);
    EXPECT_EQ(out.at<int64_t>(2, 0), SUPPLIED);
    EXPECT_EQ(out.at<int64_t>(2, 1), LATER);
}

/// @brief it should put samples in the order of the times written to the index.
TEST(NamedIndexWrite, OrdersSamplesByTheWrittenTimes) {
    auto s = on_index(x::telem::FLOAT64_T);
    s.write_channel_i64(2, LATER);
    s.write_channel_i64(2, SUPPLIED);
    s.write_channel_f64(1, 1.0);
    s.write_channel_f64(1, 2.0);
    x::telem::Frame out;
    const auto highest = s.flush_into(out, FLUSH_NOW);
    ASSERT_EQ(series_of(out, 2).size(), 2);
    EXPECT_EQ(out.at<double>(1, 0), 2.0);
    EXPECT_EQ(out.at<double>(1, 1), 1.0);
    EXPECT_EQ(out.at<int64_t>(2, 0), SUPPLIED);
    EXPECT_EQ(out.at<int64_t>(2, 1), LATER);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

/// @brief it should keep the counts apart when the index gets fewer times than the
/// channel gets samples.
TEST(NamedIndexMismatch, FewerTimesThanSamples) {
    auto s = on_index(x::telem::FLOAT64_T);
    s.write_channel_i64(2, LATER);
    s.write_channel_f64(1, 1.0);
    s.write_channel_f64(1, 2.0);
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(series_of(out, 1).size(), 2);
    EXPECT_EQ(series_of(out, 2).size(), 3);
}

/// @brief it should write the index alone when no channel on it is written.
TEST(NamedIndexWrite, IndexAlone) {
    auto s = on_index(x::telem::FLOAT64_T);
    s.write_channel_i64(2, LATER);
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    ASSERT_EQ(out.size(), 1);
    EXPECT_EQ(out.at<int64_t>(2, 0), LATER);
}

/// @brief it should stamp a body write after the time that an earlier cycle wrote to
/// the index alone.
TEST(NamedIndexWrite, BodyWriteAfterIndexAlone) {
    auto s = on_index(x::telem::FLOAT64_T);
    s.write_channel_i64(2, LATER);
    x::telem::Frame first;
    s.flush_into(first, FLUSH_NOW);
    s.write_channel_f64(1, 1.0);
    x::telem::Frame out;
    const auto highest = s.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<int64_t>(2, 0), LATER + 1);
    EXPECT_EQ(highest.nanoseconds(), LATER + 1);
}

/// @brief it should move a time written to the index alone after the last time of the
/// index.
TEST(NamedIndexWrite, IndexAloneAfterABodyWrite) {
    auto s = on_index(x::telem::FLOAT64_T);
    s.write_channel_f64(1, 1.0);
    x::telem::Frame first;
    s.flush_into(first, FLUSH_NOW);
    s.write_channel_i64(2, FLUSH_NOW.nanoseconds());
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<int64_t>(2, 0), FLUSH_NOW.nanoseconds() + 1);
}

/// @brief it should not read past the index when body and flow writes mix with a named
/// write.
TEST(NamedIndexMismatch, InterleavedWritesDoNotThrow) {
    auto s = on_index(x::telem::FLOAT64_T);
    s.write_channel_f64(1, 1.0);
    for (int i = 0; i < 5; i++)
        write_stamped(s, 1, 2.0f + i, SUPPLIED + i);
    s.write_channel_f64(1, 7.0);
    write_stamped(s, 1, 8.0f, SUPPLIED + 5);
    s.write_channel_i64(2, LATER);
    x::telem::Frame out;
    EXPECT_NO_THROW(s.flush_into(out, FLUSH_NOW));
    EXPECT_EQ(series_of(out, 2).size(), 9);
    EXPECT_EQ(series_of(out, 1).size(), 8);
}

/// @brief it should leave two channels on one index with different counts.
TEST(NamedIndexMismatch, TwoChannelsDifferentCounts) {
    auto s = state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = x::telem::FLOAT64_T, .index = 2},
            {.key = 3, .data_type = x::telem::FLOAT64_T, .index = 2},
            {.key = 2, .data_type = x::telem::TIMESTAMP_T, .index = 2},
        }
    );
    s.write_channel_i64(2, LATER);
    s.write_channel_f64(1, 1.0);
    s.write_channel_f64(1, 2.0);
    s.write_channel_f64(3, 3.0);
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(series_of(out, 1).size(), 2);
    EXPECT_EQ(series_of(out, 3).size(), 1);
    EXPECT_EQ(series_of(out, 2).size(), 1);
}
namespace {
/// @brief a state with two FLOAT64 channels (1 and 3) on one index (2).
State two_on_index() {
    return state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = x::telem::FLOAT64_T, .index = 2},
            {.key = 3, .data_type = x::telem::FLOAT64_T, .index = 2},
            {.key = 2, .data_type = x::telem::TIMESTAMP_T, .index = 2},
        }
    );
}

/// @brief buffers values with supplied timestamps, as a sink does.
void write_flow(
    State &state,
    const types::ChannelKey key,
    const std::vector<double> &values,
    const std::vector<int64_t> &stamps
) {
    std::vector<x::telem::Timestamp> times;
    times.reserve(stamps.size());
    for (const auto s: stamps)
        times.emplace_back(s);
    ASSERT_NIL(state.write_value(
        key,
        x::mem::make_local_shared<x::telem::Series>(values),
        x::mem::make_local_shared<x::telem::Series>(times)
    ));
}
}

/// @brief it should store one time for each sample, the newest of the flows.
TEST(SharedIndexFlows, StoresTheNewestTimeOfTheFlows) {
    const std::vector<std::array<int64_t, 3>> cases = {
        {SUPPLIED, SUPPLIED, SUPPLIED},
        {LATER, SUPPLIED, LATER},
        {SUPPLIED, LATER, LATER},
        {LATER, LATER + 1, LATER + 1},
    };
    for (const auto &[a, b, want]: cases) {
        auto s = two_on_index();
        write_flow(s, 1, {1.0}, {a});
        write_flow(s, 3, {2.0}, {b});
        x::telem::Frame out;
        const auto highest = s.flush_into(out, FLUSH_NOW);
        ASSERT_EQ(out.size(), 3);
        ASSERT_EQ(series_of(out, 2).size(), 1);
        EXPECT_EQ(out.at<int64_t>(2, 0), want);
        EXPECT_EQ(out.at<double>(1, 0), 1.0);
        EXPECT_EQ(out.at<double>(3, 0), 2.0);
        EXPECT_EQ(highest.nanoseconds(), 0);
    }
}

/// @brief it should pair the samples of flows with several samples in order.
TEST(SharedIndexFlows, PairsSeveralSamplesInOrder) {
    auto s = two_on_index();
    write_flow(s, 1, {1.0, 2.0}, {SUPPLIED, LATER});
    write_flow(s, 3, {3.0, 4.0}, {SUPPLIED + 1, LATER - 1});
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    ASSERT_EQ(series_of(out, 2).size(), 2);
    EXPECT_EQ(out.at<int64_t>(2, 0), SUPPLIED + 1);
    EXPECT_EQ(out.at<int64_t>(2, 1), LATER);
    EXPECT_EQ(series_of(out, 1).size(), 2);
    EXPECT_EQ(series_of(out, 3).size(), 2);
}

/// @brief it should keep the counts apart when the flows differ in samples.
TEST(SharedIndexFlows, KeepsDifferentCountsApart) {
    auto s = two_on_index();
    write_flow(s, 1, {1.0, 2.0}, {SUPPLIED, LATER});
    write_flow(s, 3, {3.0}, {SUPPLIED});
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(series_of(out, 2).size(), 2);
    EXPECT_EQ(series_of(out, 3).size(), 1);
}

/// @brief it should write one flow alone when only it has a value.
TEST(SharedIndexFlows, WritesOneFlowAlone) {
    auto s = two_on_index();
    write_flow(s, 1, {1.0}, {SUPPLIED});
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    ASSERT_EQ(out.size(), 2);
    EXPECT_EQ(out.at<int64_t>(2, 0), SUPPLIED);
}

/// @brief it should keep the time that the program writes to the index.
TEST(SharedIndexFlows, KeepsTheTimeWrittenToTheIndex) {
    auto s = two_on_index();
    write_flow(s, 1, {1.0}, {LATER});
    write_flow(s, 3, {2.0}, {LATER});
    s.write_channel_i64(2, SUPPLIED);
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    ASSERT_EQ(series_of(out, 2).size(), 1);
    EXPECT_EQ(out.at<int64_t>(2, 0), SUPPLIED);
}

/// @brief it should keep the time that the program writes to the index with a body
/// write.
TEST(SharedIndexFlows, KeepsTheTimeWrittenWithABodyWrite) {
    auto s = two_on_index();
    write_flow(s, 1, {1.0}, {LATER});
    s.write_channel_i64(2, SUPPLIED);
    s.write_channel_f64(3, 2.0);
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    ASSERT_EQ(series_of(out, 2).size(), 1);
    EXPECT_EQ(out.at<int64_t>(2, 0), SUPPLIED);
    EXPECT_EQ(out.at<double>(1, 0), 1.0);
    EXPECT_EQ(out.at<double>(3, 0), 2.0);
}
/// @brief it should append the times of a flow with more samples than the others.
TEST(SharedIndexFlows, AppendsTheTimesOfALongerFlow) {
    auto s = two_on_index();
    write_flow(s, 1, {1.0}, {SUPPLIED});
    write_flow(s, 3, {2.0, 3.0}, {SUPPLIED + 1, LATER});
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    ASSERT_EQ(series_of(out, 2).size(), 2);
    EXPECT_EQ(out.at<int64_t>(2, 0), SUPPLIED + 1);
    EXPECT_EQ(out.at<int64_t>(2, 1), LATER);
}

/// @brief it should give the index one time for each sample when a flow writes the
/// index, before or after a flow into a channel on it.
TEST(SharedIndexFlows, FlowIntoTheIndexInEitherOrder) {
    for (const bool index_first: {true, false}) {
        auto s = on_index(x::telem::FLOAT64_T);
        const auto stamp = x::mem::make_local_shared<x::telem::Series>(
            std::vector<x::telem::Timestamp>{x::telem::Timestamp(LATER)}
        );
        if (index_first) ASSERT_NIL(s.write_value(2, stamp, stamp));
        write_flow(s, 1, {1.0}, {LATER});
        if (!index_first) ASSERT_NIL(s.write_value(2, stamp, stamp));
        x::telem::Frame out;
        s.flush_into(out, FLUSH_NOW);
        ASSERT_EQ(series_of(out, 2).size(), 1);
        EXPECT_EQ(out.at<int64_t>(2, 0), LATER);
        EXPECT_EQ(out.at<double>(1, 0), 1.0);
    }
}

/// @brief it should leave an index out of every group.
TEST(CreateGroups, LeavesAnIndexOutOfEveryGroup) {
    const std::vector<Digest> digests{
        {.key = 1, .data_type = x::telem::FLOAT64_T, .index = 2},
        {.key = 2, .data_type = x::telem::TIMESTAMP_T, .index = 2},
    };
    const auto groups = create_groups(digests, {1, 2}, {});
    ASSERT_EQ(groups.size(), 1);
    EXPECT_EQ(groups[0].channels, std::vector<types::ChannelKey>{1});
    EXPECT_EQ(groups[0].clock, 2);
}

/// @brief it should leave an index out of every group when the program writes only the
/// index.
TEST(CreateGroups, MakesNoGroupForAnIndexAlone) {
    const std::vector<Digest> digests{
        {.key = 2, .data_type = x::telem::TIMESTAMP_T, .index = 2},
    };
    EXPECT_TRUE(create_groups(digests, {2}, {}).empty());
}

/// @brief it should put the outputs on one index in one group, virtual outputs too.
TEST(CreateGroups, PutsTheOutputsOnOneIndexInOneGroup) {
    const std::vector<Digest> digests{
        {.key = 5, .data_type = x::telem::FLOAT64_T, .index = 2, .is_virtual = true},
        {.key = 1, .data_type = x::telem::FLOAT64_T, .index = 2},
        {.key = 3, .data_type = x::telem::FLOAT64_T, .index = 2},
    };
    const auto groups = create_groups(digests, {1, 3, 5}, {});
    ASSERT_EQ(groups.size(), 1);
    EXPECT_EQ(groups[0].channels, std::vector<types::ChannelKey>({1, 3, 5}));
    EXPECT_EQ(groups[0].clock, 2);
}

/// @brief it should give the outputs on two indexes a group each, ordered by their
/// lowest key.
TEST(CreateGroups, GivesEachIndexItsOwnGroup) {
    const std::vector<Digest> digests{
        {.key = 7, .data_type = x::telem::FLOAT64_T, .index = 8},
        {.key = 1, .data_type = x::telem::FLOAT64_T, .index = 2},
        {.key = 9, .data_type = x::telem::FLOAT64_T, .index = 2},
    };
    const auto groups = create_groups(digests, {1, 7, 9}, {});
    ASSERT_EQ(groups.size(), 2);
    EXPECT_EQ(groups[0].channels, std::vector<types::ChannelKey>({1, 9}));
    EXPECT_EQ(groups[0].clock, 2);
    EXPECT_EQ(groups[1].channels, std::vector<types::ChannelKey>{7});
    EXPECT_EQ(groups[1].clock, 8);
}

/// @brief it should leave a virtual output with no index out of every group, and give
/// a stored output with no index a group of its own with no clock.
TEST(CreateGroups, GroupsOnlyTheStoredOutputsWithNoIndex) {
    const std::vector<Digest> digests{
        {.key = 1, .data_type = x::telem::FLOAT64_T, .index = 0, .is_virtual = true},
        {.key = 3, .data_type = x::telem::FLOAT64_T, .index = 0},
        {.key = 4, .data_type = x::telem::FLOAT64_T, .index = 0},
    };
    const auto groups = create_groups(digests, {1, 3, 4}, {});
    ASSERT_EQ(groups.size(), 2);
    EXPECT_EQ(groups[0].channels, std::vector<types::ChannelKey>{3});
    EXPECT_EQ(groups[0].clock, 0);
    EXPECT_EQ(groups[1].channels, std::vector<types::ChannelKey>{4});
    EXPECT_EQ(groups[1].clock, 0);
}

/// @brief it should leave a channel that the program only reads out of every group.
TEST(CreateGroups, LeavesAReadOutOfEveryGroup) {
    const std::vector<Digest> digests{
        {.key = 1, .data_type = x::telem::FLOAT64_T, .index = 2},
        {.key = 3, .data_type = x::telem::FLOAT64_T, .index = 4},
    };
    const auto groups = create_groups(digests, {3}, {});
    ASSERT_EQ(groups.size(), 1);
    EXPECT_EQ(groups[0].channels, std::vector<types::ChannelKey>{3});
}

/// @brief it should put the stored outputs with no index in one compiled group in one
/// group with no clock.
TEST(CreateGroups, PutsTheOutputsOfACompiledGroupInOneGroup) {
    const std::vector<Digest> digests{
        {.key = 4, .data_type = x::telem::FLOAT64_T, .index = 0},
        {.key = 3, .data_type = x::telem::FLOAT64_T, .index = 0},
        {.key = 5, .data_type = x::telem::FLOAT64_T, .index = 0},
    };
    const auto groups = create_groups(digests, {3, 4, 5}, {{3, 4}});
    ASSERT_EQ(groups.size(), 2);
    EXPECT_EQ(groups[0].channels, std::vector<types::ChannelKey>({3, 4}));
    EXPECT_EQ(groups[0].clock, 0);
    EXPECT_EQ(groups[1].channels, std::vector<types::ChannelKey>{5});
    EXPECT_EQ(groups[1].clock, 0);
}

/// @brief it should give two compiled groups a group each, ordered by their lowest key.
TEST(CreateGroups, GivesEachCompiledGroupItsOwnGroup) {
    const std::vector<Digest> digests{
        {.key = 1, .data_type = x::telem::FLOAT64_T, .index = 0},
        {.key = 2, .data_type = x::telem::FLOAT64_T, .index = 0},
        {.key = 3, .data_type = x::telem::FLOAT64_T, .index = 0},
        {.key = 4, .data_type = x::telem::FLOAT64_T, .index = 0},
    };
    const auto groups = create_groups(digests, {1, 2, 3, 4}, {{2, 4}, {1, 3}});
    ASSERT_EQ(groups.size(), 2);
    EXPECT_EQ(groups[0].channels, std::vector<types::ChannelKey>({1, 3}));
    EXPECT_EQ(groups[1].channels, std::vector<types::ChannelKey>({2, 4}));
}

/// @brief it should keep an output of a compiled group that has an index in the group
/// of its index.
TEST(CreateGroups, KeepsAnIndexedOutputOfACompiledGroupOnItsIndex) {
    const std::vector<Digest> digests{
        {.key = 3, .data_type = x::telem::FLOAT64_T, .index = 9},
        {.key = 4, .data_type = x::telem::FLOAT64_T, .index = 0},
        {.key = 5, .data_type = x::telem::FLOAT64_T, .index = 0},
    };
    const auto groups = create_groups(digests, {3, 4, 5}, {{3, 4, 5}});
    ASSERT_EQ(groups.size(), 2);
    EXPECT_EQ(groups[0].channels, std::vector<types::ChannelKey>{3});
    EXPECT_EQ(groups[0].clock, 9);
    EXPECT_EQ(groups[1].channels, std::vector<types::ChannelKey>({4, 5}));
    EXPECT_EQ(groups[1].clock, 0);
}

/// @brief it should leave a virtual output of a compiled group, and a channel of one
/// that the program only reads, out of every group.
TEST(CreateGroups, LeavesVirtualOutputsAndReadsOfACompiledGroupOut) {
    const std::vector<Digest> digests{
        {.key = 3, .data_type = x::telem::FLOAT64_T, .index = 0, .is_virtual = true},
        {.key = 4, .data_type = x::telem::FLOAT64_T, .index = 0},
        {.key = 5, .data_type = x::telem::FLOAT64_T, .index = 0},
    };
    const auto groups = create_groups(digests, {3, 4}, {{3, 4, 5}});
    ASSERT_EQ(groups.size(), 1);
    EXPECT_EQ(groups[0].channels, std::vector<types::ChannelKey>{4});
}

/// @brief it should add the time of one port once for the outputs of a group.
TEST(GroupFlush, AddsTheTimeOfOnePortOnceForAGroup) {
    const std::vector<Digest> digests{
        {.key = 3, .data_type = x::telem::FLOAT64_T, .index = 0},
        {.key = 4, .data_type = x::telem::FLOAT64_T, .index = 0},
    };
    State s(digests, create_groups(digests, {3, 4}, {{3, 4}}));
    write_flow(s, 3, {1.0, 2.0}, {SUPPLIED, LATER});
    write_flow(s, 4, {1.0, 2.0}, {SUPPLIED, LATER});
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    ASSERT_NE(out.times, nullptr);
    ASSERT_EQ(out.times->size(), 1);
    EXPECT_EQ(out.times->at(0).group, 0);
    ASSERT_EQ(out.times->at(0).series.size(), 2);
    EXPECT_EQ(out.times->at(0).series.at<int64_t>(0), SUPPLIED);
    EXPECT_EQ(out.times->at(0).series.at<int64_t>(1), LATER);
}

/// @brief it should give each index the time of the outputs on it.
TEST(GroupFlush, GivesEachIndexTheTimeOfItsOutputs) {
    auto s = state_of({
        {.key = 1, .data_type = x::telem::FLOAT64_T, .index = 2},
        {.key = 3, .data_type = x::telem::FLOAT64_T, .index = 4},
    });
    write_flow(s, 1, {1.0}, {SUPPLIED});
    write_flow(s, 3, {2.0}, {SUPPLIED + 1});
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<int64_t>(2, 0), SUPPLIED);
    EXPECT_EQ(out.at<int64_t>(4, 0), SUPPLIED + 1);
    EXPECT_EQ(out.at<double>(1, 0), 1.0);
    EXPECT_EQ(out.at<double>(3, 0), 2.0);
}

/// @brief it should give the index one time for a virtual output and a stored output
/// on it.
TEST(GroupFlush, GivesAVirtualAndAStoredOutputOnOneIndexOneTime) {
    auto s = state_of({
        {.key = 1, .data_type = x::telem::FLOAT64_T, .index = 2, .is_virtual = true},
        {.key = 3, .data_type = x::telem::FLOAT64_T, .index = 2},
    });
    write_flow(s, 1, {1.0}, {SUPPLIED});
    write_flow(s, 3, {2.0}, {SUPPLIED + 1});
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    ASSERT_EQ(series_of(out, 2).size(), 1);
    EXPECT_EQ(out.at<int64_t>(2, 0), SUPPLIED + 1);
}

/// @brief it should write a virtual output with no index in the order of its writes,
/// with no time, beside a stored output.
TEST(GroupFlush, KeepsTheWriteOrderOfAVirtualOutputWithNoIndex) {
    auto s = state_of({
        {.key = 1, .data_type = x::telem::FLOAT64_T, .index = 0, .is_virtual = true},
        {.key = 3, .data_type = x::telem::FLOAT64_T, .index = 2},
    });
    write_flow(s, 1, {1.0, 2.0}, {LATER, SUPPLIED});
    write_flow(s, 3, {3.0}, {SUPPLIED});
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    ASSERT_EQ(series_of(out, 1).size(), 2);
    EXPECT_EQ(out.at<double>(1, 0), 1.0);
    EXPECT_EQ(out.at<double>(1, 1), 2.0);
    EXPECT_EQ(out.at<int64_t>(2, 0), SUPPLIED);
    EXPECT_EQ(out.size(), 3);
}

/// @brief it should order the samples of a stored output with no index by their time,
/// as its own group.
TEST(GroupFlush, OrdersAStoredOutputWithNoIndexByTime) {
    auto s = state_of({{.key = 1, .data_type = x::telem::FLOAT64_T, .index = 0}});
    write_flow(s, 1, {1.0, 2.0}, {LATER, SUPPLIED});
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    ASSERT_EQ(series_of(out, 1).size(), 2);
    EXPECT_EQ(out.at<double>(1, 0), 2.0);
    EXPECT_EQ(out.at<double>(1, 1), 1.0);
    EXPECT_EQ(out.size(), 1) << "a group with no clock sends its time by position";
    ASSERT_NE(out.times, nullptr);
    ASSERT_EQ(out.times->size(), 1);
    EXPECT_EQ(out.times->at(0).group, 0);
    EXPECT_EQ(out.times->at(0).series.at<int64_t>(0), SUPPLIED);
    EXPECT_EQ(out.times->at(0).series.at<int64_t>(1), LATER);
}

/// @brief it should give the time written to an index by name to the outputs on it,
/// with no output written too.
TEST(GroupFlush, SendsATimeWrittenToAnIndexByNameAlone) {
    auto s = on_index(x::telem::FLOAT64_T);
    s.write_channel_i64(2, LATER);
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    ASSERT_EQ(series_of(out, 2).size(), 1);
    EXPECT_EQ(out.at<int64_t>(2, 0), LATER);
    EXPECT_FALSE(out.contains(1));
}

/// @brief it should pair two channels on one clock with the time of that clock.
TEST(OnClockTest, PairsTwoChannelsOnOneClock) {
    OnUnderTest on(
        10,
        {{10, ::x::telem::FLOAT32_T, 11}, {20, ::x::telem::FLOAT32_T, 11}}
    );
    ::x::telem::Frame frame(3);
    frame.emplace(10, clocked(aligned_at(::x::telem::Series(1.0f), 0), 11));
    frame.emplace(20, clocked(aligned_at(::x::telem::Series(2.0f), 0), 11));
    frame.emplace(
        11,
        clocked(aligned_at(::x::telem::Series(static_cast<int64_t>(100)), 0), 11)
    );
    on.s->ingest(frame);
    bool changed = false;
    const auto [d, t] = on.next(changed);
    ASSERT_TRUE(changed);
    EXPECT_EQ(d, 1);
    auto checker = ASSERT_NIL_P(on.s->node("source"));
    EXPECT_EQ(checker.output_time(0)->at<int64_t>(0), 100);
}

/// @brief it should pair a series with the time of a clock that the frame holds only as
/// a time, not among its channels.
TEST(OnClockTest, PairsASeriesWithATimeOutsideTheChannels) {
    OnUnderTest on(10, {{10, ::x::telem::FLOAT32_T, 0}});
    ::x::telem::Frame frame(1);
    frame.emplace(10, clocked(aligned_at(::x::telem::Series(1.0f), 0), 11));
    frame.times = std::make_unique<std::vector<::x::telem::GroupTime>>();
    frame.times->push_back({
        .series = clocked(
            aligned_at(::x::telem::Series(static_cast<int64_t>(100)), 0),
            11
        ),
    });
    on.s->ingest(frame);
    bool changed = false;
    const auto [d, t] = on.next(changed);
    ASSERT_TRUE(changed);
    EXPECT_EQ(d, 1);
    auto checker = ASSERT_NIL_P(on.s->node("source"));
    EXPECT_EQ(checker.output_time(0)->at<int64_t>(0), 100);
    // The time is not a sample of the channel of the clock.
    EXPECT_FALSE(checker.read_series(11).ok);
}

/// @brief it should pair a series with the time beside the channels that has its own
/// alignments, over a time among the channels that holds others too.
TEST(OnClockTest, PrefersTheTimeWithItsOwnAlignments) {
    OnUnderTest on(10, {{10, ::x::telem::FLOAT32_T, 0}});
    ::x::telem::Frame frame(2);
    frame.emplace(
        11,
        clocked(
            aligned_at(::x::telem::Series(std::vector<int64_t>{100, 200, 300}), 0),
            11
        )
    );
    frame.emplace(10, clocked(aligned_at(::x::telem::Series(1.0f), 2), 11));
    frame.emplace_time(
        ::x::telem::NO_GROUP,
        clocked(aligned_at(::x::telem::Series(static_cast<int64_t>(250)), 2), 11)
    );
    on.s->ingest(frame);
    bool changed = false;
    const auto [d, t] = on.next(changed);
    ASSERT_TRUE(changed);
    EXPECT_EQ(d, 1);
    auto checker = ASSERT_NIL_P(on.s->node("source"));
    EXPECT_EQ(checker.output_time(0)->at<int64_t>(0), 250);
    // The channel of the clock keeps its own samples alone.
    EXPECT_EQ(checker.read_series(11).data.series.size(), 1);
}

/// @brief it should pair each part of a data series that a writer split with the part
/// of the time series of its clock that holds it.
TEST(OnClockTest, PairsADataSeriesSplitInsideItsTime) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T, 11}});
    ::x::telem::Frame frame(3);
    frame.emplace(
        11,
        clocked(
            aligned_at(::x::telem::Series(std::vector<int64_t>{100, 200, 300}), 0),
            11
        )
    );
    frame.emplace(
        10,
        clocked(aligned_at(::x::telem::Series(std::vector<float>{1, 2}), 0), 11)
    );
    frame.emplace(10, clocked(aligned_at(::x::telem::Series(3.0f), 2), 11));
    t.on.s->ingest(frame);
    const auto first = t.fire();
    ASSERT_TRUE(first.has_value());
    EXPECT_FLOAT_EQ(first.value().first, 1);
    EXPECT_EQ(first.value().second, 100);
    const auto second = t.fire();
    ASSERT_TRUE(second.has_value());
    EXPECT_FLOAT_EQ(second.value().first, 3);
    EXPECT_EQ(second.value().second, 300);
}

/// @brief it should pair a series with the samples of a longer time series of its
/// clock that hold it.
TEST(OnClockTest, PairsADataSeriesWithASliceOfALongerTime) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T, 11}});
    ::x::telem::Frame frame(2);
    frame.emplace(
        11,
        clocked(
            aligned_at(::x::telem::Series(std::vector<int64_t>{100, 200, 300}), 0),
            11
        )
    );
    frame.emplace(10, clocked(aligned_at(::x::telem::Series(2.0f), 1), 11));
    t.on.s->ingest(frame);
    const auto fired = t.fire();
    ASSERT_TRUE(fired.has_value());
    EXPECT_FLOAT_EQ(fired.value().first, 2);
    EXPECT_EQ(fired.value().second, 200);
}

/// @brief it should pair a series with a time series of the same bounds before a
/// longer one that holds it, as an average and its input share an alignment.
TEST(OnClockTest, PairsATimeOfTheSameBoundsFirst) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T, 11}});
    ::x::telem::Frame frame(3);
    frame.emplace(
        11,
        clocked(
            aligned_at(::x::telem::Series(std::vector<int64_t>{100, 200, 300}), 0),
            11
        )
    );
    frame.emplace(10, clocked(aligned_at(::x::telem::Series(2.0f), 0), 11));
    frame.emplace(
        11,
        clocked(aligned_at(::x::telem::Series(static_cast<int64_t>(300)), 0), 11)
    );
    t.on.s->ingest(frame);
    const auto fired = t.fire();
    ASSERT_TRUE(fired.has_value());
    EXPECT_EQ(fired.value().second, 300);
}

/// @brief it should start the mark again on each change of clock, so that a series of
/// one clock does not hide a lower series of another.
TEST(OnClockTest, StartsTheMarkAgainOnEachClockChange) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T, 11}});
    t.write(10, 11, 1, 100, ::x::telem::Alignment(0, 5));
    t.expect_fire(1);
    t.clear_reads();
    t.write(10, 21, 2, 200, ::x::telem::Alignment(0, 1));
    t.expect_fire(2);
    t.clear_reads();
    t.write(10, 11, 3, 300, ::x::telem::Alignment(0, 2));
    t.expect_fire(3);
}

/// @brief it should keep the mark through a series of another clock that has no time,
/// so that a series behind the mark does not fire again.
TEST(OnClockTest, KeepsTheMarkThroughASeriesOfAnotherClockWithNoTime) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T, 99}});
    t.write(10, 99, 1, 100, ::x::telem::Alignment(0, 1));
    t.expect_fire(1);
    t.clear_reads();
    t.write_data(10, 31, 2, ::x::telem::Alignment(0, 0));
    t.write(10, 99, 3, 300, ::x::telem::Alignment(0, 0));
    EXPECT_FALSE(t.fire().has_value()) << "the earlier series is behind the mark";
}

/// @brief it should keep the time of a series that a flush keeps, so that the series
/// fires with its own time after the flush.
TEST(OnClockTest, KeepsTheTimeOfAKeptSeriesThroughAFlush) {
    const Stretches t(
        10,
        {{10, ::x::telem::FLOAT32_T, 11}, {20, ::x::telem::FLOAT32_T, 11}}
    );
    t.write(10, 11, 1, 100, ::x::telem::Alignment(0, 0));
    t.write(20, 11, 2, 200, ::x::telem::Alignment(0, 1));
    t.clear_reads();
    const auto fired = t.fire();
    ASSERT_TRUE(fired.has_value());
    EXPECT_FLOAT_EQ(fired.value().first, 1);
    EXPECT_EQ(fired.value().second, 100);
}

/// @brief it should read an index by its name, with its own samples as the time.
TEST(OnClockTest, ReadsAnIndexByName) {
    OnUnderTest on(11, {{11, ::x::telem::TIMESTAMP_T, 11}}, types::Kind::I64);
    ::x::telem::Frame frame(1);
    frame.emplace(
        11,
        clocked(aligned_at(::x::telem::Series(std::vector<int64_t>{100, 200}), 0), 11)
    );
    on.s->ingest(frame);
    bool changed = false;
    const auto [d, t] = on.next(changed);
    ASSERT_TRUE(changed);
    EXPECT_EQ(d, 2);
    auto checker = ASSERT_NIL_P(on.s->node("source"));
    EXPECT_EQ(checker.output(0)->at<int64_t>(1), 200);
    EXPECT_EQ(checker.output_time(0)->at<int64_t>(1), 200);
}

/// @brief it should list the channels of each group with no clock, in the order of
/// the groups, and no group with a clock.
TEST(TimeGroups, ListsOnlyTheGroupsWithNoClock) {
    const std::vector<Group> groups{
        {.channels = {1}, .clock = 0},
        {.channels = {3, 5}, .clock = 4},
        {.channels = {6}, .clock = 0},
    };
    EXPECT_EQ(
        time_groups(groups),
        (std::vector<std::vector<types::ChannelKey>>{{1}, {6}})
    );
}

/// @brief it should list no group for outputs on one index.
TEST(TimeGroups, ListsNoGroupForOutputsOnOneIndex) {
    const std::vector<Digest> digests{
        {.key = 1, .data_type = x::telem::FLOAT64_T, .index = 2},
        {.key = 3, .data_type = x::telem::FLOAT64_T, .index = 2},
    };
    EXPECT_TRUE(time_groups(create_groups(digests, {1, 3}, {})).empty());
}

/// @brief it should give the time of a group with no clock by its position among the
/// groups with no clock, and the time of an index group under its index.
TEST(GroupFlush, GivesAGroupWithNoClockItsTimeByPosition) {
    auto s = state_of({
        {.key = 1, .data_type = x::telem::FLOAT64_T, .index = 2},
        {.key = 3, .data_type = x::telem::FLOAT64_T, .index = 0},
        {.key = 4, .data_type = x::telem::FLOAT64_T, .index = 0},
    });
    write_flow(s, 1, {1.0}, {SUPPLIED});
    write_flow(s, 4, {4.0}, {LATER});
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<int64_t>(2, 0), SUPPLIED);
    EXPECT_EQ(out.at<double>(4, 0), 4.0);
    ASSERT_NE(out.times, nullptr);
    ASSERT_EQ(out.times->size(), 1);
    EXPECT_EQ(out.times->at(0).group, 1) << "4 is in the second group with no clock";
    EXPECT_EQ(out.times->at(0).series.at<int64_t>(0), LATER);
}

/// @brief it should give outputs on one index no time by position, so that a cycle that
/// writes one of them sends the frame that it sends on main.
TEST(GroupFlush, GivesOutputsOnOneIndexNoTimeByPosition) {
    auto s = two_on_index();
    write_flow(s, 1, {1.0}, {SUPPLIED});
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.times, nullptr);
    EXPECT_EQ(out.size(), 2);
    EXPECT_EQ(out.at<double>(1, 0), 1.0);
    EXPECT_EQ(out.at<int64_t>(2, 0), SUPPLIED);
}

namespace {
/// @brief two stored outputs with no index (3 and 4), and an output (1) on an index
/// (2).
const std::vector<Digest> APART_AND_INDEXED{
    {.key = 1, .data_type = x::telem::FLOAT64_T, .index = 2},
    {.key = 2, .data_type = x::telem::TIMESTAMP_T, .index = 2},
    {.key = 3, .data_type = x::telem::FLOAT64_T, .index = 0},
    {.key = 4, .data_type = x::telem::FLOAT64_T, .index = 0},
};
}

/// @brief it should give two stored outputs with no index a declared group and a time
/// each, so that a cycle that writes one of them sends no data and no time for the
/// other.
TEST(GroupFlush, GivesTwoOutputsWithNoIndexATimeEachInSeparateCycles) {
    const std::vector<Digest> digests{
        {.key = 3, .data_type = x::telem::FLOAT64_T, .index = 0},
        {.key = 4, .data_type = x::telem::FLOAT64_T, .index = 0},
    };
    const auto groups = create_groups(digests, {3, 4}, {});
    ASSERT_EQ(
        time_groups(groups),
        (std::vector<std::vector<types::ChannelKey>>{{3}, {4}})
    );
    State s(digests, groups);
    write_flow(s, 3, {1.0}, {LATER});
    x::telem::Frame first;
    s.flush_into(first, FLUSH_NOW);
    EXPECT_EQ(first.size(), 1);
    EXPECT_EQ(first.at<double>(3, 0), 1.0);
    ASSERT_NE(first.times, nullptr);
    ASSERT_EQ(first.times->size(), 1);
    EXPECT_EQ(first.times->at(0).group, 0);
    ASSERT_EQ(first.times->at(0).series.size(), 1);
    EXPECT_EQ(first.times->at(0).series.at<int64_t>(0), LATER);
    s.write_channel_f64(4, 2.0);
    x::telem::Frame second;
    s.flush_into(second, FLUSH_NOW);
    EXPECT_EQ(second.size(), 1);
    EXPECT_EQ(second.at<double>(4, 0), 2.0);
    ASSERT_NE(second.times, nullptr);
    ASSERT_EQ(second.times->size(), 1);
    EXPECT_EQ(second.times->at(0).group, 1);
    ASSERT_EQ(second.times->at(0).series.size(), 1);
    EXPECT_EQ(second.times->at(0).series.at<int64_t>(0), FLUSH_NOW.nanoseconds())
        << "4 is on its own clock, so the time of 3 does not move it";
    s.write_channel_f64(3, 3.0);
    x::telem::Frame third;
    s.flush_into(third, FLUSH_NOW);
    EXPECT_EQ(third.size(), 1);
    ASSERT_NE(third.times, nullptr);
    ASSERT_EQ(third.times->size(), 1);
    EXPECT_EQ(third.times->at(0).group, 0);
    EXPECT_EQ(third.times->at(0).series.at<int64_t>(0), LATER + 1)
        << "3 keeps its own last time across the cycle that wrote only 4";
}

/// @brief it should declare only the groups with no index when an output on an index
/// is among them.
TEST(TimeGroups, ListsOnlyTheGroupsWithNoIndexBesideAnOutputOnAnIndex) {
    EXPECT_EQ(
        time_groups(create_groups(APART_AND_INDEXED, {1, 3, 4}, {})),
        (std::vector<std::vector<types::ChannelKey>>{{3}, {4}})
    );
}

/// @brief it should send an output on an index with the time of its index and no
/// declared group time, in a cycle that writes only it beside groups with no index.
TEST(GroupFlush, SendsAnOutputOnAnIndexAloneWithNoGroupTime) {
    State s(APART_AND_INDEXED, create_groups(APART_AND_INDEXED, {1, 3, 4}, {}));
    write_flow(s, 1, {1.0}, {SUPPLIED});
    s.write_channel_f64(1, 2.0);
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.times, nullptr);
    EXPECT_EQ(out.size(), 2);
    EXPECT_FALSE(out.contains(3));
    EXPECT_FALSE(out.contains(4));
    ASSERT_EQ(series_of(out, 1).size(), 2);
    ASSERT_EQ(series_of(out, 2).size(), 2);
    EXPECT_EQ(out.at<int64_t>(2, 0), SUPPLIED);
    EXPECT_EQ(out.at<int64_t>(2, 1), FLUSH_NOW.nanoseconds());
}

/// @brief it should stamp the body writes of a compiled pair with no index with one
/// time, under one declared group.
TEST(GroupFlush, StampsTheBodyWritesOfACompiledPairWithOneTime) {
    const std::vector<Digest> digests{
        {.key = 3, .data_type = x::telem::FLOAT64_T, .index = 0},
        {.key = 4, .data_type = x::telem::FLOAT64_T, .index = 0},
    };
    const auto groups = create_groups(digests, {3, 4}, {{3, 4}});
    ASSERT_EQ(
        time_groups(groups),
        (std::vector<std::vector<types::ChannelKey>>{{3, 4}})
    );
    State s(digests, groups);
    s.write_channel_f64(3, 1.0);
    s.write_channel_f64(3, 2.0);
    s.write_channel_f64(4, 3.0);
    s.write_channel_f64(4, 4.0);
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.size(), 2);
    ASSERT_NE(out.times, nullptr);
    ASSERT_EQ(out.times->size(), 1);
    EXPECT_EQ(out.times->at(0).group, 0);
    ASSERT_EQ(out.times->at(0).series.size(), 2);
    EXPECT_EQ(out.times->at(0).series.at<int64_t>(0), FLUSH_NOW.nanoseconds());
    EXPECT_EQ(out.times->at(0).series.at<int64_t>(1), FLUSH_NOW.nanoseconds() + 1);
}

namespace {
/// @brief returns a frame that writer published on the bus, with data on ch in time
/// group group, and time as the time of that group.
::x::telem::Frame bus_frame(
    const std::uint64_t writer,
    const types::ChannelKey ch,
    ::x::telem::Series data,
    const std::uint32_t group,
    ::x::telem::Series time
) {
    ::x::telem::Frame frame(2);
    frame.writer = writer;
    frame.groups = std::make_unique<std::vector<std::uint32_t>>();
    frame.emplace(ch, std::move(data));
    frame.groups->back() = group;
    frame.emplace_time(group, std::move(time));
    return frame;
}

/// @brief returns a series of one stamp at alignment a.
::x::telem::Series stamp_at(const int64_t stamp, const uint64_t a) {
    return aligned_at(::x::telem::Series(stamp), a);
}
}

/// @brief it should pair a series with no clock from the bus with the time that its
/// writer gave its group in the same frame.
TEST(OnGroupTimeTest, PairsASeriesWithNoClockWithTheTimeOfItsGroup) {
    OnUnderTest on(10, {{10, ::x::telem::FLOAT32_T, 0}});
    on.s->ingest(bus_frame(
        7,
        10,
        aligned_at(::x::telem::Series(std::vector<float>{1, 2}), 0),
        0,
        aligned_at(::x::telem::Series(std::vector<int64_t>{100, 200}), 0)
    ));
    bool changed = false;
    const auto [d, t] = on.next(changed);
    ASSERT_TRUE(changed);
    EXPECT_EQ(d, 2);
    EXPECT_EQ(t, 2);
    auto checker = ASSERT_NIL_P(on.s->node("source"));
    EXPECT_EQ(checker.output_time(0)->at<int64_t>(0), 100);
    EXPECT_EQ(checker.output_time(0)->at<int64_t>(1), 200);
}

/// @brief it should start the mark again when another writer sends the channel, since
/// each writer aligns its groups with no clock on its own.
TEST(OnGroupTimeTest, StartsTheMarkAgainForANewWriter) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T, 0}});
    t.on.s->ingest(
        bus_frame(7, 10, aligned_at(::x::telem::Series(1.0f), 5), 0, stamp_at(100, 5))
    );
    t.expect_fire(1);
    t.clear_reads();
    t.on.s->ingest(
        bus_frame(8, 10, aligned_at(::x::telem::Series(2.0f), 0), 0, stamp_at(200, 0))
    );
    const auto fired = t.fire();
    ASSERT_TRUE(fired.has_value()) << "the new writer's series is not behind the mark";
    EXPECT_FLOAT_EQ(fired.value().first, 2);
    EXPECT_EQ(fired.value().second, 200);
}

/// @brief it should keep the mark for one writer, so that a series behind it does not
/// fire again.
TEST(OnGroupTimeTest, KeepsTheMarkForOneWriter) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T, 0}});
    t.on.s->ingest(
        bus_frame(7, 10, aligned_at(::x::telem::Series(1.0f), 5), 0, stamp_at(100, 5))
    );
    t.expect_fire(1);
    t.clear_reads();
    t.on.s->ingest(
        bus_frame(7, 10, aligned_at(::x::telem::Series(2.0f), 0), 0, stamp_at(200, 0))
    );
    EXPECT_FALSE(t.fire().has_value()) << "the series is behind the mark";
}

/// @brief it should stamp a series with no clock and no group on its arrival, though
/// the frame holds the time of a group.
TEST(OnGroupTimeTest, StampsASeriesWithNoGroupOnArrival) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T, 0}});
    auto frame = bus_frame(
        7,
        20,
        aligned_at(::x::telem::Series(9.0f), 0),
        0,
        stamp_at(100, 0)
    );
    frame.emplace(10, aligned_at(::x::telem::Series(1.0f), 0));
    t.on.s->ingest(frame);
    const auto fired = t.fire();
    ASSERT_TRUE(fired.has_value());
    EXPECT_FLOAT_EQ(fired.value().first, 1);
    EXPECT_EQ(fired.value().second, 0) << "the first stamp that the cycle reserves";
}

/// @brief it should pair a series with a clock with the time under its index, and not
/// with the time of its group.
TEST(OnGroupTimeTest, PairsASeriesWithAClockByItsIndex) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T, 11}});
    auto frame = bus_frame(
        7,
        10,
        clocked(aligned_at(::x::telem::Series(1.0f), 0), 11),
        0,
        stamp_at(999, 0)
    );
    frame.emplace(11, clocked(stamp_at(100, 0), 11));
    t.on.s->ingest(frame);
    const auto fired = t.fire();
    ASSERT_TRUE(fired.has_value());
    EXPECT_EQ(fired.value().second, 100);
}

/// @brief it should keep the group time of a series that a flush keeps.
TEST(OnGroupTimeTest, KeepsTheGroupTimeOfAKeptSeriesThroughAFlush) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T, 0}});
    t.on.s->ingest(
        bus_frame(7, 10, aligned_at(::x::telem::Series(1.0f), 0), 0, stamp_at(100, 0))
    );
    t.on.s->ingest(
        bus_frame(7, 10, aligned_at(::x::telem::Series(2.0f), 1), 0, stamp_at(200, 1))
    );
    t.clear_reads();
    const auto fired = t.fire();
    ASSERT_TRUE(fired.has_value());
    EXPECT_FLOAT_EQ(fired.value().first, 2);
    EXPECT_EQ(fired.value().second, 200);
}

/// @brief it should not fire on a series whose group time holds another number of
/// samples, and fire on the next series.
TEST(OnGroupTimeTest, SkipsAGroupTimeOfAnotherLength) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T, 0}});
    t.on.s->ingest(bus_frame(
        7,
        10,
        aligned_at(::x::telem::Series(std::vector<float>{1, 2}), 0),
        0,
        stamp_at(100, 0)
    ));
    t.on.s->ingest(
        bus_frame(7, 10, aligned_at(::x::telem::Series(3.0f), 2), 0, stamp_at(300, 2))
    );
    const auto fired = t.fire();
    ASSERT_TRUE(fired.has_value());
    EXPECT_FLOAT_EQ(fired.value().first, 3);
    EXPECT_EQ(fired.value().second, 300);
}

/// @brief adds to frame a series of channel key on clock at alignment, and its time
/// beside the channels unless stamps is empty.
void emplace_part(
    ::x::telem::Frame &frame,
    const std::uint32_t key,
    ::x::telem::Series data,
    const std::vector<int64_t> &stamps,
    const std::uint32_t clock,
    const uint64_t alignment
) {
    frame.emplace(key, clocked(aligned_at(std::move(data), alignment), clock));
    if (!stamps.empty())
        frame.emplace_time(
            ::x::telem::NO_GROUP,
            clocked(aligned_at(::x::telem::Series(stamps), alignment), clock)
        );
}

/// @brief it should give the samples of the series that a frame added, and their times,
/// in one cycle, and then those of the next frame alone.
TEST(JoinSeriesTest, GivesTheSamplesOfAllSeriesWithTheirTimesAtOnce) {
    OnUnderTest on(10, {{10, ::x::telem::FLOAT32_T, 0}});
    auto checker = ASSERT_NIL_P(on.s->node("source"));
    bool changed = false;
    for (const int64_t first: {1, 4}) {
        ::x::telem::Frame frame(3);
        for (auto i = first; i < first + 3; i++)
            emplace_part(
                frame,
                10,
                ::x::telem::Series(static_cast<float>(11 * i)),
                {i},
                12,
                2 * i
            );
        on.s->ingest(frame);
        on.s->join_series();
        EXPECT_EQ(on.next(changed), (std::pair<size_t, size_t>{3, 3}));
        const auto f = static_cast<float>(11 * first);
        EXPECT_EQ(
            checker.output(0)->values<float>(),
            (std::vector<float>{f, f + 11, f + 22})
        );
        EXPECT_EQ(
            checker.output_time(0)->values<int64_t>(),
            (std::vector<int64_t>{first, first + 1, first + 2})
        );
        on.next(changed);
        EXPECT_FALSE(changed);
        ::x::telem::Frame out;
        on.s->flush_into(out, FLUSH_NOW);
    }
}

/// @brief the digests of channel 10 on clock 12, and of the clock when it is named.
std::vector<runtime::state::ChannelDigest> on_clock_12(const bool named) {
    std::vector<runtime::state::ChannelDigest> digests{
        {10, ::x::telem::FLOAT32_T, 12},
    };
    if (named) digests.push_back({12, ::x::telem::TIMESTAMP_T, 12});
    return digests;
}

/// @brief gives node the series of frame in one cycle, and returns the samples that it
/// emits. The cycle after it must emit nothing.
template<typename T>
std::vector<T> gathered(const OnUnderTest &on, const ::x::telem::Frame &frame) {
    on.s->ingest(frame);
    on.s->join_series();
    std::vector<T> out;
    bool changed = false;
    const auto [data, time] = on.next(changed);
    EXPECT_EQ(data, time);
    if (changed)
        out = ASSERT_NIL_P(on.s->node("source")).output(0)->template values<T>();
    on.next(changed);
    EXPECT_FALSE(changed);
    ::x::telem::Frame flushed;
    on.s->flush_into(flushed, FLUSH_NOW);
    return out;
}

/// @brief adds to frame a series of channel 10 and one of the channel of its clock.
void emplace_named(
    ::x::telem::Frame &frame,
    const std::vector<float> &data,
    const std::vector<int64_t> &stamps,
    const ::x::telem::Alignment alignment
) {
    const auto at = alignment.uint64();
    if (!data.empty()) emplace_part(frame, 10, ::x::telem::Series(data), {}, 12, at);
    ::x::telem::Series time(stamps, ::x::telem::TIMESTAMP_T);
    frame.emplace(12, clocked(aligned_at(std::move(time), at), 12));
}

/// @brief it should give as many samples of a time that the program reads by name as of
/// a channel on its clock.
TEST(JoinSeriesTest, GivesANamedTimeLikeItsChannel) {
    const auto frame = [] {
        ::x::telem::Frame fr(6);
        for (const int64_t i: {1, 2, 3})
            emplace_named(
                fr,
                {static_cast<float>(11 * i)},
                {i},
                ::x::telem::Alignment(static_cast<uint64_t>(2 * i))
            );
        return fr;
    };
    const OnUnderTest values(10, on_clock_12(true));
    EXPECT_EQ(gathered<float>(values, frame()), (std::vector<float>{11, 22, 33}));
    const OnUnderTest times(12, on_clock_12(true), types::Kind::I64);
    EXPECT_EQ(gathered<int64_t>(times, frame()), (std::vector<int64_t>{1, 2, 3}));
}

/// @brief it should not give the stamps of earlier sessions of a named time again.
TEST(JoinSeriesTest, DoesNotGiveTheTimesOfEarlierSessionsAgain) {
    const OnUnderTest times(12, on_clock_12(true), types::Kind::I64);
    for (const uint32_t i: {3, 4, 5}) {
        ::x::telem::Frame fr(1);
        emplace_named(fr, {}, {i}, ::x::telem::Alignment(i, 0));
        EXPECT_EQ(gathered<int64_t>(times, fr), (std::vector<int64_t>{i}));
    }
    ::x::telem::Frame again(6);
    for (const uint32_t i: {3, 4, 5})
        emplace_named(again, {1.0f}, {i}, ::x::telem::Alignment(i, 0));
    EXPECT_TRUE(gathered<int64_t>(times, again).empty());
}

/// @brief it should give the samples that go on in the first stretch of a frame that
/// ended in another one.
TEST(JoinSeriesTest, GivesTheNextSamplesOfTheFirstStretch) {
    const OnUnderTest values(10, on_clock_12(true));
    ::x::telem::Frame first(4);
    emplace_named(first, {1}, {1}, ::x::telem::Alignment(1, 5));
    emplace_named(first, {2, 3, 4}, {2, 3, 4}, ::x::telem::Alignment(2, 0));
    EXPECT_EQ(gathered<float>(values, first), (std::vector<float>{1, 2, 3, 4}));
    ::x::telem::Frame second(2);
    emplace_named(second, {5}, {5}, ::x::telem::Alignment(1, 6));
    EXPECT_EQ(gathered<float>(values, second), (std::vector<float>{5}));
}

/// @brief it should give each sample its own time when one time holds those of several
/// series, and convert series of another data type.
TEST(JoinSeriesTest, GivesEachSampleItsOwnTime) {
    const OnUnderTest on(10, on_clock_12(false));
    ::x::telem::Frame frame(2);
    emplace_part(frame, 10, ::x::telem::Series(11.0f), {}, 12, 0);
    emplace_part(frame, 10, ::x::telem::Series(22.0), {}, 12, 2);
    frame.emplace_time(
        ::x::telem::NO_GROUP,
        clocked(::x::telem::Series(std::vector<int64_t>{1, 2, 3}), 12)
    );
    EXPECT_EQ(gathered<float>(on, frame), (std::vector<float>{11, 22}));
    EXPECT_EQ(
        ASSERT_NIL_P(on.s->node("source")).output_time(0)->values<int64_t>(),
        (std::vector<int64_t>{1, 3})
    );
}

/// @brief it should give the series with no clock of each frame at once, each sample
/// with a later time.
TEST(JoinSeriesTest, GivesEachSeriesWithNoClockOfEachFrame) {
    const OnUnderTest on(10, {{10, ::x::telem::FLOAT32_T, 0}});
    const auto checker = ASSERT_NIL_P(on.s->node("source"));
    bool changed = false;
    int64_t last = 0;
    for (const float first: {1.0f, 11.0f}) {
        ::x::telem::Frame frame(3);
        const auto at = static_cast<uint64_t>(first) * 10;
        emplace_part(frame, 10, ::x::telem::Series(first), {}, 0, at);
        emplace_part(frame, 10, ::x::telem::Series(first + 1), {}, 0, at + 5);
        emplace_part(frame, 10, ::x::telem::Series(first + 2), {}, 0, at + 10);
        on.s->ingest(frame);
        on.s->join_series();
        EXPECT_EQ(on.next(changed), (std::pair<size_t, size_t>{3, 3}));
        EXPECT_EQ(
            checker.output(0)->values<float>(),
            (std::vector<float>{first, first + 1, first + 2})
        );
        for (const auto stamp: checker.output_time(0)->values<int64_t>()) {
            EXPECT_GT(stamp, last);
            last = stamp;
        }
        ::x::telem::Frame out;
        on.s->flush_into(out, FLUSH_NOW);
    }
}

}
