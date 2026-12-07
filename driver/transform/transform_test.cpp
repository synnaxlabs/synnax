// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cmath>

#include "gtest/gtest.h"

#include "x/cpp/testutil/testutil.h"

#include "driver/transform/transform.h"

namespace driver::transform {
class MockTransform final : public Transform {
public:
    explicit MockTransform(bool should_fail = false): should_fail(should_fail) {}

    x::errors::Error transform(x::telem::Frame &frame) override {
        this->called = true;
        if (this->should_fail)
            return x::errors::Error(x::errors::INTERNAL, "Mock transform failed");
        return x::errors::NIL;
    }

    [[nodiscard]] bool was_called() const { return this->called; }

private:
    bool called = false;
    bool should_fail;
};

/// @brief it should correctly execute a chain transform.
TEST(TransformTests, ChainTransform) {
    Chain chain;
    const auto mock1 = std::make_shared<MockTransform>();
    const auto mock2 = std::make_shared<MockTransform>();

    chain.add(mock1);
    chain.add(mock2);

    x::telem::Frame frame;
    ASSERT_NIL(chain.transform(frame));
    ASSERT_TRUE(mock1->was_called());
    ASSERT_TRUE(mock2->was_called());
}

/// @brief it should not call subsequence transforms when a previous transform
/// returns an error.
TEST(TransformTests, ChainTransformFailure) {
    Chain chain;
    const auto mock1 = std::make_shared<MockTransform>();
    const auto mock2 = std::make_shared<MockTransform>(true); // This one will fail
    const auto mock3 = std::make_shared<MockTransform>();
    // This one shouldn't be called

    chain.add(mock1);
    chain.add(mock2);
    chain.add(mock3);

    x::telem::Frame frame;
    ASSERT_OCCURRED_AS(chain.transform(frame), x::errors::INTERNAL);
    ASSERT_TRUE(mock1->was_called());
    ASSERT_TRUE(mock2->was_called());
    ASSERT_FALSE(mock3->was_called());
}

/// @brief it should do nothing in an empty chain.
TEST(TransformTests, EmptyChain) {
    Chain chain;
    x::telem::Frame frame;
    ASSERT_NIL(chain.transform(frame));
}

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

    ASSERT_NIL(tare.transform(frame));

    ASSERT_EQ(frame.at<double>(1, -1), 20.0);
    ASSERT_EQ(frame.at<float>(2, -1), 15.0f);

    x::json::json::object_t tare_args;
    ASSERT_NIL(tare.tare(tare_args));

    x::telem::Frame new_frame(2);
    auto new_series1 = x::telem::Series(x::telem::FLOAT64_T, 2);
    new_series1.write(30.0);
    new_series1.write(40.0);
    new_frame.emplace(1, std::move(new_series1));

    auto new_series2 = x::telem::Series(x::telem::FLOAT32_T, 2);
    new_series2.write(25.0f);
    new_series2.write(35.0f);
    new_frame.emplace(2, std::move(new_series2));

    ASSERT_NIL(tare.transform(new_frame));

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
    auto s1 = x::telem::Series(x::telem::FLOAT64_T, 1);
    s1.write(10.0);
    other.emplace(1, std::move(s1));
    ASSERT_NIL(tare.transform(other));
    ASSERT_EQ(other.at<double>(1, 0), 10.0);

    ASSERT_NIL(tare.transform(frame));
    ASSERT_EQ(frame.at<float>(2, 0), -5.0f);
    ASSERT_EQ(frame.at<double>(1, 0), 10.0);
}

/// @brief it should tare every channel of a tare all across separate frames.
TEST_F(TareTests, TareAllWaitsForEachChannel) {
    Tare tare(channels);
    x::json::json::object_t tare_args;
    ASSERT_NIL(tare.tare(tare_args));

    x::telem::Frame first(1);
    auto s1 = x::telem::Series(x::telem::FLOAT64_T, 1);
    s1.write(10.0);
    first.emplace(1, std::move(s1));
    ASSERT_NIL(tare.transform(first));
    ASSERT_EQ(first.at<double>(1, 0), 0.0);

    ASSERT_NIL(tare.transform(frame));
    ASSERT_EQ(frame.at<float>(2, 0), -5.0f);
}

