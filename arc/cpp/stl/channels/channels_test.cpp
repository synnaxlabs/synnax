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
#include <utility>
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

/// @brief returns a state over digests, with each channel an output, and one time group
/// for each group of compiled.
State state_of(
    const std::vector<Digest> &digests,
    const std::vector<Group> &compiled = {}
) {
    return {digests, testutil::groups_of(digests, compiled)};
}

/// @brief returns the time that frame holds for a time group.
const x::telem::Series &
time_in(const x::telem::Frame &frame, const std::uint32_t group = 0) {
    const auto *time = frame.time(group);
    if (time == nullptr) throw std::runtime_error("time group not in frame");
    return *time;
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
    std::shared_ptr<State> channels;
    std::shared_ptr<runtime::state::State> s;
    std::unique_ptr<runtime::node::Node> node;

    OnUnderTest(
        const uint32_t ch,
        const std::vector<Digest> &channels,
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
        this->channels = std::make_shared<State>(state_of(channels));
        this->s = testutil::open_state(this->ir);
        channels::Module module(this->channels, nullptr, nullptr);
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

/// @brief it should return no merged groups for a program with no time groups.
TEST(MergedGroups, ReturnsNoGroupsForAProgramWithNone) {
    EXPECT_TRUE(merged_groups(ir::IR{}).empty());
}

/// @brief it should return the channels of each time group of a program, in order.
TEST(MergedGroups, ReturnsTheChannelsOfEachTimeGroup) {
    ir::IR prog;
    prog.time_groups = std::vector<ir::TimeGroup>{
        {.channels = {1, 3}},
        {.channels = {2, 4, 5}},
    };
    const auto merged = merged_groups(prog);
    ASSERT_EQ(merged.size(), 2);
    EXPECT_EQ(merged[0], std::vector<types::ChannelKey>({1, 3}));
    EXPECT_EQ(merged[1], std::vector<types::ChannelKey>({2, 4, 5}));
}

TEST(ChannelModuleTest, CreateSourceNode) {
    OnUnderTest source(10, {{10, ::x::telem::FLOAT32_T}});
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

    channels::Module module(nullptr, nullptr, nullptr);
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

    channels::Module module(nullptr, nullptr, nullptr);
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

    channels::Module module(nullptr, nullptr, nullptr);
    auto state_node = ASSERT_NIL_P(s->node("unknown"));
    const auto node = ASSERT_OCCURRED_AS_P(
        module.create(runtime::node::Config(ir, ir_node, std::move(state_node))),
        x::errors::NOT_FOUND
    );
    EXPECT_EQ(node, nullptr);
}

TEST(ChannelModuleTest, HandlesOnAndWrite) {
    channels::Module module(nullptr, nullptr, nullptr);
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
    const auto channels = std::make_shared<State>(
        state_of({{10, ::x::telem::FLOAT32_T}, {20, ::x::telem::FLOAT32_T}})
    );
    const auto s = testutil::open_state(ir);
    channels::Module module(channels, nullptr, nullptr);
    ::x::telem::Frame frame(4);
    frame.emplace(10, clocked(::x::telem::Series(1.0f), 11));
    frame.emplace_time(
        ::x::telem::NO_GROUP,
        clocked(::x::telem::Series(static_cast<int64_t>(100)), 11)
    );
    frame.emplace(20, clocked(::x::telem::Series(2.0f), 21));
    frame.emplace_time(
        ::x::telem::NO_GROUP,
        clocked(::x::telem::Series(static_cast<int64_t>(500)), 21)
    );
    channels->ingest(frame);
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
    OnUnderTest source(10, {{10, ::x::telem::FLOAT32_T}});
    const auto &s = source.s;
    const auto &node = source.node;

    ::x::telem::Frame frame(2);
    auto data = ::x::telem::Series(std::vector<float>{1.5f, 2.5f, 3.5f});
    auto time = ::x::telem::Series(std::vector<int64_t>{100, 101, 102});
    frame.emplace(10, clocked(std::move(data), 11));
    frame.emplace_time(::x::telem::NO_GROUP, clocked(std::move(time), 11));
    source.channels->ingest(frame);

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
    OnUnderTest source(10, {{10, ::x::telem::FLOAT32_T}});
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
    frame.emplace_time(::x::telem::NO_GROUP, clocked(std::move(time), 11));
    source.channels->ingest(frame);

    ASSERT_NIL(node->next(ctx));
    auto checker = ASSERT_NIL_P(s->node("source"));
    const auto &output = checker.output(0);
    ASSERT_EQ(output->size(), 2);
    EXPECT_FLOAT_EQ(output->at<float>(0), 2.5f);
    EXPECT_EQ(output->time_range, range);
    EXPECT_EQ(checker.output_time(0)->time_range, range);
}

TEST(OnTest, SkipsABatchTakenEntirelyBeforeEntry) {
    OnUnderTest source(10, {{10, ::x::telem::FLOAT32_T}});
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
    frame1.emplace_time(::x::telem::NO_GROUP, clocked(std::move(t1), 11));
    source.channels->ingest(frame1);

    ::x::telem::Frame frame2(2);
    auto d2 = ::x::telem::Series(3.5f);
    d2.alignment = ::x::telem::Alignment(2);
    auto t2 = ::x::telem::Series(static_cast<int64_t>(201));
    t2.alignment = ::x::telem::Alignment(2);
    frame2.emplace(10, clocked(std::move(d2), 11));
    frame2.emplace_time(::x::telem::NO_GROUP, clocked(std::move(t2), 11));
    source.channels->ingest(frame2);

    ASSERT_NIL(node->next(ctx));
    EXPECT_TRUE(changed);
    auto checker = ASSERT_NIL_P(s->node("source"));
    const auto &output = checker.output(0);
    ASSERT_EQ(output->size(), 1);
    EXPECT_FLOAT_EQ(output->at<float>(0), 3.5f);
    EXPECT_EQ(output->alignment, ::x::telem::Alignment(2));
}

TEST(OnTest, TrimsAStringBatchAtEntry) {
    OnUnderTest source(12, {{12, ::x::telem::STRING_T}}, types::Kind::String);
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
    frame.emplace_time(
        ::x::telem::NO_GROUP,
        clocked(::x::telem::Series(std::vector<int64_t>{100, 101, 102}), 13)
    );
    source.channels->ingest(frame);

    ASSERT_NIL(node->next(ctx));
    auto checker = ASSERT_NIL_P(s->node("source"));
    const auto &output = checker.output(0);
    ASSERT_EQ(output->size(), 2);
    EXPECT_EQ(output->at<std::string>(0), "b");
    EXPECT_EQ(output->at<std::string>(1), "c");
    EXPECT_EQ(checker.output_time(0)->at<int64_t>(0), 101);
}

TEST(OnTest, NextHandlesChannelWithoutIndex) {
    OnUnderTest source(20, {{20, ::x::telem::INT32_T}}, types::Kind::I32);
    const auto &s = source.s;
    const auto &node = source.node;

    ::x::telem::Frame frame(1);
    auto data = ::x::telem::Series(std::vector<int32_t>{100, 200});
    frame.emplace(20, std::move(data));
    source.channels->ingest(frame);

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
    OnUnderTest source(999, {{999, ::x::telem::FLOAT32_T}});
    const auto &node = source.node;

    bool changed = false;
    auto ctx = make_context(&changed);
    ASSERT_NIL(node->next(ctx));

    EXPECT_FALSE(changed);
}

TEST(OnTest, NextHandlesMultipleSeries) {
    OnUnderTest source(10, {{10, ::x::telem::FLOAT32_T}});
    const auto &s = source.s;
    const auto &node = source.node;

    ::x::telem::Frame frame1(2);
    auto d1 = ::x::telem::Series(1.0f);
    d1.alignment = ::x::telem::Alignment(0);
    auto t1 = ::x::telem::Series(static_cast<int64_t>(10));
    t1.alignment = ::x::telem::Alignment(0);
    frame1.emplace(10, clocked(std::move(d1), 11));
    frame1.emplace_time(::x::telem::NO_GROUP, clocked(std::move(t1), 11));
    source.channels->ingest(frame1);

    ::x::telem::Frame frame2(2);
    auto d2 = ::x::telem::Series(2.0f);
    d2.alignment = ::x::telem::Alignment(1);
    auto t2 = ::x::telem::Series(static_cast<int64_t>(20));
    t2.alignment = ::x::telem::Alignment(1);
    frame2.emplace(10, clocked(std::move(d2), 11));
    frame2.emplace_time(::x::telem::NO_GROUP, clocked(std::move(t2), 11));
    source.channels->ingest(frame2);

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
    OnUnderTest source(11, {{11, ::x::telem::TIMESTAMP_T}});
    const auto &s = source.s;
    const auto &node = source.node;
    const auto write = [&](const std::uint32_t from,
                           const std::vector<int64_t> &stamps) {
        auto time = ::x::telem::Series(::x::telem::TIMESTAMP_T, stamps.size());
        for (const auto stamp: stamps)
            time.write(::x::telem::Timestamp(stamp));
        time.alignment = ::x::telem::Alignment(3, from);
        source.channels->ingest(::x::telem::Frame(11, clocked(std::move(time), 11)));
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
    OnUnderTest source(10, {{10, ::x::telem::FLOAT32_T}});
    const auto &node = source.node;

    ::x::telem::Frame frame1(2);
    auto d1 = ::x::telem::Series(1.0f);
    auto t1 = ::x::telem::Series(static_cast<int64_t>(10));
    frame1.emplace(10, clocked(std::move(d1), 11));
    frame1.emplace_time(::x::telem::NO_GROUP, clocked(std::move(t1), 11));
    source.channels->ingest(frame1);

    ::x::telem::Frame frame2(1);
    auto d2 = ::x::telem::Series(2.0f);
    frame2.emplace(10, clocked(std::move(d2), 11));
    source.channels->ingest(frame2);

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
    OnUnderTest source(30, {{30, ::x::telem::FLOAT64_T}}, types::Kind::F64);
    const auto &node = source.node;

    ::x::telem::Frame frame(2);
    auto data = ::x::telem::Series(std::vector<double>{1.0, 2.0});
    data.alignment = ::x::telem::Alignment(100);
    auto time = ::x::telem::Series(std::vector<int64_t>{10, 20});
    time.alignment = ::x::telem::Alignment(200);
    frame.emplace(30, clocked(std::move(data), 31));
    frame.emplace_time(::x::telem::NO_GROUP, clocked(std::move(time), 31));
    source.channels->ingest(frame);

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
    OnUnderTest source(10, {{10, ::x::telem::FLOAT32_T}});
    const auto &node = source.node;

    ::x::telem::Frame frame(2);
    auto data = ::x::telem::Series(1.0f);
    auto time = ::x::telem::Series(static_cast<int64_t>(10));
    frame.emplace(10, clocked(std::move(data), 11));
    frame.emplace_time(::x::telem::NO_GROUP, clocked(std::move(time), 11));
    source.channels->ingest(frame);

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
    std::shared_ptr<State> channels;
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

        this->channels = std::make_shared<State>(state_of({{100, channel_type}}));
        this->s = testutil::open_state(this->ir);
        channels::Module module(this->channels, nullptr, nullptr);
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
    w.channels->flush_into(out, FLUSH_NOW);
    EXPECT_FALSE(out.empty());
    ASSERT_TRUE(out.contains(100));
    EXPECT_FLOAT_EQ(out.at<float>(100, 0), 7.7f);
    EXPECT_FLOAT_EQ(out.at<float>(100, 1), 8.8f);
    EXPECT_EQ(time_in(out).at<int64_t>(0), 500);
    EXPECT_EQ(time_in(out).at<int64_t>(1), 501);
}

/// @brief a write node over channel 100 that takes a series f64.
class SeriesWriteUnderTest {
    WriteUnderTest w;
    std::unique_ptr<runtime::node::Node> sink;

public:
    /// @brief whether the last cycle marked the output as changed.
    bool changed = false;
    /// @brief the error that the last cycle reported.
    x::errors::Error error;

    explicit SeriesWriteUnderTest(const ::x::telem::DataType &channel_type):
        w(types::Kind::U32, channel_type) {
        types::Type series;
        series.kind = types::Kind::Series;
        series.elem = types::Type{.kind = types::Kind::F64};
        this->w.ir.nodes[1].inputs[0].type = std::move(series);
        channels::Module module(this->w.channels, nullptr, nullptr);
        this->sink = ASSERT_NIL_P(module.create(
            runtime::node::Config(
                this->w.ir,
                this->w.ir.nodes[1],
                ASSERT_NIL_P(this->w.s->node("sink"))
            )
        ));
    }

    /// @brief sends each series of values at now, and returns what the cycle writes.
    x::telem::Frame
    cycle(const int64_t now, const std::vector<std::vector<double>> &values) {
        auto upstream = ASSERT_NIL_P(this->w.s->node("upstream"));
        auto data = x::mem::make_local_shared<::x::telem::Series>(
            ::x::telem::BYTES_T,
            0
        );
        for (const auto &v: values)
            data->write_bytes(
                {reinterpret_cast<const char *>(v.data()), v.size() * sizeof(double)}
            );
        upstream.output(0) = data;
        upstream.output_time(0) = x::mem::make_local_shared<::x::telem::Series>(
            std::vector<int64_t>(values.size(), now)
        );
        upstream.mark_fresh(0);
        this->changed = false;
        this->error = x::errors::NIL;
        runtime::node::Context ctx{
            .mark_changed = [this](size_t) { this->changed = true; },
            .report_error = [this](const x::errors::Error &e) { this->error = e; },
        };
        EXPECT_NIL(this->sink->next(ctx));
        x::telem::Frame out;
        this->w.channels->flush_into(out, ::x::telem::Timestamp(now));
        return out;
    }
};

/// @brief it should write each element of a series 1 ns apart, after the last write of
/// the cycle before, and nothing for an empty series.
TEST(WriteTest, NextWritesEachElementOfASeries) {
    SeriesWriteUnderTest w(::x::telem::FLOAT32_T);

    const auto first = w.cycle(500, {{1.5, 2.5}, {3.5}});
    ASSERT_NIL(w.error);
    ASSERT_TRUE(first.contains(100));
    EXPECT_FLOAT_EQ(first.at<float>(100, 0), 1.5f);
    EXPECT_FLOAT_EQ(first.at<float>(100, 1), 2.5f);
    EXPECT_FLOAT_EQ(first.at<float>(100, 2), 3.5f);
    EXPECT_EQ(time_in(first).values<int64_t>(), (std::vector<int64_t>{500, 501, 502}));

    const auto second = w.cycle(501, {{4.5, 5.5}});
    EXPECT_EQ(time_in(second).values<int64_t>(), (std::vector<int64_t>{503, 504}));

    EXPECT_TRUE(w.cycle(600, {{}}).empty());
    EXPECT_NIL(w.error);
    EXPECT_TRUE(w.changed);
}

/// @brief it should write no element of a cycle when one does not convert to the data
/// type of the channel.
TEST(WriteTest, NextWritesNoSeriesWhenAnElementDoesNotConvert) {
    SeriesWriteUnderTest w(::x::telem::INT32_T);
    EXPECT_TRUE(w.cycle(500, {{1.0, 2.0}, {1e20}}).empty());
    ASSERT_OCCURRED_AS(w.error, ::x::telem::OUT_OF_RANGE);
    EXPECT_FALSE(w.changed);

    EXPECT_EQ(w.cycle(501, {{3.0}}).at<int32_t>(100, 0), 3);
    EXPECT_NIL(w.error);
}

/// @brief a time input that does not match the data length reports an error and
/// skips the write instead of synthesizing a time.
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
    w.channels->flush_into(out, FLUSH_NOW);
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
    w.channels->flush_into(out, FLUSH_NOW);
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
    w.channels->flush_into(out, FLUSH_NOW);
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
    w.channels->flush_into(out1, FLUSH_NOW);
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
    w.channels->flush_into(out2, FLUSH_NOW);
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

    const auto channels = std::make_shared<State>(
        state_of({{1, ::x::telem::INT32_T}, {3, ::x::telem::INT32_T}})
    );
    const auto s = testutil::open_state(ir);

    channels::Module module(channels, nullptr, nullptr);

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
    ingest_frame.emplace_time(::x::telem::NO_GROUP, clocked(std::move(time), 2));
    channels->ingest(ingest_frame);

    auto ctx = make_context();
    ASSERT_NIL(source->next(ctx));

    auto write_checker = ASSERT_NIL_P(s->node("write"));
    EXPECT_TRUE(write_checker.refresh_inputs());

    ASSERT_NIL(sink->next(ctx));

    x::telem::Frame out;
    channels->flush_into(out, FLUSH_NOW);
    EXPECT_FALSE(out.empty());
    ASSERT_TRUE(out.contains(3));
    EXPECT_EQ(out.at<int32_t>(3, 0), 42);
    EXPECT_EQ(out.at<int32_t>(3, 1), 99);
}

TEST(ChannelStateTest, FlushPreservesLatestSeries) {
    State s;

    auto series1 = x::telem::Series(x::telem::FLOAT32_T, 3);
    series1.write(1.0f);
    series1.write(2.0f);
    series1.write(3.0f);
    s.ingest(x::telem::Frame(10, std::move(series1)));

    auto series2 = x::telem::Series(x::telem::FLOAT32_T, 2);
    series2.write(4.0f);
    series2.write(5.0f);
    s.ingest(x::telem::Frame(10, std::move(series2)));

    auto [data_before, ok_before] = s.read_value(10);
    ASSERT_TRUE(ok_before);
    ASSERT_EQ(data_before.series.size(), 2);

    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);

    auto [data_after, ok_after] = s.read_value(10);
    ASSERT_TRUE(ok_after);
    ASSERT_EQ(data_after.series.size(), 1);
    EXPECT_EQ(data_after.series[0].size(), 2);
    EXPECT_EQ(data_after.series[0].at<float>(0), 4.0f);
    EXPECT_EQ(data_after.series[0].at<float>(1), 5.0f);
}

TEST(ChannelStateTest, FlushPreservesMultipleChannels) {
    State s;

    auto series1 = x::telem::Series(x::telem::FLOAT32_T, 2);
    series1.write(1.0f);
    series1.write(2.0f);
    s.ingest(x::telem::Frame(10, std::move(series1)));

    auto series2 = x::telem::Series(x::telem::FLOAT64_T, 3);
    series2.write(10.0);
    series2.write(20.0);
    series2.write(30.0);
    s.ingest(x::telem::Frame(20, std::move(series2)));

    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);

    auto [data10, ok10] = s.read_value(10);
    ASSERT_TRUE(ok10);
    ASSERT_EQ(data10.series.size(), 1);
    EXPECT_EQ(data10.series[0].at<float>(-1), 2.0f);

    auto [data20, ok20] = s.read_value(20);
    ASSERT_TRUE(ok20);
    ASSERT_EQ(data20.series.size(), 1);
    EXPECT_EQ(data20.series[0].at<double>(-1), 30.0);
}

