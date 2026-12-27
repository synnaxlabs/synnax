// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "client/cpp/status/json.gen.h"
#include "client/cpp/status/proto.gen.h"
#include "client/cpp/status/status.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/json/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::status {

/// @brief Custom details type for testing templated status operations.
struct CustomStatusDetails {
    std::string device_id;
    int error_code = 0;
    bool critical = false;

    static CustomStatusDetails parse(x::json::Parser parser) {
        return CustomStatusDetails{
            .device_id = parser.field<std::string>("device_id"),
            .error_code = parser.field<int>("error_code"),
            .critical = parser.field<bool>("critical"),
        };
    }

    [[nodiscard]] x::json::json to_json() const {
        return {
            {"device_id", device_id},
            {"error_code", error_code},
            {"critical", critical},
        };
    }
};

/// @brief it should set a single status in the cluster.
TEST(StatusTest, SetSingleStatus) {
    const auto client = new_test_client();
    Status<x::json::json> s;
    s.key = "test-status-1";
    s.variant = synnax::status::VARIANT_INFO;
    s.message = "Test message";
    s.time = x::telem::Timestamp::now();
    ASSERT_NIL(client.statuses.set(s));
    EXPECT_EQ(s.key, "test-status-1");
}

/// @brief it should retrieve a status by its key.
TEST(StatusTest, RetrieveStatus) {
    const auto client = new_test_client();
    Status<x::json::json> s;
    s.key = "test-status-retrieve";
    s.variant = synnax::status::VARIANT_SUCCESS;
    s.message = "Retrievable";
    s.time = x::telem::Timestamp::now();
    ASSERT_NIL(client.statuses.set(s));
    const auto retrieved = ASSERT_NIL_P(client.statuses.retrieve(s.key));
    EXPECT_EQ(retrieved.key, s.key);
    EXPECT_EQ(retrieved.message, s.message);
    EXPECT_EQ(retrieved.variant, s.variant);
}

/// @brief it should delete a status from the cluster.
TEST(StatusTest, DeleteStatus) {
    const auto client = new_test_client();
    Status<x::json::json> s;
    s.key = "test-status-delete";
    s.variant = synnax::status::VARIANT_INFO;
    s.message = "To delete";
    s.time = x::telem::Timestamp::now();
    ASSERT_NIL(client.statuses.set(s));
    ASSERT_NIL(client.statuses.del(s.key));
    ASSERT_OCCURRED_AS_P(client.statuses.retrieve(s.key), x::errors::NOT_FOUND);
}

/// @brief it should set multiple statuses in a batch.
TEST(StatusTest, SetMultipleStatuses) {
    const auto client = new_test_client();
    std::vector<Status<x::json::json>> statuses;
    for (int i = 0; i < 3; i++) {
        Status<x::json::json> s;
        s.key = "test-batch-" + std::to_string(i);
        s.variant = synnax::status::VARIANT_INFO;
        s.message = "Batch status " + std::to_string(i);
        s.time = x::telem::Timestamp::now();
        statuses.push_back(s);
    }
    ASSERT_NIL(client.statuses.set(statuses));
    EXPECT_EQ(statuses.size(), 3);
    for (size_t i = 0; i < statuses.size(); i++)
        EXPECT_EQ(statuses[i].key, "test-batch-" + std::to_string(i));
}

/// @brief it should retrieve multiple statuses by their keys.
TEST(StatusTest, RetrieveMultipleStatuses) {
    const auto client = new_test_client();
    std::vector<Status<x::json::json>> to_create;
    for (int i = 0; i < 3; i++) {
        Status<x::json::json> s;
        s.key = "test-multi-retrieve-" + std::to_string(i);
        s.variant = synnax::status::VARIANT_SUCCESS;
        s.message = "Multi retrieve " + std::to_string(i);
        s.time = x::telem::Timestamp::now();
        to_create.push_back(s);
    }
    ASSERT_NIL(client.statuses.set(to_create));
    const std::vector<std::string> keys = {
        "test-multi-retrieve-0",
        "test-multi-retrieve-1",
        "test-multi-retrieve-2"
    };
    const auto retrieved = ASSERT_NIL_P(client.statuses.retrieve(keys));
    EXPECT_EQ(retrieved.size(), 3);
    for (size_t i = 0; i < retrieved.size(); i++) {
        EXPECT_EQ(retrieved[i].key, "test-multi-retrieve-" + std::to_string(i));
        EXPECT_EQ(retrieved[i].variant, synnax::status::VARIANT_SUCCESS);
    }
}