/// @brief it should not tare from an empty series.
TEST_F(TareTests, TareSkipsEmptySeries) {
    Tare tare(channels);
    x::json::json::object_t tare_args;
    ASSERT_NIL(tare.tare(tare_args));

    x::telem::Frame empty(1);
    empty.emplace(1, x::telem::Series(x::telem::FLOAT64_T, 2));
    ASSERT_NIL(tare.transform(empty));

    ASSERT_NIL(tare.transform(frame));
    ASSERT_EQ(frame.at<double>(1, 0), -5.0);
    ASSERT_EQ(frame.at<double>(1, 1), 5.0);
}

/// @brief it should tare all channels without taring the index of the frame.
TEST_F(TareTests, TareAllSkipsIndex) {
    Tare tare(channels);
    x::json::json::object_t tare_args;
    ASSERT_NIL(tare.tare(tare_args));
    frame.emplace(3, x::telem::Series(x::telem::Timestamp(100)));
    ASSERT_NIL(tare.transform(frame));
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
    ASSERT_NIL(tare.transform(frame));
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

    ASSERT_NIL(tare.transform(frame));

    // Request tare of only channel 1
    x::json::json::object_t tare_args = {{"keys", {1}}};
    ASSERT_NIL(tare.tare(tare_args));

    x::telem::Frame new_frame(2);
    auto new_series1 = x::telem::Series(x::telem::FLOAT64_T, 2);
    new_series1.write(30.0);
    new_series1.write(40.0);
    new_frame.emplace(1, std::move(new_series1));

    auto new_series2 = x::telem::Series(x::telem::FLOAT32_T, 2);
    new_series2.write(25.0f);
    new_series2.write(35.0f);
    new_frame.emplace(2, std::move(new_series2));

    ASSERT_NIL(tare.transform(new_frame));

    // Only channel 1 should be tared, using average value (35)
    ASSERT_EQ(new_frame.at<double>(1, 0), -5.0); // 30 - 35
    ASSERT_EQ(new_frame.at<double>(1, 1), 5.0); // 40 - 35
    ASSERT_EQ(new_frame.at<float>(2, 0), 25.0f); // Unchanged
    ASSERT_EQ(new_frame.at<float>(2, 1), 35.0f); // Unchanged

    // Subsequent frame should use same tare values
    x::telem::Frame third_frame(2);
    auto third_series1 = x::telem::Series(x::telem::FLOAT64_T, 2);
    third_series1.write(50.0);
    third_series1.write(60.0);
    third_frame.emplace(1, std::move(third_series1));

    auto third_series2 = x::telem::Series(x::telem::FLOAT32_T, 2);
    third_series2.write(45.0f);
    third_series2.write(55.0f);
    third_frame.emplace(2, std::move(third_series2));

    ASSERT_NIL(tare.transform(third_frame));
    ASSERT_EQ(third_frame.at<double>(1, 0), 15.0); // 50 - 35
    ASSERT_EQ(third_frame.at<double>(1, 1), 25.0); // 60 - 35
    ASSERT_EQ(third_frame.at<float>(2, 0), 45.0f); // Unchanged
    ASSERT_EQ(third_frame.at<float>(2, 1), 55.0f); // Unchanged
}

/// @brief it should return an error when the channel key is invalid.
TEST_F(TareTests, InvalidChannelKey) {
    Tare tare(channels);

    ASSERT_NIL(tare.transform(frame));

    x::json::json::object_t tare_args = {{"keys", {999}}};
    ASSERT_OCCURRED_AS(tare.tare(tare_args), x::errors::VALIDATION);
}

/// @brief it should correctly apply a linear scale to a channel
TEST(ScaleTests, LinearScale) {
    Scale scale;
    scale.add(1, UnaryLinearScale(2.0, 5.0, x::telem::FLOAT64_T));

    x::telem::Frame frame(1);
    auto series = x::telem::Series(x::telem::FLOAT64_T, 2);
    series.write(10.0);
    series.write(20.0);
    frame.emplace(1, std::move(series));

    ASSERT_NIL(scale.transform(frame));

    ASSERT_EQ(frame.at<double>(1, 0), 25.0); // 10 * 2 + 5
    ASSERT_EQ(frame.at<double>(1, 1), 45.0); // 20 * 2 + 5
}

