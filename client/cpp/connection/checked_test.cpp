// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <string>
#include <utility>

#include "google/protobuf/empty.pb.h"
#include "gtest/gtest.h"

#include "client/cpp/connection/checked.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/testutil/testutil.h"

#include "core/pkg/api/channel/pb/channel.pb.h"

namespace synnax::connection {
namespace {
using Response = ::api::channel::pb::RetrieveResponse;

/// @brief a unary transport that answers each request with a channel of the given
/// concurrency.
class Reply final : public freighter::UnaryClient<google::protobuf::Empty, Response> {
    int concurrency;

public:
    explicit Reply(const int concurrency): concurrency(concurrency) {}

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<Response, x::errors::Error>
    send(const std::string &, google::protobuf::Empty &) override {
        Response res;
        res.add_channels()->set_concurrency(
            static_cast<::x::control::pb::Concurrency>(this->concurrency)
        );
        return {res, x::errors::NIL};
    }
};

std::pair<Response, x::errors::Error>
send(const int concurrency, const std::string &core) {
    auto versions = std::make_shared<Versions>("0.63.0");
    versions->set_core(core);
    Checked<google::protobuf::Empty, Response> client(
        std::make_unique<Reply>(concurrency),
        versions
    );
    google::protobuf::Empty req;
    return client.send("/channel/retrieve", req);
}
}

/// @brief it should return a DECODE error with both versions for a reply that holds
/// an enum value this client does not know when the Core is at another version.
TEST(Checked, FailsAnUnknownReplyFromAnotherVersion) {
    const auto [_, err] = send(99, "0.61.2");
    EXPECT_TRUE(err.matches(x::errors::DECODE));
    EXPECT_NE(
        err.data().find("the Core is at 0.61.2 and this client is at 0.63.0"),
        std::string::npos
    ) << err.data();
}

/// @brief it should pass the reply unchanged when the Core is at the same version.
TEST(Checked, PassesAReplyFromTheSameVersion) {
    const auto [res, err] = send(99, "0.63.0");
    EXPECT_NIL(err);
    EXPECT_EQ(res.channels(0).concurrency(), 99);
}

/// @brief a unary transport that finds the Core unreachable.
class Unreachable final
    : public freighter::UnaryClient<google::protobuf::Empty, Response> {
public:
    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<Response, x::errors::Error>
    send(const std::string &, google::protobuf::Empty &) override {
        return {Response(), freighter::UNREACHABLE};
    }
};

/// @brief it should forget the version of the Core when the Core is unreachable, since
/// it can come back at another version.
TEST(Checked, ForgetsTheCoreVersionWhenTheCoreIsUnreachable) {
    auto versions = std::make_shared<Versions>("0.63.0");
    versions->set_core("0.63.0");
    Checked<google::protobuf::Empty, Response> client(
        std::make_unique<Unreachable>(),
        versions
    );
    google::protobuf::Empty req;
    const auto [_, err] = client.send("/channel/retrieve", req);
    EXPECT_TRUE(err.matches(freighter::UNREACHABLE));
    EXPECT_TRUE(versions->skewed());
}

/// @brief it should pass a reply with only known values from another version.
TEST(Checked, PassesAKnownReplyFromAnotherVersion) {
    const auto [res, err] = send(::x::control::pb::CONCURRENCY_SHARED, "0.61.2");
    EXPECT_NIL(err);
    EXPECT_EQ(res.channels_size(), 1);
}
}