/// @brief it should retrieve the statuses that match a tree with an or and a not.
TEST(StatusTest, RetrieveWhere) {
    const auto client = new_test_client();
    const auto suffix = x::uuid::create().to_string();
    std::vector<Status<x::json::json>> statuses;
    for (const auto &variant: {VARIANT_INFO, VARIANT_ERROR, VARIANT_WARNING}) {
        Status<x::json::json> s;
        s.key = std::string("test-where-") + variant + "-" + suffix;
        s.variant = variant;
        s.message = "Where";
        s.time = x::telem::Timestamp::now();
        statuses.push_back(s);
    }
    ASSERT_NIL(client.statuses.set(statuses));
    const auto retrieved = ASSERT_NIL_P(client.statuses.retrieve(
        (Where{.variant = VARIANT_ERROR} || Where{.key = statuses[2].key}) &&
        !Where{.variant = VARIANT_WARNING} &&
        Where{.key = {statuses[0].key, statuses[1].key, statuses[2].key}}
    ));
    ASSERT_EQ(retrieved.size(), 1);
    ASSERT_EQ(retrieved[0].key, statuses[1].key);
}

/// @brief it should retrieve the one status that a filter matches.
TEST(StatusTest, RetrieveOneWhere) {
    const auto client = new_test_client();
    Status<x::json::json> s;
    s.key = "test-one-where-" + x::uuid::create().to_string();
    s.variant = VARIANT_INFO;
    s.time = x::telem::Timestamp::now();
    ASSERT_NIL(client.statuses.set(s));
    const auto got = ASSERT_NIL_P(
        client.statuses.retrieve(Where{.key = s.key}, x::filter::one)
    );
    ASSERT_EQ(got.key, s.key);
}

/// @brief it should name the filter in the error when no status matches it.
TEST(StatusTest, RetrieveOneWhereNotFound) {
    const auto client = new_test_client();
    const auto key = "test-one-none-" + x::uuid::create().to_string();
    const auto [_, err] = client.statuses.retrieve(Where{.key = key}, x::filter::one);
    ASSERT_MATCHES(err, x::errors::NOT_FOUND);
    ASSERT_EQ(err.data(), "Found no status where key = \"" + key + "\"");
}

/// @brief it should return an error when more than one status matches a filter.
TEST(StatusTest, RetrieveOneWhereMultipleFound) {
    const auto client = new_test_client();
    const auto suffix = x::uuid::create().to_string();
    std::vector<Status<x::json::json>> statuses(2);
    for (size_t i = 0; i < statuses.size(); i++) {
        statuses[i].key = "test-one-twice-" + std::to_string(i) + "-" + suffix;
        statuses[i].variant = VARIANT_INFO;
        statuses[i].time = x::telem::Timestamp::now();
    }
    ASSERT_NIL(client.statuses.set(statuses));
    ASSERT_OCCURRED_AS_P(
        client.statuses
            .retrieve(Where{.key = {statuses[0].key, statuses[1].key}}, x::filter::one),
        x::errors::MULTIPLE_RESULTS
    );
}

/// @brief it should reject a limit or a cursor on a retrieve of one status.
TEST(StatusTest, RetrieveRejectsPage) {
    const auto client = new_test_client();
    for (const auto &options:
         {RetrieveOptions{.limit = 1}, RetrieveOptions{.after = Cursor{}}})
        for (const auto &err:
             {client.statuses.retrieve("status", options).second,
              client.statuses.retrieve(Where{.key = "status"}, x::filter::one, options)
                  .second}) {
            ASSERT_MATCHES(err, x::errors::VALIDATION);
            ASSERT_EQ(
                err.data(),
                "a query for one record takes no limit or cursor, since a page could "
                "hide a second match"
            );
        }
}

