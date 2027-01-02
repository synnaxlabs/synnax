// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <string>
#include <vector>

#include <include/gtest/gtest.h>

#include "client/cpp/channel/json.gen.h"
#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

namespace synnax::channel {
/// @brief it should create a rate based channel and assign it a non-zero key.
TEST(TestChannel, testCreate) {
    const auto client = new_test_client();
    const auto name = make_unique_channel_name("test");
    const auto channel = ASSERT_NIL_P(
        client.channels.create(name, x::telem::FLOAT64_T, true)
    );
    ASSERT_EQ(channel.name, name);
    ASSERT_FALSE(channel.key == 0);
}

/// @brief it should create a stored channel from a name and a data type.
TEST(TestChannel, testCreateStoredByDefault) {
    const auto client = new_test_client();
    const auto created = ASSERT_NIL_P(
        client.channels.create(make_unique_channel_name("stored"), x::telem::FLOAT64_T)
    );
    const auto channel = ASSERT_NIL_P(client.channels.retrieve(created.key));
    ASSERT_FALSE(channel.is_virtual);
}

/// @brief it should create a channel with a unit and get it back as its usual symbol.
TEST(TestChannel, testCreateWithUnit) {
    const auto client = new_test_client();
    auto created = Channel{
        .name = make_unique_channel_name("with_unit"),
        .data_type = x::telem::FLOAT64_T,
        .unit = "degC",
    };
    ASSERT_NIL(client.channels.create(created));
    ASSERT_EQ(created.unit, "°C");
    const auto channel = ASSERT_NIL_P(client.channels.retrieve(created.key));
    ASSERT_EQ(channel.unit, "°C");
}

/// @brief it should read a channel with no unit as empty text.
TEST(TestChannel, testCreateWithNoUnit) {
    const auto client = new_test_client();
    const auto created = ASSERT_NIL_P(
        client.channels.create(make_unique_channel_name("no_unit"), x::telem::FLOAT64_T)
    );
    const auto channel = ASSERT_NIL_P(client.channels.retrieve(created.key));
    ASSERT_EQ(channel.unit, "");
}

template<typename C, typename T>
concept CreatesWith = requires(const C &client, const T third) {
    client.create(std::string{}, x::telem::FLOAT64_T, third);
};

/// @brief it should refuse a key after the data type, which would convert to a true
/// is_virtual.
static_assert(CreatesWith<Client, bool>);
static_assert(!CreatesWith<Client, Key>);

/// @brief it should create a virtual channel and assign it a non-zero key.
TEST(TestChannel, testCreateVirtual) {
    const auto name = make_unique_channel_name("virtual");
    auto ch = Channel{
        .name = name,
        .data_type = x::telem::FLOAT64_T,
        .is_virtual = true
    };
    const auto client = new_test_client();
    ASSERT_NIL(client.channels.create(ch));
    ASSERT_EQ(ch.name, name);
    ASSERT_TRUE(ch.is_virtual);
    ASSERT_FALSE(ch.key == 0);
}

/// @brief it should create many channels and assign them all non-zero keys.
TEST(TestChannel, testCreateMany) {
    const auto client = new_test_client();
    std::vector<Channel> channels;
    channels.push_back(
        Channel{
            .name = make_unique_channel_name("test1"),
            .data_type = x::telem::FLOAT64_T,
            .is_virtual = true,
        }
    );
    channels.push_back(
        Channel{
            .name = make_unique_channel_name("test2"),
            .data_type = x::telem::FLOAT64_T,
            .is_virtual = true,
        }
    );
    channels.push_back(
        Channel{
            .name = make_unique_channel_name("test3"),
            .data_type = x::telem::FLOAT64_T,
            .is_virtual = true,
        }
    );
    ASSERT_NIL(client.channels.create(channels));
    ASSERT_EQ(channels.size(), 3);
    for (const auto &ch: channels)
        ASSERT_FALSE(ch.key == 0);
}

/// @brief it should retrieve a channel by key.
TEST(TestChannel, testRetrieve) {
    auto client = new_test_client();
    auto channel = create_virtual_channel(client, x::telem::FLOAT64_T, "retrieve");
    auto retrieved = ASSERT_NIL_P(client.channels.retrieve(channel.key));
    ASSERT_EQ(channel.name, retrieved.name);
    ASSERT_EQ(channel.key, retrieved.key);
    ASSERT_EQ(channel.data_type, retrieved.data_type);
    ASSERT_EQ(channel.is_virtual, retrieved.is_virtual);
    ASSERT_EQ(channel.leaseholder, retrieved.leaseholder);
}

/// @brief it should return a query error when the channel cannot be found.
TEST(TestChannel, testRetrieveNotFound) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(client.channels.retrieve(22), x::errors::QUERY);
}