/// @brief it should properly apply a map scale to a channel.
TEST(ScaleTests, MapScale) {
    Scale scale;
    scale.add(1, UnaryMapScale(0.0, 100.0, 0.0, 1.0, x::telem::FLOAT64_T));

    x::telem::Frame frame(1);
    auto series = x::telem::Series(x::telem::FLOAT64_T, 3);
    series.write(0.0);
    series.write(50.0);
    series.write(100.0);
    frame.emplace(1, std::move(series));

    ASSERT_NIL(scale.transform(frame));

    ASSERT_NEAR(frame.at<double>(1, 0), 0.0, 0.001);
    ASSERT_NEAR(frame.at<double>(1, 1), 0.5, 0.001);
    ASSERT_NEAR(frame.at<double>(1, 2), 1.0, 0.001);
}

/// @brief it should apply a linear scale from a task scale configuration.
TEST(ScaleTests, LinearScaleConfig) {
    Scale scale;
    scale.add(
        1,
        x::telem::FLOAT64_T,
        ::synnax::task::LinearScale{.slope = 2.0, .offset = 5.0}
    );

    x::telem::Frame frame(1);
    auto series = x::telem::Series(x::telem::FLOAT64_T, 1);
    series.write(10.0);
    frame.emplace(1, std::move(series));

    ASSERT_NIL(scale.transform(frame));
    ASSERT_EQ(frame.at<double>(1, 0), 25.0);
}

/// @brief it should apply a map scale from a task scale configuration.
TEST(ScaleTests, MapScaleConfig) {
    Scale scale;
    scale.add(
        1,
        x::telem::FLOAT64_T,
        ::synnax::task::MapScale{
            .pre_scaled_min = 0.0,
            .pre_scaled_max = 100.0,
            .scaled_min = 0.0,
            .scaled_max = 1.0,
        }
    );

    x::telem::Frame frame(1);
    auto series = x::telem::Series(x::telem::FLOAT64_T, 1);
    series.write(50.0);
    frame.emplace(1, std::move(series));

    ASSERT_NIL(scale.transform(frame));
    ASSERT_NEAR(frame.at<double>(1, 0), 0.5, 0.001);
}

/// @brief it should leave the samples of a channel with no scale unchanged.
TEST(ScaleTests, NoneScaleConfig) {
    Scale scale;
    scale.add(1, x::telem::FLOAT64_T, ::synnax::task::NoneScale{});

    x::telem::Frame frame(1);
    auto series = x::telem::Series(x::telem::FLOAT64_T, 1);
    series.write(10.0);
    frame.emplace(1, std::move(series));

    ASSERT_NIL(scale.transform(frame));
    ASSERT_EQ(frame.at<double>(1, 0), 10.0);
}

/// @brief it should evaluate the polynomial with the constant coefficient first.
TEST(ScaleTests, PolynomialScaleConfig) {
    Scale scale;
    scale.add(
        1,
        x::telem::FLOAT64_T,
        ::synnax::task::PolynomialScale{.coeffs = {1.0, 2.0, 3.0}}
    );

    x::telem::Frame frame(1);
    auto series = x::telem::Series(x::telem::FLOAT64_T, 2);
    series.write(2.0);
    series.write(-1.0);
    frame.emplace(1, std::move(series));

    ASSERT_NIL(scale.transform(frame));
    ASSERT_EQ(frame.at<double>(1, 0), 17.0);
    ASSERT_EQ(frame.at<double>(1, 1), 2.0);
}

/// @brief it should interpolate between table points, clip outside the table, and keep
/// NaN as NaN.
TEST(ScaleTests, TableScaleConfig) {
    Scale scale;
    scale.add(
        1,
        x::telem::FLOAT64_T,
        ::synnax::task::TableScale{
            .pre_scaled_vals = {0.0, 10.0, 20.0},
            .scaled_vals = {0.0, 100.0, 400.0},
        }
    );

    x::telem::Frame frame(1);
    auto series = x::telem::Series(x::telem::FLOAT64_T, 6);
    for (const double v: {5.0, 10.0, 15.0, -5.0, 25.0, std::nan("")})
        series.write(v);
    frame.emplace(1, std::move(series));

    ASSERT_NIL(scale.transform(frame));
    ASSERT_EQ(frame.at<double>(1, 0), 50.0);
    ASSERT_EQ(frame.at<double>(1, 1), 100.0);
    ASSERT_EQ(frame.at<double>(1, 2), 250.0);
    ASSERT_EQ(frame.at<double>(1, 3), 0.0);
    ASSERT_EQ(frame.at<double>(1, 4), 400.0);
    ASSERT_TRUE(std::isnan(frame.at<double>(1, 5)));
}

