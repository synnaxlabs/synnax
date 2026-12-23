// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstring>
#include <string>

#include "gtest/gtest.h"

#include "client/clib/synnax.h"
#include "client/clib/testutil/testutil.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::clib {
/// @brief it should reject a channel retrieve with a null client.
TEST(ClibChannel, testRetrieveWithNullClientReturnsValidationError) {
    SynnaxError err;
    uint32_t keys[1] = {0};
    const int32_t
        code = synnax_channel_retrieve_keys(nullptr, "name", 1, keys, nullptr, 0, &err);
    EXPECT_EQ(code, SYNNAX_CODE_VALIDATION);
    EXPECT_STREQ(err.type, "sy.validation");
}

/// @brief it should reject a retrieve whose name_count disagrees with the names string.
TEST(ClibChannel, testRejectsNameCountMismatch) {
    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;

    uint32_t keys[3] = {0, 0, 0};
    const int32_t
        code = synnax_channel_retrieve_keys(client, "a\nb", 3, keys, nullptr, 0, &err);
    EXPECT_EQ(code, SYNNAX_CODE_VALIDATION);
    EXPECT_STREQ(err.type, "sy.validation");
    EXPECT_NE(std::strstr(err.message, "name_count"), nullptr);

    synnax_client_close(client);
}

/// @brief it should resolve names to their keys and data types.
TEST(ClibChannel, testResolvesKeysAndDataTypes) {
    auto cpp_client = new_test_client();
    const auto stamps = create_stored_channel(cpp_client, x::telem::TIMESTAMP_T);
    const auto data = create_stored_channel(cpp_client);

    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;

    const std::string names = stamps.name + "\n" + data.name;
    uint32_t keys[2] = {0, 0};
    char dtypes[128] = {0};
    const int32_t code = synnax_channel_retrieve_keys(
        client,
        names.c_str(),
        2,
        keys,
        dtypes,
        sizeof(dtypes),
        &err
    );
    ASSERT_EQ(code, OK) << err.message;
    EXPECT_EQ(keys[0], stamps.key);
    EXPECT_EQ(keys[1], data.key);
    const std::string expected_dtypes = stamps.data_type.name() + "\n" +
                                        data.data_type.name();
    EXPECT_STREQ(dtypes, expected_dtypes.c_str());

    synnax_client_close(client);
}

/// @brief it should report a not-found error for a missing channel while keeping the
/// data type slots aligned with the requested names.
TEST(ClibChannel, testReportsMissingChannelWithAlignedDataTypes) {
    auto cpp_client = new_test_client();
    const auto stamps = create_stored_channel(cpp_client, x::telem::TIMESTAMP_T);
    const auto data = create_stored_channel(cpp_client);
    const std::string missing = make_unique_channel_name("missing");

    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;

    const std::string names = data.name + "\n" + missing + "\n" + stamps.name;
    uint32_t keys[3] = {9, 9, 9};
    char dtypes[128] = {0};
    const int32_t code = synnax_channel_retrieve_keys(
        client,
        names.c_str(),
        3,
        keys,
        dtypes,
        sizeof(dtypes),
        &err
    );
    EXPECT_NE(code, OK);
    EXPECT_NE(std::strstr(err.type, "not_found"), nullptr);
    EXPECT_NE(std::strstr(err.message, missing.c_str()), nullptr);

    EXPECT_EQ(keys[0], data.key);
    EXPECT_EQ(keys[1], 0u);
    EXPECT_EQ(keys[2], stamps.key);

    const std::string expected_dtypes = data.data_type.name() + "\n\n" +
                                        stamps.data_type.name();
    EXPECT_STREQ(dtypes, expected_dtypes.c_str());

    synnax_client_close(client);
}

