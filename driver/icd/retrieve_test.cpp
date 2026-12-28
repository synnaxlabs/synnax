// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <set>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/enumeration/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "client/cpp/testutil/testutil.h"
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