/// @brief it should cast the table result back to the integer type of the series.
TEST(ScaleTests, TableScaleIntegerSeries) {
    Scale scale;
    scale.add(
        1,
        x::telem::INT32_T,
        ::synnax::task::TableScale{
            .pre_scaled_vals = {0.0, 10.0},
            .scaled_vals = {0.0, 5.0},
        }
    );

    x::telem::Frame frame(1);
    auto series = x::telem::Series(x::telem::INT32_T, 1);
    series.write(static_cast<int32_t>(4));
    frame.emplace(1, std::move(series));

    ASSERT_NIL(scale.transform(frame));
    ASSERT_EQ(frame.at<int32_t>(1, 0), 2);
}

/// @brief validates the scale and returns the errors it bound.
x::json::json validate(const ::synnax::task::Scale &scale) {
    x::json::Parser parser(x::json::json::object());
    validate_scale(parser, "scale", scale);
    return parser.error_json()["errors"];
}

/// @brief it should accept each scale type with a valid configuration.
TEST(ValidateScaleTests, Valid) {
    EXPECT_TRUE(validate(::synnax::task::NoneScale{}).empty());
    EXPECT_TRUE(validate(::synnax::task::LinearScale{.slope = 0}).empty());
    EXPECT_TRUE(validate(
                    ::synnax::task::MapScale{
                        .pre_scaled_min = 10,
                        .pre_scaled_max = 0,
                        .scaled_min = 0,
                        .scaled_max = 1,
                    }
    )
                    .empty());
    EXPECT_TRUE(validate(::synnax::task::PolynomialScale{.coeffs = {0}}).empty());
    EXPECT_TRUE(validate(
                    ::synnax::task::TableScale{
                        .pre_scaled_vals = {0, 1},
                        .scaled_vals = {5, 5},
                    }
    )
                    .empty());
}

/// @brief it should reject a map scale with equal pre-scaled bounds.
TEST(ValidateScaleTests, MapEqualPreScaledBounds) {
    const auto errs = validate(
        ::synnax::task::MapScale{
            .pre_scaled_min = 1,
            .pre_scaled_max = 1,
            .scaled_min = 0,
            .scaled_max = 1,
        }
    );
    ASSERT_EQ(errs.size(), 1);
    EXPECT_EQ(errs[0]["path"], "scale.pre_scaled_max");
    EXPECT_EQ(errs[0]["message"], "Pre-scaled min and pre-scaled max must differ");
}

/// @brief it should reject a polynomial scale with no coefficients.
TEST(ValidateScaleTests, PolynomialNoCoefficients) {
    const auto errs = validate(::synnax::task::PolynomialScale{});
    ASSERT_EQ(errs.size(), 1);
    EXPECT_EQ(errs[0]["path"], "scale.coeffs");
    EXPECT_EQ(errs[0]["message"], "At least one coefficient is required");
}

/// @brief it should reject a table scale whose columns differ in length.
TEST(ValidateScaleTests, TableLengthMismatch) {
    const auto errs = validate(
        ::synnax::task::TableScale{.pre_scaled_vals = {0, 1, 2}, .scaled_vals = {0, 1}}
    );
    const std::string msg = "Pre-scaled and scaled values must have the same length";
    ASSERT_EQ(errs.size(), 2);
    EXPECT_EQ(errs[0]["path"], "scale.pre_scaled_vals");
    EXPECT_EQ(errs[0]["message"], msg);
    EXPECT_EQ(errs[1]["path"], "scale.scaled_vals");
    EXPECT_EQ(errs[1]["message"], msg);
}

/// @brief it should reject a table scale with fewer than two points.
TEST(ValidateScaleTests, TableTooFewPoints) {
    const auto errs = validate(
        ::synnax::task::TableScale{.pre_scaled_vals = {0}, .scaled_vals = {1}}
    );
    ASSERT_EQ(errs.size(), 1);
    EXPECT_EQ(errs[0]["path"], "scale.pre_scaled_vals");
    EXPECT_EQ(errs[0]["message"], "At least two points are required");
}

/// @brief it should reject a table scale whose pre-scaled values do not increase.
TEST(ValidateScaleTests, TableNotIncreasing) {
    const auto errs = validate(
        ::synnax::task::TableScale{
            .pre_scaled_vals = {0, 2, 2},
            .scaled_vals = {0, 1, 2},
        }
    );
    ASSERT_EQ(errs.size(), 1);
    EXPECT_EQ(errs[0]["path"], "scale.pre_scaled_vals");
    EXPECT_EQ(errs[0]["message"], "Pre-scaled values must be in increasing order");
}

