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
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/scale/scale.h"
#include "client/cpp/scale/testutil/testutil.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/common/input.h"
#include "driver/errors/errors.h"

namespace driver::common {
namespace {
using synnax::scale::testutil::line;
using synnax::scale::testutil::Transport;

/// @brief returns an input that fills a channel of type dt named name.
Input input(
    const std::string &name,
    const x::telem::DataType &dt,
    const std::optional<synnax::scale::Key> scale = std::nullopt
) {
    return {.ch = {.name = name, .data_type = dt}, .scale = scale};
}
}

/// @brief it should give the curve of its scale to each input that names one, and read
/// those inputs as float64.
TEST(TestBindCurves, testBindsEachScaledInput) {
    const auto twice = line(2);
    const auto triple = line(3);
    const auto client = std::make_shared<Transport>(
        std::vector<synnax::scale::Scale>{triple, twice}
    );
    std::vector inputs{
        input("a", x::telem::INT16_T, twice.key),
        input("b", x::telem::INT16_T),
        input("c", x::telem::FLOAT32_T, triple.key),
    };
    ASSERT_NIL(bind_curves(synnax::scale::Client(client), inputs));
    EXPECT_EQ(std::get<x::curve::LinearCurve>(inputs[0].curve.value()).slope, 2);
    EXPECT_FALSE(inputs[1].curve.has_value());
    EXPECT_EQ(std::get<x::curve::LinearCurve>(inputs[2].curve.value()).slope, 3);
    EXPECT_EQ(inputs[0].read_type(), x::telem::FLOAT64_T);
    EXPECT_EQ(inputs[1].read_type(), x::telem::INT16_T);
    EXPECT_EQ(inputs[2].read_type(), x::telem::FLOAT64_T);
}

/// @brief it should send no request when no input names a scale.
TEST(TestBindCurves, testSendsNoRequestWithNoScale) {
    const auto client = std::make_shared<Transport>(
        std::vector<synnax::scale::Scale>{}
    );
    std::vector inputs{input("a", x::telem::STRING_T)};
    ASSERT_NIL(bind_curves(synnax::scale::Client(client), inputs));
    EXPECT_EQ(client->requests, 0);
}

/// @brief it should name the channel whose scale does not exist.
TEST(TestBindCurves, testRefusesAMissingScale) {
    const auto client = std::make_shared<Transport>(
        std::vector<synnax::scale::Scale>{}
    );
    std::vector inputs{input("PT-1", x::telem::FLOAT32_T, x::uuid::create())};
    ASSERT_OCCURRED_AS(
        bind_curves(synnax::scale::Client(client), inputs),
        errors::CONFIGURATION_ERROR
    );
}

/// @brief it should refuse a scale on a channel that does not hold numbers.
TEST(TestBindCurves, testRefusesAChannelWithNoNumbers) {
    const auto twice = line(2);
    for (const auto &dt:
         {x::telem::STRING_T, x::telem::BOOLEAN_T, x::telem::TIMESTAMP_T}) {
        const auto client = std::make_shared<Transport>(
            std::vector<synnax::scale::Scale>{twice}
        );
        std::vector inputs{input("PT-1", dt, twice.key)};
        const auto err = bind_curves(synnax::scale::Client(client), inputs);
        ASSERT_MATCHES(err, errors::CONFIGURATION_ERROR);
        EXPECT_EQ(
            err.data(),
            "Channel PT-1 has a scale, but its data type is " + dt.name() +
                ". Pick a channel that holds numbers, or remove the scale."
        );
    }
}

/// @brief it should return the error of the retrieve.
TEST(TestBindCurves, testReturnsTheRetrieveError) {
    const auto client = std::make_shared<Transport>(
        std::vector<synnax::scale::Scale>{},
        freighter::UNREACHABLE
    );
    std::vector inputs{input("PT-1", x::telem::FLOAT32_T, x::uuid::create())};
    ASSERT_OCCURRED_AS(
        bind_curves(synnax::scale::Client(client), inputs),
        freighter::UNREACHABLE
    );
}
}
