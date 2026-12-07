// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "client/cpp/ni/chassis/json.gen.h"
#include "client/cpp/ni/chassis/proto.gen.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::ni::chassis {
/// @brief it should round trip a chassis through protobuf.
TEST(Chassis, RoundTripsProto) {
    const Chassis chassis{
        .key = x::uuid::create(),
        .rack = 65537,
        .name = "cDAQ-9189",
        .resource_name = "{GUID}",
        .model = "cDAQ-9189",
    };
    const auto pb = ASSERT_NIL_P(chassis.to_proto());
    const auto parsed = ASSERT_NIL_P(Chassis::from_proto(pb));
    ASSERT_EQ(parsed.to_json(), chassis.to_json());
}
}