TEST(ChannelStateTest, PreservedDataAvailableNextCycle) {
    State s;

    auto series1 = x::telem::Series(x::telem::FLOAT32_T, 2);
    series1.write(1.0f);
    series1.write(2.0f);
    s.ingest(x::telem::Frame(10, std::move(series1)));
    x::telem::Frame out1;
    s.flush_into(out1, FLUSH_NOW);

    auto series2 = x::telem::Series(x::telem::FLOAT32_T, 2);
    series2.write(3.0f);
    series2.write(4.0f);
    s.ingest(x::telem::Frame(20, std::move(series2)));

    auto [data10, ok10] = s.read_value(10);
    ASSERT_TRUE(ok10);
    EXPECT_EQ(data10.series[0].at<float>(-1), 2.0f);

    auto [data20, ok20] = s.read_value(20);
    ASSERT_TRUE(ok20);
    EXPECT_EQ(data20.series[0].at<float>(-1), 4.0f);

    x::telem::Frame out2;
    s.flush_into(out2, FLUSH_NOW);

    auto [data10_2, ok10_2] = s.read_value(10);
    ASSERT_TRUE(ok10_2);
    EXPECT_EQ(data10_2.series[0].at<float>(-1), 2.0f);

    auto [data20_2, ok20_2] = s.read_value(20);
    ASSERT_TRUE(ok20_2);
    EXPECT_EQ(data20_2.series[0].at<float>(-1), 4.0f);
}

TEST(ChannelStateTest, NewDataOverwritesPreserved) {
    State s;

    auto series1 = x::telem::Series(x::telem::FLOAT32_T, 1);
    series1.write(100.0f);
    s.ingest(x::telem::Frame(10, std::move(series1)));
    x::telem::Frame out1;
    s.flush_into(out1, FLUSH_NOW);

    auto [data1, ok1] = s.read_value(10);
    ASSERT_TRUE(ok1);
    EXPECT_EQ(data1.series[0].at<float>(-1), 100.0f);

    auto series2 = x::telem::Series(x::telem::FLOAT32_T, 1);
    series2.write(200.0f);
    s.ingest(x::telem::Frame(10, std::move(series2)));
    x::telem::Frame out2;
    s.flush_into(out2, FLUSH_NOW);

    auto [data2, ok2] = s.read_value(10);
    ASSERT_TRUE(ok2);
    ASSERT_EQ(data2.series.size(), 1);
    EXPECT_EQ(data2.series[0].at<float>(-1), 200.0f);
}

TEST(ChannelStateTest, SingleSeriesNoOp) {
    State s;

    auto series = x::telem::Series(x::telem::INT32_T, 3);
    series.write(1);
    series.write(2);
    series.write(3);
    s.ingest(x::telem::Frame(10, std::move(series)));

    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);

    auto [data, ok] = s.read_value(10);
    ASSERT_TRUE(ok);
    ASSERT_EQ(data.series.size(), 1);
    EXPECT_EQ(data.series[0].size(), 3);
    EXPECT_EQ(data.series[0].at<int32_t>(0), 1);
    EXPECT_EQ(data.series[0].at<int32_t>(1), 2);
    EXPECT_EQ(data.series[0].at<int32_t>(2), 3);
}

TEST(ChannelStateTest, EmptyState) {
    State s;

    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);

    auto [data, ok] = s.read_value(10);
    ASSERT_FALSE(ok);
    EXPECT_TRUE(data.series.empty());
}

TEST(ChannelStateTest, UnknownChannel) {
    State s;

    auto series = x::telem::Series(x::telem::FLOAT32_T, 1);
    series.write(1.0f);
    s.ingest(x::telem::Frame(10, std::move(series)));

    auto [data, ok] = s.read_value(99);
    ASSERT_FALSE(ok);
    EXPECT_TRUE(data.series.empty());
}

TEST(ChannelStateTest, ResetClearsReadsAndWrites) {
    State s;

    auto series = x::telem::Series(x::telem::FLOAT32_T, 2);
    series.write(1.0f);
    series.write(2.0f);
    s.ingest(x::telem::Frame(10, std::move(series)));

    auto [data_before, ok_before] = s.read_value(10);
    ASSERT_TRUE(ok_before);
    ASSERT_EQ(data_before.series.size(), 1);

    s.reset();

    auto [data_after, ok_after] = s.read_value(10);
    ASSERT_FALSE(ok_after);
    EXPECT_TRUE(data_after.series.empty());
}

TEST(ChannelStateTest, WriteValue_AccumulatesSameChannelIntoSingleSeries) {
    auto channel_state = state_of(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T}}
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

    ASSERT_NE(out.time(0), nullptr);
}

TEST(ChannelStateTest, WriteChannelTyped_WritesTimestamp) {
    auto channel_state = state_of(
        std::vector<Digest>{{.key = 5, .data_type = ::x::telem::INT32_T}}
    );

    channel_state.write_channel_typed(5, ::x::telem::INT32_T, 10);
    channel_state.write_channel_typed(5, ::x::telem::INT32_T, 20);

    x::telem::Frame out;
    channel_state.flush_into(out, FLUSH_NOW);

    ASSERT_TRUE(out.contains(5));
    EXPECT_EQ(out.at<int32_t>(5, 0), 10);
    EXPECT_EQ(out.at<int32_t>(5, 1), 20);

    ASSERT_NE(out.time(0), nullptr);
}

TEST(ChannelStateTest, WriteChannelTyped_WritesOnlyData) {
    auto channel_state = state_of(
        std::vector<Digest>{{.key = 7, .data_type = ::x::telem::FLOAT64_T}}
    );

    channel_state.write_channel_typed(7, ::x::telem::FLOAT64_T, 1.5);
    channel_state.write_channel_typed(7, ::x::telem::FLOAT64_T, 2.5);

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
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T}}
    );

    auto data = ::x::telem::Series(std::vector<float>{1.0f, 2.0f});
    auto time = ::x::telem::Series(std::vector<int64_t>{100, 200});
    ::x::telem::Frame frame(1);
    frame.emplace(1, clocked(std::move(data), 2));
    frame.emplace_time(::x::telem::NO_GROUP, clocked(std::move(time), 2));
    channel_state.ingest(frame);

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
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T}}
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
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T}}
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

/// @brief it should keep a clock that the program names while no channel is on it.
TEST(ChannelStateTest, FlushInto_KeepsAClockThatTheProgramNames) {
    auto channel_state = state_of(
        std::vector<Digest>{{.key = 2, .data_type = ::x::telem::TIMESTAMP_T}}
    );
    channel_state.ingest(
        ::x::telem::Frame(2, clocked(::x::telem::Series(static_cast<int64_t>(100)), 2))
    );
    ::x::telem::Frame out;
    channel_state.flush_into(out, FLUSH_NOW);
    EXPECT_TRUE(channel_state.read_value(2).second);
}

/// @brief it should number the buffered series of a channel in the order the program
/// ingested them, through a flush and a reset.
TEST(ChannelStateTest, ReadSeries_GivesTheIngestNumberOfTheFirstBufferedSeries) {
    auto channel_state = state_of(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T}}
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
            {.key = 1, .data_type = ::x::telem::FLOAT32_T},
            {.key = 2, .data_type = ::x::telem::FLOAT32_T}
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
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T}}
    );
    auto data = clocked(::x::telem::Series(std::vector<float>{1.0f, 2.0f}), 2);
    data.alignment = ::x::telem::Alignment(1);
    ::x::telem::Frame frame(1);
    frame.emplace(1, std::move(data));
    frame.emplace_time(
        ::x::telem::NO_GROUP,
        clocked(::x::telem::Series(std::vector<int64_t>{10, 20, 30, 40}), 2)
    );
    channel_state.ingest(frame);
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

/// @brief it should give a sample the stamp that comes for it in a later frame.
TEST(ChannelStateTest, ReadStamp_GivesAStampOfALaterFrame) {
    auto channel_state = state_of(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T}}
    );
    channel_state.ingest(::x::telem::Frame(1, clocked(::x::telem::Series(1.0f), 8)));
    EXPECT_EQ(channel_state.read_stamp(1), ::x::telem::Timestamp(0));
    ::x::telem::Frame out;
    channel_state.flush_into(out, FLUSH_NOW);
    ::x::telem::Frame times;
    times.emplace_time(
        ::x::telem::NO_GROUP,
        clocked(::x::telem::Series(static_cast<int64_t>(100)), 8)
    );
    channel_state.ingest(times);
    EXPECT_EQ(channel_state.read_stamp(1), ::x::telem::Timestamp(100));
}

/// @brief it should hold the stamps of a clock only while a channel has its newest
/// series on the clock.
TEST(ChannelStateTest, FlushInto_DropsTheStampsOfAClockThatEveryChannelLeft) {
    auto channel_state = state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = ::x::telem::FLOAT32_T},
            {.key = 2, .data_type = ::x::telem::FLOAT32_T},
        }
    );
    const auto write =
        [&](const std::uint32_t clock, const std::uint32_t key, const bool timed) {
            ::x::telem::Frame frame(key, clocked(::x::telem::Series(1.0f), clock));
            if (timed)
                frame.emplace_time(
                    ::x::telem::NO_GROUP,
                    clocked(::x::telem::Series(static_cast<int64_t>(100)), clock)
                );
            channel_state.ingest(frame);
            const auto found = channel_state.time_of(key, 1, {}).has_value();
            ::x::telem::Frame out;
            channel_state.flush_into(out, FLUSH_NOW);
            return found;
        };
    write(8, 1, true);
    write(8, 2, true);
    EXPECT_TRUE(write(9, 1, true));
    EXPECT_TRUE(write(8, 1, false)) << "channel 2 has its newest series on the clock";
    EXPECT_TRUE(write(9, 1, true));
    EXPECT_TRUE(write(9, 2, true));
    EXPECT_FALSE(write(8, 1, false));
}

/// @brief it should count a series that waited in the ingest that brings its time
/// beside a new series, once.
TEST(ChannelStateTest, MostAdded_CountsASeriesThatWaited) {
    auto channel_state = state_of(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T}}
    );
    const auto ingest = [&](const std::vector<std::uint32_t> &samples,
                            const std::vector<std::uint32_t> &times) {
        ::x::telem::Frame frame;
        const auto at = [](::x::telem::Series series, const std::uint32_t sample) {
            series = clocked(std::move(series), 8);
            series.alignment = ::x::telem::Alignment(0, sample);
            return series;
        };
        for (const auto s: samples)
            frame.emplace(1, at(::x::telem::Series(1.0f), s));
        for (const auto s: times)
            frame.emplace_time(
                ::x::telem::NO_GROUP,
                at(::x::telem::Series(static_cast<int64_t>(100)), s)
            );
        channel_state.ingest(frame);
        return channel_state.most_added();
    };
    EXPECT_EQ(ingest({0}, {}), 1);
    channel_state.clear_reads(FLUSH_NOW);
    EXPECT_EQ(ingest({1}, {1}), 1) << "the time of the first series is missing";
    channel_state.clear_reads(FLUSH_NOW);
    EXPECT_EQ(ingest({2}, {}), 1);
    channel_state.clear_reads(FLUSH_NOW);
    EXPECT_EQ(ingest({3}, {2, 3}), 2);
    EXPECT_EQ(ingest({4}, {4}), 3);
    channel_state.clear_reads(FLUSH_NOW);
    EXPECT_EQ(ingest({5}, {5}), 1);
}

namespace {
constexpr std::uint32_t WAITS = 1, WAITS_CLOCK = 2, OTHER_CLOCK = 7;

/// @brief a series in a frame: samples of WAITS, or their stamps when time is true. The
/// value of each sample is its stamp.
struct WaitPart {
    ::x::telem::Alignment alignment;
    std::vector<std::int64_t> stamps;
    bool time = false;
    std::uint32_t clock = WAITS_CLOCK;
};

/// @brief a frame of a live program, and the stamps of the samples that a source over
/// WAITS gives after it.
struct WaitStep {
    std::vector<WaitPart> parts;
    std::vector<std::int64_t> given;
};

WaitPart samples_at(const std::uint64_t at, std::vector<std::int64_t> stamps) {
    return {.alignment = ::x::telem::Alignment(at), .stamps = std::move(stamps)};
}

WaitPart stamps_at(const std::uint64_t at, std::vector<std::int64_t> stamps) {
    return {
        .alignment = ::x::telem::Alignment(at),
        .stamps = std::move(stamps),
        .time = true,
    };
}

::x::telem::Frame frame_of(const std::vector<WaitPart> &parts) {
    ::x::telem::Frame frame;
    for (const auto &part: parts) {
        auto series = part.time
                        ? ::x::telem::Series(part.stamps)
                        : ::x::telem::Series(
                              std::vector<float>(part.stamps.begin(), part.stamps.end())
                          );
        series.alignment = part.alignment;
        series.clock = part.clock;
        if (part.time)
            frame.emplace_time(::x::telem::NO_GROUP, std::move(series));
        else
            frame.emplace(WAITS, std::move(series));
    }
    return frame;
}

/// @brief returns the samples that source gives of frame. With join, it gives all of
/// them in one cycle. Without it, it gives one series in each cycle, for as many cycles
/// as the state counts, as a calculation does.
std::vector<std::int64_t>
given_of(const OnUnderTest &source, const ::x::telem::Frame &frame, const bool join) {
    source.channels->ingest(frame);
    if (join) source.channels->join_series();
    const auto cycles = join
                          ? 1
                          : std::max<std::uint64_t>(source.channels->most_added(), 1);
    auto view = ASSERT_NIL_P(source.s->node("source"));
    std::vector<std::int64_t> given;
    for (std::uint64_t cycle = 0; cycle < cycles; cycle++) {
        auto changed = false;
        source.next(changed);
        if (!changed) continue;
        const auto stamps = view.output_time(0)->values<std::int64_t>();
        const auto values = view.output(0)->values<float>();
        EXPECT_EQ(std::vector<std::int64_t>(values.begin(), values.end()), stamps);
        given.insert(given.end(), stamps.begin(), stamps.end());
    }
    ::x::telem::Frame out;
    source.channels->flush_into(out, FLUSH_NOW);
    return given;
}
}

/// @brief it should count the newest series, which stopped waiting because a later time
/// of its clock came, in the frame that brings its own time beside a new series.
TEST(WaitTest, CountsTheNewestSeriesThatStoppedWaiting) {
    for (const auto comes: {false, true}) {
        SCOPED_TRACE(comes);
        auto channel_state = state_of(
            std::vector<Digest>{{.key = WAITS, .data_type = ::x::telem::FLOAT32_T}}
        );
        const auto ingest = [&](const std::vector<WaitPart> &parts) {
            channel_state.ingest(frame_of(parts));
            const auto most = channel_state.most_added();
            channel_state.clear_reads(FLUSH_NOW);
            return most;
        };
        EXPECT_EQ(ingest({samples_at(0, {10})}), 1);
        EXPECT_EQ(ingest({stamps_at(4, {14})}), 0);
        EXPECT_EQ(channel_state.take_skips().size(), 1);
        std::vector<WaitPart> parts{samples_at(5, {15}), stamps_at(5, {15})};
        if (comes) parts.push_back(stamps_at(0, {10}));
        EXPECT_EQ(ingest(parts), comes ? 2 : 1);
        EXPECT_EQ(ingest({samples_at(6, {16}), stamps_at(6, {16})}), 1);
    }
}