/// @brief it should reject a retrieve whose out_dtypes buffer cannot hold the joined
/// data type names.
TEST(ClibChannel, testRejectsOutDataTypesBufferTooSmall) {
    auto cpp_client = new_test_client();
    const auto stamps = create_stored_channel(cpp_client, x::telem::TIMESTAMP_T);
    const auto data = create_stored_channel(cpp_client);

    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;

    const std::string names = stamps.name + "\n" + data.name;
    uint32_t keys[2] = {0, 0};
    char dtypes[4] = {0};
    const int32_t code = synnax_channel_retrieve_keys(
        client,
        names.c_str(),
        2,
        keys,
        dtypes,
        sizeof(dtypes),
        &err
    );
    EXPECT_EQ(code, SYNNAX_CODE_VALIDATION);
    EXPECT_STREQ(err.type, "sy.validation");
    EXPECT_NE(std::strstr(err.message, "out_dtypes too small"), nullptr);

    synnax_client_close(client);
}

/// @brief it should resolve keys when the optional out_dtypes output is null.
TEST(ClibChannel, testRetrievesWithNullOptionalOutput) {
    auto cpp_client = new_test_client();
    const auto stamps = create_stored_channel(cpp_client, x::telem::TIMESTAMP_T);
    const auto data = create_stored_channel(cpp_client);

    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;

    const std::string names = stamps.name + "\n" + data.name;
    uint32_t keys[2] = {0, 0};
    const int32_t code = synnax_channel_retrieve_keys(
        client,
        names.c_str(),
        2,
        keys,
        nullptr,
        0,
        &err
    );
    ASSERT_EQ(code, OK) << err.message;
    EXPECT_EQ(keys[0], stamps.key);
    EXPECT_EQ(keys[1], data.key);

    synnax_client_close(client);
}

/// @brief it should fill a raw 644-byte buffer, as LabVIEW passes it, so the code,
/// type, and message can be read back at their fixed offsets.
TEST(ClibChannel, testRetrieveFillsErrorByteBufferForLabVIEW) {
    uint8_t buf[644] = {0};
    uint32_t keys[1] = {0};
    const int32_t code = synnax_channel_retrieve_keys(
        nullptr,
        "name",
        1,
        keys,
        nullptr,
        0,
        reinterpret_cast<SynnaxError *>(buf)
    );
    EXPECT_EQ(code, SYNNAX_CODE_VALIDATION);
    int32_t err_code = 0;
    std::memcpy(&err_code, buf, sizeof(err_code));
    EXPECT_EQ(err_code, code);
    EXPECT_STREQ(reinterpret_cast<const char *>(buf + 4), "sy.validation");
    EXPECT_STREQ(
        reinterpret_cast<const char *>(buf + 132),
        "null client, names, or out_keys"
    );
}

/// @brief it should reject a channel create with a null client.
TEST(ClibChannel, testCreateWithNullClientReturnsValidationError) {
    SynnaxError err;
    uint32_t keys[1] = {0};
    const uint8_t is_virtual[1] = {0};
    const int32_t code = synnax_channel_create(
        nullptr,
        "ch",
        "float32",
        is_virtual,
        1,
        keys,
        &err
    );
    EXPECT_EQ(code, SYNNAX_CODE_VALIDATION);
    EXPECT_STREQ(err.type, "sy.validation");
}

/// @brief it should reject a create whose count disagrees with the names string.
TEST(ClibChannel, testCreateRejectsCountMismatch) {
    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;

    uint32_t keys[2] = {0, 0};
    const uint8_t is_virtual[2] = {0, 0};
    const int32_t code = synnax_channel_create(
        client,
        "a\nb",
        "timestamp\ntimestamp",
        is_virtual,
        3,
        keys,
        &err
    );
    EXPECT_EQ(code, SYNNAX_CODE_VALIDATION);
    EXPECT_STREQ(err.type, "sy.validation");

    synnax_client_close(client);
}