/// @brief it should page a retrieve of statuses by keys or by filter.
TEST(StatusTest, RetrieveListPage) {
    const auto client = new_test_client();
    const auto suffix = x::uuid::create().to_string();
    std::vector<Status<x::json::json>> statuses;
    std::vector<std::string> keys;
    for (int i = 0; i < 3; i++) {
        Status<x::json::json> s;
        s.key = "test-page-" + std::to_string(i) + "-" + suffix;
        s.variant = VARIANT_INFO;
        s.message = "Page";
        s.time = x::telem::Timestamp::now();
        statuses.push_back(s);
        keys.push_back(s.key);
    }
    ASSERT_NIL(client.statuses.set(statuses));
    const auto by_key = ASSERT_NIL_P(client.statuses.retrieve(keys, {.limit = 2}));
    ASSERT_EQ(by_key.size(), 2);
    const auto by_where = ASSERT_NIL_P(
        client.statuses.retrieve(Where{.key = keys}, {.after = Cursor{.key = keys[1]}})
    );
    ASSERT_EQ(by_where.size(), 1);
}

/// @brief it should update an existing status with new values.
TEST(StatusTest, UpdateExistingStatus) {
    const auto client = new_test_client();
    Status<x::json::json> s;
    s.key = "test-status-update";
    s.variant = synnax::status::VARIANT_INFO;
    s.message = "Original message";
    s.time = x::telem::Timestamp::now();
    ASSERT_NIL(client.statuses.set(s));
    s.variant = synnax::status::VARIANT_WARNING;
    s.message = "Updated message";
    s.description = "Added description";
    s.time = x::telem::Timestamp::now();
    ASSERT_NIL(client.statuses.set(s));
    const auto retrieved = ASSERT_NIL_P(client.statuses.retrieve(s.key));
    EXPECT_EQ(retrieved.key, "test-status-update");
    EXPECT_EQ(retrieved.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(retrieved.message, "Updated message");
    EXPECT_EQ(retrieved.description, "Added description");
}

/// @brief it should assign a key to a status that names an owner and no key.
TEST(StatusTest, SetOwnedStatusAssignsKey) {
    const auto client = new_test_client();
    auto r = synnax::rack::Rack{.name = "status_owner_rack"};
    ASSERT_NIL(client.racks.create(r));
    Status<x::json::json> s;
    s.variant = synnax::status::VARIANT_INFO;
    s.message = "Owned";
    s.time = x::telem::Timestamp::now();
    s.owner = synnax::rack::resource_id(r.key);
    ASSERT_NIL(client.statuses.set(s));
    EXPECT_FALSE(s.key.empty());
    EXPECT_EQ(s.owner.value(), synnax::rack::resource_id(r.key));
}

/// @brief it should write to the status the owner holds when a write names the owner
/// and no key.
TEST(StatusTest, SetOwnedStatusUpdatesOwnerStatus) {
    const auto client = new_test_client();
    auto r = synnax::rack::Rack{.name = "status_owner_update_rack"};
    ASSERT_NIL(client.racks.create(r));
    Status<x::json::json> first;
    first.variant = synnax::status::VARIANT_INFO;
    first.message = "First";
    first.time = x::telem::Timestamp::now();
    first.owner = synnax::rack::resource_id(r.key);
    ASSERT_NIL(client.statuses.set(first));
    Status<x::json::json> second;
    second.variant = synnax::status::VARIANT_WARNING;
    second.message = "Second";
    second.time = x::telem::Timestamp::now();
    second.owner = synnax::rack::resource_id(r.key);
    ASSERT_NIL(client.statuses.set(second));
    EXPECT_EQ(second.key, first.key);
    const auto retrieved = ASSERT_NIL_P(client.statuses.retrieve(first.key));
    EXPECT_EQ(retrieved.message, "Second");
    EXPECT_EQ(retrieved.variant, synnax::status::VARIANT_WARNING);
}

/// @brief it should retrieve the status that an owner holds.
TEST(StatusTest, RetrieveByOwner) {
    const auto client = new_test_client();
    auto r = synnax::rack::Rack{.name = "status_retrieve_owner_rack"};
    ASSERT_NIL(client.racks.create(r));
    Status<x::json::json> s;
    s.variant = synnax::status::VARIANT_INFO;
    s.message = "Owned";
    s.time = x::telem::Timestamp::now();
    s.owner = synnax::rack::resource_id(r.key);
    ASSERT_NIL(client.statuses.set(s));
    const auto retrieved = ASSERT_NIL_P(
        client.statuses.retrieve_by_owner(synnax::rack::resource_id(r.key))
    );
    EXPECT_EQ(retrieved.key, s.key);
    EXPECT_EQ(retrieved.message, "Owned");
}

/// @brief it should return a not found error for an owner that holds no status.
TEST(StatusTest, RetrieveByOwnerNotFound) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        client.statuses.retrieve_by_owner(
            synnax::resource::ID{.type = "task", .key = x::uuid::create().to_string()}
        ),
        x::errors::NOT_FOUND
    );
}

