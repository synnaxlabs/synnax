// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "x/cpp/testutil/testutil.h"

#include "arc/cpp/program/program.h"

namespace arc::program {
/// @brief it should correctly round-trip Program through protobuf
TEST(ProgramTest, testProgramProtobufRoundTrip) {
    Program original;

    ir::Node node;
    node.key = "test_node";
    node.type = "multiply";
    original.nodes.push_back(node);

    original.wasm = {0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00};

    original.output_memory_bases["output1"] = 1024;
    original.output_memory_bases["output2"] = 2048;

    const auto pb = ASSERT_NIL_P(original.to_proto());
    const auto reconstructed = ASSERT_NIL_P(Program::from_proto(pb));

    ASSERT_EQ(reconstructed.nodes.size(), 1);
    ASSERT_EQ(reconstructed.nodes[0].key, "test_node");
    ASSERT_EQ(reconstructed.wasm.size(), 8);
    ASSERT_EQ(reconstructed.wasm[0], 0x00);
    ASSERT_EQ(reconstructed.output_memory_bases.size(), 2);
    ASSERT_EQ(reconstructed.output_memory_bases.at("output1"), 1024);
    ASSERT_EQ(reconstructed.output_memory_bases.at("output2"), 2048);
}

/// @brief it should round-trip the time groups of a Program through protobuf and JSON.
TEST(ProgramTest, testTimeGroupsRoundTrip) {
    Program original;
    original.time_groups = std::vector<ir::TimeGroup>{{.channels = {3, 5}}};
    original.wasm = {0x00, 0x61};

    const auto pb = ASSERT_NIL_P(original.to_proto());
    ASSERT_EQ(pb.time_groups().values_size(), 1);
    EXPECT_EQ(pb.wasm().size(), 2);
    const auto from_pb = ASSERT_NIL_P(Program::from_proto(pb));
    ASSERT_TRUE(from_pb.time_groups.has_value());
    ASSERT_EQ(from_pb.time_groups.value().size(), 1);
    EXPECT_EQ(
        from_pb.time_groups.value().at(0).channels,
        std::vector<std::uint32_t>({3, 5})
    );
    EXPECT_EQ(from_pb.wasm.size(), 2);

    x::json::Parser parser(original.to_json());
    const auto from_json = Program::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_TRUE(from_json.time_groups.has_value());
    ASSERT_EQ(from_json.time_groups.value().size(), 1);
    EXPECT_EQ(
        from_json.time_groups.value().at(0).channels,
        std::vector<std::uint32_t>({3, 5})
    );
}

/// @brief it should leave the time groups of a Program with none unset through
/// protobuf and JSON.
TEST(ProgramTest, testNoTimeGroupsRoundTrip) {
    Program original;

    const auto pb = ASSERT_NIL_P(original.to_proto());
    EXPECT_FALSE(pb.has_time_groups());
    const auto from_pb = ASSERT_NIL_P(Program::from_proto(pb));
    EXPECT_FALSE(from_pb.time_groups.has_value());

    const auto j = original.to_json();
    EXPECT_FALSE(j.contains("time_groups"));
    x::json::Parser parser(j);
    const auto from_json = Program::parse(parser);
    ASSERT_NIL(parser.error());
    EXPECT_FALSE(from_json.time_groups.has_value());
}
}
