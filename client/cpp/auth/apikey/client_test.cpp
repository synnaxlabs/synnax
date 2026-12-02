// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>

#include "gtest/gtest.h"

#include "client/cpp/auth/apikey/apikey.h"
#include "freighter/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "core/pkg/transport/grpc/auth/auth.pb.h"

namespace synnax::auth::apikey {
namespace {
Client client_with(
    std::unique_ptr<CreateClient> create,
    std::unique_ptr<RetrieveClient> retrieve = nullptr
) {
    return Client(std::move(create), std::move(retrieve), nullptr);
}
}

/// @brief it should fail to create a key when the Core returns a key that is not a
/// UUID.
TEST(TestAPIKeyClient, CreateRejectsNonUUIDKey) {
    grpc::auth::APIKeyCreateResponse res;
    res.set_token("syk_token");
    res.mutable_key()->set_key("not-a-uuid");
    const auto client = client_with(
        std::make_unique<freighter::testutil::UnaryClient<
            grpc::auth::APIKeyCreateRequest,
            grpc::auth::APIKeyCreateResponse>>(res, x::errors::NIL)
    );
    ASSERT_OCCURRED_AS_P(client.create("bad"), x::uuid::INVALID);
}

/// @brief it should send the secret only when one is given.
TEST(TestAPIKeyClient, CreateSendsSecret) {
    grpc::auth::APIKeyCreateResponse res;
    res.mutable_key()->set_key(x::uuid::create().to_string());
    auto transport = std::make_unique<freighter::testutil::UnaryClient<
        grpc::auth::APIKeyCreateRequest,
        grpc::auth::APIKeyCreateResponse>>(
        std::vector{res, res},
        std::vector{x::errors::NIL, x::errors::NIL}
    );
    const auto *sent = transport.get();
    const auto client = client_with(std::move(transport));
    const std::string secret(32, 's');
    ASSERT_NIL_P(client.create("with secret", {}, secret));
    ASSERT_NIL_P(client.create("plain"));
    ASSERT_EQ(sent->requests[0].secret(), secret);
    ASSERT_TRUE(sent->requests[1].secret().empty());
}

/// @brief it should fail to list keys when one has a key that is not a UUID.
TEST(TestAPIKeyClient, RetrieveRejectsNonUUIDKey) {
    grpc::auth::APIKeyRetrieveResponse res;
    res.add_keys()->set_key(x::uuid::create().to_string());
    res.add_keys()->set_key("not-a-uuid");
    const auto client = client_with(
        nullptr,
        std::make_unique<freighter::testutil::UnaryClient<
            grpc::auth::APIKeyRetrieveRequest,
            grpc::auth::APIKeyRetrieveResponse>>(res, x::errors::NIL)
    );
    ASSERT_OCCURRED_AS_P(client.retrieve(), x::uuid::INVALID);
}

/// @brief it should read the expiry of each key.
TEST(TestAPIKeyClient, RetrieveReadsExpiry) {
    grpc::auth::APIKeyRetrieveResponse res;
    auto *expiring = res.add_keys();
    expiring->set_key(x::uuid::create().to_string());
    expiring->set_expires(42);
    auto *never = res.add_keys();
    never->set_key(x::uuid::create().to_string());
    never->set_expires(x::telem::TIME_STAMP_MAX.nanoseconds());
    const auto client = client_with(
        nullptr,
        std::make_unique<freighter::testutil::UnaryClient<
            grpc::auth::APIKeyRetrieveRequest,
            grpc::auth::APIKeyRetrieveResponse>>(res, x::errors::NIL)
    );
    const auto keys = ASSERT_NIL_P(client.retrieve());
    ASSERT_EQ(keys.size(), 2);
    ASSERT_EQ(keys[0].expires, x::telem::TimeStamp(42));
    ASSERT_EQ(keys[1].expires, x::telem::TIME_STAMP_MAX);
}
}