/// @brief it should give each sample that waited for its time once, in the frame that
/// brings its last one, joined or one series in each cycle.
TEST(WaitTest, GivesEachSampleThatWaitedForItsTimeOnce) {
    const std::vector<std::pair<std::string, std::vector<WaitStep>>> cases{
        {"one time series holds two that wait",
         {{{samples_at(0, {1})}, {}},
          {{samples_at(1, {2})}, {}},
          {{stamps_at(0, {1, 2})}, {1, 2}}}},
        {"each of two that wait has a time series",
         {{{samples_at(0, {1})}, {}},
          {{samples_at(1, {2})}, {}},
          {{stamps_at(0, {1}), stamps_at(1, {2})}, {1, 2}}}},
        {"the times come one frame for each sample",
         {{{samples_at(0, {1, 2, 3})}, {}},
          {{stamps_at(0, {1})}, {}},
          {{stamps_at(1, {2})}, {}},
          {{stamps_at(2, {3})}, {1, 2, 3}}}},
        {"the times come in parts of one frame",
         {{{samples_at(0, {1, 2, 3})}, {}},
          {{stamps_at(0, {1}), stamps_at(1, {2}), stamps_at(2, {3})}, {1, 2, 3}}}},
        {"a time series ends inside the second that waits",
         {{{samples_at(0, {1, 2})}, {}},
          {{samples_at(2, {3, 4})}, {}},
          {{stamps_at(0, {1, 2, 3})}, {1, 2}},
          {{stamps_at(3, {4})}, {3, 4}}}},
        {"the last time comes beside the next sample",
         {{{samples_at(0, {1, 2})}, {}},
          {{stamps_at(0, {1})}, {}},
          {{stamps_at(1, {2, 3}), samples_at(2, {3})}, {1, 2, 3}}}},
        {"two time series overlap",
         {{{samples_at(0, {1, 2, 3})}, {}},
          {{stamps_at(0, {1, 2})}, {}},
          {{stamps_at(1, {2, 3})}, {1, 2, 3}}}},
        {"the first time comes in the frame of the samples",
         {{{samples_at(0, {1, 2}), stamps_at(0, {1})}, {}},
          {{stamps_at(1, {2})}, {1, 2}}}},
        {"the clock is in a later domain",
         {{{samples_at(0, {1, 2})}, {}},
          {{stamps_at(0, {1})}, {}},
          {{samples_at(::x::telem::Alignment(1, 0).uint64(), {3}),
            stamps_at(::x::telem::Alignment(1, 0).uint64(), {3})},
           {3}},
          {{stamps_at(1, {2})}, {}}}},
        {"the clock passed the time",
         {{{samples_at(0, {1, 2})}, {}},
          {{stamps_at(0, {1})}, {}},
          {{stamps_at(4, {5})}, {}},
          {{samples_at(5, {6}), stamps_at(5, {6})}, {6}}}},
        {"one stamp comes twice in one frame",
         {{{samples_at(0, {1})}, {}},
          {{stamps_at(0, {1, 2}), stamps_at(1, {2, 3}), samples_at(1, {2, 3})},
           {1, 2, 3}}}},
        {"one stamp comes twice in two frames",
         {{{samples_at(0, {1}), stamps_at(0, {1, 2})}, {1}},
          {{samples_at(1, {2}), stamps_at(1, {2, 3})}, {2}},
          {{samples_at(2, {3})}, {3}},
          {{stamps_at(1, {2, 3})}, {}}}},
        {"the older of two times comes last in a frame",
         {{{samples_at(0, {1, 2}), stamps_at(0, {1, 2, 3}), stamps_at(0, {1, 2})},
           {1, 2}},
          {{samples_at(2, {3}), stamps_at(2, {3})}, {3}}}},
        {"a writer behind repeats the times of one ahead",
         {{{stamps_at(0, {1, 2, 3})}, {}},
          {{samples_at(0, {1}), stamps_at(0, {1})}, {1}},
          {{samples_at(1, {2}), stamps_at(1, {2})}, {2}},
          {{stamps_at(3, {4})}, {}},
          {{samples_at(2, {3, 4}), stamps_at(2, {3, 4})}, {3, 4}}}},
    };
    for (const auto &[name, steps]: cases)
        for (const auto join: {true, false}) {
            const OnUnderTest source(WAITS, {{WAITS, ::x::telem::FLOAT32_T}});
            for (size_t i = 0; i < steps.size(); i++) {
                SCOPED_TRACE(
                    name + ", frame " + std::to_string(i) + (join ? ", joined" : "")
                );
                EXPECT_EQ(
                    given_of(source, frame_of(steps[i].parts), join),
                    steps[i].given
                );
            }
        }
}

/// @brief it should not hold a series with its time for an older one that waits.
TEST(WaitTest, GivesASeriesBeforeAnOlderOneThatWaits) {
    const OnUnderTest source(WAITS, {{WAITS, ::x::telem::FLOAT32_T}});
    const auto given = [&source](const std::vector<WaitPart> &parts) {
        return given_of(source, frame_of(parts), true);
    };
    EXPECT_TRUE(given({samples_at(0, {1})}).empty());
    auto next = samples_at(9, {2}), next_time = stamps_at(9, {2});
    next.clock = next_time.clock = OTHER_CLOCK;
    EXPECT_EQ(given({next, next_time}), std::vector<std::int64_t>{2});
    EXPECT_TRUE(given({stamps_at(0, {1})}).empty());
}

/// @brief it should not write to the times of a frame that it joins, which other
/// readers of the frame share.
TEST(WaitTest, WritesNothingToTheTimesOfAFrame) {
    const OnUnderTest source(WAITS, {{WAITS, ::x::telem::FLOAT32_T}});
    // The buffer of the first time has room for the second one.
    ::x::telem::Series first(::x::telem::INT64_T, 3);
    first.write(static_cast<std::int64_t>(1));
    first.clock = WAITS_CLOCK;
    const auto *bytes = reinterpret_cast<const std::int64_t *>(first.data());
    const auto after = bytes[1];
    EXPECT_TRUE(given_of(source, frame_of({samples_at(0, {1, 2})}), true).empty());
    ::x::telem::Frame frame;
    frame.emplace_time(::x::telem::NO_GROUP, first.shallow_copy());
    EXPECT_TRUE(given_of(source, frame, true).empty());
    EXPECT_EQ(
        given_of(source, frame_of({stamps_at(1, {2})}), true),
        (std::vector<std::int64_t>{1, 2})
    );
    EXPECT_EQ(first.size(), 1);
    EXPECT_EQ(bytes[1], after);
}

/// @brief it should report a channel once when its clock passes the times of its
/// samples, for a series before the newest one and for the newest one.
TEST(WaitTest, ReportsAChannelOnceWhenItsClockPassesTheTimesOfItsSamples) {
    for (const auto newest: {true, false}) {
        SCOPED_TRACE(newest);
        const OnUnderTest source(
            WAITS,
            {{.key = WAITS, .data_type = ::x::telem::FLOAT32_T, .name = "valve"}}
        );
        const auto given = [&source](const std::vector<WaitPart> &parts) {
            return given_of(source, frame_of(parts), true);
        };
        EXPECT_TRUE(given({samples_at(0, {1, 2})}).empty());
        EXPECT_TRUE(given({stamps_at(0, {1})}).empty());
        EXPECT_TRUE(source.channels->take_skips().empty());
        if (newest)
            EXPECT_TRUE(given({stamps_at(4, {5})}).empty());
        else
            EXPECT_EQ(
                given({samples_at(4, {5}), stamps_at(4, {5})}),
                std::vector<std::int64_t>{5}
            );
        const auto skips = source.channels->take_skips();
        ASSERT_EQ(skips.size(), 1);
        EXPECT_EQ(skips[0].key, WAITS);
        EXPECT_EQ(skips[0].name, "valve");
        EXPECT_TRUE(given({samples_at(6, {7})}).empty());
        EXPECT_TRUE(given({stamps_at(9, {10})}).empty());
        EXPECT_TRUE(source.channels->take_skips().empty());
        (*source.channels).reset();
        EXPECT_TRUE(given({samples_at(12, {13})}).empty());
        EXPECT_TRUE(given({stamps_at(15, {16})}).empty());
        EXPECT_EQ(source.channels->take_skips().size(), 1);
    }
}

/// @brief it should give samples that come after their stamps those stamps when older
/// stamps came again, a result repeated some of them, or they are of an earlier
/// stretch, and report a channel whose samples came once their stamps passed.
TEST(WaitTest, HoldsTheLastStampsOfAClockWhenOthersComeAgain) {
    struct Case {
        std::string name;
        std::vector<std::vector<WaitPart>> frames;
        WaitPart samples;
        std::vector<std::int64_t> want;
    };
    const auto first = stamps_at(0, {1, 2, 3}), second = stamps_at(3, {4, 5, 6});
    const auto stretch_1 = ::x::telem::Alignment(1, 0).uint64();
    const auto stretch_2 = ::x::telem::Alignment(2, 0).uint64();
    for (const auto &[name, frames, samples, want]: std::vector<Case>{
             {"older stamps came again",
              {{second}, {first}},
              samples_at(3, {4, 5, 6}),
              {4, 5, 6}},
             {"a result repeated the last stamp",
              {{second}, {stamps_at(5, {6})}},
              samples_at(3, {4, 5, 6}),
              {4, 5, 6}},
             {"a result came in the frame of its stamps",
              {{second, stamps_at(5, {6})}},
              samples_at(3, {4, 5, 6}),
              {4, 5, 6}},
             {"a result came before the stamps it ends with",
              {{stamps_at(5, {6})}, {second}},
              samples_at(3, {4, 5, 6}),
              {4, 5, 6}},
             {"stamps of an earlier stretch came",
              {{stamps_at(stretch_2, {4, 5, 6})}, {stamps_at(stretch_1, {7, 8, 9})}},
              samples_at(stretch_1, {7, 8, 9}),
              {7, 8, 9}},
             {"the stamps of the samples passed",
              {{second}, {first}},
              samples_at(2, {3, 4}),
              {}},
         }) {
        SCOPED_TRACE(name);
        const OnUnderTest source(WAITS, {{WAITS, ::x::telem::FLOAT32_T}});
        const auto given = [&source](const std::vector<WaitPart> &parts) {
            return given_of(source, frame_of(parts), true);
        };
        EXPECT_EQ(given({samples_at(0, {1}), first}), std::vector<std::int64_t>{1});
        for (const auto &frame: frames)
            EXPECT_TRUE(given(frame).empty());
        EXPECT_EQ(given({samples}), want);
        EXPECT_EQ(source.channels->take_skips().size(), want.empty() ? 1 : 0);
    }
}

/// @brief it should give the newest series of a channel, also while it waits.
TEST(WaitTest, Newest_GivesASeriesThatWaits) {
    State state = state_of({{WAITS, ::x::telem::FLOAT32_T}});
    EXPECT_EQ(state.newest(WAITS), nullptr);
    for (const auto stamp: {1, 2}) {
        ::x::telem::Frame out;
        state.ingest(frame_of({samples_at(stamp - 1, {stamp})}));
        state.flush_into(out, FLUSH_NOW);
        ASSERT_NE(state.newest(WAITS), nullptr);
        EXPECT_EQ(state.newest(WAITS)->values<float>(), std::vector<float>(1, stamp));
    }
}

/// @brief it should keep the stamp of a sample while its clock goes on.
TEST(WaitTest, KeepsTheStampOfASampleWhileItsClockGoesOn) {
    State state = state_of({{WAITS, ::x::telem::FLOAT32_T}});
    const auto stamp_after = [&state](const std::vector<WaitPart> &parts) {
        state.ingest(frame_of(parts));
        const auto stamp = state.read_stamp(WAITS);
        ::x::telem::Frame out;
        state.flush_into(out, FLUSH_NOW);
        return stamp.nanoseconds();
    };
    EXPECT_EQ(stamp_after({samples_at(0, {1, 2})}), 0);
    EXPECT_EQ(stamp_after({stamps_at(0, {1})}), 0);
    EXPECT_EQ(stamp_after({stamps_at(1, {2})}), 2);
    for (const std::int64_t stamp: {3, 4, 5})
        EXPECT_EQ(stamp_after({stamps_at(stamp - 1, {stamp})}), 2);
    EXPECT_TRUE(state.take_skips().empty());
}

/// @brief it should drop each series that waits at a reset, and report no skip.
TEST(WaitTest, DropsEachSeriesThatWaitsAtAReset) {
    const OnUnderTest source(WAITS, {{WAITS, ::x::telem::FLOAT32_T}});
    const auto given = [&source](const std::vector<WaitPart> &parts) {
        return given_of(source, frame_of(parts), true);
    };
    EXPECT_TRUE(given({samples_at(0, {1})}).empty());
    EXPECT_TRUE(given({samples_at(1, {2})}).empty());
    (*source.channels).reset();
    EXPECT_TRUE(given({stamps_at(0, {1, 2})}).empty());
    EXPECT_TRUE(source.channels->take_skips().empty());
}

/// @brief it should keep the newest series of a channel and MAX_WAITS before it, and
/// report the channel when it drops an older one.
TEST(WaitTest, DropsTheOldestSeriesOfAChannelPastItsLimit) {
    const OnUnderTest source(WAITS, {{WAITS, ::x::telem::FLOAT32_T}});
    std::vector<std::int64_t> stamps;
    const auto wait = [&] {
        const auto at = stamps.size();
        stamps.push_back(static_cast<std::int64_t>(at) + 1);
        return given_of(source, frame_of({samples_at(at, {stamps.back()})}), true);
    };
    for (size_t i = 0; i < stl::channels::MAX_WAITS + 1; i++)
        EXPECT_TRUE(wait().empty());
    EXPECT_TRUE(source.channels->take_skips().empty());
    EXPECT_TRUE(wait().empty());
    EXPECT_EQ(source.channels->take_skips().size(), 1);
    const auto times = frame_of({stamps_at(0, stamps)});
    stamps.erase(stamps.begin());
    EXPECT_EQ(given_of(source, times, true), stamps);
}

/// @brief it should keep the clock of a series when an append goes past its capacity.
TEST(AppendSeriesTest, KeepsTheClockPastTheCapacity) {
    const auto append = [](const auto &first, const auto &second) {
        stl::channels::Series dest;
        for (const auto &samples: {first, second})
            stl::channels::append_series(
                dest,
                x::mem::make_local_shared<::x::telem::Series>(
                    clocked(::x::telem::Series(samples), WAITS_CLOCK)
                )
            );
        EXPECT_EQ(dest->size(), first.size() + second.size());
        return dest->clock;
    };
    EXPECT_EQ(
        append(std::vector<float>{1.0f}, std::vector<float>{2.0f, 3.0f}),
        WAITS_CLOCK
    );
    EXPECT_EQ(
        append(std::vector<std::string>{"a"}, std::vector<std::string>{"b", "c"}),
        WAITS_CLOCK
    );
}

/// @brief it should take the clock of the samples when the series holds none, as the
/// write buffer of a channel does in each cycle.
TEST(AppendSeriesTest, TakesTheClockIntoAnEmptySeries) {
    stl::channels::Series dest;
    for (const auto clock: {WAITS_CLOCK, OTHER_CLOCK}) {
        if (dest != nullptr) dest->detach_buffer();
        stl::channels::append_series(
            dest,
            x::mem::make_local_shared<::x::telem::Series>(
                clocked(::x::telem::Series(1.0f), clock)
            )
        );
        EXPECT_EQ(dest->clock, clock);
    }
}

/// @brief it should hold at most MAX_WAIT_BYTES for all channels, without the newest
/// series of each, and drop the oldest of the channel that goes past them.
TEST(WaitTest, DropsTheOldestSeriesPastTheBytesOfTheProgram) {
    constexpr std::uint32_t OTHER = 3;
    constexpr size_t PART = stl::channels::MAX_WAIT_BYTES / 4;
    State state = state_of(
        {{WAITS, ::x::telem::UINT8_T}, {OTHER, ::x::telem::UINT8_T}}
    );
    const auto wait = [&state](const std::uint32_t key, const size_t part) {
        ::x::telem::Series series{std::vector<std::uint8_t>(PART)};
        series.alignment = ::x::telem::Alignment(part * PART);
        series.clock = key == OTHER ? OTHER_CLOCK : WAITS_CLOCK;
        ::x::telem::Frame frame(key, std::move(series)), out;
        state.ingest(frame);
        state.flush_into(out, FLUSH_NOW);
        EXPECT_FALSE(state.read_series(key).ok) << "a series that waits";
        return state.read_value(key).first.series.size();
    };
    for (size_t part = 0; part < 3; part++)
        EXPECT_EQ(wait(WAITS, part), part + 1);
    for (size_t part = 0; part < 3; part++)
        EXPECT_EQ(wait(OTHER, part), part + 1);
    EXPECT_TRUE(state.take_skips().empty());
    EXPECT_EQ(wait(OTHER, 3), 3);
    EXPECT_EQ(state.read_value(WAITS).first.series.size(), 3);
    const auto skips = state.take_skips();
    ASSERT_EQ(skips.size(), 1);
    EXPECT_EQ(skips[0].key, OTHER);
}