/// @brief it should correctly apply a scale to multiple channels.
TEST(ScaleTests, MultipleChannels) {
    Scale scale;
    scale.add(1, UnaryLinearScale(2.0, 0.0, x::telem::FLOAT64_T));
    scale.add(2, UnaryMapScale(0.0, 10.0, 0.0, 100.0, x::telem::FLOAT64_T));

    x::telem::Frame frame(2);
    auto series1 = x::telem::Series(x::telem::FLOAT64_T, 1);
    series1.write(5.0);
    frame.emplace(1, std::move(series1));
    auto series2 = x::telem::Series(x::telem::FLOAT64_T, 1);
    series2.write(5.0);
    frame.emplace(2, std::move(series2));
    ASSERT_NIL(scale.transform(frame));
    ASSERT_EQ(frame.at<double>(1, 0), 10.0); // Linear: 5 * 2 + 0
    ASSERT_EQ(frame.at<double>(2, 0),
              50.0); // Map: (5 - 0) / (10 - 0) * (100 - 0) + 0
}

/// @brief it should correctly ignore channels that are not configured for scaling.
TEST(ScaleTests, IgnoreUnknownChannels) {
    Scale scale;
    scale.add(1, UnaryLinearScale(2.0, 0.0, x::telem::FLOAT64_T));

    x::telem::Frame frame(2);

    auto series1 = x::telem::Series(x::telem::FLOAT64_T, 1);
    series1.write(5.0);
    frame.emplace(1, std::move(series1));

    auto series2 = x::telem::Series(x::telem::FLOAT64_T, 1);
    series2.write(5.0);
    frame.emplace(2, std::move(series2));

    ASSERT_NIL(scale.transform(frame));

    ASSERT_EQ(frame.at<double>(1, 0), 10.0); // Scaled: 5 * 2 + 0
    ASSERT_EQ(frame.at<double>(2, 0), 5.0); // Unchanged
}

/// @brief it should leave channels whose scale was not registered unchanged, as
/// callers skip registration for disabled channels.
TEST(ScaleTests, DisabledChannel) {
    Scale scale;
    scale.add(1, UnaryLinearScale(2.0, 5.0, x::telem::FLOAT64_T));

    x::telem::Frame frame(2);

    auto series1 = x::telem::Series(x::telem::FLOAT64_T, 1);
    series1.write(10.0);
    frame.emplace(1, std::move(series1));

    auto series2 = x::telem::Series(x::telem::FLOAT64_T, 1);
    series2.write(10.0);
    frame.emplace(2, std::move(series2));

    ASSERT_NIL(scale.transform(frame));

    ASSERT_EQ(frame.at<double>(1, 0), 25.0); // Enabled: 10 * 2 + 5
    ASSERT_EQ(frame.at<double>(2, 0), 10.0); // Disabled: unchanged
}

