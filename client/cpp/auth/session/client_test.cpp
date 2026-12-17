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

#include "client/cpp/auth/session/session.h"
#include "freighter/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "core/pkg/transport/grpc/auth/auth.pb.h"

namespace synnax::auth::session {
namespace {
using MockDeleteClient = freighter::testutil::
    UnaryClient<grpc::auth::SessionDeleteRequest, google::protobuf::Empty>;
}

/// @brief it should send the keys of the sessions to end.
TEST(TestSessionClient, DeleteSendsKeys) {
    auto mock = std::make_unique<MockDeleteClient>(
        google::protobuf::Empty(),
        x::errors::NIL
    );
    const auto *del = mock.get();
    const Client client(std::move(mock));
    const auto a = x::uuid::create();
    const auto b = x::uuid::create();
    ASSERT_NIL(client.del({a, b}));
    ASSERT_EQ(del->requests.size(), 1);
    ASSERT_EQ(del->requests[0].keys(0), a.to_string());
    ASSERT_EQ(del->requests[0].keys(1), b.to_string());
}

/// @brief it should return the error of the Core.
TEST(TestSessionClient, DeleteReturnsError) {
    const Client client(
        std::make_unique<MockDeleteClient>(google::protobuf::Empty(), ERR_ACCESS_DENIED)
    );
    ASSERT_OCCURRED_AS(client.del({x::uuid::create()}), ERR_ACCESS_DENIED);
}
}