/// @brief it should find each time on the clock of a series that clear_reads kept once,
/// and tell whether a series stops waiting with one of them.
TEST(ChannelStateTest, UseTimes_FindsTheTimesOfTheKeptSeries) {
    auto channel_state = state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = ::x::telem::FLOAT32_T},
            {.key = 2, .data_type = ::x::telem::FLOAT32_T},
        }
    );
    std::vector<::x::telem::GroupTime> times;
    const auto add = [&times](const std::uint32_t clock, const std::uint32_t sample) {
        auto time = clocked(::x::telem::Series(static_cast<int64_t>(100)), clock);
        time.alignment = ::x::telem::Alignment(0, sample);
        times.push_back({.group = ::x::telem::NO_GROUP, .series = std::move(time)});
    };
    add(9, 0);
    add(8, 5);
    add(8, 0);
    add(7, 0);
    const std::vector<size_t> by_clock{3, 1, 2, 0};
    std::vector<size_t> used{42};
    EXPECT_FALSE(channel_state.use_times(times, by_clock, used));
    EXPECT_TRUE(used.empty());
    for (const auto key: {1U, 2U})
        channel_state.ingest(
            ::x::telem::Frame(key, clocked(::x::telem::Series(1.0f), 8))
        );
    channel_state.clear_reads(FLUSH_NOW);
    EXPECT_TRUE(channel_state.use_times(times, by_clock, used));
    EXPECT_EQ(used, (std::vector<size_t>{1, 2}));
    EXPECT_TRUE(channel_state.use_times(times, std::vector<size_t>{1}, used))
        << "the time passes the samples that wait";
    EXPECT_EQ(used, std::vector<size_t>{1});
    ::x::telem::Frame late;
    late.emplace_time(times[2].group, times[2].series.shallow_copy());
    channel_state.ingest(late);
    channel_state.clear_reads(FLUSH_NOW);
    EXPECT_FALSE(channel_state.use_times(times, by_clock, used))
        << "each series has its time";
    EXPECT_EQ(used, (std::vector<size_t>{1, 2}));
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
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T}}
    );
    EXPECT_FALSE(channel_state.time_of(1, 0, {}).has_value());
    channel_state.ingest(::x::telem::Frame(1, clocked(::x::telem::Series(1.0f), 2)));
    EXPECT_FALSE(channel_state.time_of(1, 1, {}).has_value());
}

TEST(ChannelStateTest, WriteSeries_RoundTripsViaReadSeries) {
    auto channel_state = state_of(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T}}
    );

    auto data = ::x::mem::make_local_shared<::x::telem::Series>(
        std::vector<float>{5.0f, 6.0f}
    );
    auto time = ::x::mem::make_local_shared<::x::telem::Series>(
        std::vector<int64_t>{300, 400}
    );
    ASSERT_NIL(channel_state.write_value(1, data, time));

    x::telem::Frame out;
    channel_state.flush_into(out, FLUSH_NOW);
    ASSERT_TRUE(out.contains(1));
    EXPECT_EQ(out.at<float>(1, 0), 5.0f);
    EXPECT_EQ(out.at<float>(1, 1), 6.0f);
    ASSERT_NE(out.time(0), nullptr);
    EXPECT_EQ(time_in(out).at<int64_t>(0), 300);
    EXPECT_EQ(time_in(out).at<int64_t>(1), 400);
}

TEST(ChannelStateTest, StampWrites_OneSamplePerDataSample) {
    auto channel_state = state_of(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T}}
    );
    channel_state.write_channel_typed(1, ::x::telem::FLOAT32_T, 1.0f);
    channel_state.write_channel_typed(1, ::x::telem::FLOAT32_T, 2.0f);
    channel_state.write_channel_typed(1, ::x::telem::FLOAT32_T, 3.0f);

    x::telem::Frame out;
    const auto highest = channel_state.flush_into(out, FLUSH_NOW);

    ASSERT_NE(out.time(0), nullptr);
    EXPECT_EQ(time_in(out).at<int64_t>(0), FLUSH_NOW.nanoseconds());
    EXPECT_EQ(time_in(out).at<int64_t>(1), FLUSH_NOW.nanoseconds() + 1);
    EXPECT_EQ(time_in(out).at<int64_t>(2), FLUSH_NOW.nanoseconds() + 2);
    EXPECT_EQ(highest.nanoseconds(), FLUSH_NOW.nanoseconds() + 2);
}

/// @brief it should stamp a first body write at a now below zero.
TEST(ChannelStateTest, StampWrites_FirstBodyWriteAtANowBelowZero) {
    auto state = state_of(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T}}
    );
    state.write_channel_typed(1, ::x::telem::FLOAT32_T, 1.0f);
    x::telem::Frame out;
    state.flush_into(out, x::telem::Timestamp(-100));
    EXPECT_EQ(time_in(out).at<int64_t>(0), -100);
}

TEST(ChannelStateTest, StampWrites_GroupMembersStartTogether) {
    auto channel_state = state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = ::x::telem::FLOAT32_T},
            {.key = 3, .data_type = ::x::telem::FLOAT32_T}
        },
        {{1, 3}}
    );
    channel_state.write_channel_typed(1, ::x::telem::FLOAT32_T, 1.0f);
    channel_state.write_channel_typed(1, ::x::telem::FLOAT32_T, 2.0f);
    channel_state.write_channel_typed(3, ::x::telem::FLOAT32_T, 3.0f);
    channel_state.write_channel_typed(3, ::x::telem::FLOAT32_T, 4.0f);

    x::telem::Frame out;
    channel_state.flush_into(out, FLUSH_NOW);

    ASSERT_NE(out.time(0), nullptr);
    ASSERT_EQ(out.size(), 2);
    ASSERT_EQ(out.times->size(), 1) << "the group has one time";
    EXPECT_EQ(time_in(out).at<int64_t>(0), FLUSH_NOW.nanoseconds());
    EXPECT_EQ(time_in(out).at<int64_t>(1), FLUSH_NOW.nanoseconds() + 1);
}

TEST(ChannelStateTest, StampWrites_KeepsSuppliedTimestamps) {
    auto channel_state = state_of(
        std::vector<Digest>{{.key = 1, .data_type = ::x::telem::FLOAT32_T}}
    );
    const auto data = ::x::mem::make_local_shared<::x::telem::Series>(
        std::vector<float>{5.0f, 6.0f}
    );
    const auto time = ::x::mem::make_local_shared<::x::telem::Series>(
        std::vector<int64_t>{300, 400}
    );
    ASSERT_NIL(channel_state.write_value(1, data, time));

    x::telem::Frame out;
    const auto highest = channel_state.flush_into(out, FLUSH_NOW);

    ASSERT_NE(out.time(0), nullptr);
    EXPECT_EQ(time_in(out).at<int64_t>(0), 300);
    EXPECT_EQ(time_in(out).at<int64_t>(1), 400);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

TEST(ChannelStateTest, StampWrites_SkipsVirtualChannelWithNoIndex) {
    auto channel_state = state_of(
        std::vector<Digest>{
            {.key = 7, .data_type = ::x::telem::FLOAT64_T, .is_virtual = true}
        }
    );
    channel_state.write_channel_typed(7, ::x::telem::FLOAT64_T, 1.5);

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

/// @brief a state with one FLOAT32 channel (1) alone in its time group.
State alone() {
    return state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = x::telem::FLOAT32_T},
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
    auto state = alone();
    write_stamped(state, 1, 1.0f, SUPPLIED);
    state.write_channel_typed(1, ::x::telem::FLOAT32_T, 2.0f);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<float>(1, 0), 1.0f);
    EXPECT_EQ(out.at<float>(1, 1), 2.0f);
    EXPECT_EQ(time_in(out).at<int64_t>(0), SUPPLIED);
    EXPECT_EQ(time_in(out).at<int64_t>(1), FLUSH_NOW.nanoseconds());
    EXPECT_EQ(highest.nanoseconds(), FLUSH_NOW.nanoseconds());
}

TEST(ChannelStateTest, MixedWrites_BodyWriteFirst) {
    auto state = alone();
    state.write_channel_typed(1, ::x::telem::FLOAT32_T, 2.0f);
    write_stamped(state, 1, 1.0f, SUPPLIED);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<float>(1, 0), 1.0f);
    EXPECT_EQ(out.at<float>(1, 1), 2.0f);
    EXPECT_EQ(time_in(out).at<int64_t>(0), SUPPLIED);
    EXPECT_EQ(time_in(out).at<int64_t>(1), FLUSH_NOW.nanoseconds());
    EXPECT_EQ(highest.nanoseconds(), FLUSH_NOW.nanoseconds());
}

TEST(ChannelStateTest, MixedWrites_BodyBeforeSuppliedStampLaterThanNow) {
    auto state = alone();
    write_stamped(state, 1, 1.0f, LATER);
    state.write_channel_typed(1, ::x::telem::FLOAT32_T, 2.0f);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<float>(1, 0), 2.0f);
    EXPECT_EQ(out.at<float>(1, 1), 1.0f);
    EXPECT_EQ(time_in(out).at<int64_t>(0), FLUSH_NOW.nanoseconds());
    EXPECT_EQ(time_in(out).at<int64_t>(1), LATER);
    EXPECT_EQ(highest.nanoseconds(), FLUSH_NOW.nanoseconds());
}

TEST(ChannelStateTest, MixedWrites_KeepsWriteOrderAtNow_BodyWriteFirst) {
    auto state = alone();
    state.write_channel_typed(1, ::x::telem::FLOAT32_T, 0.7f);
    write_stamped(state, 1, 0.0f, FLUSH_NOW.nanoseconds());
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<float>(1, 0), 0.7f);
    EXPECT_EQ(out.at<float>(1, 1), 0.0f);
    EXPECT_EQ(time_in(out).at<int64_t>(0), FLUSH_NOW.nanoseconds());
    EXPECT_EQ(time_in(out).at<int64_t>(1), FLUSH_NOW.nanoseconds() + 1);
    EXPECT_EQ(highest.nanoseconds(), FLUSH_NOW.nanoseconds() + 1);
}

TEST(ChannelStateTest, MixedWrites_KeepsWriteOrderAtNow_SuppliedWriteFirst) {
    auto state = alone();
    write_stamped(state, 1, 0.0f, FLUSH_NOW.nanoseconds());
    state.write_channel_typed(1, ::x::telem::FLOAT32_T, 0.7f);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<float>(1, 0), 0.0f);
    EXPECT_EQ(out.at<float>(1, 1), 0.7f);
    EXPECT_EQ(time_in(out).at<int64_t>(0), FLUSH_NOW.nanoseconds());
    EXPECT_EQ(time_in(out).at<int64_t>(1), FLUSH_NOW.nanoseconds() + 1);
    EXPECT_EQ(highest.nanoseconds(), FLUSH_NOW.nanoseconds() + 1);
}

TEST(ChannelStateTest, MixedWrites_MovesEqualSuppliedStampsApart) {
    auto state = alone();
    write_stamped(state, 1, 1.0f, FLUSH_NOW.nanoseconds());
    write_stamped(state, 1, 2.0f, FLUSH_NOW.nanoseconds());
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<float>(1, 0), 1.0f);
    EXPECT_EQ(out.at<float>(1, 1), 2.0f);
    EXPECT_EQ(time_in(out).at<int64_t>(0), FLUSH_NOW.nanoseconds());
    EXPECT_EQ(time_in(out).at<int64_t>(1), FLUSH_NOW.nanoseconds() + 1);
    EXPECT_EQ(highest.nanoseconds(), FLUSH_NOW.nanoseconds() + 1);
}

TEST(ChannelStateTest, MixedWrites_OrdersSuppliedStampsByTime) {
    auto state = alone();
    write_stamped(state, 1, 1.0f, 20);
    write_stamped(state, 1, 2.0f, 10);
    x::telem::Frame out;
    state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(out.at<float>(1, 0), 2.0f);
    EXPECT_EQ(out.at<float>(1, 1), 1.0f);
    EXPECT_EQ(time_in(out).at<int64_t>(0), 10);
    EXPECT_EQ(time_in(out).at<int64_t>(1), 20);
}

TEST(ChannelStateTest, MixedWrites_BodyAfterPreviousFramesLastStamp) {
    auto state = alone();
    write_stamped(state, 1, 1.0f, LATER);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    state.write_channel_typed(1, ::x::telem::FLOAT32_T, 2.0f);
    x::telem::Frame out;
    state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(time_in(out).at<int64_t>(0), LATER + 1);
}

/// @brief it should start a group after its last timestamp.
TEST(ChannelStateTest, MixedWrites_GroupStartsAfterItsLastStamp) {
    auto state = state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = ::x::telem::FLOAT32_T},
            {.key = 3, .data_type = ::x::telem::FLOAT32_T}
        },
        {{1, 3}}
    );
    write_stamped(state, 1, 1.0f, LATER);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    state.write_channel_typed(1, ::x::telem::FLOAT32_T, 2.0f);
    state.write_channel_typed(1, ::x::telem::FLOAT32_T, 3.0f);
    state.write_channel_typed(3, ::x::telem::FLOAT32_T, 4.0f);
    state.write_channel_typed(3, ::x::telem::FLOAT32_T, 5.0f);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(time_in(out).at<int64_t>(0), LATER + 1);
    EXPECT_EQ(time_in(out).at<int64_t>(1), LATER + 2);
    EXPECT_EQ(highest.nanoseconds(), LATER + 2);
}

/// @brief it should start a group after the timestamps an earlier group supplied.
TEST(ChannelStateTest, MixedWrites_GroupStartsAfterSuppliedGroupStamps) {
    auto state = state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = ::x::telem::FLOAT32_T},
            {.key = 3, .data_type = ::x::telem::FLOAT32_T}
        },
        {{1, 3}}
    );
    write_stamped(state, 1, 1.0f, LATER);
    write_stamped(state, 3, 2.0f, LATER);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    state.write_channel_typed(1, ::x::telem::FLOAT32_T, 3.0f);
    state.write_channel_typed(3, ::x::telem::FLOAT32_T, 4.0f);
    x::telem::Frame out;
    state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(time_in(out).at<int64_t>(0), LATER + 1);
}

/// @brief it should stamp a channel alone after the timestamps a group supplied.
TEST(ChannelStateTest, MixedWrites_AloneStartsAfterSuppliedGroupStamps) {
    auto state = state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = ::x::telem::FLOAT32_T},
            {.key = 3, .data_type = ::x::telem::FLOAT32_T}
        },
        {{1, 3}}
    );
    write_stamped(state, 1, 1.0f, LATER);
    write_stamped(state, 3, 2.0f, LATER);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    state.write_channel_typed(1, ::x::telem::FLOAT32_T, 3.0f);
    x::telem::Frame out;
    state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(time_in(out).at<int64_t>(0), LATER + 1);
}

