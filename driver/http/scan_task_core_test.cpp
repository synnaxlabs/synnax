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

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/http/scan_task.h"
#include "driver/http/testutil/server.h"

namespace driver::http {
/// @brief it should send the request of a read endpoint once, and answer with the
/// response as a person reads it and the shapes of its JSON documents, with the
/// constant flag of each field and the containers that the Core infers.
TEST(HTTPScanTaskCore, SampleReturnsShapes) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::GET,
                .path = "/data",
                .response_body = R"({"pressure":1.5,"tags":[]})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "HTTP Scanner";
    const auto ctx = std::make_shared<task::MockContext>(
        std::make_shared<synnax::Synnax>(new_test_client())
    );
    Scanner scanner(ctx, task, std::make_shared<Processor>());
    synnax::task::Command cmd;
    cmd.type = SAMPLE_CMD_TYPE;
    cmd.key = "cmd-1";
    cmd.args = {
        {"connection",
         {{"base_url", server.base_url()},
          {"timeout_ms", 1000},
          {"verify_ssl", false}}},
        {"endpoint", {{"method", "GET"}, {"path", "/data"}}},
    };

    EXPECT_TRUE(scanner.exec(cmd, task, ctx));
    ASSERT_EQ(ctx->statuses.size(), 1);
    const auto &status = ctx->statuses.back();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.message, "Sampled endpoint");
    EXPECT_EQ(status.details.cmd, "cmd-1");
    ASSERT_TRUE(status.details.data.has_value());
    const x::json::json data = status.details.data.value();
    EXPECT_EQ(
        data["samples"],
        x::json::json::array({{
            {"format", "json"},
            {"payload", R"({"pressure":1.5,"tags":[]})"},
            {"truncated", false},
        }})
    );
    ASSERT_EQ(data["shapes"].size(), 1);
    ASSERT_EQ(data["shapes"][0]["fields"].size(), 1);
    EXPECT_EQ(data["shapes"][0]["fields"][0]["pointer"], "/pressure");
    EXPECT_EQ(data["shapes"][0]["fields"][0]["constant"], true);
    EXPECT_EQ(
        data["shapes"][0]["containers"],
        x::json::json::array({{{"pointer", "/tags"}, {"optional", false}}})
    );
    server.stop();
}
}
