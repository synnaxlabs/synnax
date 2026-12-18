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
#include <set>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/channel/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/bus/sender.h"
#include "driver/bus/tasks.h"
#include "driver/bus/testutil/testutil.h"
#include "driver/transport/connection.h"
#include "driver/transport/errors.h"

namespace driver::bus {
namespace {
/// @returns a channel of floats with key 2, named valve_cmd.
synnax::channel::Channel valve() {
    auto ch = testutil::channel(2, x::telem::FLOAT64_T, 0);
    ch.name = "valve_cmd";
    return ch;
}

/// @returns a sink that sends valve() every second, as a field with a max of 10, to a
/// device that is off.
Sink create_sink() {
    auto field = testutil::text_field("setpoint");
    field.max = 10;
    const auto ic = testutil::text_icd(field);
    auto target = testutil::write_target(ic, field, 2);
    target.period = x::telem::SECOND;
    auto sender = ASSERT_NIL_P(
        Sender::create({target}, {ic}, {{2, valve()}}, {}, false)
    );
    const auto conn = std::make_shared<transport::Connection>(
        transport::Connection::Config{
            .open = []
            -> std::pair<std::unique_ptr<transport::Transport>, x::errors::Error> {
                return {nullptr, transport::UNREACHABLE_ERROR};
            },
        }
    );
    return {
        [conn] { return std::pair{conn, x::errors::NIL}; },
        std::move(sender),
        {valve()},
    };
}
}

/// @brief it should give the name of each command channel, and nothing for another
/// channel.
TEST(Sink, NamesItsCommandChannels) {
    const auto sink = create_sink();
    EXPECT_EQ(sink.command_name(2), "valve_cmd");
    EXPECT_EQ(sink.command_name(3), std::nullopt);
    EXPECT_EQ(sink.streamer_config().channels, std::vector<synnax::channel::Key>{2});
}

/// @brief it should name the channel of a command that its field refuses, and no
/// channel of a command that it keeps.
TEST(Sink, RefusesACommandOutOfRange) {
    auto sink = create_sink();
    x::breaker::Breaker cancel;
    ASSERT_NIL(sink.start("", cancel));
    x::telem::Frame good(2, x::telem::Series(5.0));
    ASSERT_NIL(sink.write(good));
    EXPECT_TRUE(sink.take_refused().empty());
    x::telem::Frame bad(2, x::telem::Series(50.0));
    ASSERT_NIL(sink.write(bad));
    EXPECT_EQ(sink.take_warning().message, "Skipped invalid command");
    EXPECT_EQ(sink.take_refused(), std::set<synnax::channel::Key>{2});
    ASSERT_NIL(sink.stop());
}

/// @brief it should name only the channel of a refused command when the same write
/// takes the command of another target.
TEST(Sink, RefusesOnlyTheChannelOfTheRefusedCommand) {
    auto pressure = testutil::channel(3, x::telem::FLOAT64_T, 0);
    pressure.name = "pressure_cmd";
    std::vector<synnax::bus::WriteTarget> targets;
    std::vector<synnax::icd::ICD> icds;
    for (const synnax::channel::Key key: {2, 3}) {
        auto field = testutil::text_field("setpoint");
        field.max = 10;
        const auto ic = testutil::text_icd(field);
        auto target = testutil::write_target(ic, field, key);
        target.period = x::telem::SECOND;
        targets.push_back(target);
        icds.push_back(ic);
    }
    auto sender = ASSERT_NIL_P(
        Sender::create(targets, icds, {{2, valve()}, {3, pressure}}, {}, false)
    );
    const auto conn = std::make_shared<transport::Connection>(
        transport::Connection::Config{
            .open = []
            -> std::pair<std::unique_ptr<transport::Transport>, x::errors::Error> {
                return {nullptr, transport::UNREACHABLE_ERROR};
            },
        }
    );
    Sink sink(
        [conn] { return std::pair{conn, x::errors::NIL}; },
        std::move(sender),
        {valve(), pressure}
    );
    x::breaker::Breaker cancel;
    ASSERT_NIL(sink.start("", cancel));
    x::telem::Frame fr(2);
    fr.emplace(2, x::telem::Series(50.0));
    fr.emplace(3, x::telem::Series(5.0));
    ASSERT_NIL(sink.write(fr));
    EXPECT_EQ(sink.take_refused(), std::set<synnax::channel::Key>{2});
    ASSERT_NIL(sink.stop());
}
}