TEST(ChannelStateTest, MixedWrites_OrdersStringChannelByTimeThenWriteOrder) {
    auto state = state_of(
        std::vector<Digest>{
            {.key = 7, .data_type = x::telem::STRING_T},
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
    EXPECT_EQ(time_in(out).at<int64_t>(0), 10);
    EXPECT_EQ(time_in(out).at<int64_t>(1), 20);
    EXPECT_EQ(time_in(out).at<int64_t>(2), FLUSH_NOW.nanoseconds());
    EXPECT_EQ(time_in(out).at<int64_t>(3), FLUSH_NOW.nanoseconds() + 1);
}

/// @brief it should move each repeat in a later cycle 1ns after the one before.
TEST(ChannelStateTest, RepeatedStamps_MovesEachRepeatInALaterCycle) {
    auto state = alone();
    for (int64_t i = 0; i < 3; i++) {
        write_stamped(state, 1, 1.0f, SUPPLIED);
        x::telem::Frame out;
        const auto highest = state.flush_into(out, FLUSH_NOW);
        EXPECT_EQ(time_in(out).at<int64_t>(0), SUPPLIED + i);
        EXPECT_EQ(highest.nanoseconds(), 0);
    }
}

/// @brief it should keep a stamp that falls below the last one.
TEST(ChannelStateTest, RepeatedStamps_KeepsAStampThatFalls) {
    auto state = alone();
    for (int i = 0; i < 2; i++) {
        write_stamped(state, 1, 1.0f, SUPPLIED);
        x::telem::Frame frame;
        state.flush_into(frame, FLUSH_NOW);
    }
    write_stamped(state, 1, 2.0f, SUPPLIED - 1);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(time_in(out).at<int64_t>(0), SUPPLIED - 1);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

/// @brief it should move a new stamp that the moved ones reached.
TEST(ChannelStateTest, RepeatedStamps_MovesANewStampThatTheMovedOnesReached) {
    auto state = alone();
    for (int i = 0; i < 2; i++) {
        write_stamped(state, 1, 1.0f, SUPPLIED);
        x::telem::Frame frame;
        state.flush_into(frame, FLUSH_NOW);
    }
    write_stamped(state, 1, 2.0f, SUPPLIED + 1);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(time_in(out).at<int64_t>(0), SUPPLIED + 2);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

/// @brief it should keep a stamp that passes the last one.
TEST(ChannelStateTest, RepeatedStamps_KeepsAStampThatPassesTheLastOne) {
    auto state = alone();
    write_stamped(state, 1, 1.0f, SUPPLIED);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    write_stamped(state, 1, 2.0f, SUPPLIED + 1);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(time_in(out).at<int64_t>(0), SUPPLIED + 1);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

/// @brief it should move only the samples that repeat.
TEST(ChannelStateTest, RepeatedStamps_MovesOnlyTheSamplesThatRepeat) {
    auto state = alone();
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
    EXPECT_EQ(time_in(out).at<int64_t>(0), SUPPLIED + 1);
    EXPECT_EQ(time_in(out).at<int64_t>(1), SUPPLIED + 2);
    EXPECT_EQ(time_in(out).at<int64_t>(2), SUPPLIED + 10);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

/// @brief it should stamp a body write after a stamp it moved.
TEST(ChannelStateTest, RepeatedStamps_BodyWriteGoesAfterAMovedStamp) {
    auto state = alone();
    for (int i = 0; i < 2; i++) {
        write_stamped(state, 1, 1.0f, FLUSH_NOW.nanoseconds());
        x::telem::Frame frame;
        state.flush_into(frame, FLUSH_NOW);
    }
    state.write_channel_typed(1, ::x::telem::FLOAT32_T, 2.0f);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(time_in(out).at<int64_t>(0), FLUSH_NOW.nanoseconds() + 2);
    EXPECT_EQ(highest.nanoseconds(), FLUSH_NOW.nanoseconds() + 2);
}

/// @brief it should move a stamp below the time of an earlier body write.
TEST(ChannelStateTest, RepeatedStamps_MovesAStampBelowAnEarlierBodyWrite) {
    const auto now = FLUSH_NOW.nanoseconds();
    auto state = alone();
    const auto cycle = [&](const int64_t supplied) {
        write_stamped(state, 1, 1.0f, supplied);
        x::telem::Frame out;
        state.flush_into(out, FLUSH_NOW);
        return time_in(out).at<int64_t>(0);
    };
    cycle(SUPPLIED);
    state.write_channel_typed(1, ::x::telem::FLOAT32_T, 2.0f);
    x::telem::Frame frame;
    state.flush_into(frame, FLUSH_NOW);
    EXPECT_EQ(cycle(SUPPLIED), now + 1);
    EXPECT_EQ(cycle(now - 5), now + 2);
    EXPECT_EQ(cycle(now + 10), now + 10);
}

/// @brief it should keep a stamp below one supplied before a body write.
TEST(ChannelStateTest, RepeatedStamps_KeepsAFallAcrossABodyWrite) {
    auto state = alone();
    write_stamped(state, 1, 1.0f, SUPPLIED);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    state.write_channel_typed(1, ::x::telem::FLOAT32_T, 2.0f);
    x::telem::Frame second;
    state.flush_into(second, FLUSH_NOW);
    write_stamped(state, 1, 3.0f, SUPPLIED - 1);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(time_in(out).at<int64_t>(0), SUPPLIED - 1);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

/// @brief it should move a stamp below the body writes of a mixed cycle.
TEST(ChannelStateTest, RepeatedStamps_MovesAStampBelowAMixedCycle) {
    const auto now = FLUSH_NOW.nanoseconds();
    auto state = alone();
    state.write_channel_typed(1, ::x::telem::FLOAT32_T, 1.0f);
    state.write_channel_typed(1, ::x::telem::FLOAT32_T, 2.0f);
    write_stamped(state, 1, 3.0f, SUPPLIED);
    x::telem::Frame mixed;
    const auto highest = state.flush_into(mixed, FLUSH_NOW);
    EXPECT_EQ(time_in(mixed).at<int64_t>(0), SUPPLIED);
    EXPECT_EQ(time_in(mixed).at<int64_t>(1), now);
    EXPECT_EQ(time_in(mixed).at<int64_t>(2), now + 1);
    EXPECT_EQ(highest.nanoseconds(), now + 1);
    write_stamped(state, 1, 4.0f, SUPPLIED);
    x::telem::Frame out;
    state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(time_in(out).at<int64_t>(0), now + 2);
}

/// @brief it should keep a first stamp of zero.
TEST(ChannelStateTest, RepeatedStamps_KeepsAFirstStampOfZero) {
    auto state = alone();
    for (int64_t i = 0; i < 2; i++) {
        write_stamped(state, 1, 1.0f, 0);
        x::telem::Frame out;
        const auto highest = state.flush_into(out, FLUSH_NOW);
        EXPECT_EQ(time_in(out).at<int64_t>(0), i);
        EXPECT_EQ(highest.nanoseconds(), 0);
    }
}

/// @brief it should keep a first stamp of zero beside a body write.
TEST(ChannelStateTest, RepeatedStamps_KeepsAFirstStampOfZeroBesideABodyWrite) {
    auto state = alone();
    write_stamped(state, 1, 1.0f, 0);
    state.write_channel_typed(1, ::x::telem::FLOAT32_T, 2.0f);
    x::telem::Frame out;
    state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(time_in(out).at<int64_t>(0), 0);
    EXPECT_EQ(time_in(out).at<int64_t>(1), FLUSH_NOW.nanoseconds());
}

/// @brief it should keep a fall below a supplied stamp of zero.
TEST(ChannelStateTest, RepeatedStamps_KeepsAFallBelowASuppliedZero) {
    auto state = alone();
    for (const int64_t stamp: {-10, 0}) {
        write_stamped(state, 1, 1.0f, stamp);
        x::telem::Frame out;
        state.flush_into(out, FLUSH_NOW);
        EXPECT_EQ(time_in(out).at<int64_t>(0), stamp);
    }
    write_stamped(state, 1, 2.0f, -5);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(time_in(out).at<int64_t>(0), -5);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

/// @brief it should move a first supplied stamp below a body write to 1ns after it.
TEST(ChannelStateTest, RepeatedStamps_MovesAFirstSuppliedStampBelowABodyWrite) {
    const auto now = FLUSH_NOW.nanoseconds();
    auto state = alone();
    state.write_channel_typed(1, ::x::telem::FLOAT32_T, 1.0f);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    EXPECT_EQ(time_in(first).at<int64_t>(0), now);
    write_stamped(state, 1, 2.0f, -5);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(time_in(out).at<int64_t>(0), now + 1);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

/// @brief it should not count a stamp that Arc made at zero as supplied.
TEST(ChannelStateTest, RepeatedStamps_DoesNotCountAStampMadeAtZeroAsSupplied) {
    const auto zero = x::telem::Timestamp(0);
    auto state = alone();
    state.write_channel_typed(1, ::x::telem::FLOAT32_T, 1.0f);
    x::telem::Frame first;
    state.flush_into(first, zero);
    EXPECT_EQ(time_in(first).at<int64_t>(0), 0);
    write_stamped(state, 1, 2.0f, -5);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, zero);
    EXPECT_EQ(time_in(out).at<int64_t>(0), 1);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

/// @brief it should not return a repeat of a device whose clock is ahead, so a body
/// write to another group keeps the time of its cycle.
TEST(ChannelStateTest, RepeatedStamps_DoesNotReturnARepeatAheadOfNow) {
    const auto ahead = (FLUSH_NOW + 5 * x::telem::SECOND).nanoseconds();
    auto state = state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = ::x::telem::FLOAT32_T},
            {.key = 3, .data_type = ::x::telem::FLOAT32_T}
        }
    );
    for (int64_t i = 0; i < 2; i++) {
        const auto now = FLUSH_NOW + i * x::telem::SECOND;
        write_stamped(state, 1, 1.0f, ahead);
        state.write_channel_typed(3, ::x::telem::FLOAT32_T, 2.0f);
        x::telem::Frame out;
        const auto highest = state.flush_into(out, now);
        EXPECT_EQ(time_in(out).at<int64_t>(0), ahead + i);
        EXPECT_EQ(time_in(out, 1).at<int64_t>(0), now.nanoseconds());
        EXPECT_EQ(highest, now);
    }
}

/// @brief it should not count a stamp at now as supplied.
TEST(ChannelStateTest, RepeatedStamps_DoesNotCountAStampAtNowAsSupplied) {
    const auto now = FLUSH_NOW.nanoseconds();
    auto state = alone();
    write_stamped(state, 1, 1.0f, now);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    write_stamped(state, 1, 2.0f, now - 5);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(time_in(out).at<int64_t>(0), now + 1);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

/// @brief it should move a stamp at now past those of a device whose clock is ahead.
TEST(ChannelStateTest, RepeatedStamps_MovesAStampAtNowPastAClockAhead) {
    const auto ahead = (FLUSH_NOW + 5 * x::telem::SECOND).nanoseconds();
    auto state = alone();
    write_stamped(state, 1, 1.0f, ahead);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    write_stamped(state, 1, 2.0f, FLUSH_NOW.nanoseconds());
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(time_in(out).at<int64_t>(0), ahead + 1);
    EXPECT_EQ(highest.nanoseconds(), ahead + 1);
}

/// @brief it should move a stamp below one that the clock of an earlier cycle gave to a
/// node.
TEST(ChannelStateTest, RepeatedStamps_MovesAStampBelowAReservedOne) {
    const auto now = FLUSH_NOW.nanoseconds();
    auto state = alone();
    state.set_reserved(x::telem::Timestamp(now + 2));
    write_stamped(state, 1, 1.0f, now + 2);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    EXPECT_EQ(time_in(first).at<int64_t>(0), now + 2);
    state.set_reserved(x::telem::Timestamp(0));
    write_stamped(state, 1, 2.0f, SUPPLIED);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(time_in(out).at<int64_t>(0), now + 3);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

/// @brief it should keep a stamp below one after the last that a cycle reserved.
TEST(ChannelStateTest, RepeatedStamps_KeepsAFallBelowAStampAfterTheReservedOnes) {
    const auto now = FLUSH_NOW.nanoseconds();
    auto state = alone();
    state.set_reserved(x::telem::Timestamp(now + 2));
    write_stamped(state, 1, 1.0f, now + 3);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    write_stamped(state, 1, 2.0f, SUPPLIED);
    x::telem::Frame out;
    state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(time_in(out).at<int64_t>(0), SUPPLIED);
}

/// @brief it should forget the last stamp on a reset.
TEST(ChannelStateTest, RepeatedStamps_ResetForgetsTheLastStamp) {
    auto state = alone();
    for (int i = 0; i < 2; i++) {
        write_stamped(state, 1, 1.0f, SUPPLIED);
        x::telem::Frame out;
        state.flush_into(out, FLUSH_NOW);
        EXPECT_EQ(time_in(out).at<int64_t>(0), SUPPLIED);
        state.reset();
    }
}

/// @brief it should keep a fall below a supplied stamp of zero in a group of two.
TEST(ChannelStateTest, RepeatedStamps_KeepsAFallBelowASuppliedZeroInAGroup) {
    auto state = state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = ::x::telem::FLOAT32_T},
            {.key = 3, .data_type = ::x::telem::FLOAT32_T}
        },
        {{1, 3}}
    );
    write_stamped(state, 1, 1.0f, -10);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    write_stamped(state, 1, 2.0f, 0);
    state.write_channel_typed(3, ::x::telem::FLOAT32_T, 9.0f);
    x::telem::Frame second;
    state.flush_into(second, FLUSH_NOW);
    EXPECT_EQ(time_in(second).at<int64_t>(0), 0);
    write_stamped(state, 1, 3.0f, -5);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(time_in(out).at<int64_t>(0), -5);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

/// @brief it should move a repeat in a group of two.
TEST(ChannelStateTest, RepeatedStamps_MovesARepeatInAGroup) {
    auto state = state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = ::x::telem::FLOAT32_T},
            {.key = 3, .data_type = ::x::telem::FLOAT32_T}
        },
        {{1, 3}}
    );
    write_stamped(state, 1, 1.0f, SUPPLIED);
    x::telem::Frame first;
    state.flush_into(first, FLUSH_NOW);
    write_stamped(state, 3, 2.0f, SUPPLIED);
    x::telem::Frame out;
    const auto highest = state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(time_in(out).at<int64_t>(0), SUPPLIED + 1);
    EXPECT_EQ(highest.nanoseconds(), 0);
}

/// @brief it should move a stamp below an earlier body write in a group of two.
TEST(ChannelStateTest, RepeatedStamps_MovesAStampBelowABodyWriteInAGroup) {
    const auto now = FLUSH_NOW.nanoseconds();
    auto state = state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = ::x::telem::FLOAT32_T},
            {.key = 3, .data_type = ::x::telem::FLOAT32_T}
        },
        {{1, 3}}
    );
    for (const types::ChannelKey key: {1, 3}) {
        state.write_channel_typed(key, ::x::telem::FLOAT32_T, 1.0f);
        state.write_channel_typed(key, ::x::telem::FLOAT32_T, 2.0f);
    }
    x::telem::Frame first;
    const auto highest = state.flush_into(first, FLUSH_NOW);
    EXPECT_EQ(time_in(first).at<int64_t>(0), now);
    EXPECT_EQ(time_in(first).at<int64_t>(1), now + 1);
    EXPECT_EQ(highest.nanoseconds(), now + 1);
    write_stamped(state, 1, 3.0f, SUPPLIED);
    x::telem::Frame out;
    state.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(time_in(out).at<int64_t>(0), now + 2);
}

