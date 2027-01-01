// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <optional>
#include <string>
#include <vector>

#include <include/gtest/gtest.h>

#include "client/cpp/rack/json.gen.h"
#include "client/cpp/rack/proto.gen.h"
#include "client/cpp/rack/types.gen.h"
#include "x/cpp/json/json.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::rack {
const std::vector<std::string> KNOWN = {INTEGRATION_NI};

/// @brief it should drop an integration that no member has when it parses JSON.
TEST(TypesTests, testParseDropsUnknownIntegration) {
    const x::json::Parser parser(
        x::json::json{{"key", 1}, {"name", "r"}, {"integrations", {"ni", "future"}}}
    );
    const auto r = Rack::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(r.integrations, KNOWN);
}

/// @brief it should drop an integration that no member has when it reads protobuf.
TEST(TypesTests, testFromProtoDropsUnknownIntegration) {
    ::service::rack::pb::Rack pb;
    pb.add_integrations("ni");
    pb.add_integrations("future");
    const auto r = ASSERT_NIL_P(Rack::from_proto(pb));
    ASSERT_EQ(r.integrations, KNOWN);
}

/// @brief it should drop an integration that no member has from a protobuf filter.
TEST(TypesTests, testIntegrationContainsFromProtoDropsUnknown) {
    ::service::rack::pb::IntegrationContains pb;
    pb.mutable_any()->add_values("ni");
    pb.mutable_any()->add_values("future");
    const auto c = ASSERT_NIL_P(integration_contains_from_proto(pb));
    ASSERT_EQ(c.any, std::make_optional(KNOWN));
}
}
