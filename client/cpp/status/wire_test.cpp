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
#include <variant>
#include <vector>

#include "google/protobuf/util/message_differencer.h"
#include "gtest/gtest.h"

#include "client/cpp/status/proto.gen.h"
#include "client/cpp/status/status.h"
#include "freighter/cpp/testutil/testutil.h"
#include "x/cpp/json/json.h"
#include "x/cpp/testutil/testutil.h"

#include "core/pkg/api/status/pb/status.pb.h"
#include "core/pkg/transport/grpc/status/status.pb.h"

namespace synnax::status {
namespace {
struct Details {
    std::string device;
    int code = 0;

    static Details parse(x::json::Parser parser) {
        return Details{
            .device = parser.field<std::string>("device"),
            .code = parser.field<int>("code"),
        };
    }

    [[nodiscard]] x::json::json to_json() const {
        return {{"device", this->device}, {"code", this->code}};
    }

    bool operator==(const Details &) const = default;
};

using MockSet = freighter::testutil::
    UnaryClient<grpc::status::SetRequest, grpc::status::SetResponse>;
using MockRetrieve = freighter::testutil::
    UnaryClient<grpc::status::RetrieveRequest, ::api::status::pb::RetrieveResponse>;

template<typename D>
Status<D> sample(D details) {
    return Status<D>{
        .key = "sample",
        .name = "Sample",
        .variant = VARIANT_WARNING,
        .message = "Sample message",
        .description = "Sample description",
        .time = x::telem::Timestamp(12345),
        .details = std::move(details),
        .labels = {x::uuid::UUID::parse("6ba7b810-9dad-11d1-80b4-00c04fd430c8").first},
        .owner = resource::ID{.type = "task", .key = "42"},
    };
}

/// @returns a set response that echoes expected.
grpc::status::SetResponse echo(const std::vector<::service::status::pb::Status> &pbs) {
    grpc::status::SetResponse res;
    for (const auto &pb: pbs)
        *res.add_statuses() = pb;
    return res;
}

Client client_of(
    const std::shared_ptr<MockSet> &set,
    const std::shared_ptr<MockRetrieve> &retrieve = nullptr
) {
    return Client(retrieve, set, nullptr, nullptr);
}

bool same(
    const ::service::status::pb::Status &a,
    const ::service::status::pb::Status &b
) {
    return google::protobuf::util::MessageDifferencer::Equals(a, b);
}
}

/// @brief it should send the proto that to_proto gives for typed details, and read
/// the details back.
TEST(StatusWireTest, SetTypedDetails) {
    auto s = sample(Details{.device = "dev", .code = 7});
    const auto want = ASSERT_NIL_P(s.to_proto());
    auto set = std::make_shared<MockSet>(echo({want}), x::errors::NIL);
    ASSERT_NIL(client_of(set).set(s));
    ASSERT_EQ(set->requests.size(), 1);
    ASSERT_EQ(set->requests[0].statuses_size(), 1);
    EXPECT_TRUE(same(set->requests[0].statuses(0), want));
    EXPECT_EQ(s.details, (Details{.device = "dev", .code = 7}));
    EXPECT_EQ(s.owner, (resource::ID{.type = "task", .key = "42"}));
    EXPECT_EQ(s.time, x::telem::Timestamp(12345));
}

/// @brief it should send no details for null JSON details, as to_proto does.
TEST(StatusWireTest, SetNullDetails) {
    auto s = sample(x::json::json());
    const auto want = ASSERT_NIL_P(s.to_proto());
    ASSERT_FALSE(want.has_details());
    auto set = std::make_shared<MockSet>(echo({want}), x::errors::NIL);
    ASSERT_NIL(client_of(set).set(s));
    ASSERT_EQ(set->requests[0].statuses_size(), 1);
    EXPECT_TRUE(same(set->requests[0].statuses(0), want));
    EXPECT_FALSE(set->requests[0].statuses(0).has_details());
    EXPECT_TRUE(s.details.is_null());
}

/// @brief it should send no details for a status without details, as to_proto does.
TEST(StatusWireTest, SetMonostateDetails) {
    auto s = sample(std::monostate{});
    const auto want = ASSERT_NIL_P(s.to_proto());
    auto set = std::make_shared<MockSet>(echo({want}), x::errors::NIL);
    ASSERT_NIL(client_of(set).set(s));
    EXPECT_TRUE(same(set->requests[0].statuses(0), want));
    EXPECT_FALSE(set->requests[0].statuses(0).has_details());
}

/// @brief it should send each status of a batch as to_proto gives it.
TEST(StatusWireTest, SetBatchTypedDetails) {
    std::vector statuses{
        sample(Details{.device = "a", .code = 1}),
        sample(Details{.device = "b", .code = 2}),
    };
    statuses[1].key = "other";
    const auto want_0 = ASSERT_NIL_P(statuses[0].to_proto());
    const auto want_1 = ASSERT_NIL_P(statuses[1].to_proto());
    auto set = std::make_shared<MockSet>(echo({want_0, want_1}), x::errors::NIL);
    ASSERT_NIL(client_of(set).set(statuses));
    ASSERT_EQ(set->requests[0].statuses_size(), 2);
    EXPECT_TRUE(same(set->requests[0].statuses(0), want_0));
    EXPECT_TRUE(same(set->requests[0].statuses(1), want_1));
    EXPECT_EQ(statuses[1].details, (Details{.device = "b", .code = 2}));
}

/// @brief it should leave the batch at its size when the Core returns more statuses
/// than it was sent.
TEST(StatusWireTest, SetBatchExtraResponseStatuses) {
    std::vector statuses{
        sample(Details{.device = "a", .code = 1}),
        sample(Details{.device = "b", .code = 2}),
    };
    const auto pb = ASSERT_NIL_P(statuses[0].to_proto());
    auto set = std::make_shared<MockSet>(echo({pb, pb, pb}), x::errors::NIL);
    ASSERT_NIL(client_of(set).set(statuses));
    ASSERT_EQ(statuses.size(), 2);
    EXPECT_EQ(statuses[1].details, (Details{.device = "a", .code = 1}));
}

/// @brief it should leave a JSON batch at its size when the Core returns more
/// statuses than it was sent.
TEST(StatusWireTest, SetJSONBatchExtraResponseStatuses) {
    std::vector statuses{sample(x::json::json()), sample(x::json::json())};
    const auto pb = ASSERT_NIL_P(statuses[0].to_proto());
    auto set = std::make_shared<MockSet>(echo({pb, pb, pb}), x::errors::NIL);
    ASSERT_NIL(client_of(set).set(statuses));
    ASSERT_EQ(statuses.size(), 2);
}

/// @brief it should name the status whose variant does not convert.
TEST(StatusWireTest, SetBatchBadVariant) {
    std::vector statuses{sample(Details{})};
    statuses[0].variant = "bogus";
    auto set = std::make_shared<MockSet>();
    const auto err = client_of(set).set(statuses);
    ASSERT_OCCURRED_AS(err, "unrecognized Variant value: bogus");
    EXPECT_NE(err.data().find("status sample: "), std::string::npos);
    EXPECT_TRUE(set->requests.empty());
}

/// @brief it should parse typed details of retrieved statuses.
TEST(StatusWireTest, RetrieveTypedDetails) {
    const auto s = sample(Details{.device = "dev", .code = 3});
    ::api::status::pb::RetrieveResponse res;
    *res.add_statuses() = ASSERT_NIL_P(s.to_proto());
    auto retrieve = std::make_shared<MockRetrieve>(res, x::errors::NIL);
    const auto got = ASSERT_NIL_P(
        client_of(nullptr, retrieve)
            .retrieve<Details>(std::vector<std::string>{"sample"})
    );
    ASSERT_EQ(got.size(), 1);
    EXPECT_EQ(got[0].details, s.details);
    EXPECT_EQ(got[0].key, s.key);
    EXPECT_EQ(got[0].labels, s.labels);
}

/// @brief it should send the name, message, and description of a status as valid UTF-8,
/// alone and in a batch.
TEST(StatusWireTest, SetReplacesInvalidUTF8) {
    auto s = sample(x::json::json());
    s.name = "Pump \xFF";
    s.message = "Read caf\xE9 failed";
    s.description = "Tank \xC3\xA9 \xFF";
    const auto res = echo({ASSERT_NIL_P(sample(x::json::json()).to_proto())});
    auto set = std::make_shared<MockSet>(
        std::vector{res, res},
        std::vector{x::errors::NIL, x::errors::NIL}
    );
    std::vector batch{s};
    ASSERT_NIL(client_of(set).set(s));
    ASSERT_NIL(client_of(set).set(batch));
    ASSERT_EQ(set->requests.size(), 2);
    for (const auto &req: set->requests) {
        ASSERT_EQ(req.statuses_size(), 1);
        EXPECT_EQ(req.statuses(0).name(), "Pump \xEF\xBF\xBD");
        EXPECT_EQ(req.statuses(0).message(), "Read caf\xEF\xBF\xBD failed");
        EXPECT_EQ(req.statuses(0).description(), "Tank \xC3\xA9 \xEF\xBF\xBD");
    }
}

/// @brief it should send the message of a set by key or name as valid UTF-8.
TEST(StatusWireTest, SetByKeyOrNameReplacesInvalidUTF8) {
    auto set = std::make_shared<freighter::testutil::UnaryClient<
        grpc::status::SetByKeyOrNameRequest,
        grpc::status::SetByKeyOrNameResponse>>(
        grpc::status::SetByKeyOrNameResponse(),
        x::errors::NIL
    );
    const Client client(nullptr, nullptr, nullptr, set);
    ASSERT_NIL_P(client.set_by_key_or_name(
        "pump",
        "Bad \xFF",
        VARIANT_WARNING,
        x::telem::Timestamp(1)
    ));
    ASSERT_EQ(set->requests.size(), 1);
    EXPECT_EQ(set->requests[0].message(), "Bad \xEF\xBF\xBD");
}
}