/// @brief it should move repeats in a group of two in one cycle and across cycles.
TEST(ChannelStateTest, RepeatedStamps_MovesRepeatsInAGroupInOneCycle) {
    auto state = state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = ::x::telem::FLOAT32_T},
            {.key = 3, .data_type = ::x::telem::FLOAT32_T}
        },
        {{1, 3}}
    );
    for (int64_t i = 0; i < 2; i++) {
        state.write_channel_typed(3, ::x::telem::FLOAT32_T, 3.0f);
        state.write_channel_typed(3, ::x::telem::FLOAT32_T, 4.0f);
        write_stamped(state, 1, 1.0f, SUPPLIED);
        write_stamped(state, 1, 2.0f, SUPPLIED);
        x::telem::Frame out;
        state.flush_into(out, FLUSH_NOW);
        ASSERT_EQ(series_of(out, 1).size(), 2);
        ASSERT_EQ(series_of(out, 3).size(), 2);
        ASSERT_EQ(time_in(out).size(), 2);
        EXPECT_EQ(time_in(out).at<int64_t>(0), SUPPLIED + 2 * i);
        EXPECT_EQ(time_in(out).at<int64_t>(1), SUPPLIED + 2 * i + 1);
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
        auto state = alone();
        std::vector<std::pair<int64_t, float>> written;
        std::vector<bool> synthesized;
        int64_t behind = now - 100, ahead = now + 100;
        for (size_t i = 0; i < order.size(); i++) {
            const auto value = static_cast<float>(i + 1);
            auto stamp = now;
            if (order[i] == 'l') stamp = behind++;
            if (order[i] == 'a') stamp = ahead++;
            if (order[i] == 'b')
                state.write_channel_typed(1, ::x::telem::FLOAT32_T, value);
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
        const auto &times = time_in(out);
        ASSERT_EQ(times.size(), order.size());
        ASSERT_EQ(values.size(), times.size());
        for (size_t i = 0; i < expected.size(); i++)
            ASSERT_EQ(
                std::make_pair(
                    times.at<int64_t>(static_cast<int>(i)),
                    values.at<float>(static_cast<int>(i))
                ),
                expected[i]
            );
        ASSERT_EQ(actual_highest.nanoseconds(), highest);
        const auto last = expected.back().first;
        state.write_channel_typed(1, ::x::telem::FLOAT32_T, 0);
        x::telem::Frame next;
        state.flush_into(next, x::telem::Timestamp(now + 1));
        ASSERT_EQ(time_in(next).at<int64_t>(0), std::max(now + 1, last + 1));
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
    channels::Module module(nullptr, nullptr, nullptr);
    ASSERT_OCCURRED_AS_P(module.create(f.make_config()), x::errors::NOT_FOUND);
}

TEST(ChannelModuleTest, ErrorsWhenSinkHasNeitherChannelKeyNorBindingEdge) {
    const auto f = testutil::fixture_of(testutil::make_node("sink", "write", {}, {}));
    channels::Module module(nullptr, nullptr, nullptr);
    ASSERT_OCCURRED_AS_P(module.create(f.make_config()), x::errors::VALIDATION);
}

/// @brief owns an IR and the state built from it, plus a source node whose channel
/// input is fed by the "bind" variable. Both outlive the node, so it must stay put
/// for the test's duration.
class SourceRebind {
    ir::IR prog;
    std::shared_ptr<State> channels = std::make_shared<State>(
        state_of({{10, ::x::telem::FLOAT32_T}, {20, ::x::telem::FLOAT32_T}})
    );
    std::shared_ptr<runtime::state::State> state;

public:
    std::unique_ptr<runtime::node::Node> source;

    SourceRebind(): prog(build_ir()), state(testutil::open_state(prog)) {
        channels::Module module(this->channels, nullptr, nullptr);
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
        this->channels->ingest(frame);
    }

    /// @brief drops every read series but the latest on each channel.
    void clear_reads() {
        ::x::telem::Frame out;
        this->channels->flush_into(out, FLUSH_NOW);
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
    std::shared_ptr<series::State> series_state;
    std::shared_ptr<strings::State> str_state;
    Module mod;
    wasmtime::Engine engine;
    wasmtime::Store store;
    wasmtime::Linker linker;
    wasmtime::Instance instance;

    WasmFixture(const std::string &wat, const std::vector<Digest> &digests):
        state(std::make_shared<State>(state_of(digests))),
        series_state(std::make_shared<series::State>()),
        str_state(std::make_shared<strings::State>()),
        mod(state, series_state, str_state),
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
    WasmFixture f(std::string(BOOL_CHANNEL_WAT), {{4, ::x::telem::BOOLEAN_T}});
    f.write_bool(4, 1);
    f.flush_and_ingest();
    EXPECT_EQ(f.read_bool(4), 1);
}

TEST(BoolChannelTest, WritesAndReadsBackFalse) {
    WasmFixture f(std::string(BOOL_CHANNEL_WAT), {{4, ::x::telem::BOOLEAN_T}});
    f.write_bool(4, 0);
    f.flush_and_ingest();
    EXPECT_EQ(f.read_bool(4), 0);
}

TEST(BoolChannelTest, NormalizesNonzeroWriteToOne) {
    WasmFixture f(std::string(BOOL_CHANNEL_WAT), {{4, ::x::telem::BOOLEAN_T}});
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
        {{5, ::x::telem::FLOAT32_T, false, "level"}}
    );
    f.state->ingest(frame_of(5, ::x::telem::Series(std::vector<int64_t>{3, 9})));
    const auto
        result = f.get("read_f32").call(f.store, {wasmtime::Val(int32_t{5})}).unwrap();
    EXPECT_FLOAT_EQ(result[0].f32(), 9.0F);
}

/// @brief it should read a uuid series as the canonical text of its last value.
TEST(ChannelReadTest, ReadsUUIDAsText) {
    WasmFixture f(std::string(CONVERT_WAT), {{6, ::x::telem::UUID_T, false, "run_id"}});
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
    WasmFixture f(std::string(CONVERT_WAT), {{5, ::x::telem::INT64_T, false, "level"}});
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
        {{9, ::x::telem::FLOAT64_T, false, "flow"}}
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
        {{9, ::x::telem::STRING_T, false, "note"}}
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
    WasmFixture f(std::string(CONVERT_WAT), {{7, ::x::telem::INT64_T, false, "valve"}});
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

/// @brief it should leave out the samples in a unit that does not convert, and return
/// each unit of a channel once, and again after a reset.
TEST(ChannelMixTest, LeavesOutSamplesAndReturnsEachUnitOnce) {
    State state(
        {{.key = 7,
          .data_type = ::x::telem::FLOAT64_T,
          .name = "tank",
          .unit = 1,
          .units = {{0, "K"}, {1, "psi"}}}},
        {}
    );
    const auto ingest = [&](const double value, const std::uint16_t unit) {
        ::x::telem::Series s(std::vector<double>{value});
        s.unit_key = unit;
        state.ingest(frame_of(7, std::move(s)));
    };
    const auto newest = [&] { return state.newest(7)->at<double>(-1); };
    ingest(1, 1);
    ingest(2, 0);
    ingest(3, 0);
    ingest(4, 2);
    EXPECT_EQ(newest(), 1);
    const auto mixes = state.take_mixes();
    ASSERT_EQ(mixes.size(), 2);
    EXPECT_EQ(mixes[0].channel, "channel tank (7)");
    EXPECT_EQ(mixes[0].from, "K");
    EXPECT_EQ(mixes[0].to, "psi");
    EXPECT_EQ(mixes[1].from, "");
    ingest(5, 0);
    EXPECT_TRUE(state.take_mixes().empty());
    ingest(6, 1);
    EXPECT_EQ(newest(), 6);
    state.reset();
    ingest(7, 0);
    EXPECT_EQ(state.take_mixes().size(), 1);
}

/// @brief it should give the samples of a channel in the unit of the program, as
/// float64 when they are whole numbers.
TEST(ChannelMixTest, ConvertsSamplesToTheUnitOfTheProgram) {
    Digest digest{
        .key = 7,
        .data_type = ::x::telem::INT16_T,
        .name = "tank",
        .unit = 1,
        .units = {{0, "psi"}, {1, "bar"}},
    };
    digest.use_unit(0);
    State state({digest}, {});
    ::x::telem::Series bar(std::vector<std::int16_t>{3});
    bar.unit_key = 1;
    state.ingest(frame_of(7, std::move(bar)));
    EXPECT_TRUE(state.take_mixes().empty());
    EXPECT_TRUE(state.take_truncations().empty());
    EXPECT_NEAR(state.newest(7)->at<double>(-1), 43.5113, 1e-3);
    ::x::telem::Series psi(std::vector<std::int16_t>{50});
    psi.unit_key = 0;
    state.ingest(frame_of(7, std::move(psi)));
    EXPECT_EQ(state.newest(7)->at<std::int16_t>(-1), 50);
}

/// @brief it should convert samples only between two units that the digest knows, and
/// refuse those that do not convert.
TEST(DigestTest, ConvertsKnownUnits) {
    using Units = std::unordered_map<std::uint16_t, std::string>;
    struct Case {
        std::string name;
        std::uint16_t unit;
        Units units;
        std::uint16_t from;
        bool converts;
        double value;
        std::uint16_t key;
    };
    const std::vector<Case> cases{
        {"the same unit", 1, {{1, "psi"}}, 1, true, 2, 1},
        {"a channel with no unit", 0, {}, 1, true, 2, 1},
        {"samples from before the unit", 1, {{1, "psi"}}, 0, true, 2, 0},
        {"samples whose unit was lost",
         1,
         {{0, "K"}, {1, "psi"}},
         65535,
         true,
         2,
         65535},
        {"samples from when it had none", 1, {{1, "psi"}, {2, ""}}, 2, true, 2, 2},
        {"another unit", 1, {{0, "bar"}, {1, "kPa"}}, 0, true, 200, 1},
        {"another key of one unit", 1, {{0, "psi"}, {1, "psi"}}, 0, true, 2, 1},
        {"another quantity", 1, {{0, "K"}, {1, "psi"}}, 0, false, 2, 0},
        {"text that names no unit", 1, {{0, "widgets"}, {1, "psi"}}, 0, false, 2, 0},
        {"a unit that the channel got later", 0, {{0, "psi"}}, 1, false, 2, 1},
    };
    for (const auto &c: cases) {
        const Digest digest{
            .key = 7,
            .data_type = ::x::telem::FLOAT64_T,
            .unit = c.unit,
            .units = c.units
        };
        ::x::telem::Series series(std::vector<double>{2});
        series.unit_key = c.from;
        EXPECT_EQ(digest.convert_unit(series), c.converts) << c.name;
        EXPECT_DOUBLE_EQ(series.at<double>(0), c.value) << c.name;
        EXPECT_EQ(series.unit_key, c.key) << c.name;
    }
}

/// @brief it should leave samples that measure nothing as they are.
TEST(DigestTest, ConvertsNoText) {
    const Digest digest{
        .key = 7,
        .data_type = ::x::telem::STRING_T,
        .unit = 1,
        .units = {{0, "bar"}, {1, "psi"}}
    };
    ::x::telem::Series series(std::vector<std::string>{"open"});
    EXPECT_TRUE(digest.convert_unit(series));
    EXPECT_EQ(series.at<std::string>(0), "open");
}

/// @brief it should make whole numbers float64 only in another unit than the channel
/// has.
TEST(DigestTest, UsesAUnit) {
    using Units = std::unordered_map<std::uint16_t, std::string>;
    struct Case {
        std::string name;
        ::x::telem::DataType type;
        Units units;
        std::uint16_t unit;
        ::x::telem::DataType want;
    };
    const Units moved{{0, "psi"}, {1, "bar"}};
    const std::vector<Case> cases{
        {"whole numbers", ::x::telem::INT16_T, moved, 0, ::x::telem::FLOAT64_T},
        {"the unit it has", ::x::telem::INT16_T, moved, 1, ::x::telem::INT16_T},
        {"a small float", ::x::telem::FLOAT32_T, moved, 0, ::x::telem::FLOAT32_T},
        {"text", ::x::telem::STRING_T, moved, 0, ::x::telem::STRING_T},
        {"no first unit", ::x::telem::INT16_T, {{1, "bar"}}, 0, ::x::telem::INT16_T},
        {"no unit now", ::x::telem::INT16_T, {{0, "psi"}}, 0, ::x::telem::INT16_T},
        {"one unit twice",
         ::x::telem::INT16_T,
         {{0, "psi"}, {1, "psi"}},
         0,
         ::x::telem::INT16_T},
    };
    for (const auto &c: cases) {
        Digest digest{.key = 7, .data_type = c.type, .unit = 1, .units = c.units};
        digest.use_unit(c.unit);
        EXPECT_EQ(digest.unit, c.unit) << c.name;
        EXPECT_EQ(digest.data_type, c.want) << c.name;
    }
}

/// @brief it should skip a float channel and a channel in no digest.
TEST(ChannelTruncationTest, SkipsAFloatAndAnUnknownChannel) {
    WasmFixture f(
        std::string(CONVERT_WAT),
        {{7, ::x::telem::FLOAT32_T, false, "valve"}}
    );
    f.state->ingest(frame_of(7, ::x::telem::Series(std::vector<double>{2.5})));
    f.state->ingest(frame_of(9, ::x::telem::Series(std::vector<double>{2.5})));
    EXPECT_TRUE(f.state->take_truncations().empty());
}

/// @brief it should convert a write to the data type of its channel.
TEST(ChannelWriteTest, ConvertsToTheTypeOfTheChannel) {
    WasmFixture f(
        std::string(CONVERT_WAT),
        {{7, ::x::telem::FLOAT32_T, false, "valve"}}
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
    WasmFixture f(std::string(CONVERT_WAT), {{8, ::x::telem::UINT8_T, false, "valve"}});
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
    OnUnderTest on(10, {{10, ::x::telem::FLOAT32_T}});
    ::x::telem::Frame first(2);
    first.emplace(10, clocked(::x::telem::Series(std::vector<float>{1.5F}), 11));
    first.emplace_time(
        ::x::telem::NO_GROUP,
        clocked(::x::telem::Series(std::vector<int64_t>{100}), 11)
    );
    on.channels->ingest(first);
    bool changed = false;
    EXPECT_EQ(on.next(changed).first, 1);
    auto data = clocked(::x::telem::Series(std::vector<int64_t>{4, 5}), 11);
    data.alignment = ::x::telem::Alignment(1);
    auto time = clocked(::x::telem::Series(std::vector<int64_t>{101, 102}), 11);
    time.alignment = ::x::telem::Alignment(1);
    ::x::telem::Frame second(2);
    second.emplace(10, std::move(data));
    second.emplace_time(::x::telem::NO_GROUP, std::move(time));
    on.channels->ingest(second);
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
    OnUnderTest on(10, {{10, ::x::telem::INT64_T, false, "level"}}, types::Kind::U8);
    ::x::telem::Frame first(2);
    first.emplace(10, clocked(::x::telem::Series(std::vector<int64_t>{7, 300}), 11));
    first.emplace_time(
        ::x::telem::NO_GROUP,
        clocked(::x::telem::Series(std::vector<int64_t>{100, 101}), 11)
    );
    on.channels->ingest(first);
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
    second.emplace_time(::x::telem::NO_GROUP, std::move(time));
    on.channels->ingest(second);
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
    OnUnderTest on(10, {{10, ::x::telem::FLOAT32_T, false, "flow"}});
    ::x::telem::Frame first(2);
    first.emplace(10, clocked(::x::telem::Series(std::vector<std::string>{"hot"}), 11));
    first.emplace_time(
        ::x::telem::NO_GROUP,
        clocked(::x::telem::Series(std::vector<int64_t>{100}), 11)
    );
    on.channels->ingest(first);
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
    second.emplace_time(::x::telem::NO_GROUP, std::move(time));
    on.channels->ingest(second);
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
    w.channels->flush_into(out, FLUSH_NOW);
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
    w.channels->flush_into(out, FLUSH_NOW);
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
    WasmFixture f(std::string(STR_CHANNEL_WAT), {{4, ::x::telem::STRING_T}});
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
    OnUnderTest on(10, {{10, ::x::telem::FLOAT32_T}});
    ::x::telem::Frame frame(5);
    frame.emplace(10, clocked(aligned_at(::x::telem::Series(1.0f), 0), 21));
    frame.emplace_time(
        ::x::telem::NO_GROUP,
        clocked(aligned_at(::x::telem::Series(static_cast<int64_t>(100)), 0), 21)
    );
    frame.emplace_time(
        ::x::telem::NO_GROUP,
        clocked(aligned_at(::x::telem::Series(static_cast<int64_t>(999)), 5), 21)
    );
    frame.emplace(10, clocked(aligned_at(::x::telem::Series(2.0f), 5), 11));
    frame.emplace_time(
        ::x::telem::NO_GROUP,
        clocked(aligned_at(::x::telem::Series(static_cast<int64_t>(500)), 5), 11)
    );
    on.channels->ingest(frame);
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
    OnUnderTest on(10, {{10, ::x::telem::FLOAT32_T}});
    ::x::telem::Frame frame(2);
    frame.emplace(10, clocked(aligned_at(::x::telem::Series(2.0f), 6), 11));
    frame.emplace_time(
        ::x::telem::NO_GROUP,
        clocked(
            aligned_at(::x::telem::Series(std::vector<int64_t>{100, 200, 300}), 5),
            11
        )
    );
    on.channels->ingest(frame);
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
    OnUnderTest on(10, {{10, ::x::telem::FLOAT32_T}});
    ::x::telem::Frame frame(3);
    frame.emplace_time(
        ::x::telem::NO_GROUP,
        clocked(aligned_at(::x::telem::Series(std::vector<int64_t>{100}), 0), 11)
    );
    frame.emplace(
        10,
        clocked(aligned_at(::x::telem::Series(std::vector<float>{1}), 0), 11)
    );
    frame.emplace(10, aligned_at(::x::telem::Series(std::vector<float>{2}), 1));
    on.channels->ingest(frame);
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

    Stretches(const types::ChannelKey ch, const std::vector<Digest> &channels):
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
        frame.emplace_time(
            ::x::telem::NO_GROUP,
            clocked(aligned_at(::x::telem::Series(stamp), a.uint64()), index)
        );
        this->on.channels->ingest(frame);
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
        this->on.channels->ingest(frame);
    }

    /// @brief buffers stamps on index from alignment a, in a frame with no channel, as
    /// the Core streams the stamps of samples that went ahead of their clock.
    void write_times(
        const types::ChannelKey index,
        const std::vector<int64_t> &stamps,
        const ::x::telem::Alignment a
    ) const {
        ::x::telem::Frame frame(0);
        frame.emplace_time(
            ::x::telem::NO_GROUP,
            clocked(aligned_at(::x::telem::Series(stamps), a.uint64()), index)
        );
        this->on.channels->ingest(frame);
    }

    /// @brief drops every read series but the latest on each channel, as a flush does.
    void clear_reads() const {
        ::x::telem::Frame out;
        this->on.channels->flush_into(out, FLUSH_NOW);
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
    const Stretches t(30, {{30, ::x::telem::FLOAT32_T}});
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
    const Stretches t(30, {{30, ::x::telem::FLOAT32_T}});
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
    const Stretches t(30, {{30, ::x::telem::FLOAT32_T}});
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
    const Stretches t(30, {{30, ::x::telem::FLOAT32_T}});
    t.write(30, 31, 7, 1000, ::x::telem::Alignment(7, 0));
    t.write(30, 31, 3, 2000, ::x::telem::Alignment(3, 0));
    t.expect_fire(7);
    t.expect_fire(3);
    EXPECT_FALSE(t.fire().has_value());
}

/// @brief it should pair a stored session with the time of its own stretch after a
/// session that only another channel on the index wrote.
TEST(OnStretchTest, PairsAStoredSessionWithItsOwnStretchAfterASkippedSession) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T}, {12, ::x::telem::FLOAT32_T}});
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
    const Stretches t(30, {{30, ::x::telem::FLOAT32_T}});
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
    const Stretches t(30, {{30, ::x::telem::FLOAT32_T}});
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
    const Stretches t(30, {{30, ::x::telem::FLOAT32_T}});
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

/// @brief it should keep the mark of a stretch through a stale series that it drops.
TEST(OnStretchTest, KeepsTheMarkThroughADroppedStaleSeries) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T}});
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
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T}});
    t.write_data(10, 99, 1, ::x::telem::Alignment(0, 0));
    t.write(10, 99, 2, 200, ::x::telem::Alignment(0, 1));
    const auto later = t.fire();
    ASSERT_TRUE(later.has_value()) << "a series with no time must not hold the next";
    EXPECT_FLOAT_EQ(later.value().first, 2);
    EXPECT_EQ(later.value().second, 200);
    EXPECT_FALSE(t.fire().has_value()) << "the earlier series is behind the mark";
}

/// @brief it should fire on a series whose stamps come in a later frame.
TEST(OnStretchTest, FiresOnASeriesWhoseTimeComesInALaterFrame) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T}});
    t.write_data(10, 99, 1, ::x::telem::Alignment(1, 3));
    EXPECT_FALSE(t.fire().has_value());
    t.clear_reads();
    t.write_times(98, {100}, ::x::telem::Alignment(1, 3));
    EXPECT_FALSE(t.fire().has_value()) << "the stamps of another clock";
    t.clear_reads();
    t.write_times(99, {100, 200, 300}, ::x::telem::Alignment(1, 2));
    const auto fired = t.fire();
    ASSERT_TRUE(fired.has_value());
    EXPECT_FLOAT_EQ(fired.value().first, 1);
    EXPECT_EQ(fired.value().second, 200);
    t.clear_reads();
    EXPECT_FALSE(t.fire().has_value());
}