/// @brief it should correctly retrieve a channel by name.
TEST(TestChannel, testRetrieveByName) {
    auto client = new_test_client();
    const auto name = make_unique_channel_name("retrieve_by_name_test");
    auto channel = ASSERT_NIL_P(
        client.channels.create(name, x::telem::FLOAT64_T, true)
    );
    auto retrieved = ASSERT_NIL_P(client.channels.retrieve(name));
    ASSERT_EQ(channel.name, retrieved.name);
    ASSERT_EQ(channel.key, retrieved.key);
    ASSERT_EQ(channel.data_type, retrieved.data_type);
    ASSERT_EQ(channel.is_virtual, retrieved.is_virtual);
    ASSERT_EQ(channel.leaseholder, retrieved.leaseholder);
}

/// @brief it should return the Core's error when no channel is at a path.
TEST(TestChannel, testRetrieveByNameNotFound) {
    const auto client = new_test_client();
    const auto name = make_unique_channel_name("not_found");
    const auto [_, err] = client.channels.retrieve(name);
    ASSERT_MATCHES(err, x::errors::NOT_FOUND);
    ASSERT_EQ(err.data(), "channel " + name + " does not exist");
}

/// @brief it should read a string that holds only digits as a path, not as a key.
TEST(TestChannel, testRetrieveDigitsAsPath) {
    const auto client = new_test_client();
    const auto ch = create_virtual_channel(client);
    const auto digits = std::to_string(ch.key);
    const auto [_, err] = client.channels.retrieve(digits);
    ASSERT_MATCHES(err, x::errors::NOT_FOUND);
    ASSERT_EQ(err.data(), "channel " + digits + " does not exist");
    const auto got = ASSERT_NIL_P(client.channels.retrieve(ch.key));
    ASSERT_EQ(got.key, ch.key);
}

/// @brief it should read a name pattern as an exact name and find no channel.
TEST(TestChannel, testRetrieveByNamePattern) {
    const auto client = new_test_client();
    const auto prefix = make_unique_channel_name("retrieve_by_name_pattern");
    ASSERT_NIL_P(client.channels.create(prefix + "_a", x::telem::FLOAT64_T, true));
    ASSERT_NIL_P(client.channels.create(prefix + "_b", x::telem::FLOAT64_T, true));
    ASSERT_OCCURRED_AS_P(
        client.channels.retrieve(prefix + "_[ab]"),
        x::errors::NOT_FOUND
    );
}

/// @brief it should retrieve many channels by their key.
TEST(TestChannel, testRetrieveMany) {
    auto client = new_test_client();
    std::vector<Channel> channels;
    channels.push_back(
        Channel{
            .name = make_unique_channel_name("retrieve_many_1"),
            .data_type = x::telem::FLOAT64_T,
            .is_virtual = true,
        }
    );
    channels.push_back(
        Channel{
            .name = make_unique_channel_name("retrieve_many_2"),
            .data_type = x::telem::FLOAT64_T,
            .is_virtual = true,
        }
    );
    channels.push_back(
        Channel{
            .name = make_unique_channel_name("retrieve_many_3"),
            .data_type = x::telem::FLOAT64_T,
            .is_virtual = true,
        }
    );
    ASSERT_NIL(client.channels.create(channels));
    auto retrieved = ASSERT_NIL_P(
        client.channels.retrieve(keys_from_channels(channels))
    );
    ASSERT_EQ(channels.size(), retrieved.size());
    for (auto &channel: channels) {
        auto found = false;
        for (auto &r: retrieved) {
            if (r.key == channel.key) {
                found = true;
                ASSERT_EQ(channel.name, r.name);
                ASSERT_EQ(channel.key, r.key);
                ASSERT_EQ(channel.data_type, r.data_type);
                ASSERT_EQ(channel.is_virtual, r.is_virtual);
                ASSERT_EQ(channel.leaseholder, r.leaseholder);
            }
        }
        ASSERT_TRUE(found);
    }
}

