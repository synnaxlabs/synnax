// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cmath>
#include <limits>

#include "gtest/gtest.h"

#include "x/cpp/testutil/testutil.h"

#include "driver/common/tare.h"

namespace driver::common {
class TareTests : public ::testing::Test {
protected:
    void SetUp() override {
        synnax::channel::Channel ch1;
        ch1.key = 1;
        ch1.name = "test1";
        ch1.data_type = x::telem::FLOAT64_T;

        synnax::channel::Channel ch2;
        ch2.key = 2;
        ch2.name = "test2";
        ch2.data_type = x::telem::FLOAT32_T;
        channels = {ch1, ch2};

        frame.reserve(2);
        auto series1 = x::telem::Series(x::telem::FLOAT64_T, 2);
        series1.write(10.0);
        series1.write(20.0);
        frame.emplace(1, std::move(series1));

        auto series2 = x::telem::Series(x::telem::FLOAT32_T, 2);
        series2.write(5.0f);
        series2.write(15.0f);
        frame.emplace(2, std::move(series2));
    }

    std::vector<synnax::channel::Channel> channels;
    x::telem::Frame frame;
};

/// @brief it should tare the value of a channel.
TEST_F(TareTests, BasicTare) {
    Tare tare(channels);

    tare.transform(frame);

    ASSERT_EQ(frame.at<double>(1, -1), 20.0);
    ASSERT_EQ(frame.at<float>(2, -1), 15.0f);

    x::json::json::object_t tare_args;
    ASSERT_NIL(tare.tare(tare_args));

    x::telem::Frame new_frame(2);
    new_frame.emplace(1, x::telem::Series(std::vector<double>{30.0, 40.0}));

    new_frame.emplace(2, x::telem::Series(std::vector<float>{25.0f, 35.0f}));

    tare.transform(new_frame);

    // Using averages: avg1 = 35, avg2 = 30
    ASSERT_EQ(new_frame.at<double>(1, 0), -5.0); // 30 - 35
    ASSERT_EQ(new_frame.at<double>(1, 1), 5.0); // 40 - 35
    ASSERT_EQ(new_frame.at<float>(2, 0), -5.0f); // 25 - 30
    ASSERT_EQ(new_frame.at<float>(2, 1), 5.0f); // 35 - 30
}

/// @brief it should keep a tare request until a frame holds a value of the channel.
TEST_F(TareTests, TareWaitsForChannel) {
    Tare tare(channels);
    x::json::json::object_t tare_args = {{"keys", {2}}};
    ASSERT_NIL(tare.tare(tare_args));

    x::telem::Frame other(1);
    other.emplace(1, x::telem::Series(std::vector<double>{10.0}));
    tare.transform(other);
    ASSERT_EQ(other.at<double>(1, 0), 10.0);

    tare.transform(frame);
    ASSERT_EQ(frame.at<float>(2, 0), -5.0f);
    ASSERT_EQ(frame.at<double>(1, 0), 10.0);
}

/// @brief it should tare every channel of a tare all across separate frames.
TEST_F(TareTests, TareAllWaitsForEachChannel) {
    Tare tare(channels);
    x::json::json::object_t tare_args;
    ASSERT_NIL(tare.tare(tare_args));

    x::telem::Frame first(1);
    first.emplace(1, x::telem::Series(std::vector<double>{10.0}));
    tare.transform(first);
    ASSERT_EQ(first.at<double>(1, 0), 0.0);

    tare.transform(frame);
    ASSERT_EQ(frame.at<float>(2, 0), -5.0f);
}

/// @brief it should not tare from an empty series.
TEST_F(TareTests, TareSkipsEmptySeries) {
    Tare tare(channels);
    x::json::json::object_t tare_args;
    ASSERT_NIL(tare.tare(tare_args));

    x::telem::Frame empty(1);
    empty.emplace(1, x::telem::Series(x::telem::FLOAT64_T, 2));
    tare.transform(empty);

    tare.transform(frame);
    ASSERT_EQ(frame.at<double>(1, 0), -5.0);
    ASSERT_EQ(frame.at<double>(1, 1), 5.0);
}

/// @brief it should tare from the finite samples of a series that holds NaN.
TEST_F(TareTests, TareSkipsNaN) {
    Tare tare(channels);
    x::json::json::object_t tare_args = {{"keys", {1}}};
    ASSERT_NIL(tare.tare(tare_args));

    x::telem::Frame first(1);
    first.emplace(1, x::telem::Series(std::vector<double>{10.0, std::nan(""), 20.0}));
    tare.transform(first);
    ASSERT_EQ(first.at<double>(1, 0), -5.0);
    ASSERT_TRUE(std::isnan(first.at<double>(1, 1)));
    ASSERT_EQ(first.at<double>(1, 2), 5.0);

    x::telem::Frame next(1);
    next.emplace(1, x::telem::Series(std::vector<double>{25.0}));
    tare.transform(next);
    ASSERT_EQ(next.at<double>(1, 0), 10.0);
}

/// @brief it should tare from the finite samples of a float32 series that holds NaN.
TEST_F(TareTests, TareSkipsNaNFloat32) {
    Tare tare(channels);
    x::json::json::object_t tare_args = {{"keys", {2}}};
    ASSERT_NIL(tare.tare(tare_args));

    x::telem::Frame first(1);
    first.emplace(2, x::telem::Series(std::vector<float>{10.0f, std::nanf(""), 20.0f}));
    tare.transform(first);
    ASSERT_EQ(first.at<float>(2, 0), -5.0f);
    ASSERT_TRUE(std::isnan(first.at<float>(2, 1)));
    ASSERT_EQ(first.at<float>(2, 2), 5.0f);

    x::telem::Frame next(1);
    next.emplace(2, x::telem::Series(std::vector<float>{25.0f}));
    tare.transform(next);
    ASSERT_EQ(next.at<float>(2, 0), 10.0f);
}

/// @brief it should keep a tare request while a series holds no finite sample.
TEST_F(TareTests, TareWaitsForFiniteSample) {
    Tare tare(channels);
    x::json::json::object_t tare_args = {{"keys", {1}}};
    ASSERT_NIL(tare.tare(tare_args));

    x::telem::Frame first(1);
    first.emplace(
        1,
        x::telem::Series(
            std::vector<double>{std::nan(""), std::numeric_limits<double>::infinity()}
        )
    );
    tare.transform(first);

    x::telem::Frame next(1);
    next.emplace(1, x::telem::Series(std::vector<double>{10.0, 20.0}));
    tare.transform(next);
    ASSERT_EQ(next.at<double>(1, 0), -5.0);
    ASSERT_EQ(next.at<double>(1, 1), 5.0);
}

/// @brief it should tare all channels without taring the index of the frame.
TEST_F(TareTests, TareAllSkipsIndex) {
    Tare tare(channels);
    x::json::json::object_t tare_args;
    ASSERT_NIL(tare.tare(tare_args));
    frame.emplace(3, x::telem::Series(x::telem::Timestamp(100)));
    tare.transform(frame);
    ASSERT_EQ(frame.at<double>(1, 0), -5.0);
    ASSERT_EQ(frame.at<float>(2, 0), -5.0f);
    ASSERT_EQ(frame.at<x::telem::Timestamp>(3, 0), x::telem::Timestamp(100));
}

/// @brief it should tare all channels without taring a non-numeric channel.
TEST_F(TareTests, TareAllSkipsNonNumeric) {
    synnax::channel::Channel str_ch;
    str_ch.key = 4;
    str_ch.data_type = x::telem::STRING_T;
    synnax::channel::Channel ts_ch;
    ts_ch.key = 5;
    ts_ch.data_type = x::telem::TIMESTAMP_T;
    channels.push_back(str_ch);
    channels.push_back(ts_ch);
    Tare tare(channels);
    x::json::json::object_t tare_args;
    ASSERT_NIL(tare.tare(tare_args));
    frame.emplace(4, x::telem::Series(std::vector<std::string>{"a", "b"}));
    frame.emplace(5, x::telem::Series(x::telem::Timestamp(100)));
    tare.transform(frame);
    ASSERT_EQ(frame.at<double>(1, 0), -5.0);
    ASSERT_EQ(frame.at<x::telem::Timestamp>(5, 0), x::telem::Timestamp(100));
}

/// @brief it should reject a tare of a non-numeric channel.
TEST_F(TareTests, TareNonNumericChannel) {
    synnax::channel::Channel str_ch;
    str_ch.key = 4;
    str_ch.data_type = x::telem::STRING_T;
    channels.push_back(str_ch);
    Tare tare(channels);
    x::json::json::object_t tare_args = {{"keys", {4}}};
    ASSERT_OCCURRED_AS(tare.tare(tare_args), x::errors::VALIDATION);
}

/// @brief it should tare only specific channels.
TEST_F(TareTests, TareSpecificChannels) {
    Tare tare(channels);

    tare.transform(frame);

    // Request tare of only channel 1
    x::json::json::object_t tare_args = {{"keys", {1}}};
    ASSERT_NIL(tare.tare(tare_args));

    x::telem::Frame new_frame(2);
    new_frame.emplace(1, x::telem::Series(std::vector<double>{30.0, 40.0}));

    new_frame.emplace(2, x::telem::Series(std::vector<float>{25.0f, 35.0f}));

    tare.transform(new_frame);

    // Only channel 1 should be tared, using average value (35)
    ASSERT_EQ(new_frame.at<double>(1, 0), -5.0); // 30 - 35
    ASSERT_EQ(new_frame.at<double>(1, 1), 5.0); // 40 - 35
    ASSERT_EQ(new_frame.at<float>(2, 0), 25.0f); // Unchanged
    ASSERT_EQ(new_frame.at<float>(2, 1), 35.0f); // Unchanged

    // Subsequent frame should use same tare values
    x::telem::Frame third_frame(2);
    third_frame.emplace(1, x::telem::Series(std::vector<double>{50.0, 60.0}));

    third_frame.emplace(2, x::telem::Series(std::vector<float>{45.0f, 55.0f}));

    tare.transform(third_frame);
    ASSERT_EQ(third_frame.at<double>(1, 0), 15.0); // 50 - 35
    ASSERT_EQ(third_frame.at<double>(1, 1), 25.0); // 60 - 35
    ASSERT_EQ(third_frame.at<float>(2, 0), 45.0f); // Unchanged
    ASSERT_EQ(third_frame.at<float>(2, 1), 55.0f); // Unchanged
}

/// @brief it should return an error when the channel key is invalid.
TEST_F(TareTests, InvalidChannelKey) {
    Tare tare(channels);

    tare.transform(frame);

    x::json::json::object_t tare_args = {{"keys", {999}}};
    ASSERT_OCCURRED_AS(tare.tare(tare_args), x::errors::VALIDATION);
}

/// @brief it should tare no channel when a tare request names an invalid channel.
TEST_F(TareTests, InvalidChannelKeyTaresNothing) {
    Tare tare(channels);
    x::json::json::object_t tare_args = {{"keys", {1, 999}}};
    ASSERT_OCCURRED_AS(tare.tare(tare_args), x::errors::VALIDATION);
    tare.transform(frame);
    ASSERT_EQ(frame.at<double>(1, 0), 10.0);
    ASSERT_EQ(frame.at<double>(1, 1), 20.0);
}

/// @brief it should correctly tare channels with different data types.
TEST_F(TareTests, TareWithDifferentDataTypes) {
    std::vector<synnax::channel::Channel> channels;

    synnax::channel::Channel ch1;
    ch1.key = 1;
    ch1.name = "int32";
    ch1.data_type = x::telem::INT32_T;

    synnax::channel::Channel ch2;
    ch2.key = 2;
    ch2.name = "float32";
    ch2.data_type = x::telem::FLOAT32_T;

    synnax::channel::Channel ch3;
    ch3.key = 3;
    ch3.name = "float64";
    ch3.data_type = x::telem::FLOAT64_T;

    channels = {ch1, ch2, ch3};

    Tare tare(channels);

    x::telem::Frame frame(3);
    frame.emplace(1, x::telem::Series(std::vector<int32_t>{100, 200}));

    frame.emplace(2, x::telem::Series(std::vector<float>{10.5f, 20.5f}));

    frame.emplace(3, x::telem::Series(std::vector<double>{1000.25, 2000.25}));

    tare.transform(frame);

    x::json::json::object_t tare_args;
    ASSERT_NIL(tare.tare(tare_args));

    x::telem::Frame new_frame(3);
    new_frame.emplace(1, x::telem::Series(std::vector<int32_t>{300, 400}));

    new_frame.emplace(2, x::telem::Series(std::vector<float>{30.5f, 40.5f}));

    new_frame.emplace(3, x::telem::Series(std::vector<double>{3000.25, 4000.25}));

    tare.transform(new_frame);

    // Values should be tared using averages from this frame
    // avg1 = 350, avg2 = 35.5, avg3 = 3500.25
    ASSERT_EQ(new_frame.at<int32_t>(1, 0), -50); // 300 - 350
    ASSERT_EQ(new_frame.at<int32_t>(1, 1), 50); // 400 - 350
    ASSERT_EQ(new_frame.at<float>(2, 0), -5.0f); // 30.5 - 35.5
    ASSERT_EQ(new_frame.at<float>(2, 1), 5.0f); // 40.5 - 35.5
    ASSERT_EQ(new_frame.at<double>(3, 0), -500.0); // 3000.25 - 3500.25
    ASSERT_EQ(new_frame.at<double>(3, 1), 500.0); // 4000.25 - 3500.25

    // Test subsequent frame with same tare values
    x::telem::Frame third_frame(3);
    third_frame.emplace(1, x::telem::Series(std::vector<int32_t>{500, 600}));

    third_frame.emplace(2, x::telem::Series(std::vector<float>{50.5f, 60.5f}));

    third_frame.emplace(3, x::telem::Series(std::vector<double>{5000.25, 6000.25}));

    tare.transform(third_frame);
    ASSERT_EQ(third_frame.at<int32_t>(1, 0), 150); // 500 - 350
    ASSERT_EQ(third_frame.at<int32_t>(1, 1), 250); // 600 - 350
    ASSERT_EQ(third_frame.at<float>(2, 0), 15.0f); // 50.5 - 35.5
    ASSERT_EQ(third_frame.at<float>(2, 1), 25.0f); // 60.5 - 35.5
    ASSERT_EQ(third_frame.at<double>(3, 0), 1500.0); // 5000.25 - 3500.25
    ASSERT_EQ(third_frame.at<double>(3, 1), 2500.0); // 6000.25 - 3500.25
}
}