/// @brief it should create channels that take one time, write that time and a sample to
/// each, and store both.
TEST(ClibChannel, testCreatesChannelsThatStoreTheTimeOfTheirGroup) {
    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;

    const std::string names = make_unique_channel_name("a") + "\n" +
                              make_unique_channel_name("b");
    uint32_t keys[2] = {0, 0};
    ASSERT_EQ(
        synnax_channel_create(
            client,
            names.c_str(),
            "float32\nfloat32",
            nullptr,
            2,
            keys,
            &err
        ),
        OK
    ) << err.message;
    ASSERT_NE(keys[0], 0u);
    ASSERT_NE(keys[1], 0u);
    const auto cpp_client = new_test_client();
    const auto created = ASSERT_NIL_P(
        cpp_client.channels.retrieve(std::vector<std::uint32_t>{keys[0], keys[1]})
    );
    ASSERT_EQ(created.size(), 2);
    for (const auto &ch: created) {
        EXPECT_FALSE(ch.is_virtual);
        EXPECT_FALSE(ch.is_index);
        EXPECT_EQ(ch.index, 0);
    }

    const auto now = x::telem::Timestamp::now();
    const int64_t time = now.nanoseconds();
    const auto options = new_writer_options();
    const uint32_t group_size = 2;
    synnax_writer_options_set_channels(options.get(), keys, 2, nullptr);
    synnax_writer_options_set_time_groups(options.get(), keys, &group_size, 1, nullptr);
    synnax_writer_options_set_start(options.get(), time, nullptr);
    SynnaxWriter *writer = nullptr;
    ASSERT_EQ(synnax_writer_open(client, options.get(), &writer, &err), OK)
        << err.message;
    const float samples[2] = {1.5f, 2.5f};
    EXPECT_EQ(
        synnax_writer_write(
            writer,
            0,
            &time,
            keys,
            2,
            samples,
            sizeof(samples),
            1,
            "float32",
            &err
        ),
        OK
    ) << err.message;
    ASSERT_EQ(synnax_writer_close(writer, &err), OK) << err.message;

    for (size_t i = 0; i < 2; i++) {
        SCOPED_TRACE(keys[i]);
        auto iter = ASSERT_NIL_P(cpp_client.telem.open_iterator({
            .channels = {keys[i]},
            .bounds = {now, now + x::telem::SECOND},
        }));
        ASSERT_TRUE(ASSERT_NIL_P(iter.seek_ge(now)));
        ASSERT_TRUE(ASSERT_NIL_P(iter.next(x::telem::SECOND)));
        ASSERT_TRUE(iter.value.contains(keys[i]));
        EXPECT_EQ(iter.value.at<float>(keys[i], 0), samples[i]);
        EXPECT_NIL(iter.close());
    }

    synnax_client_close(client);
}

/// @brief it should create a virtual channel beside a stored one.
TEST(ClibChannel, testCreatesVirtualChannelBesideStoredOne) {
    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;

    const std::string names = make_unique_channel_name("live") + "\n" +
                              make_unique_channel_name("stored");
    uint32_t keys[2] = {0, 0};
    const uint8_t is_virtual[2] = {1, 0};
    ASSERT_EQ(
        synnax_channel_create(
            client,
            names.c_str(),
            "float32\nfloat32",
            is_virtual,
            2,
            keys,
            &err
        ),
        OK
    ) << err.message;
    const auto cpp_client = new_test_client();
    const auto created = ASSERT_NIL_P(
        cpp_client.channels.retrieve(std::vector<std::uint32_t>{keys[0], keys[1]})
    );
    ASSERT_EQ(created.size(), 2);
    for (const auto &ch: created)
        EXPECT_EQ(ch.is_virtual, ch.key == keys[0]);

    synnax_client_close(client);
}

/// @brief it should reject a create with a count of zero.
TEST(ClibChannel, testCreateRejectsZeroCount) {
    SynnaxError err;
    SynnaxClient *client = open_test_client(&err);
    ASSERT_NE(client, nullptr) << err.message;

    uint32_t keys[1] = {0};
    const uint8_t is_virtual[1] = {0};
    const int32_t
        code = synnax_channel_create(client, "", "", is_virtual, 0, keys, &err);
    EXPECT_EQ(code, SYNNAX_CODE_VALIDATION);
    EXPECT_STREQ(err.type, "sy.validation");
    EXPECT_NE(std::strstr(err.message, "at least one channel"), nullptr);

    synnax_client_close(client);
}
}
