// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <fstream>
#include <string>
#include <vector>

#include "gtest/gtest.h"
#include "nlohmann/json.hpp"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"

#include "arc/cpp/runtime/testutil/compile.h"
#include "arc/cpp/runtime/testutil/harness.h"

namespace arc::runtime {
namespace {
/// @returns the lines of source as one text.
std::string join_lines(const nlohmann::json &source) {
    std::string text;
    for (const auto &line: source)
        text += line.get<std::string>() + "\n";
    return text;
}
}

/// @brief it should not run a function whose argument has a runtime error, as the Go
/// runtime does not. A Go spec runs the same programs.
TEST(RuntimeErrorsTest, GivesTheResultsOfTheGoRuntime) {
    const std::string path = "arc/testdata/runtime_errors.json";
    std::ifstream file(path);
    ASSERT_TRUE(file.is_open()) << path;
    const auto data = nlohmann::json::parse(file);
    const auto prelude = join_lines(data["prelude"]);
    ASSERT_FALSE(data["programs"].empty());

    const auto client = new_test_client();
    const testutil::Channels channels(
        client,
        {{"x", x::telem::FLOAT64_T}, {"out", x::telem::FLOAT64_T}}
    );
    for (const auto &program: data["programs"]) {
        SCOPED_TRACE(program["name"].get<std::string>());
        testutil::Harness harness(
            client,
            channels.substitute(prelude + join_lines(program["source"]))
        );
        const auto &inputs = program["inputs"];
        for (size_t i = 0; i < inputs.size(); i++) {
            SCOPED_TRACE("step " + std::to_string(i));
            harness.ingest(
                channels.key("x"),
                x::telem::Series(inputs[i].get<std::vector<double>>())
            );
            harness.tick(static_cast<int64_t>(i + 1) * x::telem::MILLISECOND);
            const auto frame = harness.flush();
            std::vector<double> written;
            for (const auto &[key, series]: frame)
                if (key == channels.key("out"))
                    for (const auto sample: series.values<double>())
                        written.push_back(sample);
            EXPECT_EQ(written, program["expected"][i].get<std::vector<double>>());
        }
    }
}

/// @brief it should not change the authority when the argument has a runtime error.
TEST(RuntimeErrorsTest, KeepsTheAuthorityOnAnArgumentWithAnError) {
    const auto client = new_test_client();
    const testutil::Channels channels(
        client,
        {{"x", x::telem::FLOAT64_T}, {"out", x::telem::FLOAT64_T}}
    );
    testutil::Harness harness(
        client,
        channels.substitute(
            "u8(%x%) -> set_authority(value=100 / u8(%x%), channel=%out%)"
        )
    );
    harness.ingest(channels.key("x"), x::telem::Series(0.0));
    harness.tick(x::telem::MILLISECOND);
    EXPECT_TRUE(harness.flush_authority().empty());
    harness.drain();
    harness.ingest(channels.key("x"), x::telem::Series(5.0));
    harness.tick(2 * x::telem::MILLISECOND);
    const auto changes = harness.flush_authority();
    ASSERT_EQ(changes.size(), 1);
    EXPECT_EQ(changes[0].authority, 20);
}
}
