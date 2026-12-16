// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstddef>
#include <cstring>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "client/clib/internal.h"
#include "client/clib/synnax.h"
#include "client/clib/testutil/testutil.h"
#include "client/cpp/testutil/testutil.h"
#include "freighter/cpp/grpc/testutil/server.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::clib {
/// @brief it should keep the SynnaxError byte layout the LabVIEW Array Data Pointer
/// parse depends on: 644 bytes, code at 0, type at 4, message at 132.
TEST(ClibError, testSynnaxErrorLayoutMatchesLabVIEWContract) {
    EXPECT_EQ(sizeof(SynnaxError), 644u);
    EXPECT_EQ(offsetof(SynnaxError, code), 0u);
    EXPECT_EQ(offsetof(SynnaxError, type), 4u);
    EXPECT_EQ(offsetof(SynnaxError, message), 132u);
}

/// @brief it should split a '\n'-delimited string into its tokens.
TEST(ClibInternal, testSplitNewlinesSplitsTokens) {
    const std::vector<std::string> expected = {"a", "b", "c"};
    EXPECT_EQ(split_newlines("a\nb\nc"), expected);
}

/// @brief it should return a single token when there is no delimiter.
TEST(ClibInternal, testSplitNewlinesSingleToken) {
    const std::vector<std::string> expected = {"abc"};
    EXPECT_EQ(split_newlines("abc"), expected);
}

/// @brief it should return an empty vector for an empty or null string.
TEST(ClibInternal, testSplitNewlinesEmptyAndNull) {
    EXPECT_TRUE(split_newlines("").empty());
    EXPECT_TRUE(split_newlines(nullptr).empty());
}

/// @brief it should preserve empty tokens between consecutive delimiters.
TEST(ClibInternal, testSplitNewlinesPreservesEmptyTokens) {
    const std::vector<std::string> expected = {"a", "", "b"};
    EXPECT_EQ(split_newlines("a\n\nb"), expected);
}

/// @brief it should return a non-empty version string.
TEST(ClibClient, testReturnsNonEmptyVersion) {
    const char *version = synnax_client_version();
    ASSERT_NE(version, nullptr);
    EXPECT_GT(std::strlen(version), 0u);
}

/// @brief it should reject a client open with a null out_client pointer.
TEST(ClibClient, testOpenWithNullOutClientReturnsValidationError) {
    SynnaxError err;
    const int32_t code = synnax_client_open(
        "localhost",
        9090,
        "synnax",
        "seldon",
        nullptr,
        0,
        0,
        0,
        nullptr,
        &err
    );
    EXPECT_NE(code, OK);
    EXPECT_EQ(err.code, code);
    EXPECT_STREQ(err.type, "sy.validation");
}

/// @brief it should tolerate a null error pointer on a failing client open.
TEST(ClibClient, testOpenWithNullErrorDoesNotCrash) {
    EXPECT_NE(
        synnax_client_open(
            "localhost",
            9090,
            "synnax",
            "seldon",
            nullptr,
            1,
            0,
            0,
            nullptr,
            nullptr
        ),
        OK
    );
}

/// @brief it should safely ignore a close on a null client.
TEST(ClibClient, testCloseClientOnNullIsSafe) {
    synnax_client_close(nullptr);
}

/// @brief it should connect to the local test cluster and return a handle.
TEST(ClibClient, testConnectsToLocalCluster) {
    SynnaxError err;
    SynnaxClient *client = nullptr;
    const auto cfg = test_client_config();
    const int32_t code = synnax_client_open(
        cfg.host.c_str(),
        cfg.port,
        "synnax",
        "seldon",
        nullptr,
        1,
        0,
        0,
        &client,
        &err
    );
    ASSERT_EQ(code, OK) << err.message;
    ASSERT_NE(client, nullptr);
    synnax_client_close(client);
}

/// @brief it should use TLS when insecure is 0, so it fails with the no_tls error
/// against a Core without TLS.
TEST(ClibClient, OpenUsesTLSByDefault) {
    const freighter::grpc::testutil::Server server;
    SynnaxError err;
    SynnaxClient *client = nullptr;
    const int32_t code = synnax_client_open(
        "127.0.0.1",
        server.port,
        "synnax",
        "seldon",
        nullptr,
        0,
        0,
        0,
        &client,
        &err
    );
    EXPECT_NE(code, OK);
    EXPECT_EQ(client, nullptr);
    EXPECT_STREQ(err.type, "freighter.unreachable.no_tls");
}

/// @brief it should connect with an API key in place of a username and password.
TEST(ClibClient, ConnectsWithAPIKey) {
    auto admin = new_test_client();
    const auto created = ASSERT_NIL_P(admin.api_keys.create("clib"));
    SynnaxError err;
    SynnaxClient *client = nullptr;
    const auto cfg = test_client_config();
    const int32_t code = synnax_client_open(
        cfg.host.c_str(),
        cfg.port,
        nullptr,
        nullptr,
        created.token.c_str(),
        1,
        0,
        0,
        &client,
        &err
    );
    ASSERT_EQ(code, OK) << err.message;
    ASSERT_NE(client, nullptr);
    synnax_client_close(client);
    ASSERT_NIL(admin.api_keys.del({created.key.key}));
}

/// @brief it should reject an API key given alongside a username and password.
TEST(ClibClient, OpenWithAPIKeyAndPasswordReturnsValidationError) {
    SynnaxError err;
    SynnaxClient *client = nullptr;
    const int32_t code = synnax_client_open(
        "localhost",
        9090,
        "synnax",
        "seldon",
        "syk_key",
        0,
        0,
        0,
        &client,
        &err
    );
    EXPECT_NE(code, OK);
    EXPECT_EQ(client, nullptr);
    EXPECT_STREQ(err.type, "sy.validation");
}

/// @brief it should report a connection error and leave out_client null (without
/// leaking) when the target cluster is unreachable.
TEST(ClibClient, testOpenAgainstUnreachableClusterReturnsError) {
    SynnaxError err;
    SynnaxClient *client = nullptr;
    const int32_t code = synnax_client_open(
        "localhost",
        59999,
        "synnax",
        "seldon",
        nullptr,
        0,
        1,
        0,
        &client,
        &err
    );
    EXPECT_NE(code, OK);
    EXPECT_EQ(client, nullptr);
}
}
