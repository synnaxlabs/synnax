// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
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

    std::pair<Response, x::errors::Error> send_with(
        const std::string &,
        google::protobuf::Empty &,
        const freighter::SendOptions &
    ) override {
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
    const auto res = ASSERT_NIL_P(send(99, "0.63.0"));
    EXPECT_EQ(res.channels(0).concurrency(), 99);
}

/// @brief a unary transport that finds the Core unreachable.
class Unreachable final
    : public freighter::UnaryClient<google::protobuf::Empty, Response> {
public:
    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<Response, x::errors::Error> send_with(
        const std::string &,
        google::protobuf::Empty &,
        const freighter::SendOptions &
    ) override {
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
    const auto res = ASSERT_NIL_P(send(::x::control::pb::CONCURRENCY_SHARED, "0.61.2"));
    EXPECT_EQ(res.channels_size(), 1);
}

/// @brief a unary transport that keeps the options of the last send and answers with a
/// channel this client does not know.
class Recording final
    : public freighter::UnaryClient<google::protobuf::Empty, Response> {
public:
    freighter::SendOptions opts;

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<Response, x::errors::Error> send_with(
        const std::string &,
        google::protobuf::Empty &,
        const freighter::SendOptions &opts
    ) override {
        this->opts = opts;
        Response res;
        res.add_channels()->set_concurrency(
            static_cast<::x::control::pb::Concurrency>(99)
        );
        return {res, x::errors::NIL};
    }
};

/// @brief it should pass the per-call options to the inner transport and check the
/// reply.
TEST(Checked, PassesSendOptionsAndChecksTheReply) {
    auto versions = std::make_shared<Versions>("0.63.0");
    versions->set_core("0.61.2");
    auto inner = std::make_unique<Recording>();
    const auto *recording = inner.get();
    Checked<google::protobuf::Empty, Response> client(std::move(inner), versions);
    google::protobuf::Empty req;
    const auto deadline = std::chrono::system_clock::now() + std::chrono::seconds(5);
    const auto [_, err] = client.send_with(
        "/channel/retrieve",
        req,
        {.deadline = deadline, .params = {{"key", "value"}}}
    );
    EXPECT_TRUE(err.matches(x::errors::DECODE));
    EXPECT_EQ(recording->opts.deadline, deadline);
    EXPECT_EQ(recording->opts.params.at("key"), "value");
}
}
