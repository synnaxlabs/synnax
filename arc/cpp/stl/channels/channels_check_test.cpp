// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <memory>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/testutil/testutil.h"

#include "arc/cpp/runtime/state/state.h"
#include "arc/cpp/runtime/testutil/stamps.h"
#include "arc/cpp/stl/channels/channels.h"

namespace arc::stl::channels {
namespace {
/// @brief an on node over float32 channel 10, whose clock is 11.
class OnMarkCheck : public ::testing::Test {
protected:
    ir::IR ir;
    std::shared_ptr<State> channels = std::make_shared<State>(
        std::vector<Digest>{{10, ::x::telem::FLOAT32_T}},
        std::vector<Group>{}
    );
    std::shared_ptr<runtime::state::State> s;
    std::unique_ptr<runtime::node::Node> node;

    void SetUp() override {
        types::Param output;
        output.name = ir::default_output_param;
        output.type.kind = types::Kind::F32;
        types::Param channel;
        channel.name = "channel";
        channel.type.kind = types::Kind::U32;
        channel.value = std::uint32_t{10};
        ir::Node n;
        n.key = "source";
        n.type = "on";
        n.outputs.push_back(output);
        n.inputs.push_back(channel);
        this->ir.nodes.push_back(n);
        this->s = ASSERT_NIL_P(runtime::state::State::open(this->ir));
        Module module(this->channels, nullptr, nullptr);
        this->node = ASSERT_NIL_P(module.create(
            runtime::node::Config(
                this->ir,
                this->ir.nodes[0],
                ASSERT_NIL_P(this->s->node("source"))
            )
        ));
    }

    [[nodiscard]] static runtime::node::Context context(bool *changed) {
        return runtime::node::Context{
            .cycle = {.elapsed = ::x::telem::SECOND},
            .mark_changed = [changed](size_t) { *changed = true; },
            .report_error = [](const x::errors::Error &) {},
            .reserve_stamps = runtime::testutil::reserve_stamps(),
        };
    }

    /// @brief buffers values on channel 10 and stamps on clock 11, both at the
    /// alignment of sample in stretch.
    void write(
        const std::uint32_t stretch,
        const std::uint32_t sample,
        const std::vector<float> &values,
        const std::vector<std::int64_t> &stamps
    ) const {
        ::x::telem::Series data(values);
        data.alignment = ::x::telem::Alignment(stretch, sample);
        data.clock = 11;
        ::x::telem::Series time(stamps);
        time.alignment = data.alignment;
        time.clock = 11;
        ::x::telem::Frame frame(1);
        frame.emplace(10, std::move(data));
        frame.emplace_time(::x::telem::NO_GROUP, std::move(time));
        this->channels->ingest(frame);
    }

    /// @brief drops every read series but the latest on each channel, as a flush does.
    void clear_reads() const {
        ::x::telem::Frame out;
        this->channels->flush_into(
            out,
            ::x::telem::Timestamp(1000LL * 1000 * 1000 * 1000)
        );
    }

    /// @brief resets the node as a stage entry at now does.
    void reset(const std::int64_t now) const {
        bool changed = false;
        auto ctx = context(&changed);
        ctx.cycle.now = ::x::telem::Timestamp(now);
        this->node->reset(ctx);
    }

    /// @brief runs one next and returns whether the node fired.
    [[nodiscard]] bool fires() const {
        bool changed = false;
        auto ctx = context(&changed);
        EXPECT_NIL(this->node->next(ctx));
        return changed;
    }

    /// @brief expects one next to fire with value as its first sample.
    void expect_fire(const float value) const {
        ASSERT_TRUE(this->fires()) << value << " must fire";
        const auto out = ASSERT_NIL_P(this->s->node("source"));
        EXPECT_FLOAT_EQ(out.output(0)->at<float>(0), value);
    }
};
}

/// @brief it should move the mark to the end of a dropped series that overlaps it.
TEST_F(OnMarkCheck, MovesTheMarkToTheEndOfADroppedSeriesThatOverlapsIt) {
    this->write(5, 0, {1, 2}, {100, 200});
    this->expect_fire(1);
    this->clear_reads();
    this->write(5, 1, {2, 3, 4}, {200, 300, 400});
    EXPECT_FALSE(this->fires()) << "the series starts below the mark";
    this->clear_reads();
    this->write(5, 3, {4, 5}, {400, 500});
    EXPECT_FALSE(this->fires()) << "the dropped series moved the mark";
    this->clear_reads();
    this->write(5, 5, {6}, {600});
    this->expect_fire(6);
}

/// @brief it should move the mark past a series that the entry stamp drops.
TEST_F(OnMarkCheck, MovesTheMarkPastASeriesThatTheEntryStampDrops) {
    this->reset(1000);
    this->write(5, 0, {1, 2}, {500, 600});
    EXPECT_FALSE(this->fires()) << "every sample is before the entry";
    this->clear_reads();
    this->write(5, 1, {2}, {1100});
    EXPECT_FALSE(this->fires()) << "the dropped series moved the mark";
    this->clear_reads();
    this->write(5, 2, {3}, {1200});
    this->expect_fire(3);
}
}