/// @brief it should fire on each of two series that wait for their stamps.
TEST(OnStretchTest, FiresOnEachSeriesThatWaitsForItsTime) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T}});
    t.write_data(10, 99, 1, ::x::telem::Alignment(1, 0));
    t.write_data(10, 99, 2, ::x::telem::Alignment(1, 1));
    EXPECT_FALSE(t.fire().has_value());
    t.write_times(99, {100, 200}, ::x::telem::Alignment(1, 0));
    t.expect_fire(1);
    t.expect_fire(2);
    EXPECT_FALSE(t.fire().has_value());
}

/// @brief it should fire on each of the series that wait over a flush.
TEST(OnStretchTest, FiresOnEachSeriesThatWaitsOverAFlush) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T}});
    t.write_data(10, 99, 1, ::x::telem::Alignment(1, 0));
    t.write_data(10, 99, 2, ::x::telem::Alignment(1, 1));
    EXPECT_FALSE(t.fire().has_value());
    t.clear_reads();
    t.write_times(99, {100, 200}, ::x::telem::Alignment(1, 0));
    t.expect_fire(1);
    t.expect_fire(2);
    EXPECT_FALSE(t.fire().has_value());
}

/// @brief it should fire on a series of a writer that is behind another one on its
/// clock. The Core streams the stamps again with the series.
TEST(OnStretchTest, FiresOnASeriesBehindTheNewestTimeOfItsClock) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T}, {12, ::x::telem::FLOAT32_T}});
    t.write_data(12, 99, 9, ::x::telem::Alignment(1, 0));
    t.clear_reads();
    t.write_times(99, {100}, ::x::telem::Alignment(1, 0));
    t.clear_reads();
    t.write_times(99, {200}, ::x::telem::Alignment(1, 1));
    t.clear_reads();
    t.write(10, 99, 1, 100, ::x::telem::Alignment(1, 0));
    const auto fired = t.fire();
    ASSERT_TRUE(fired.has_value());
    EXPECT_FLOAT_EQ(fired.value().first, 1);
    EXPECT_EQ(fired.value().second, 100);
}

/// @brief it should ignore data buffered before a reset whose stamps come after it.
TEST(OnStretchTest, IgnoresDataBufferedBeforeAResetWhoseTimeComesAfterIt) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T}});
    t.write_data(10, 99, 1, ::x::telem::Alignment(0, 0));
    t.reset(100);
    t.write_times(99, {200}, ::x::telem::Alignment(0, 0));
    EXPECT_FALSE(t.fire().has_value());
    t.clear_reads();
    t.write(10, 99, 2, 300, ::x::telem::Alignment(0, 1));
    t.expect_fire(2);
}

/// @brief it should drop a stale series of a lower stretch after it fires on that
/// stretch.
TEST(OnStretchTest, DropsAStaleSeriesOfALowerStretchAfterItFires) {
    const Stretches t(30, {{30, ::x::telem::FLOAT32_T}});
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
    const Stretches t(30, {{30, ::x::telem::FLOAT32_T}});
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
/// @brief a state with two FLOAT64 channels (1 and 3) in one time group.
State pair() {
    return state_of(
        std::vector<Digest>{
            {.key = 1, .data_type = x::telem::FLOAT64_T},
            {.key = 3, .data_type = x::telem::FLOAT64_T},
        },
        {{1, 3}}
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
TEST(GroupFlows, StoresTheNewestTimeOfTheFlows) {
    const std::vector<std::array<int64_t, 3>> cases = {
        {SUPPLIED, SUPPLIED, SUPPLIED},
        {LATER, SUPPLIED, LATER},
        {SUPPLIED, LATER, LATER},
        {LATER, LATER + 1, LATER + 1},
    };
    for (const auto &[a, b, want]: cases) {
        auto s = pair();
        write_flow(s, 1, {1.0}, {a});
        write_flow(s, 3, {2.0}, {b});
        x::telem::Frame out;
        const auto highest = s.flush_into(out, FLUSH_NOW);
        ASSERT_EQ(out.size(), 2);
        ASSERT_EQ(time_in(out).size(), 1);
        EXPECT_EQ(time_in(out).at<int64_t>(0), want);
        EXPECT_EQ(out.at<double>(1, 0), 1.0);
        EXPECT_EQ(out.at<double>(3, 0), 2.0);
        EXPECT_EQ(highest.nanoseconds(), 0);
    }
}

/// @brief it should pair the samples of flows with several samples in order.
TEST(GroupFlows, PairsSeveralSamplesInOrder) {
    auto s = pair();
    write_flow(s, 1, {1.0, 2.0}, {SUPPLIED, LATER});
    write_flow(s, 3, {3.0, 4.0}, {SUPPLIED + 1, LATER - 1});
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    ASSERT_EQ(time_in(out).size(), 2);
    EXPECT_EQ(time_in(out).at<int64_t>(0), SUPPLIED + 1);
    EXPECT_EQ(time_in(out).at<int64_t>(1), LATER);
    EXPECT_EQ(series_of(out, 1).size(), 2);
    EXPECT_EQ(series_of(out, 3).size(), 2);
}

/// @brief it should keep the counts apart when the flows differ in samples.
TEST(GroupFlows, KeepsDifferentCountsApart) {
    auto s = pair();
    write_flow(s, 1, {1.0, 2.0}, {SUPPLIED, LATER});
    write_flow(s, 3, {3.0}, {SUPPLIED});
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(time_in(out).size(), 2);
    EXPECT_EQ(series_of(out, 3).size(), 1);
}

/// @brief it should write one flow alone when only it has a value.
TEST(GroupFlows, WritesOneFlowAlone) {
    auto s = pair();
    write_flow(s, 1, {1.0}, {SUPPLIED});
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    ASSERT_EQ(out.size(), 1);
    EXPECT_EQ(time_in(out).at<int64_t>(0), SUPPLIED);
}
/// @brief it should append the times of a flow with more samples than the others.
TEST(GroupFlows, AppendsTheTimesOfALongerFlow) {
    auto s = pair();
    write_flow(s, 1, {1.0}, {SUPPLIED});
    write_flow(s, 3, {2.0, 3.0}, {SUPPLIED + 1, LATER});
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    ASSERT_EQ(time_in(out).size(), 2);
    EXPECT_EQ(time_in(out).at<int64_t>(0), SUPPLIED + 1);
    EXPECT_EQ(time_in(out).at<int64_t>(1), LATER);
}

/// @brief it should leave a virtual output out of every group, and give a stored
/// output a group of its own.
TEST(CreateGroups, GroupsOnlyTheStoredOutputs) {
    const std::vector<Digest> digests{
        {.key = 1, .data_type = x::telem::FLOAT64_T, .is_virtual = true},
        {.key = 3, .data_type = x::telem::FLOAT64_T},
        {.key = 4, .data_type = x::telem::FLOAT64_T},
    };
    const auto groups = create_groups(digests, {1, 3, 4}, {});
    ASSERT_EQ(groups.size(), 2);
    EXPECT_EQ(groups[0], std::vector<types::ChannelKey>{3});
    EXPECT_EQ(groups[1], std::vector<types::ChannelKey>{4});
}

/// @brief it should leave a channel that the program only reads out of every group.
TEST(CreateGroups, LeavesAReadOutOfEveryGroup) {
    const std::vector<Digest> digests{
        {.key = 1, .data_type = x::telem::FLOAT64_T},
        {.key = 3, .data_type = x::telem::FLOAT64_T},
    };
    const auto groups = create_groups(digests, {3}, {});
    ASSERT_EQ(groups.size(), 1);
    EXPECT_EQ(groups[0], std::vector<types::ChannelKey>{3});
}

/// @brief it should put the stored outputs in one compiled group in one group.
TEST(CreateGroups, PutsTheOutputsOfACompiledGroupInOneGroup) {
    const std::vector<Digest> digests{
        {.key = 4, .data_type = x::telem::FLOAT64_T},
        {.key = 3, .data_type = x::telem::FLOAT64_T},
        {.key = 5, .data_type = x::telem::FLOAT64_T},
    };
    const auto groups = create_groups(digests, {3, 4, 5}, {{3, 4}});
    ASSERT_EQ(groups.size(), 2);
    EXPECT_EQ(groups[0], std::vector<types::ChannelKey>({3, 4}));
    EXPECT_EQ(groups[1], std::vector<types::ChannelKey>{5});
}

/// @brief it should give two compiled groups a group each, ordered by their lowest
/// key.
TEST(CreateGroups, GivesEachCompiledGroupItsOwnGroup) {
    const std::vector<Digest> digests{
        {.key = 1, .data_type = x::telem::FLOAT64_T},
        {.key = 2, .data_type = x::telem::FLOAT64_T},
        {.key = 3, .data_type = x::telem::FLOAT64_T},
        {.key = 4, .data_type = x::telem::FLOAT64_T},
    };
    const auto groups = create_groups(digests, {1, 2, 3, 4}, {{2, 4}, {1, 3}});
    ASSERT_EQ(groups.size(), 2);
    EXPECT_EQ(groups[0], std::vector<types::ChannelKey>({1, 3}));
    EXPECT_EQ(groups[1], std::vector<types::ChannelKey>({2, 4}));
}

/// @brief it should leave a virtual output of a compiled group, and a channel of
/// one that the program only reads, out of every group.
TEST(CreateGroups, LeavesVirtualOutputsAndReadsOfACompiledGroupOut) {
    const std::vector<Digest> digests{
        {.key = 3, .data_type = x::telem::FLOAT64_T, .is_virtual = true},
        {.key = 4, .data_type = x::telem::FLOAT64_T},
        {.key = 5, .data_type = x::telem::FLOAT64_T},
    };
    const auto groups = create_groups(digests, {3, 4}, {{3, 4, 5}});
    ASSERT_EQ(groups.size(), 1);
    EXPECT_EQ(groups[0], std::vector<types::ChannelKey>{4});
}

/// @brief it should add the time of one port once for the outputs of a group.
TEST(GroupFlush, AddsTheTimeOfOnePortOnceForAGroup) {
    const std::vector<Digest> digests{
        {.key = 3, .data_type = x::telem::FLOAT64_T},
        {.key = 4, .data_type = x::telem::FLOAT64_T},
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

/// @brief it should give each group the time of its output.
TEST(GroupFlush, GivesEachGroupTheTimeOfItsOutput) {
    auto s = state_of({
        {.key = 1, .data_type = x::telem::FLOAT64_T},
        {.key = 3, .data_type = x::telem::FLOAT64_T},
    });
    write_flow(s, 1, {1.0}, {SUPPLIED});
    write_flow(s, 3, {2.0}, {SUPPLIED + 1});
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    EXPECT_EQ(time_in(out).at<int64_t>(0), SUPPLIED);
    EXPECT_EQ(time_in(out, 1).at<int64_t>(0), SUPPLIED + 1);
    EXPECT_EQ(out.at<double>(1, 0), 1.0);
    EXPECT_EQ(out.at<double>(3, 0), 2.0);
}

/// @brief it should write a virtual output in the order of its writes,
/// with no time, beside a stored output.
TEST(GroupFlush, KeepsTheWriteOrderOfAVirtualOutput) {
    auto s = state_of({
        {.key = 1, .data_type = x::telem::FLOAT64_T, .is_virtual = true},
        {.key = 3, .data_type = x::telem::FLOAT64_T},
    });
    write_flow(s, 1, {1.0, 2.0}, {LATER, SUPPLIED});
    write_flow(s, 3, {3.0}, {SUPPLIED});
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    ASSERT_EQ(series_of(out, 1).size(), 2);
    EXPECT_EQ(out.at<double>(1, 0), 1.0);
    EXPECT_EQ(out.at<double>(1, 1), 2.0);
    EXPECT_EQ(time_in(out).at<int64_t>(0), SUPPLIED);
    EXPECT_EQ(out.size(), 2);
}

/// @brief it should order the samples of a stored output by their time,
/// as its own group.
TEST(GroupFlush, OrdersAStoredOutputByTime) {
    auto s = state_of({{.key = 1, .data_type = x::telem::FLOAT64_T}});
    write_flow(s, 1, {1.0, 2.0}, {LATER, SUPPLIED});
    x::telem::Frame out;
    s.flush_into(out, FLUSH_NOW);
    ASSERT_EQ(series_of(out, 1).size(), 2);
    EXPECT_EQ(out.at<double>(1, 0), 2.0);
    EXPECT_EQ(out.at<double>(1, 1), 1.0);
    EXPECT_EQ(out.size(), 1) << "a group sends its time by position";
    ASSERT_NE(out.times, nullptr);
    ASSERT_EQ(out.times->size(), 1);
    EXPECT_EQ(out.times->at(0).group, 0);
    EXPECT_EQ(out.times->at(0).series.at<int64_t>(0), SUPPLIED);
    EXPECT_EQ(out.times->at(0).series.at<int64_t>(1), LATER);
}

/// @brief it should pair two channels on one clock with the time of that clock.
TEST(OnClockTest, PairsTwoChannelsOnOneClock) {
    OnUnderTest on(10, {{10, ::x::telem::FLOAT32_T}, {20, ::x::telem::FLOAT32_T}});
    ::x::telem::Frame frame(3);
    frame.emplace(10, clocked(aligned_at(::x::telem::Series(1.0f), 0), 11));
    frame.emplace(20, clocked(aligned_at(::x::telem::Series(2.0f), 0), 11));
    frame.emplace_time(
        ::x::telem::NO_GROUP,
        clocked(aligned_at(::x::telem::Series(static_cast<int64_t>(100)), 0), 11)
    );
    on.channels->ingest(frame);
    bool changed = false;
    const auto [d, t] = on.next(changed);
    ASSERT_TRUE(changed);
    EXPECT_EQ(d, 1);
    auto checker = ASSERT_NIL_P(on.s->node("source"));
    EXPECT_EQ(checker.output_time(0)->at<int64_t>(0), 100);
}

/// @brief it should pair a series with the time of a clock that the frame holds
/// only as a time, not among its channels.
TEST(OnClockTest, PairsASeriesWithATimeOutsideTheChannels) {
    OnUnderTest on(10, {{10, ::x::telem::FLOAT32_T}});
    ::x::telem::Frame frame(1);
    frame.emplace(10, clocked(aligned_at(::x::telem::Series(1.0f), 0), 11));
    frame.times = std::make_unique<std::vector<::x::telem::GroupTime>>();
    frame.times->push_back({
        .series = clocked(
            aligned_at(::x::telem::Series(static_cast<int64_t>(100)), 0),
            11
        ),
    });
    on.channels->ingest(frame);
    bool changed = false;
    const auto [d, t] = on.next(changed);
    ASSERT_TRUE(changed);
    EXPECT_EQ(d, 1);
    auto checker = ASSERT_NIL_P(on.s->node("source"));
    EXPECT_EQ(checker.output_time(0)->at<int64_t>(0), 100);
    // The time is not a sample of the channel of the clock.
    EXPECT_FALSE(on.channels->read_series(11).ok);
}

/// @brief it should pair each part of a data series that a writer split with the
/// part of the time series of its clock that holds it.
TEST(OnClockTest, PairsADataSeriesSplitInsideItsTime) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T}});
    ::x::telem::Frame frame(3);
    frame.emplace_time(
        ::x::telem::NO_GROUP,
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
    t.on.channels->ingest(frame);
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
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T}});
    ::x::telem::Frame frame(2);
    frame.emplace_time(
        ::x::telem::NO_GROUP,
        clocked(
            aligned_at(::x::telem::Series(std::vector<int64_t>{100, 200, 300}), 0),
            11
        )
    );
    frame.emplace(10, clocked(aligned_at(::x::telem::Series(2.0f), 1), 11));
    t.on.channels->ingest(frame);
    const auto fired = t.fire();
    ASSERT_TRUE(fired.has_value());
    EXPECT_FLOAT_EQ(fired.value().first, 2);
    EXPECT_EQ(fired.value().second, 200);
}

/// @brief it should pair a series with a time series of the same bounds before a
/// longer one that holds it, as an average and its input share an alignment.
TEST(OnClockTest, PairsATimeOfTheSameBoundsFirst) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T}});
    ::x::telem::Frame frame(3);
    frame.emplace_time(
        ::x::telem::NO_GROUP,
        clocked(
            aligned_at(::x::telem::Series(std::vector<int64_t>{100, 200, 300}), 0),
            11
        )
    );
    frame.emplace(10, clocked(aligned_at(::x::telem::Series(2.0f), 0), 11));
    frame.emplace_time(
        ::x::telem::NO_GROUP,
        clocked(aligned_at(::x::telem::Series(static_cast<int64_t>(300)), 0), 11)
    );
    t.on.channels->ingest(frame);
    const auto fired = t.fire();
    ASSERT_TRUE(fired.has_value());
    EXPECT_EQ(fired.value().second, 300);
}