/// @brief it should return a not found error that names every missing key.
TEST(TestChannel, testRetrieveManyNotFound) {
    const auto client = new_test_client();
    const auto ch = create_virtual_channel(client);
    const auto [channels, err] = client.channels.retrieve(
        std::vector<Key>{1, ch.key, 3}
    );
    ASSERT_MATCHES(err, x::errors::NOT_FOUND);
    ASSERT_EQ(err.data(), "channels matching keys 1, 3 not found.");
    ASSERT_TRUE(channels.empty());
}

/// @brief it should return the channels in the order of the requested keys.
TEST(TestChannel, testRetrieveManyOrder) {
    const auto client = new_test_client();
    const auto a = create_virtual_channel(client);
    const auto b = create_virtual_channel(client);
    const auto c = create_virtual_channel(client);
    const auto channels = ASSERT_NIL_P(
        client.channels.retrieve(std::vector<Key>{c.key, a.key, b.key})
    );
    ASSERT_EQ(keys_from_channels(channels), std::vector<Key>({c.key, a.key, b.key}));
}

/// @brief it should return one channel for each requested key, a repeat included.
TEST(TestChannel, testRetrieveManyRepeatedKey) {
    const auto client = new_test_client();
    const auto a = create_virtual_channel(client);
    const auto b = create_virtual_channel(client);
    const auto channels = ASSERT_NIL_P(
        client.channels.retrieve(std::vector<Key>{a.key, b.key, a.key})
    );
    ASSERT_EQ(keys_from_channels(channels), std::vector<Key>({a.key, b.key, a.key}));
}

/// @brief it should never read a name as a pattern.
TEST(TestChannel, testRetrieveManyByNameNotPattern) {
    const auto client = new_test_client();
    const auto prefix = make_unique_channel_name("pattern");
    const auto a = ASSERT_NIL_P(
        client.channels.create(prefix + "_a", x::telem::FLOAT32_T, true)
    );
    ASSERT_NIL_P(client.channels.create(prefix + "_b", x::telem::FLOAT32_T, true));
    const auto channels = ASSERT_NIL_P(
        client.channels.retrieve(std::vector<std::string>{a.name, prefix + "_[ab]"})
    );
    ASSERT_EQ(keys_from_channels(channels), std::vector<Key>({a.key}));
}

/// @brief it should match a valid channel name exactly.
TEST(TestChannel, testRetrieveManyByNameExact) {
    const auto client = new_test_client();
    const auto a = create_virtual_channel(client);
    const auto channels = ASSERT_NIL_P(
        client.channels.retrieve(std::vector<std::string>{a.name, a.name + "_missing"})
    );
    ASSERT_EQ(keys_from_channels(channels), std::vector<Key>({a.key}));
}

/// @brief it should retrieve the channels that a where selects.
TEST(TestChannel, testRetrieveWhere) {
    const auto client = new_test_client();
    const auto a = create_virtual_channel(client, x::telem::FLOAT64_T);
    const auto b = create_virtual_channel(client, x::telem::FLOAT64_T);
    const auto c = create_virtual_channel(client, x::telem::UINT8_T);
    const auto channels = ASSERT_NIL_P(client.channels.retrieve(
        (Where{.key = a.key} || Where{.handle = c.name}) &&
        Where{.data_type = x::telem::FLOAT64_T}
    ));
    ASSERT_EQ(keys_from_channels(channels), std::vector<Key>({a.key}));
    const auto limited = ASSERT_NIL_P(client.channels.retrieve(
        Where{.key = std::vector<Key>{a.key, b.key, c.key}},
        {.limit = 2}
    ));
    ASSERT_EQ(limited.size(), 2);
}