/// @brief it should return a not found error for non-existent status.
TEST(StatusTest, RetrieveNonExistentStatus) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        client.statuses.retrieve("non-existent-status-key"),
        x::errors::NOT_FOUND
    );
}

/// @brief it should delete multiple statuses in a batch.
TEST(StatusTest, DeleteMultipleStatuses) {
    const auto client = new_test_client();
    std::vector<Status<x::json::json>> to_create;
    for (int i = 0; i < 3; i++) {
        Status<x::json::json> s;
        s.key = "test-multi-delete-" + std::to_string(i);
        s.variant = synnax::status::VARIANT_INFO;
        s.message = "To be deleted " + std::to_string(i);
        s.time = x::telem::Timestamp::now();
        to_create.push_back(s);
    }
    ASSERT_NIL(client.statuses.set(to_create));
    std::vector<std::string> keys = {
        "test-multi-delete-0",
        "test-multi-delete-1",
        "test-multi-delete-2"
    };
    ASSERT_NIL(client.statuses.del(keys));
    EXPECT_TRUE(ASSERT_NIL_P(client.statuses.retrieve(keys)).empty());
}

/// @brief it should round-trip status details through JSON.
TEST(StatusTest, DetailsRoundTrip) {
    const auto client = new_test_client();
    Status<x::json::json> s;
    s.key = "test-status-details";
    s.variant = synnax::status::VARIANT_INFO;
    s.message = "Testing details";
    s.time = x::telem::Timestamp::now();
    ASSERT_NIL(client.statuses.set(s));
    const auto retrieved = ASSERT_NIL_P(client.statuses.retrieve(s.key));
    EXPECT_EQ(retrieved.key, s.key);
    EXPECT_EQ(retrieved.message, s.message);
    EXPECT_TRUE(retrieved.details.is_null());
}

/// @brief it should round-trip details that are not an object.
TEST(StatusTest, ScalarDetailsRoundTrip) {
    Status<x::json::json> s;
    s.key = "test-status-scalar-details";
    s.variant = synnax::status::VARIANT_INFO;
    s.time = x::telem::Timestamp::now();
    s.details = 42;
    const auto pb = ASSERT_NIL_P(s.to_proto());
    ASSERT_EQ(ASSERT_NIL_P(Status<x::json::json>::from_proto(pb)).details, 42);
}

/// @brief it should name the status that does not convert when setting a batch.
TEST(StatusTest, BatchConversionErrorNamesTheStatus) {
    const auto client = new_test_client();
    Status<x::json::json> ok;
    ok.key = "test-batch-convertible";
    ok.variant = synnax::status::VARIANT_INFO;
    ok.time = x::telem::Timestamp::now();
    Status<x::json::json> bad = ok;
    bad.key = "test-batch-unconvertible-details";
    bad.details = x::json::deeply_nested_object();
    std::vector<Status<x::json::json>> statuses = {ok, bad};
    const auto err = client.statuses.set(statuses);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_NE(err.data().find(bad.key), std::string::npos);
}