/// @brief it should give two channels on one clock each their own time when one of them
/// holds fewer samples, such as an average.
TEST(OnClockTest, GivesEachOfTwoChannelsOnOneClockItsOwnTime) {
    auto state = state_of({
        {.key = 1, .data_type = ::x::telem::FLOAT32_T},
        {.key = 2, .data_type = ::x::telem::FLOAT32_T},
    });
    const auto on = [](::x::telem::Series series) {
        return clocked(aligned_at(std::move(series), 0), 11);
    };
    ::x::telem::Frame frame(2);
    frame.emplace(1, on(::x::telem::Series(std::vector<float>{1, 2, 3})));
    frame.emplace(2, on(::x::telem::Series(2.0f)));
    frame.emplace_time(
        ::x::telem::NO_GROUP,
        on(::x::telem::Series(std::vector<int64_t>{100, 200, 300}))
    );
    frame.emplace_time(
        ::x::telem::NO_GROUP,
        on(::x::telem::Series(static_cast<int64_t>(300)))
    );
    state.ingest(frame);
    const auto stamps = [&](const types::ChannelKey key) {
        return state.time_of(key, 0, {}).value().series.values<int64_t>();
    };
    EXPECT_EQ(stamps(1), (std::vector<int64_t>{100, 200, 300}));
    EXPECT_EQ(stamps(2), std::vector<int64_t>{300});
    EXPECT_FALSE(state.read_value(11).second) << "a time is not a sample of a channel";
}

/// @brief it should start the mark again on each change of clock, so that a series
/// of one clock does not hide a lower series of another.
TEST(OnClockTest, StartsTheMarkAgainOnEachClockChange) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T}});
    t.write(10, 11, 1, 100, ::x::telem::Alignment(0, 5));
    t.expect_fire(1);
    t.clear_reads();
    t.write(10, 21, 2, 200, ::x::telem::Alignment(0, 1));
    t.expect_fire(2);
    t.clear_reads();
    t.write(10, 11, 3, 300, ::x::telem::Alignment(0, 2));
    t.expect_fire(3);
}

/// @brief it should fire on a series that has its time after a series of another clock
/// that has none.
TEST(OnClockTest, FiresPastASeriesOfAnotherClockWithNoTime) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T}});
    t.write_data(10, 31, 1, ::x::telem::Alignment(0, 5));
    t.write(10, 99, 2, 200, ::x::telem::Alignment(0, 0));
    const auto fired = t.fire();
    ASSERT_TRUE(fired.has_value());
    EXPECT_EQ(fired.value(), (std::pair{2.0f, int64_t{200}}));
    EXPECT_FALSE(t.fire().has_value());
}

/// @brief it should keep the mark through a series of another clock that has no
/// time, so that a series behind the mark does not fire again.
TEST(OnClockTest, KeepsTheMarkThroughASeriesOfAnotherClockWithNoTime) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T}});
    t.write(10, 99, 1, 100, ::x::telem::Alignment(0, 1));
    t.expect_fire(1);
    t.clear_reads();
    t.write_data(10, 31, 2, ::x::telem::Alignment(0, 0));
    t.write(10, 99, 3, 300, ::x::telem::Alignment(0, 0));
    EXPECT_FALSE(t.fire().has_value()) << "the earlier series is behind the mark";
}

/// @brief it should keep the time of a series that a flush keeps, so that the
/// series fires with its own time after the flush.
TEST(OnClockTest, KeepsTheTimeOfAKeptSeriesThroughAFlush) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T}, {20, ::x::telem::FLOAT32_T}});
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
    OnUnderTest on(11, {{11, ::x::telem::TIMESTAMP_T}}, types::Kind::I64);
    ::x::telem::Frame frame(1);
    frame.emplace(
        11,
        clocked(aligned_at(::x::telem::Series(std::vector<int64_t>{100, 200}), 0), 11)
    );
    on.channels->ingest(frame);
    bool changed = false;
    const auto [d, t] = on.next(changed);
    ASSERT_TRUE(changed);
    EXPECT_EQ(d, 2);
    auto checker = ASSERT_NIL_P(on.s->node("source"));
    EXPECT_EQ(checker.output(0)->at<int64_t>(1), 200);
    EXPECT_EQ(checker.output_time(0)->at<int64_t>(1), 200);
}

/// @brief it should give two stored outputs a declared group and a time
/// each, so that a cycle that writes one of them sends no data and no time for the
/// other.
TEST(GroupFlush, GivesTwoOutputsATimeEachInSeparateCycles) {
    const std::vector<Digest> digests{
        {.key = 3, .data_type = x::telem::FLOAT64_T},
        {.key = 4, .data_type = x::telem::FLOAT64_T},
    };
    const auto groups = create_groups(digests, {3, 4}, {});
    ASSERT_EQ(groups, (std::vector<std::vector<types::ChannelKey>>{{3}, {4}}));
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
    s.write_channel_typed(4, ::x::telem::FLOAT64_T, 2.0);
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
    s.write_channel_typed(3, ::x::telem::FLOAT64_T, 3.0);
    x::telem::Frame third;
    s.flush_into(third, FLUSH_NOW);
    EXPECT_EQ(third.size(), 1);
    ASSERT_NE(third.times, nullptr);
    ASSERT_EQ(third.times->size(), 1);
    EXPECT_EQ(third.times->at(0).group, 0);
    EXPECT_EQ(third.times->at(0).series.at<int64_t>(0), LATER + 1)
        << "3 keeps its own last time across the cycle that wrote only 4";
}

/// @brief it should stamp the body writes of a compiled pair with one
/// time, under one declared group.
TEST(GroupFlush, StampsTheBodyWritesOfACompiledPairWithOneTime) {
    const std::vector<Digest> digests{
        {.key = 3, .data_type = x::telem::FLOAT64_T},
        {.key = 4, .data_type = x::telem::FLOAT64_T},
    };
    const auto groups = create_groups(digests, {3, 4}, {{3, 4}});
    ASSERT_EQ(groups, (std::vector<std::vector<types::ChannelKey>>{{3, 4}}));
    State s(digests, groups);
    s.write_channel_typed(3, ::x::telem::FLOAT64_T, 1.0);
    s.write_channel_typed(3, ::x::telem::FLOAT64_T, 2.0);
    s.write_channel_typed(4, ::x::telem::FLOAT64_T, 3.0);
    s.write_channel_typed(4, ::x::telem::FLOAT64_T, 4.0);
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
    OnUnderTest on(10, {{10, ::x::telem::FLOAT32_T}});
    on.channels->ingest(bus_frame(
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

/// @brief it should start the mark again when another writer sends the channel,
/// since each writer aligns its groups with no clock on its own.
TEST(OnGroupTimeTest, StartsTheMarkAgainForANewWriter) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T}});
    t.on.channels->ingest(
        bus_frame(7, 10, aligned_at(::x::telem::Series(1.0f), 5), 0, stamp_at(100, 5))
    );
    t.expect_fire(1);
    t.clear_reads();
    t.on.channels->ingest(
        bus_frame(8, 10, aligned_at(::x::telem::Series(2.0f), 0), 0, stamp_at(200, 0))
    );
    const auto fired = t.fire();
    ASSERT_TRUE(fired.has_value()) << "the new writer's series is not behind the mark";
    EXPECT_FLOAT_EQ(fired.value().first, 2);
    EXPECT_EQ(fired.value().second, 200);
}

/// @brief it should give each sample once, with its time, when a channel comes first
/// from a writer on the bus, then from the Core on the clock that storage picked.
TEST(OnGroupTimeTest, GivesEachSampleOnceWhenAChannelGoesFromTheBusToTheCore) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T}});
    t.on.channels->ingest(
        bus_frame(7, 10, aligned_at(::x::telem::Series(1.0f), 5), 0, stamp_at(100, 5))
    );
    EXPECT_EQ(t.fire(), (std::pair{1.0f, int64_t{100}}));
    t.clear_reads();
    ::x::telem::Frame core(1);
    core.emplace(10, clocked(aligned_at(::x::telem::Series(2.0f), 0), 21));
    core.emplace_time(::x::telem::NO_GROUP, clocked(stamp_at(200, 0), 21));
    t.on.channels->ingest(core);
    EXPECT_EQ(t.fire(), (std::pair{2.0f, int64_t{200}}));
    EXPECT_FALSE(t.fire().has_value());
}

/// @brief it should keep the mark for one writer, so that a series behind it does
/// not fire again.
TEST(OnGroupTimeTest, KeepsTheMarkForOneWriter) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T}});
    t.on.channels->ingest(
        bus_frame(7, 10, aligned_at(::x::telem::Series(1.0f), 5), 0, stamp_at(100, 5))
    );
    t.expect_fire(1);
    t.clear_reads();
    t.on.channels->ingest(
        bus_frame(7, 10, aligned_at(::x::telem::Series(2.0f), 0), 0, stamp_at(200, 0))
    );
    EXPECT_FALSE(t.fire().has_value()) << "the series is behind the mark";
}

/// @brief it should stamp a series with no clock and no group on its arrival,
/// though the frame holds the time of a group.
TEST(OnGroupTimeTest, StampsASeriesWithNoGroupOnArrival) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T}});
    auto frame = bus_frame(
        7,
        20,
        aligned_at(::x::telem::Series(9.0f), 0),
        0,
        stamp_at(100, 0)
    );
    frame.emplace(10, aligned_at(::x::telem::Series(1.0f), 0));
    t.on.channels->ingest(frame);
    const auto fired = t.fire();
    ASSERT_TRUE(fired.has_value());
    EXPECT_FLOAT_EQ(fired.value().first, 1);
    EXPECT_EQ(fired.value().second, 0) << "the first stamp that the cycle reserves";
}

/// @brief it should pair a series with a clock with the time under its index, and
/// not with the time of its group.
TEST(OnGroupTimeTest, PairsASeriesWithAClockByItsIndex) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T}});
    auto frame = bus_frame(
        7,
        10,
        clocked(aligned_at(::x::telem::Series(1.0f), 0), 11),
        0,
        stamp_at(999, 0)
    );
    frame.emplace_time(::x::telem::NO_GROUP, clocked(stamp_at(100, 0), 11));
    t.on.channels->ingest(frame);
    const auto fired = t.fire();
    ASSERT_TRUE(fired.has_value());
    EXPECT_EQ(fired.value().second, 100);
}

/// @brief it should keep the group time of a series that a flush keeps.
TEST(OnGroupTimeTest, KeepsTheGroupTimeOfAKeptSeriesThroughAFlush) {
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T}});
    t.on.channels->ingest(
        bus_frame(7, 10, aligned_at(::x::telem::Series(1.0f), 0), 0, stamp_at(100, 0))
    );
    t.on.channels->ingest(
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
    const Stretches t(10, {{10, ::x::telem::FLOAT32_T}});
    t.on.channels->ingest(bus_frame(
        7,
        10,
        aligned_at(::x::telem::Series(std::vector<float>{1, 2}), 0),
        0,
        stamp_at(100, 0)
    ));
    t.on.channels->ingest(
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
    OnUnderTest on(10, {{10, ::x::telem::FLOAT32_T}});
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
        on.channels->ingest(frame);
        on.channels->join_series();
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
        on.channels->flush_into(out, FLUSH_NOW);
    }
}

/// @brief gives node the series of frame in one cycle, and returns the samples that it
/// emits. The cycle after it must emit nothing.
template<typename T>
std::vector<T> gathered(const OnUnderTest &on, const ::x::telem::Frame &frame) {
    on.channels->ingest(frame);
    on.channels->join_series();
    std::vector<T> out;
    bool changed = false;
    const auto [data, time] = on.next(changed);
    EXPECT_EQ(data, time);
    if (changed)
        out = ASSERT_NIL_P(on.s->node("source")).output(0)->template values<T>();
    on.next(changed);
    EXPECT_FALSE(changed);
    ::x::telem::Frame flushed;
    on.channels->flush_into(flushed, FLUSH_NOW);
    return out;
}

/// @brief it should give the samples that go on in the first stretch of a frame that
/// ended in another one.
TEST(JoinSeriesTest, GivesTheNextSamplesOfTheFirstStretch) {
    const OnUnderTest values(10, {{10, ::x::telem::FLOAT32_T}});
    const auto part = [](::x::telem::Frame &frame,
                         const std::vector<float> &data,
                         const std::vector<int64_t> &stamps,
                         const ::x::telem::Alignment at) {
        emplace_part(frame, 10, ::x::telem::Series(data), stamps, 12, at.uint64());
    };
    ::x::telem::Frame first(4);
    part(first, {1}, {1}, ::x::telem::Alignment(1, 5));
    part(first, {2, 3, 4}, {2, 3, 4}, ::x::telem::Alignment(2, 0));
    EXPECT_EQ(gathered<float>(values, first), (std::vector<float>{1, 2, 3, 4}));
    ::x::telem::Frame second(2);
    part(second, {5}, {5}, ::x::telem::Alignment(1, 6));
    EXPECT_EQ(gathered<float>(values, second), (std::vector<float>{5}));
}

/// @brief it should give each sample its own time when one time holds those of several
/// series, and convert series of another data type.
TEST(JoinSeriesTest, GivesEachSampleItsOwnTime) {
    const OnUnderTest on(10, {{10, ::x::telem::FLOAT32_T}});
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

/// @brief it should give one series with no clock each cycle.
TEST(JoinSeriesTest, LeavesSeriesWithNoClockApart) {
    const OnUnderTest on(10, {{10, ::x::telem::FLOAT32_T}});
    ::x::telem::Frame frame(2);
    emplace_part(frame, 10, ::x::telem::Series(1.0f), {}, 0, 0);
    emplace_part(frame, 10, ::x::telem::Series(2.0f), {}, 0, 2);
    on.channels->ingest(frame);
    on.channels->join_series();
    bool changed = false;
    EXPECT_EQ(on.next(changed), (std::pair<size_t, size_t>{1, 1}));
    EXPECT_EQ(on.next(changed), (std::pair<size_t, size_t>{1, 1}));
}

const std::string_view CHAN_SERIES_WAT = R"wat(
(module
  (import "channels" "read_series_f64" (func $read (param i32) (result i32)))
  (import "channels" "write_series_f64" (func $write (param i32 i32)))

  (func (export "copy") (param i32 i32)
    (call $write (local.get 1) (call $read (local.get 0))))
  (func (export "write") (param i32 i32)
    (call $write (local.get 0) (local.get 1)))
)
)wat";

/// @brief runs CHAN_SERIES_WAT over channels 1 and 2 of 64-bit floats.
struct ChanSeriesFixture : WasmFixture {
    ChanSeriesFixture():
        WasmFixture(
            std::string(CHAN_SERIES_WAT),
            {{1, ::x::telem::FLOAT64_T, false, "in"}, {2, ::x::telem::FLOAT64_T}}
        ) {
        this->state->set_node("node");
    }

    wasmtime::TrapResult<std::vector<wasmtime::Val>>
    run(const std::string &name, const std::int32_t a, const std::int32_t b) {
        this->state->start_run();
        return this->get(name).call(this->store, {wasmtime::Val(a), wasmtime::Val(b)});
    }

    /// @brief returns what the program wrote to channel 2 in this cycle.
    [[nodiscard]] std::vector<double> written() const {
        ::x::telem::Frame out;
        this->state->flush_into(out, FLUSH_NOW);
        for (size_t i = 0; i < out.size(); i++)
            if (out.channels->at(i) == 2) return out.series->at(i).values<double>();
        return {};
    }
};

/// @brief it should write the samples that a read gave.
TEST(ChanSeriesModuleTest, CopiesTheNewSamples) {
    ChanSeriesFixture f;
    f.state->ingest(::x::telem::Frame(1, ::x::telem::Series(std::vector{1.0, 2.0})));
    f.state->ingest(::x::telem::Frame(1, ::x::telem::Series(3.0)));
    ASSERT_TRUE(f.run("copy", 1, 2));
    EXPECT_EQ(f.written(), (std::vector{1.0, 2.0, 3.0}));
    ASSERT_TRUE(f.run("copy", 1, 2));
    EXPECT_TRUE(f.written().empty());
}

/// @brief it should name the channel of a read that does not convert.
TEST(ChanSeriesModuleTest, TrapsAReadThatDoesNotConvert) {
    ChanSeriesFixture f;
    f.state->ingest(::x::telem::Frame(1, ::x::telem::Series(std::string("a"))));
    const auto result = f.run("copy", 1, 2);
    ASSERT_FALSE(result);
    EXPECT_NE(result.err().message().find("channel in (1)"), std::string::npos);
}

/// @brief it should keep the samples of a write when the program changes the series
/// after it.
TEST(ChanSeriesModuleTest, CopiesTheSeriesOfAWrite) {
    ChanSeriesFixture f;
    const auto handle = f.series_state->store(
        ::x::telem::Series(std::vector{1.0, 2.0})
    );
    ASSERT_TRUE(f.run("write", 2, static_cast<std::int32_t>(handle)));
    f.series_state->get(handle)->set(0, 9.0);
    ASSERT_TRUE(f.run("write", 2, static_cast<std::int32_t>(handle)));
    EXPECT_EQ(f.written(), (std::vector{1.0, 2.0, 9.0, 2.0}));
}

/// @brief it should write nothing for an empty series and for an unknown handle.
TEST(ChanSeriesModuleTest, WritesNothingForNoSamples) {
    ChanSeriesFixture f;
    const auto empty = f.series_state->store(
        ::x::telem::Series(::x::telem::FLOAT64_T, 0)
    );
    ASSERT_TRUE(f.run("write", 2, static_cast<std::int32_t>(empty)));
    ASSERT_TRUE(f.run("write", 2, 12345));
    EXPECT_TRUE(f.written().empty());
}

}
