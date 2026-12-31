// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstddef>
#include <cstdint>
#include <set>
#include <string>
#include <variant>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/enumeration/types.gen.h"
#include "client/cpp/icd/json.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/icd/retrieve.h"

namespace driver::icd {
namespace {
/// @brief creates an ICD with no messages.
synnax::icd::ICD create_icd(const synnax::Synnax &client) {
    synnax::icd::ICD ic;
    ic.key = x::uuid::create();
    ic.name = "Plant " + ic.key.to_string();
    EXPECT_NIL(client.icds.create(ic));
    return ic;
}

/// @brief the key of the built-in Valve enumeration, which every Core has.
constexpr const char *VALVE_KEY = "0fdb5bf9-8929-4839-84f4-5bc0cda63344";

/// @brief creates an ICD with one JSON message that has a field for each key of
/// enumerations, which links it, and a field with no states.
synnax::icd::ICD create_linked_icd(
    const synnax::Synnax &client,
    const std::vector<synnax::enumeration::Key> &enumerations
) {
    synnax::icd::JSONPayload payload;
    for (std::size_t i = 0; i <= enumerations.size(); i++) {
        synnax::icd::IntegerJSONField f;
        f.key = x::uuid::create();
        f.name = "v" + std::to_string(i);
        f.pointer = "/" + f.name;
        f.scale = 1;
        if (i < enumerations.size())
            f.states = synnax::icd::States{.enumeration = enumerations[i]};
        payload.fields.emplace_back(f);
    }
    synnax::icd::ICD ic;
    ic.key = x::uuid::create();
    ic.name = "Plant " + ic.key.to_string();
    synnax::icd::Message m;
    m.key = x::uuid::create();
    m.name = "reading";
    m.payload = payload;
    ic.messages.push_back(m);
    EXPECT_NIL(client.icds.create(ic));
    return ic;
}

/// @brief creates a virtual float64 channel.
synnax::channel::Channel create_channel(const synnax::Synnax &client) {
    synnax::channel::Channel ch{
        .name = make_unique_channel_name("cmd"),
        .data_type = x::telem::FLOAT64_T,
        .is_virtual = true,
    };
    EXPECT_NIL(client.channels.create(ch));
    return ch;
}
}

/// @brief it should give the channel, the scale, and the raw readings of each binding,
/// in binding order, and skip a binding to a channel that it does not hold.
TEST(Resources, InputsOfBindings) {
    const Resources resources{
        .channels = {{1, {.key = 1, .name = "a"}}, {2, {.key = 2, .name = "b"}}}
    };
    const auto scale = x::uuid::create();
    const std::vector<synnax::bus::ReadEntry> entries{
        {.messages = {{.bindings = {{.channel = 2, .scale = scale}, {.channel = 3}}}}},
        {.messages = {{.bindings = {{.channel = 1, .raw = {{4}}}}}}},
    };
    const auto inputs = resources.inputs_of(entries);
    ASSERT_EQ(inputs.size(), 2);
    EXPECT_EQ(inputs[0].ch.name, "b");
    EXPECT_EQ(inputs[0].scale, scale);
    EXPECT_FALSE(inputs[0].raw.has_value());
    EXPECT_EQ(inputs[1].ch.name, "a");
    EXPECT_FALSE(inputs[1].scale.has_value());
    EXPECT_EQ(inputs[1].raw.value().channel, 4);
}

/// @returns the settings of an input that reads the first field of the first message of
/// ic.
x::json::json settings_of(const synnax::icd::ICD &ic) {
    const Resources resources{.icds = {ic}, .channels = {{1, {.key = 1}}}};
    const auto &m = ic.messages[0];
    const auto field = synnax::icd::to_json(m.payload).at("fields").at(0).at("key");
    const std::vector<synnax::bus::ReadEntry> entries{{
        .icd = ic.key,
        .messages = {{
            .message = m.key,
            .bindings = {
                {.field = x::json::Parser(field).field<synnax::icd::FieldKey>(),
                 .channel = 1}
            },
        }},
    }};
    return resources.inputs_of(entries)[0].settings;
}

/// @brief it should give an input other settings when its field or the way its message
/// is found changes, and the same settings when a label or another field changes.
TEST(Resources, SettingsOfAnInput) {
    synnax::icd::FloatJSONField field;
    field.key = x::uuid::create();
    field.name = "pressure";
    field.pointer = "/pressure";
    synnax::icd::FloatJSONField other;
    other.key = x::uuid::create();
    other.pointer = "/other";
    synnax::icd::Message m;
    m.key = x::uuid::create();
    m.payload = synnax::icd::JSONPayload{.fields = {field, other}};
    synnax::icd::ICD ic;
    ic.key = x::uuid::create();
    ic.messages = {m};
    const auto settings = settings_of(ic);
    ASSERT_TRUE(settings.is_object());

    const auto with = [&](const synnax::icd::JSONPayload &payload) {
        auto out = ic;
        out.messages[0].payload = payload;
        return settings_of(out);
    };
    auto renamed = field;
    renamed.name = "p1";
    EXPECT_EQ(with({.fields = {renamed, other}}), settings);
    auto other_moved = other;
    other_moved.pointer = "/elsewhere";
    EXPECT_EQ(with({.fields = {field, other_moved}}), settings);
    auto moved = field;
    moved.pointer = "/p1";
    EXPECT_NE(with({.fields = {moved, other}}), settings);
    auto scaled = field;
    scaled.scale = 2;
    EXPECT_NE(with({.fields = {scaled, other}}), settings);
    synnax::icd::PresentJSONMatch match;
    match.pointer = "/type";
    EXPECT_NE(
        with({
            .match = match,
            .fields = {field, other},
        }),
        settings
    );
}

/// @brief it should give an input other settings when a field that picks its frames
/// moves: the identifier of the message, or a multiplexor above the field.
TEST(Resources, SettingsOfAnInputWhoseFramesAFieldPicks) {
    const auto field = [](const std::uint16_t start_bit) {
        synnax::icd::UnsignedBinaryField f;
        f.key = x::uuid::create();
        f.start_bit = start_bit;
        return f;
    };
    auto value = field(0);
    const auto id = field(8);
    const auto outer = field(16);
    auto inner = field(24);
    const auto other = field(32);
    value.multiplexor = inner.key;
    inner.multiplexor = outer.key;
    const std::vector<synnax::icd::BinaryField> fields{value, id, outer, inner, other};
    const auto with = [&](const std::vector<synnax::icd::BinaryField> &all) {
        synnax::icd::Message m;
        m.payload = synnax::icd::BinaryPayload{
            .identifier = synnax::icd::FieldIdentifier{.field = id.key},
            .fields = all,
        };
        synnax::icd::ICD ic;
        ic.messages = {m};
        return settings_of(ic);
    };
    const auto settings = with(fields);
    for (std::size_t i = 1; i < fields.size(); i++) {
        auto moved = fields;
        std::visit([](auto &f) { f.bit_length = 4; }, moved[i]);
        const bool same = with(moved) == settings;
        EXPECT_EQ(same, i == 4) << "field " << i;
    }
}

/// @brief it should give an input other settings when the framing of its ICD changes.
TEST(Resources, SettingsOfAnInputHoldTheFraming) {
    synnax::icd::DelimitedTextField field;
    field.key = x::uuid::create();
    synnax::icd::Message m;
    m.payload = synnax::icd::TextPayload{.fields = {field}};
    synnax::icd::ICD ic;
    ic.messages = {m};
    ic.framing = synnax::icd::DelimitedFraming{.delimiter = "\n"};
    const auto settings = settings_of(ic);
    ic.framing = synnax::icd::DelimitedFraming{.delimiter = ";"};
    EXPECT_NE(settings_of(ic), settings);
}

/// @brief it should retrieve the ICDs and channels with the given keys.
TEST(Retrieve, RetrieveICDsAndChannels) {
    const auto client = new_test_client();
    const auto ic = create_icd(client);
    const auto ch = create_channel(client);
    const auto r = ASSERT_NIL_P(retrieve(client, {ic.key}, {ch.key}));
    ASSERT_EQ(r.icds.size(), 1);
    EXPECT_EQ(r.icds[0].key, ic.key);
    ASSERT_EQ(r.channels.size(), 1);
    EXPECT_EQ(r.channels.at(ch.key).name, ch.name);
}

/// @brief it should skip a key with no ICD or channel.
TEST(Retrieve, SkipMissingKeys) {
    const auto client = new_test_client();
    const auto ic = create_icd(client);
    const auto ch = create_channel(client);
    const auto r = ASSERT_NIL_P(
        retrieve(client, {ic.key, x::uuid::create()}, {ch.key, ch.key + 1000000})
    );
    ASSERT_EQ(r.icds.size(), 1);
    EXPECT_EQ(r.icds[0].key, ic.key);
    ASSERT_EQ(r.channels.size(), 1);
    EXPECT_TRUE(r.channels.contains(ch.key));
}

/// @brief it should retrieve nothing for no keys.
TEST(Retrieve, RetrieveNothingForNoKeys) {
    const auto client = new_test_client();
    create_icd(client);
    create_channel(client);
    const auto r = ASSERT_NIL_P(retrieve(client, {}, {}));
    EXPECT_TRUE(r.icds.empty());
    EXPECT_TRUE(r.channels.empty());
}

/// @brief it should retrieve the enumerations that the fields of the ICDs link.
TEST(Retrieve, RetrieveLinkedEnumerations) {
    const auto client = new_test_client();
    const auto valve = ASSERT_NIL_P(x::uuid::UUID::parse(VALVE_KEY));
    const auto ic = create_linked_icd(client, {valve});
    const auto r = ASSERT_NIL_P(retrieve(client, {ic.key}, {}));
    ASSERT_EQ(r.enumerations.size(), 1);
    EXPECT_EQ(r.enumerations.at(valve).name, "Valve");
}

/// @brief it should retrieve no enumerations when no field links one.
TEST(Retrieve, RetrieveNoEnumerationsWithoutLinks) {
    const auto client = new_test_client();
    const auto ic = create_linked_icd(client, {});
    const auto r = ASSERT_NIL_P(retrieve(client, {ic.key}, {}));
    EXPECT_TRUE(r.enumerations.empty());
}

/// @brief it should return the channel of each key in key order, and a channel with
/// only its key for a key that the resources do not hold.
TEST(Retrieve, ChannelsOfKeys) {
    Resources r;
    r.channels[2] = synnax::channel::Channel{.key = 2, .name = "valve"};
    const auto channels = r.channels_of({3, 2});
    ASSERT_EQ(channels.size(), 2);
    EXPECT_EQ(channels[0].key, 2);
    EXPECT_EQ(channels[0].name, "valve");
    EXPECT_EQ(channels[1].key, 3);
    EXPECT_EQ(channels[1].name, "");
}
}
