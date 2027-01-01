// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "driver/common/units.h"

namespace driver::common {
namespace {
using synnax::channel::Unit;
using synnax::framer::Units;

synnax::channel::Channel channel_in(
    const synnax::channel::Key key,
    const synnax::channel::UnitKey unit_key,
    const std::string &unit
) {
    synnax::channel::Channel ch;
    ch.key = key;
    ch.unit_key = unit_key;
    ch.unit = unit;
    return ch;
}
}

/// @brief it should return the unit of each channel, also of one that has none.
TEST(UnitsOf, ReturnsTheUnitOfEachChannel) {
    EXPECT_EQ(
        units_of({channel_in(1, 2, "psi"), channel_in(3, 0, "")}),
        (Units{{1, Unit{.key = 2, .text = "psi"}}, {3, Unit{}}})
    );
}

/// @brief it should name the unit of each channel of the writer.
TEST(NameUnits, NamesTheUnitOfEachChannel) {
    synnax::framer::WriterConfig cfg{.channels = {1, 2}};
    name_units(cfg, {channel_in(1, 0, "psi"), channel_in(2, 3, "bar")});
    EXPECT_EQ(
        cfg.units,
        (Units{
            {1, Unit{.key = 0, .text = "psi"}},
            {2, Unit{.key = 3, .text = "bar"}},
        })
    );
}

/// @brief it should name the first unit of a channel that has had several, which is the
/// one with the lowest key that has text.
TEST(NameUnits, NamesTheFirstUnitOfAChannel) {
    auto ch = channel_in(1, 3, "kPa");
    ch.units = {{0, ""}, {3, "kPa"}, {1, "psi"}, {2, "bar"}};
    synnax::framer::WriterConfig cfg{.channels = {1}};
    name_units(cfg, {ch});
    EXPECT_EQ(
        cfg.units,
        (Units{
            {1, Unit{.key = 3, .text = "kPa", .first_key = 1, .first_text = "psi"}},
        })
    );
}

/// @brief it should not name a unit for a channel that has none.
TEST(NameUnits, SkipsAChannelWithNoUnit) {
    synnax::framer::WriterConfig cfg{.channels = {1, 2}};
    name_units(cfg, {channel_in(1, 0, ""), channel_in(2, 4, "")});
    EXPECT_TRUE(cfg.units.empty());
}

/// @brief it should keep a unit that the config already names.
TEST(NameUnits, KeepsANamedUnit) {
    const Units named{{1, Unit{.key = 1, .text = "bar"}}};
    synnax::framer::WriterConfig cfg{.channels = {1}, .units = named};
    name_units(cfg, {channel_in(1, 2, "psi")});
    EXPECT_EQ(cfg.units, named);
}

/// @brief it should not name a channel that the writer does not open.
TEST(NameUnits, SkipsAChannelNotInTheConfig) {
    synnax::framer::WriterConfig cfg{.channels = {1}};
    name_units(cfg, {channel_in(1, 0, "psi"), channel_in(3, 0, "bar")});
    EXPECT_EQ(cfg.units, (Units{{1, Unit{.key = 0, .text = "psi"}}}));
}

/// @brief it should name the unit that the task states for each channel, by its key
/// when it has one, and keep the unit of the others.
TEST(StateUnits, NamesTheUnitsOfTheTask) {
    const synnax::task::Task task{
        .channel_slots = std::vector<synnax::task::ChannelSlot>{
            {.channel = 1, .unit = "bar", .unit_key = 7},
            {.channel = 2, .unit = "kPa"},
            {.channel = 3},
            {.channel = 4, .unit = "psi", .unit_key = 0},
            {.channel = 9, .unit = "V"},
            {.unit = "V"},
        },
    };
    Units units{
        {1, {.key = 4, .text = "psi", .first_key = 4, .first_text = "psi"}},
        {3, {.key = 5, .text = "V"}},
    };
    state_units(units, {1, 2, 3, 4}, task);
    EXPECT_EQ(
        units,
        (Units{
            {1, {.key = 7, .text = "bar", .first_key = 4, .first_text = "psi"}},
            {2, {.key = x::unit::NAMED_KEY, .text = "kPa"}},
            {3, {.key = 5, .text = "V"}},
            {4, {.key = 0, .text = "psi"}},
        })
    );
}

/// @brief it should keep every unit when the Core sent no slots with the task.
TEST(StateUnits, KeepsTheUnitsOfATaskWithNoSlots) {
    Units units{{1, {.key = 4, .text = "psi"}}};
    state_units(units, {1}, synnax::task::Task{});
    EXPECT_EQ(units, (Units{{1, {.key = 4, .text = "psi"}}}));
}

/// @brief it should tell samples in the unit from samples in another one.
TEST(IsIn, TellsTheUnitOfASample) {
    const Unit psi{.key = 4, .text = "psi"};
    EXPECT_TRUE(is_in(psi, 4));
    EXPECT_FALSE(is_in(psi, 5));
    EXPECT_FALSE(is_in(psi, x::unit::NAMED_KEY));
    // A unit that the channel never had.
    const Unit bar{.key = x::unit::NAMED_KEY, .text = "bar"};
    EXPECT_TRUE(is_in(bar, x::unit::NAMED_KEY));
    EXPECT_FALSE(is_in(bar, 5));
    // A writer that names no unit, and a reader that has none.
    for (const auto &unit: {psi, bar, Unit{}}) {
        EXPECT_TRUE(is_in(unit, 0));
        EXPECT_TRUE(is_in(unit, x::unit::UNKNOWN_KEY));
    }
    EXPECT_TRUE(is_in(Unit{}, 5));
    // A channel created in V, so its samples with key 0 are in V.
    EXPECT_FALSE(is_in({.key = 4, .text = "psi", .first_text = "V"}, 0));
    EXPECT_TRUE(is_in({.key = x::unit::NAMED_KEY, .text = "V", .first_text = "V"}, 0));
}
}