/// @brief it should apply transformations directly to the frame.
TEST(ScaleTests, TransformInplaceUsage) {
    Scale scale;
    scale.add(1, UnaryLinearScale(3.0, 2.0, x::telem::FLOAT64_T));

    x::telem::Frame frame(3);

    auto series1 = x::telem::Series(x::telem::FLOAT64_T, 2);
    series1.write(1.0);
    series1.write(2.0);
    frame.emplace(1, std::move(series1));

    auto series2 = x::telem::Series(x::telem::INT32_T, 2);
    series2.write(10);
    series2.write(20);
    frame.emplace(2, std::move(series2));

    auto series3 = x::telem::Series(x::telem::FLOAT32_T, 2);
    series3.write(1.5f);
    series3.write(2.5f);
    frame.emplace(3, std::move(series3));

    ASSERT_NIL(scale.transform(frame));
    ASSERT_EQ(frame.at<double>(1, 0), 5.0); // 1.0 * 3.0 + 2.0
    ASSERT_EQ(frame.at<double>(1, 1), 8.0); // 2.0 * 3.0 + 2.0

    ASSERT_EQ(frame.at<int32_t>(2, 0), 10);
    ASSERT_EQ(frame.at<int32_t>(2, 1), 20);
    ASSERT_EQ(frame.at<float>(3, 0), 1.5f);
    ASSERT_EQ(frame.at<float>(3, 1), 2.5f);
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
    auto series1 = x::telem::Series(x::telem::INT32_T, 2);
    series1.write(100);
    series1.write(200);
    frame.emplace(1, std::move(series1));

    auto series2 = x::telem::Series(x::telem::FLOAT32_T, 2);
    series2.write(10.5f);
    series2.write(20.5f);
    frame.emplace(2, std::move(series2));

    auto series3 = x::telem::Series(x::telem::FLOAT64_T, 2);
    series3.write(1000.25);
    series3.write(2000.25);
    frame.emplace(3, std::move(series3));

    ASSERT_NIL(tare.transform(frame));

    x::json::json::object_t tare_args;
    ASSERT_NIL(tare.tare(tare_args));

    x::telem::Frame new_frame(3);
    auto new_series1 = x::telem::Series(x::telem::INT32_T, 2);
    new_series1.write(300);
    new_series1.write(400);
    new_frame.emplace(1, std::move(new_series1));

    auto new_series2 = x::telem::Series(x::telem::FLOAT32_T, 2);
    new_series2.write(30.5f);
    new_series2.write(40.5f);
    new_frame.emplace(2, std::move(new_series2));

    auto new_series3 = x::telem::Series(x::telem::FLOAT64_T, 2);
    new_series3.write(3000.25);
    new_series3.write(4000.25);
    new_frame.emplace(3, std::move(new_series3));

    ASSERT_NIL(tare.transform(new_frame));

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
    auto third_series1 = x::telem::Series(x::telem::INT32_T, 2);
    third_series1.write(500);
    third_series1.write(600);
    third_frame.emplace(1, std::move(third_series1));

    auto third_series2 = x::telem::Series(x::telem::FLOAT32_T, 2);
    third_series2.write(50.5f);
    third_series2.write(60.5f);
    third_frame.emplace(2, std::move(third_series2));

    auto third_series3 = x::telem::Series(x::telem::FLOAT64_T, 2);
    third_series3.write(5000.25);
    third_series3.write(6000.25);
    third_frame.emplace(3, std::move(third_series3));

    ASSERT_NIL(tare.transform(third_frame));
    ASSERT_EQ(third_frame.at<int32_t>(1, 0), 150); // 500 - 350
    ASSERT_EQ(third_frame.at<int32_t>(1, 1), 250); // 600 - 350
    ASSERT_EQ(third_frame.at<float>(2, 0), 15.0f); // 50.5 - 35.5
    ASSERT_EQ(third_frame.at<float>(2, 1), 25.0f); // 60.5 - 35.5
    ASSERT_EQ(third_frame.at<double>(3, 0), 1500.0); // 5000.25 - 3500.25
    ASSERT_EQ(third_frame.at<double>(3, 1), 2500.0); // 6000.25 - 3500.25
}

/// @brief it should correctly execute a chain with a tare and scale transform.
TEST(ChainTests, ComplexTransformChain) {
    std::vector<synnax::channel::Channel> channels;

    synnax::channel::Channel ch1;
    ch1.key = 1;
    ch1.name = "test";
    ch1.data_type = x::telem::FLOAT64_T;

    channels = {ch1};

    auto tare = std::make_shared<Tare>(channels);

    auto scale = std::make_shared<Scale>();
    scale->add(1, UnaryLinearScale(2.0, 10.0, x::telem::FLOAT64_T));

    Chain chain;
    chain.add(tare);
    chain.add(scale);

    x::json::json::object_t tare_args;
    ASSERT_NIL(tare->tare(tare_args));

    x::telem::Frame frame(1);
    auto series = x::telem::Series(x::telem::FLOAT64_T, 1);
    series.write(50.0);
    frame.emplace(1, std::move(series));

    ASSERT_NIL(chain.transform(frame));

    // Create second frame
    x::telem::Frame frame2(1);
    auto series2 = x::telem::Series(x::telem::FLOAT64_T, 1);
    series2.write(70.0);
    frame2.emplace(1, std::move(series2));

    // Second pass through the chain
    // First tare will subtract 50, then scale will multiply by 2 and add 10
    ASSERT_NIL(chain.transform(frame2));

    // Check the result: (70 - 50) * 2 + 10 = 50
    ASSERT_EQ(frame2.at<double>(1, 0), 50.0);
}
}