/// @brief it should set and retrieve a status with custom details type.
TEST(StatusTest, CustomDetailsSetAndRetrieve) {
    const auto client = new_test_client();
    synnax::status::Status<CustomStatusDetails> s;
    s.key = "test-custom-details-1";
    s.variant = synnax::status::VARIANT_ERROR;
    s.message = "Device error occurred";
    s.description = "Critical device failure";
    s.time = x::telem::Timestamp::now();
    s.details.device_id = "device-alpha-123";
    s.details.error_code = 42;
    s.details.critical = true;

    ASSERT_NIL(client.statuses.set<CustomStatusDetails>(s));

    const auto retrieved = ASSERT_NIL_P(
        client.statuses.retrieve<CustomStatusDetails>(s.key)
    );
    EXPECT_EQ(retrieved.key, s.key);
    EXPECT_EQ(retrieved.variant, s.variant);
    EXPECT_EQ(retrieved.message, s.message);
    EXPECT_EQ(retrieved.description, s.description);
    EXPECT_EQ(retrieved.details.device_id, "device-alpha-123");
    EXPECT_EQ(retrieved.details.error_code, 42);
    EXPECT_EQ(retrieved.details.critical, true);
}

/// @brief it should set and retrieve multiple statuses with custom details.
TEST(StatusTest, CustomDetailsSetMultiple) {
    const auto client = new_test_client();
    std::vector<synnax::status::Status<CustomStatusDetails>> statuses;

    for (int i = 0; i < 3; i++) {
        synnax::status::Status<CustomStatusDetails> s;
        s.key = "test-custom-batch-" + std::to_string(i);
        s.variant = synnax::status::VARIANT_WARNING;
        s.message = "Warning " + std::to_string(i);
        s.time = x::telem::Timestamp::now();
        s.details.device_id = "device-" + std::to_string(i);
        s.details.error_code = i * 10;
        s.details.critical = (i % 2 == 0);
        statuses.push_back(s);
    }

    ASSERT_NIL(client.statuses.set<CustomStatusDetails>(statuses));
    EXPECT_EQ(statuses.size(), 3);

    std::vector<std::string> keys;
    keys.reserve(statuses.size());
    for (const auto &s: statuses)
        keys.push_back(s.key);

    const auto retrieved = ASSERT_NIL_P(
        client.statuses.retrieve<CustomStatusDetails>(keys)
    );
    EXPECT_EQ(retrieved.size(), 3);

    for (size_t i = 0; i < retrieved.size(); i++) {
        EXPECT_EQ(retrieved[i].key, "test-custom-batch-" + std::to_string(i));
        EXPECT_EQ(retrieved[i].variant, synnax::status::VARIANT_WARNING);
        EXPECT_EQ(retrieved[i].details.device_id, "device-" + std::to_string(i));
        EXPECT_EQ(retrieved[i].details.error_code, static_cast<int>(i * 10));
        EXPECT_EQ(retrieved[i].details.critical, (i % 2 == 0));
    }
}

