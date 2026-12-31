// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>
#include <unordered_map>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/arc/types.gen.h"
#include "client/cpp/channel/channel.h"
#include "client/cpp/framer/framer.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"

#include "arc/cpp/stl/channels/state.h"
#include "arc/cpp/types/types.h"
#include "driver/arc/units.h"

namespace driver::arc {
/// @brief it should give each digest the unit that the program names for it, and keep
/// the unit of a channel that it does not name.
TEST(WithUnits, GivesDigestsTheUnitsOfTheProgram) {
    const auto retrieve = with_units(
        [](const std::vector<::arc::types::ChannelKey> &keys)
            -> std::pair<std::vector<::arc::stl::channels::Digest>, x::errors::Error> {
            std::vector<::arc::stl::channels::Digest> found;
            found.reserve(keys.size());
            for (const auto key: keys)
                found.push_back({
                    .key = key,
                    .data_type = x::telem::FLOAT64_T,
                    .unit = 1,
                    .units = {{0, "psi"}, {1, "bar"}},
                });
            return {std::move(found), x::errors::NIL};
        },
        {{.channel = 5, .unit = 0}}
    );
    const auto digests = ASSERT_NIL_P(retrieve({5, 6}));
    ASSERT_EQ(digests.size(), 2U);
    EXPECT_EQ(digests[0].unit, 0);
    EXPECT_EQ(digests[1].unit, 1);
}

/// @brief it should return the error of the retrieve.
TEST(WithUnits, ReturnsTheErrorOfTheRetrieve) {
    const auto retrieve = with_units(
        [](const std::vector<::arc::types::ChannelKey> &)
            -> std::pair<std::vector<::arc::stl::channels::Digest>, x::errors::Error> {
            return {{}, x::errors::NOT_FOUND};
        },
        {{.channel = 5, .unit = 0}}
    );
    ASSERT_OCCURRED_AS_P(retrieve({5}), x::errors::NOT_FOUND);
}

/// @returns a channel that is in bar and was in psi.
synnax::channel::Channel in_bar(const synnax::channel::Key key) {
    synnax::channel::Channel ch;
    ch.key = key;
    ch.unit_key = 1;
    ch.unit = "bar";
    ch.units = std::unordered_map<synnax::channel::UnitKey, std::string>{
        {0, "psi"},
        {1, "bar"},
    };
    return ch;
}

/// @brief it should give a channel the first unit that names it, and keep the unit of a
/// channel with no name.
TEST(UseUnits, GivesChannelsTheirFirstNamedUnit) {
    std::vector channels{in_bar(5), in_bar(6)};
    use_units(channels, {{.channel = 5, .unit = 0}, {.channel = 5, .unit = 1}});
    EXPECT_EQ(channels[0].unit_key, 0);
    EXPECT_EQ(channels[0].unit, "psi");
    EXPECT_EQ(channels[1].unit_key, 1);
    EXPECT_EQ(channels[1].unit, "bar");
}

/// @brief it should clear the text of a unit that has none.
TEST(UseUnits, ClearsTheTextOfAUnitWithNone) {
    std::vector channels{in_bar(5)};
    channels[0].units.value().erase(0);
    use_units(channels, {{.channel = 5, .unit = 0}});
    EXPECT_EQ(channels[0].unit_key, 0);
    EXPECT_EQ(channels[0].unit, "");
}

/// @brief it should name a unit of the program that lost its text, since its samples
/// are not in the unit that the channel has now.
TEST(NameUnits, NamesAUnitOfTheProgramWithNoText) {
    std::vector channels{in_bar(5), in_bar(6)};
    const UnitUses uses{{.channel = 5, .unit = 7}};
    use_units(channels, uses);
    synnax::framer::WriterConfig cfg{.channels = {5, 6}};
    name_units(cfg, channels, uses);
    EXPECT_EQ(cfg.units.at(5).key, 7);
    EXPECT_EQ(cfg.units.at(5).text, "");
    EXPECT_EQ(cfg.units.at(6).key, 1);
}

/// @brief it should name the unit of the oldest samples when only its text is gone, and
/// not when the channel has no unit at all.
TEST(NameUnits, NamesTheUnitOfTheOldestSamplesWithNoText) {
    std::vector channels{in_bar(5), in_bar(6), in_bar(7)};
    channels[0].units = {{0, ""}, {1, "bar"}};
    channels[1].units = {{0, ""}};
    channels[2].units = {{1, "bar"}};
    const UnitUses uses{
        {.channel = 5, .unit = 0},
        {.channel = 6, .unit = 0},
        {.channel = 7, .unit = 0},
    };
    use_units(channels, uses);
    synnax::framer::WriterConfig cfg{.channels = {5, 6, 7}};
    name_units(cfg, channels, uses);
    ASSERT_EQ(cfg.units.size(), 1U);
    EXPECT_EQ(cfg.units.at(5).key, 0);
    EXPECT_EQ(cfg.units.at(5).text, "");
}

/// @brief it should not name the unit of a channel that never had one, so that the Core
/// refuses a first unit while the writer has the channel open.
TEST(NameUnits, SkipsAChannelThatNeverHadAUnit) {
    std::vector channels{in_bar(5)};
    channels[0].units.reset();
    const UnitUses uses{{.channel = 5, .unit = 0}};
    use_units(channels, uses);
    synnax::framer::WriterConfig cfg{.channels = {5}};
    name_units(cfg, channels, uses);
    EXPECT_TRUE(cfg.units.empty());
}

/// @brief it should name the units of the Arc before those of its calculations.
TEST(StreamedUnits, NamesTheUnitsOfTheArcFirst) {
    synnax::arc::Calculation calculation;
    calculation.program_units = {
        {.channel = 5, .unit = 1},
        {.channel = 6, .unit = 1},
    };
    std::vector channels{in_bar(5), in_bar(6)};
    channels[1].unit_key = 0;
    use_units(
        channels,
        streamed_units(channels, {{.channel = 5, .unit = 0}}, {calculation})
    );
    EXPECT_EQ(channels[0].unit_key, 0);
    EXPECT_EQ(channels[1].unit_key, 1);
}

/// @brief it should stream whole numbers in the unit that they have now, and in the
/// unit of the Arc while they have none.
TEST(StreamedUnits, StreamsWholeNumbersInTheUnitOfNow) {
    std::vector channels{in_bar(5), in_bar(6)};
    for (auto &ch: channels)
        ch.data_type = x::telem::INT16_T;
    channels[1].unit_key = 2;
    channels[1].unit.clear();
    const UnitUses arc{{.channel = 5, .unit = 0}, {.channel = 6, .unit = 0}};
    use_units(channels, streamed_units(channels, arc, {}));
    EXPECT_EQ(channels[0].unit_key, 1);
    EXPECT_EQ(channels[1].unit_key, 0);
}
}
