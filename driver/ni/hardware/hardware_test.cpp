// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <deque>
#include <memory>
#include <optional>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/testutil/testutil.h"

#include "driver/ni/daqmx/mock.h"
#include "driver/ni/hardware/hardware.h"

namespace driver::ni::hardware {
const auto BAD = x::errors::Error(x::errors::VALIDATION, "bad");

namespace {
/// @brief an NI-DAQmx API that reads every sample it is asked for and reports a
/// scripted total of acquired samples. An empty total makes the query fail.
class SkewAPI final : public ni::daqmx::MockAPI {
public:
    std::deque<std::optional<uInt64>> totals;

    int32 ReadAnalogF64(
        TaskHandle,
        const int32 n,
        float64,
        int32,
        float64[],
        uInt32,
        int32 *read,
        bool32 *
    ) override {
        *read = n;
        return 0;
    }

    int32 GetReadTotalSampPerChanAcquired(TaskHandle, uInt64 *data) override {
        const auto total = this->totals.front();
        this->totals.pop_front();
        if (!total) return DAQmxErrorAttrNotSupported;
        *data = *total;
        return 0;
    }

    int32 GetExtendedErrorInfo(char error[], const uInt32 size) override {
        if (error == nullptr) return 1;
        if (size > 0) error[0] = '\0';
        return 0;
    }
};
}

/// @brief it should keep tracking skew after a failed query of the acquired samples.
TEST(AnalogReaderTest, SkewRecoversAfterFailedAcquiredQuery) {
    const auto api = std::make_shared<SkewAPI>();
    api->totals = {10, std::nullopt, 30, 40};
    daqmx::AnalogReader reader(std::make_shared<ni::daqmx::SugaredAPI>(api), nullptr);
    std::vector<double> data(10);
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(reader.read(10, data).error);
    const auto res = reader.read(10, data);
    ASSERT_NIL(res.error);
    EXPECT_EQ(res.skew, 0);
}

/// @brief it should not report a skew while the query of the acquired samples fails.
TEST(AnalogReaderTest, NoSkewDuringFailedAcquiredQueries) {
    const auto api = std::make_shared<SkewAPI>();
    api->totals = {10, std::nullopt, std::nullopt, std::nullopt};
    daqmx::AnalogReader reader(std::make_shared<ni::daqmx::SugaredAPI>(api), nullptr);
    std::vector<double> data(10);
    ASSERT_NIL(reader.read(10, data).error);
    for (int i = 0; i < 3; i++) {
        const auto res = reader.read(10, data);
        ASSERT_NIL(res.error);
        EXPECT_EQ(res.skew, 0);
    }
}

/// @brief it should read each part into the positions of its channels, in the
/// channel layout of one DAQmx task.
TEST(SplitReaderTest, MergesPartsIntoChannelLayout) {
    SplitReader<double> split;
    split.parts.push_back(
        {std::make_unique<mock::Reader<double>>(
             std::vector{x::errors::NIL},
             std::vector{x::errors::NIL},
             std::vector<mock::Reader<double>::ReadResponse>{{.data = {1, 2, 5, 6}}}
         ),
         {0, 2}}
    );
    split.parts.push_back(
        {std::make_unique<mock::Reader<double>>(
             std::vector{x::errors::NIL},
             std::vector{x::errors::NIL},
             std::vector<mock::Reader<double>::ReadResponse>{{.data = {3, 4}}}
         ),
         {1}}
    );
    std::vector<double> data(6);
    ASSERT_NIL(split.read(2, data).error);
    EXPECT_EQ(data, (std::vector<double>{1, 2, 3, 4, 5, 6}));
}

/// @brief it should return the error of the first part that fails to read.
TEST(SplitReaderTest, ReturnsPartReadError) {
    SplitReader<uint8_t> split;
    split.parts.push_back(
        {std::make_unique<mock::Reader<uint8_t>>(
             std::vector{x::errors::NIL},
             std::vector{x::errors::NIL},
             std::vector<mock::Reader<uint8_t>::ReadResponse>{{.data = {1}}}
         ),
         {0}}
    );
    split.parts.push_back(
        {std::make_unique<mock::Reader<uint8_t>>(
             std::vector{x::errors::NIL},
             std::vector{x::errors::NIL},
             std::vector<mock::Reader<uint8_t>::ReadResponse>{{.error = BAD}}
         ),
         {1}}
    );
    std::vector<uint8_t> data(2);
    ASSERT_OCCURRED_AS(split.read(1, data).error, x::errors::VALIDATION);
}

/// @brief it should write to each part the values at the positions of its channels.
TEST(SplitWriterTest, WritesEachPartItsValues) {
    const auto first = std::make_shared<std::vector<std::vector<double>>>();
    const auto second = std::make_shared<std::vector<std::vector<double>>>();
    SplitWriter<double> split;
    split.parts.push_back({std::make_unique<mock::Writer<double>>(first), {0, 2}});
    split.parts.push_back({std::make_unique<mock::Writer<double>>(second), {1}});
    ASSERT_NIL(split.write({1, 2, 3}));
    ASSERT_EQ(first->size(), 1);
    EXPECT_EQ(first->at(0), (std::vector<double>{1, 3}));
    ASSERT_EQ(second->size(), 1);
    EXPECT_EQ(second->at(0), (std::vector<double>{2}));
}

/// @brief it should return the first start error, and stop and abort every part.
TEST(SplitTest, StartsStopsAndAbortsEveryPart) {
    SplitWriter<uint8_t> split;
    auto first = std::make_unique<mock::Writer<uint8_t>>();
    auto second = std::make_unique<mock::Writer<uint8_t>>(
        std::make_shared<std::vector<std::vector<uint8_t>>>(),
        std::vector{BAD}
    );
    const auto *first_ptr = first.get();
    const auto *second_ptr = second.get();
    split.parts.push_back({std::move(first), {0}});
    split.parts.push_back({std::move(second), {1}});
    ASSERT_OCCURRED_AS(split.start(), x::errors::VALIDATION);
    EXPECT_EQ(first_ptr->start_call_count, 1);
    EXPECT_EQ(second_ptr->start_call_count, 1);
    ASSERT_NIL(split.stop());
    EXPECT_EQ(first_ptr->stop_call_count, 1);
    EXPECT_EQ(second_ptr->stop_call_count, 1);
    ASSERT_NIL(split.abort());
    EXPECT_EQ(first_ptr->abort_call_count, 1);
    EXPECT_EQ(second_ptr->abort_call_count, 1);
}
}