/// @brief it should page a retrieve of channels by name.
TEST(TestChannel, testRetrieveManyByNamePage) {
    const auto client = new_test_client();
    const auto a = create_virtual_channel(client);
    const auto b = create_virtual_channel(client);
    const auto names = std::vector<std::string>{a.name, b.name};
    const auto first = ASSERT_NIL_P(client.channels.retrieve(names, {.limit = 1}));
    ASSERT_EQ(first.size(), 1);
    const auto rest = ASSERT_NIL_P(
        client.channels.retrieve(names, {.after = Cursor{.key = first[0].key}})
    );
    ASSERT_EQ(rest.size(), 1);
    ASSERT_NE(rest[0].key, first[0].key);
}

/// @brief it should retrieve the one channel that a filter matches.
TEST(TestChannel, testRetrieveOneWhere) {
    const auto client = new_test_client();
    const auto a = create_virtual_channel(client);
    const auto got = ASSERT_NIL_P(
        client.channels.retrieve({.handle = a.name}, x::filter::one)
    );
    ASSERT_EQ(got.key, a.key);
}

/// @brief it should name the filter in the error when no channel matches it.
TEST(TestChannel, testRetrieveOneWhereNotFound) {
    const auto client = new_test_client();
    const auto name = make_unique_channel_name("one_none");
    const auto [_, err] = client.channels.retrieve({.handle = name}, x::filter::one);
    ASSERT_MATCHES(err, x::errors::NOT_FOUND);
    ASSERT_EQ(err.data(), "Found no channel where handle = \"" + name + "\"");
}

/// @brief it should return an error when more than one channel matches a filter.
TEST(TestChannel, testRetrieveOneWhereMultipleFound) {
    const auto client = new_test_client();
    const auto a = create_virtual_channel(client);
    const auto b = create_virtual_channel(client);
    ASSERT_OCCURRED_AS_P(
        client.channels.retrieve({.handle = {a.name, b.name}}, x::filter::one),
        x::errors::MULTIPLE_RESULTS
    );
}

/// @brief it should return the Core's error for a lookup of a path with a limit.
TEST(TestChannel, testRetrievePathRejectsLimit) {
    const auto client = new_test_client();
    const auto [_, err] = client.channels.retrieve(
        "channel",
        RetrieveOptions{.limit = 1}
    );
    ASSERT_MATCHES(err, x::errors::VALIDATION);
    ASSERT_NE(err.data().find("a strict retrieve takes no limit"), std::string::npos);
}

/// @brief it should find a Core-wide path that it reads in one project.
TEST(TestChannel, testRetrievePathInProject) {
    const auto client = new_test_client();
    const auto ch = create_virtual_channel(client);
    const x::json::json input{{"name", "Stand 3"}};
    const auto res = ASSERT_NIL_P(post_api(
        "/project/create",
        x::json::json{{"projects", x::json::json::array({input})}}
    ));
    const auto project = ASSERT_NIL_P(
        x::uuid::UUID::parse(res.at("projects").at(0).at("key").get<std::string>())
    );
    const RetrieveOptions options{.project = project};
    const auto one = ASSERT_NIL_P(client.channels.retrieve(ch.name, options));
    ASSERT_EQ(one.key, ch.key);
    const auto many = ASSERT_NIL_P(
        client.channels.retrieve(std::vector{ch.name}, options)
    );
    ASSERT_EQ(many.size(), 1);
    ASSERT_EQ(many[0].key, ch.key);
    ASSERT_FALSE(many[0].path.has_value());
}