/// @brief it should update a status with custom details.
TEST(StatusTest, CustomDetailsUpdate) {
    const auto client = new_test_client();
    synnax::status::Status<CustomStatusDetails> s;
    s.key = "test-custom-update";
    s.variant = synnax::status::VARIANT_WARNING;
    s.message = "Initial warning";
    s.time = x::telem::Timestamp::now();
    s.details.device_id = "device-xyz";
    s.details.error_code = 100;
    s.details.critical = false;

    ASSERT_NIL(client.statuses.set<CustomStatusDetails>(s));

    s.variant = synnax::status::VARIANT_ERROR;
    s.message = "Escalated to error";
    s.details.error_code = 500;
    s.details.critical = true;

    ASSERT_NIL(client.statuses.set<CustomStatusDetails>(s));

    const auto retrieved = ASSERT_NIL_P(
        client.statuses.retrieve<CustomStatusDetails>(s.key)
    );
    EXPECT_EQ(retrieved.key, "test-custom-update");
    EXPECT_EQ(retrieved.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(retrieved.message, "Escalated to error");
    EXPECT_EQ(retrieved.details.device_id, "device-xyz");
    EXPECT_EQ(retrieved.details.error_code, 500);
    EXPECT_EQ(retrieved.details.critical, true);
}

/// @brief it should handle custom details with empty or default fields.
TEST(StatusTest, CustomDetailsEmptyFields) {
    const auto client = new_test_client();
    synnax::status::Status<CustomStatusDetails> s;
    s.key = "test-custom-empty";
    s.variant = synnax::status::VARIANT_INFO;
    s.message = "Empty details test";
    s.time = x::telem::Timestamp::now();

    ASSERT_NIL(client.statuses.set<CustomStatusDetails>(s));

    const auto retrieved = ASSERT_NIL_P(
        client.statuses.retrieve<CustomStatusDetails>(s.key)
    );
    EXPECT_EQ(retrieved.details.device_id, "");
    EXPECT_EQ(retrieved.details.error_code, 0);
    EXPECT_EQ(retrieved.details.critical, false);
}

// Unique suffix per test to avoid cross-run contamination on a shared cluster.
static std::string unique_name(const std::string &prefix) {
    return prefix + std::to_string(
                        static_cast<unsigned>(x::telem::Timestamp::now().nanoseconds())
                    );
}

/// @brief set_by_key_or_name upserts a fresh row by name.
TEST(StatusTest, SetByKeyOrNameCreatesNewByName) {
    const auto client = new_test_client();
    const auto name = unique_name("by_kon_create_");
    const auto res = ASSERT_NIL_P(
        client.statuses.set_by_key_or_name(name, "hello", "info", x::telem::Timestamp())
    );
    EXPECT_FALSE(res.key.empty());
    EXPECT_FALSE(res.multiple_matches);

    const auto retrieved = ASSERT_NIL_P(client.statuses.retrieve(res.key));
    EXPECT_EQ(retrieved.name, name);
    EXPECT_EQ(retrieved.message, "hello");
    EXPECT_EQ(retrieved.variant, "info");
}

/// @brief set_by_key_or_name updates an existing row by name.
TEST(StatusTest, SetByKeyOrNameUpdatesByName) {
    const auto client = new_test_client();
    const auto name = unique_name("by_kon_update_name_");

    const auto preset = ASSERT_NIL_P(
        client.statuses
            .set_by_key_or_name(name, "initial", "info", x::telem::Timestamp())
    );

    const auto res = ASSERT_NIL_P(
        client.statuses
            .set_by_key_or_name(name, "updated", "warning", x::telem::Timestamp())
    );
    EXPECT_EQ(res.key, preset.key);
    EXPECT_FALSE(res.multiple_matches);

    const auto retrieved = ASSERT_NIL_P(client.statuses.retrieve(res.key));
    EXPECT_EQ(retrieved.message, "updated");
    EXPECT_EQ(retrieved.variant, "warning");
}

/// @brief set_by_key_or_name updates an existing row when passed a UUID.
TEST(StatusTest, SetByKeyOrNameUpdatesByUUID) {
    const auto client = new_test_client();
    const auto name = unique_name("by_kon_update_uuid_");

    const auto preset = ASSERT_NIL_P(
        client.statuses
            .set_by_key_or_name(name, "initial", "info", x::telem::Timestamp())
    );

    const auto res = ASSERT_NIL_P(
        client.statuses
            .set_by_key_or_name(preset.key, "via uuid", "error", x::telem::Timestamp())
    );
    EXPECT_EQ(res.key, preset.key);
    EXPECT_FALSE(res.multiple_matches);

    const auto retrieved = ASSERT_NIL_P(client.statuses.retrieve(res.key));
    EXPECT_EQ(retrieved.message, "via uuid");
    EXPECT_EQ(retrieved.variant, "error");
}

/// @brief set_by_key_or_name reports multipleMatches on by-name multi-match.
TEST(StatusTest, SetByKeyOrNameMultiMatch) {
    const auto client = new_test_client();
    const auto name = unique_name("by_kon_multi_");

    // Use the lower-level set() API to create two distinct rows that share a name.
    Status a, b;
    a.key = "by_kon_multi_a_" +
            std::to_string(
                static_cast<unsigned>(x::telem::Timestamp::now().nanoseconds())
            );
    a.name = name;
    a.variant = "info";
    a.message = "first";
    a.time = x::telem::Timestamp::now();
    b.key = "by_kon_multi_b_" +
            std::to_string(
                static_cast<unsigned>(x::telem::Timestamp::now().nanoseconds()) + 1
            );
    b.name = name;
    b.variant = "info";
    b.message = "second";
    b.time = x::telem::Timestamp::now();
    ASSERT_NIL(client.statuses.set(a));
    ASSERT_NIL(client.statuses.set(b));

    const auto res = ASSERT_NIL_P(
        client.statuses
            .set_by_key_or_name(name, "updated", "warning", x::telem::Timestamp())
    );
    EXPECT_TRUE(res.multiple_matches);
    EXPECT_TRUE(res.key == a.key || res.key == b.key);
}

/// @brief it should keep the time that the caller sets.
TEST(StatusTest, SetByKeyOrNameKeepsTime) {
    const auto client = new_test_client();
    const auto name = unique_name("by_kon_time_");
    const auto time = x::telem::Timestamp::now() - x::telem::SECOND;
    const auto res = ASSERT_NIL_P(
        client.statuses.set_by_key_or_name(name, "hello", "info", time)
    );
    const auto retrieved = ASSERT_NIL_P(client.statuses.retrieve(res.key));
    EXPECT_EQ(retrieved.time, time);
}

/// @brief it should stamp the current time when the time is zero.
TEST(StatusTest, SetByKeyOrNameZeroTimeMeansNow) {
    const auto client = new_test_client();
    const auto name = unique_name("by_kon_zero_time_");
    const auto before = x::telem::Timestamp::now();
    const auto res = ASSERT_NIL_P(
        client.statuses.set_by_key_or_name(name, "hello", "info", x::telem::Timestamp())
    );
    const auto retrieved = ASSERT_NIL_P(client.statuses.retrieve(res.key));
    EXPECT_GE(retrieved.time, before);
}

/// @brief it should not replace a stored status that is newer than the set.
TEST(StatusTest, SetByKeyOrNameOlderTimeDoesNotReplace) {
    const auto client = new_test_client();
    const auto name = unique_name("by_kon_older_");
    const auto time = x::telem::Timestamp::now();
    const auto preset = ASSERT_NIL_P(
        client.statuses.set_by_key_or_name(name, "newer", "success", time)
    );
    const auto res = ASSERT_NIL_P(
        client.statuses
            .set_by_key_or_name(name, "older", "error", time - x::telem::SECOND)
    );
    EXPECT_EQ(res.key, preset.key);
    const auto retrieved = ASSERT_NIL_P(client.statuses.retrieve(res.key));
    EXPECT_EQ(retrieved.message, "newer");
    EXPECT_EQ(retrieved.variant, "success");
    EXPECT_EQ(retrieved.time, time);
}

/// @brief set_by_key_or_name returns an error when the variant is invalid.
TEST(StatusTest, SetByKeyOrNameInvalidVariant) {
    const auto client = new_test_client();
    const auto name = unique_name("by_kon_iv_");
    const auto res = ASSERT_OCCURRED_AS_P(
        client.statuses.set_by_key_or_name(name, "x", "bogus", x::telem::Timestamp()),
        x::errors::VALIDATION
    );
    EXPECT_TRUE(res.key.empty());
}

/// @brief it should fall back to the current time when the JSON omits it.
TEST(StatusTest, ParsesMissingTime) {
    const auto before = x::telem::Timestamp::now();
    x::json::Parser parser(
        x::json::json{
            {"variant", "info"},
            {"message", "Started task"},
            {"details", nullptr},
        }
    );
    const auto status = Status<>::parse(parser);
    ASSERT_NIL(parser.error());
    EXPECT_GE(status.time, before);
}
}