/// @brief it should return the path of each channel of a list when the caller asks.
TEST(TestChannel, testRetrieveManyByNameIncludePath) {
    const auto client = new_test_client();
    const auto ch = create_virtual_channel(client);
    const auto many = ASSERT_NIL_P(
        client.channels.retrieve(std::vector{ch.name}, {.include_path = true})
    );
    ASSERT_EQ(many.size(), 1);
    ASSERT_EQ(many[0].path.value(), ch.name);
    const auto without = ASSERT_NIL_P(client.channels.retrieve(std::vector{ch.name}));
    ASSERT_EQ(without.size(), 1);
    ASSERT_FALSE(without[0].path.has_value());
}

/// @brief it should return an error for a path in a project that does not exist.
TEST(TestChannel, testRetrievePathInMissingProject) {
    const auto client = new_test_client();
    const auto ch = create_virtual_channel(client);
    const auto missing = x::uuid::create();
    const auto want = "project " + missing.to_string() + " not found";
    for (const auto &err: {
             client.channels.retrieve(ch.name, {.project = missing}).second,
             client.channels.retrieve(std::vector{ch.name}, {.project = missing}).second
         }) {
        ASSERT_MATCHES(err, x::errors::NOT_FOUND);
        ASSERT_EQ(err.data(), want);
    }
}

/// @brief it should reject a limit or a cursor on a retrieve of one channel.
TEST(TestChannel, testRetrieveRejectsPage) {
    const auto client = new_test_client();
    for (const auto &options:
         {RetrieveOptions{.limit = 1}, RetrieveOptions{.after = Cursor{}}})
        for (const auto &err:
             {client.channels.retrieve(Key(1), options).second,
              client.channels.retrieve({.handle = "channel"}, x::filter::one, options)
                  .second}) {
            ASSERT_MATCHES(err, x::errors::VALIDATION);
            ASSERT_EQ(
                err.data(),
                "a query for one record takes no limit or cursor, since a page could "
                "hide a second match"
            );
        }
}

/// @brief it should make the handle of a channel from its name.
TEST(TestChannel, testCreateMakesHandle) {
    const auto client = new_test_client();
    const auto handle = make_unique_channel_name("tank_pressure");
    const auto created = ASSERT_NIL_P(
        client.channels.create("(" + handle + ")", x::telem::FLOAT64_T, true)
    );
    ASSERT_EQ(created.name, "(" + handle + ")");
    ASSERT_EQ(created.handle, handle);
    const auto got = ASSERT_NIL_P(client.channels.retrieve(handle));
    ASSERT_EQ(got.key, created.key);
}

/// @brief it should show a channel by its name, or by its handle when it has none.
TEST(TestChannel, testDisplayName) {
    EXPECT_EQ(display_name({.handle = "pt_01", .name = "Tank (psi)"}), "Tank (psi)");
    EXPECT_EQ(display_name({.handle = "pt_01"}), "pt_01");
}

/// @brief it should convert a channel key to a resource ID
TEST(TestChannel, testResourceID) {
    constexpr Key key = 42;
    const auto id = resource_id(key);
    ASSERT_EQ(id.type, "channel");
    ASSERT_EQ(id.key, "42");
}

/// @brief it should fall back to exclusive concurrency when the JSON omits it.
TEST(TestChannel, testParseMissingConcurrency) {
    x::json::Parser parser(
        x::json::json{
            {"name", "sensor"},
            {"data_type", "float64"},
        }
    );
    const auto ch = Channel::parse(parser);
    ASSERT_NIL(parser.error());
    EXPECT_EQ(ch.concurrency, x::control::Concurrency::Exclusive);
}

/// @brief it should return CANCELLED from a retrieve whose canceler already cancelled.
TEST(TestChannel, testRetrieveCancelled) {
    const auto client = new_test_client();
    const auto canceler = std::make_shared<freighter::Canceler>();
    canceler->cancel();
    ASSERT_OCCURRED_AS_P(
        client.channels.retrieve(std::vector<Key>{1}, canceler),
        x::errors::CANCELLED
    );
}
}
