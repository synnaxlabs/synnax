// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cstdint>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/telem/frame.h"
#include "x/cpp/testutil/testutil.h"

namespace x::telem {
/// @brief it should construct a frame with a pre-allocated size.
TEST(FrameTests, testConstructionFromSize) {
    auto f = Frame(2);
    auto s = Series(std::vector<float>{1, 2, 3});
    f.emplace(65537, std::move(s));
    ASSERT_EQ(f.size(), 1);
}

/// @brief it should construct a frame from a single series and channel.
TEST(FrameTests, testConstructionFromSingleSeriesAndChannel) {
    const auto f = Frame(65537, Series(std::vector<float>{1, 2, 3}));
    ASSERT_EQ(f.size(), 1);
    ASSERT_EQ(f.channels->at(0), 65537);
    ASSERT_EQ(f.length(), 3);
    ASSERT_EQ(f.series->at(0).data_type(), FLOAT32_T);
    ASSERT_EQ(f.series->at(0).values<float>()[0], 1);
}

/// @brief it should roundtrip a frame through proto.
TEST(FrameTests, toProto) {
    auto f = Frame(2);
    auto s = Series(std::vector<float>{1, 2, 3});
    f.emplace(65537, std::move(s));
    const auto p = f.to_proto();
    ASSERT_EQ(p.keys_size(), 1);
    ASSERT_EQ(p.series_size(), 1);
    const auto f2 = ASSERT_NIL_P(Frame::from_proto(p));
    ASSERT_EQ(f2.size(), 1);
    ASSERT_EQ(f2.channels->at(0), 65537);
    ASSERT_EQ(f2.series->at(0).values<float>()[0], 1);
}

/// @brief it should output frame contents to ostream.
TEST(FrameTests, ostream) {
    auto f = Frame(2);
    auto s = Series(std::vector<float>{1, 2, 3});
    f.emplace(65537, std::move(s));
    std::stringstream ss;
    ss << f;
    ASSERT_EQ(
        ss.str(),
        "Frame{\n 65537: Series(type: float32, size: 3, cap: 3, data: [1 2 3 ]), \n}"
    );
}

/// @brief it should correctly clear the frame for reuse.
TEST(FrameTests, testClear) {
    auto f = Frame(2);
    auto s = Series(std::vector<float>{1, 2, 3});
    f.emplace(65537, std::move(s));
    f.clear();
    ASSERT_EQ(f.size(), 0);
    ASSERT_EQ(f.channels->size(), 0);
    ASSERT_EQ(f.series->size(), 0);
}

/// @brief it should correctly add a series to the frame.
TEST(FrameTests, testReserve) {
    auto f = Frame(2);
    f.reserve(10);
    ASSERT_EQ(f.size(), 0);
    ASSERT_EQ(f.channels->size(), 0);
    ASSERT_EQ(f.series->size(), 0);
    f.emplace(65537, Series(std::vector<float>{1, 2, 3}));
    ASSERT_EQ(f.size(), 1);
    ASSERT_EQ(f.channels->size(), 1);
    ASSERT_EQ(f.series->size(), 1);
    f.reserve(10);
    ASSERT_EQ(f.size(), 1);
    ASSERT_EQ(f.capacity(), 10);
    ASSERT_EQ(f.channels->capacity(), 10);
    ASSERT_EQ(f.series->capacity(), 10);
}

/// @brief it should deep copy the frame.
TEST(FrameTests, testDeepCopy) {
    auto f = Frame(2);
    auto s = Series(std::vector<float>{1, 2, 3});
    f.emplace(65537, std::move(s));
    const auto f2 = f.deep_copy();
    ASSERT_EQ(f2.size(), 1);
    ASSERT_EQ(f2.channels->at(0), 65537);
    ASSERT_EQ(f2.series->at(0).values<float>()[0], 1);
    f.emplace(65538, Series(std::vector<float>{4, 5, 6}));
    ASSERT_EQ(f.size(), 2);
    ASSERT_EQ(f2.size(), 1);
    ASSERT_EQ(f2.channels->at(0), 65537);
    ASSERT_EQ(f2.series->at(0).values<float>()[0], 1);
}

/// @brief it should iterate through the frames keys and values.
TEST(FrameTests, testIteration) {
    auto frame = Frame(3);

    frame.emplace(65537, Series(std::vector{1.0f, 2.0f, 3.0f}));
    frame.emplace(65538, Series(std::vector{4.0, 5.0, 6.0}));
    frame.emplace(65539, Series(std::vector{7, 8, 9}));

    ASSERT_EQ(frame.size(), 3);

    size_t count = 0;
    for (auto [key, series]: frame) {
        count++;
        if (key == 65537) {
            ASSERT_EQ(series.data_type(), FLOAT32_T);
            ASSERT_EQ(series.at<float>(0), 1.0f);
            ASSERT_EQ(series.at<float>(1), 2.0f);
            ASSERT_EQ(series.at<float>(2), 3.0f);
        } else if (key == 65538) {
            ASSERT_EQ(series.data_type(), FLOAT64_T);
            ASSERT_EQ(series.at<double>(0), 4.0);
            ASSERT_EQ(series.at<double>(1), 5.0);
            ASSERT_EQ(series.at<double>(2), 6.0);
        } else if (key == 65539) {
            ASSERT_EQ(series.data_type(), INT32_T);
            ASSERT_EQ(series.at<int32_t>(0), 7);
            ASSERT_EQ(series.at<int32_t>(1), 8);
            ASSERT_EQ(series.at<int32_t>(2), 9);
        } else {
            FAIL() << "Unexpected channel key: " << key;
        }
    }
    ASSERT_EQ(count, 3);

    count = 0;
    std::set<std::uint32_t> seen_keys;
    for (auto [key, series]: frame) {
        count++;
        seen_keys.insert(key);

        if (key == 65537) {
            ASSERT_EQ(series.data_type(), FLOAT32_T);
            std::vector<float> values = series.values<float>();
            ASSERT_EQ(values[0], 1.0f);
            series.set<float>(0, 10.0f);
        }
    }
    ASSERT_EQ(count, 3);
    ASSERT_EQ(seen_keys.size(), 3);
    ASSERT_TRUE(seen_keys.contains(65537));
    ASSERT_TRUE(seen_keys.contains(65538));
    ASSERT_TRUE(seen_keys.contains(65539));

    const auto &const_frame = frame;
    count = 0;
    for (auto [key, s]: const_frame) {
        count++;
        if (key == 65537) {
            ASSERT_EQ(s.at<float>(0), 10.0f); // Should see the modified value
        }
    }
    ASSERT_EQ(count, 3);

    auto empty_frame = Frame(0);
    count = 0;
    for (auto it = empty_frame.begin(); it != empty_frame.end(); ++it)
        count++;
    ASSERT_EQ(count, 0);
    ASSERT_TRUE(empty_frame.begin() == empty_frame.end());
}

/// @brief it should work with STL algorithms using begin and end iterators.
TEST(FrameTests, testIteratorWithSTLAlgorithms) {
    auto frame = Frame(3);
    frame.emplace(65537, Series(std::vector{1.0f, 2.0f, 3.0f}));
    frame.emplace(65538, Series(std::vector{4.0, 5.0, 6.0}));
    frame.emplace(65539, Series(std::vector{7, 8, 9}));

    // NOLINTNEXTLINE(modernize-use-ranges): the test covers the classic algorithms.
    const auto it = std::find_if(frame.begin(), frame.end(), [](const auto &pair) {
        return pair.first == 65538;
    });

    ASSERT_NE(it, frame.end());
    auto [key, s] = *it;
    ASSERT_EQ(key, 65538);
    ASSERT_EQ(s.data_type(), FLOAT64_T);
    ASSERT_EQ(s.values<double>()[0], 4.0);

    const auto count = std::count_if(frame.begin(), frame.end(), [](const auto &p) {
        return p.first > 65537;
    });
    ASSERT_EQ(count, 2);

    std::vector<std::uint32_t> keys;
    // NOLINTNEXTLINE(modernize-use-ranges): the test covers the classic algorithms.
    std::for_each(frame.begin(), frame.end(), [&keys](const auto &p) {
        keys.push_back(p.first);
    });

    ASSERT_EQ(keys.size(), 3);
    ASSERT_EQ(keys[0], 65537);
    ASSERT_EQ(keys[1], 65538);
    ASSERT_EQ(keys[2], 65539);
}

namespace {
/// @brief returns a frame of a float channel and a double channel.
Frame two_channel_frame() {
    auto f = Frame(2);
    f.emplace(65537, Series(std::vector<float>{1.0f, 2.0f, 3.0f}));
    f.emplace(65538, Series(std::vector<double>{4.0, 5.0, 6.0}));
    return f;
}

/// @brief expects that the frame of two_channel_frame moved from src to dst.
void expect_moved(const Frame &src, const Frame &dst) {
    ASSERT_EQ(dst.size(), 2);
    ASSERT_EQ(dst.channels->at(0), 65537);
    ASSERT_EQ(dst.channels->at(1), 65538);
    ASSERT_EQ(dst.series->at(0).at<float>(0), 1.0f);
    ASSERT_EQ(dst.series->at(0).at<float>(1), 2.0f);
    ASSERT_EQ(dst.series->at(0).at<float>(2), 3.0f);
    ASSERT_EQ(dst.series->at(1).at<double>(0), 4.0);
    ASSERT_EQ(dst.series->at(1).at<double>(1), 5.0);
    ASSERT_EQ(dst.series->at(1).at<double>(2), 6.0);
    ASSERT_EQ(src.channels, nullptr);
    ASSERT_EQ(src.series, nullptr);
    ASSERT_EQ(src.size(), 0);
}
}

/// @brief it should correctly move construct a frame.
// NOLINTBEGIN(bugprone-use-after-move): the tests check the moved-from state.
TEST(FrameTests, testMoveConstructor) {
    // Create a frame with data
    auto f1 = two_channel_frame();
    ASSERT_EQ(f1.size(), 2);
    ASSERT_EQ(f1.channels->at(0), 65537);
    ASSERT_EQ(f1.series->at(0).at<float>(0), 1.0f);

    // Move construct from f1
    auto f2 = std::move(f1);
    expect_moved(f1, f2);
}

/// @brief it should correctly move assign a frame.
TEST(FrameTests, testMoveAssignment) {
    // Create source frame with data
    auto f1 = two_channel_frame();
    ASSERT_EQ(f1.size(), 2);

    // Create destination frame with different data
    auto f2 = Frame(1);
    f2.emplace(99999, Series(std::vector<int32_t>{100, 200}));
    ASSERT_EQ(f2.size(), 1);

    // Move assign f1 to f2
    f2 = std::move(f1);
    expect_moved(f1, f2);
}

/// @brief it should correctly move assign an empty frame.
TEST(FrameTests, testMoveAssignmentFromEmpty) {
    // Create empty source frame
    auto f1 = Frame();
    ASSERT_EQ(f1.size(), 0);

    // Create destination frame with data
    auto f2 = Frame(1);
    f2.emplace(65537, Series(std::vector<float>{1.0f, 2.0f, 3.0f}));
    ASSERT_EQ(f2.size(), 1);

    // Move assign empty frame to f2
    f2 = std::move(f1);

    // f2 should now be empty
    ASSERT_EQ(f2.size(), 0);
    ASSERT_TRUE(f2.channels == nullptr || f2.channels->empty());
}

/// @brief it should emplace onto a default constructed frame without crashing.
TEST(FrameTests, testDefaultConstructedFrameEmplace) {
    Frame f;
    f.emplace(65537, Series(std::vector<float>{1.0f, 2.0f, 3.0f}));
    ASSERT_EQ(f.size(), 1);
    ASSERT_EQ(f.channels->at(0), 65537);
    ASSERT_EQ(f.series->at(0).at<float>(0), 1.0f);
    ASSERT_EQ(f.series->at(0).at<float>(1), 2.0f);
    ASSERT_EQ(f.series->at(0).at<float>(2), 3.0f);
}

/// @brief it should report a default constructed frame as empty.
TEST(FrameTests, testDefaultConstructedEmpty) {
    Frame f;
    ASSERT_TRUE(f.empty());
}

/// @brief it should report size zero for a default constructed frame.
TEST(FrameTests, testDefaultConstructedSize) {
    Frame f;
    ASSERT_EQ(f.size(), 0);
}

/// @brief it should report length zero for a default constructed frame.
TEST(FrameTests, testDefaultConstructedLength) {
    Frame f;
    ASSERT_EQ(f.length(), 0);
}

/// @brief it should report capacity zero for a default constructed frame.
TEST(FrameTests, testDefaultConstructedCapacity) {
    Frame f;
    ASSERT_EQ(f.capacity(), 0);
}

/// @brief it should return false for contains on a default constructed frame.
TEST(FrameTests, testDefaultConstructedContains) {
    Frame f;
    ASSERT_FALSE(f.contains(65537));
}

/// @brief it should safely clear a default constructed frame.
TEST(FrameTests, testDefaultConstructedClear) {
    Frame f;
    f.clear();
    ASSERT_TRUE(f.empty());
}

/// @brief it should produce an empty proto from a default constructed frame.
TEST(FrameTests, testDefaultConstructedToProto) {
    const Frame f;
    const auto p = f.to_proto();
    ASSERT_EQ(p.keys_size(), 0);
    ASSERT_EQ(p.series_size(), 0);
}

/// @brief it should produce valid ostream output from a default constructed frame.
TEST(FrameTests, testDefaultConstructedOstream) {
    const Frame f;
    std::stringstream ss;
    ss << f;
    ASSERT_EQ(ss.str(), "Frame{\n}");
}

/// @brief it should produce an empty iteration range for a default constructed frame.
TEST(FrameTests, testDefaultConstructedIteration) {
    const Frame f;
    ASSERT_TRUE(f.begin() == f.end());
    size_t count = 0;
    for (auto it = f.begin(); it != f.end(); ++it)
        count++;
    ASSERT_EQ(count, 0);
}

/// @brief it should throw channel not found when calling at on a default constructed
/// frame.
TEST(FrameTests, testDefaultConstructedAtThrows) {
    Frame f;
    ASSERT_THROW(f.at<float>(65537, 0), std::runtime_error);
}

/// @brief it should deep copy a default constructed frame into an empty frame.
TEST(FrameTests, testDefaultConstructedDeepCopy) {
    const Frame f;
    const auto f2 = f.deep_copy();
    ASSERT_TRUE(f2.empty());
    ASSERT_EQ(f2.size(), 0);
}

/// @brief it should emplace multiple series onto a default constructed frame.
TEST(FrameTests, testDefaultConstructedMultipleEmplace) {
    Frame f;
    f.emplace(65537, Series(std::vector<float>{1.0f, 2.0f}));
    f.emplace(65538, Series(std::vector<double>{3.0, 4.0}));
    f.emplace(65539, Series(std::vector<int32_t>{5, 6}));
    ASSERT_EQ(f.size(), 3);
    ASSERT_EQ(f.channels->at(0), 65537);
    ASSERT_EQ(f.channels->at(1), 65538);
    ASSERT_EQ(f.channels->at(2), 65539);
    ASSERT_EQ(f.series->at(0).at<float>(0), 1.0f);
    ASSERT_EQ(f.series->at(1).at<double>(0), 3.0);
    ASSERT_EQ(f.series->at(2).at<int32_t>(0), 5);
}

/// @brief it should reserve on a default constructed frame then emplace.
TEST(FrameTests, testDefaultConstructedReserveThenEmplace) {
    Frame f;
    f.reserve(10);
    ASSERT_EQ(f.capacity(), 10);
    ASSERT_EQ(f.size(), 0);
    f.emplace(65537, Series(std::vector<float>{1.0f}));
    ASSERT_EQ(f.size(), 1);
}

/// @brief it should report a moved-from frame as empty.
TEST(FrameTests, testMovedFromEmpty) {
    auto f1 = Frame(1);
    f1.emplace(65537, Series(std::vector<float>{1.0f}));
    auto f2 = std::move(f1);
    ASSERT_TRUE(f1.empty());
}

/// @brief it should report size zero for a moved-from frame.
TEST(FrameTests, testMovedFromSize) {
    auto f1 = Frame(1);
    f1.emplace(65537, Series(std::vector<float>{1.0f}));
    auto f2 = std::move(f1);
    ASSERT_EQ(f1.size(), 0);
}

/// @brief it should emplace onto a moved-from frame.
TEST(FrameTests, testMovedFromEmplace) {
    auto f1 = Frame(1);
    f1.emplace(65537, Series(std::vector<float>{1.0f}));
    auto f2 = std::move(f1);
    f1.emplace(65538, Series(std::vector<double>{2.0}));
    ASSERT_EQ(f1.size(), 1);
    ASSERT_EQ(f1.channels->at(0), 65538);
    ASSERT_EQ(f1.series->at(0).at<double>(0), 2.0);
}

/// @brief it should safely clear a moved-from frame.
TEST(FrameTests, testMovedFromClear) {
    auto f1 = Frame(1);
    f1.emplace(65537, Series(std::vector<float>{1.0f}));
    auto f2 = std::move(f1);
    f1.clear();
    ASSERT_TRUE(f1.empty());
}

/// @brief it should return false for contains on a moved-from frame.
TEST(FrameTests, testMovedFromContains) {
    auto f1 = Frame(1);
    f1.emplace(65537, Series(std::vector<float>{1.0f}));
    auto f2 = std::move(f1);
    ASSERT_FALSE(f1.contains(65537));
}

/// @brief it should produce an empty iteration range for a moved-from frame.
TEST(FrameTests, testMovedFromIteration) {
    auto f1 = Frame(1);
    f1.emplace(65537, Series(std::vector<float>{1.0f}));
    auto f2 = std::move(f1);
    ASSERT_TRUE(f1.begin() == f1.end());
    size_t count = 0;
    for (auto it = f1.begin(); it != f1.end(); ++it)
        count++;
    ASSERT_EQ(count, 0);
}

/// @brief it should produce an empty proto from a moved-from frame.
TEST(FrameTests, testMovedFromToProto) {
    auto f1 = Frame(1);
    f1.emplace(65537, Series(std::vector<float>{1.0f}));
    auto f2 = std::move(f1);
    const auto p = f1.to_proto();
    ASSERT_EQ(p.keys_size(), 0);
    ASSERT_EQ(p.series_size(), 0);
}

/// @brief it should deep copy a moved-from frame into an empty frame.
TEST(FrameTests, testMovedFromDeepCopy) {
    auto f1 = Frame(1);
    f1.emplace(65537, Series(std::vector<float>{1.0f}));
    auto f2 = std::move(f1);
    auto f3 = f1.deep_copy();
    ASSERT_TRUE(f3.empty());
    ASSERT_EQ(f3.size(), 0);
}

/// @brief it should report length zero for a moved-from frame.
TEST(FrameTests, testMovedFromLength) {
    auto f1 = Frame(1);
    f1.emplace(65537, Series(std::vector<float>{1.0f}));
    auto f2 = std::move(f1);
    ASSERT_EQ(f1.length(), 0);
}

/// @brief it should report capacity zero for a moved-from frame.
TEST(FrameTests, testMovedFromCapacity) {
    auto f1 = Frame(1);
    f1.emplace(65537, Series(std::vector<float>{1.0f}));
    auto f2 = std::move(f1);
    ASSERT_EQ(f1.capacity(), 0);
}

/// @brief it should produce valid ostream output from a moved-from frame.
TEST(FrameTests, testMovedFromOstream) {
    auto f1 = Frame(1);
    f1.emplace(65537, Series(std::vector<float>{1.0f}));
    auto f2 = std::move(f1);
    std::stringstream ss;
    ss << f1;
    ASSERT_EQ(ss.str(), "Frame{\n}");
}

/// @brief it should throw channel not found when calling at on a moved-from frame.
TEST(FrameTests, testMovedFromAtThrows) {
    auto f1 = Frame(1);
    f1.emplace(65537, Series(std::vector<float>{1.0f}));
    auto f2 = std::move(f1);
    ASSERT_THROW(f1.at<float>(65537, 0), std::runtime_error);
}
// NOLINTEND(bugprone-use-after-move)

/// @brief it should correctly move assign to an empty frame.
TEST(FrameTests, testMoveAssignmentToEmpty) {
    // Create source frame with data
    auto f1 = Frame(2);
    f1.emplace(65537, Series(std::vector<float>{1.0f, 2.0f, 3.0f}));
    ASSERT_EQ(f1.size(), 1);

    // Create empty destination frame
    auto f2 = Frame();
    ASSERT_EQ(f2.size(), 0);

    // Move assign to empty frame
    f2 = std::move(f1);

    // f2 should now have the data
    ASSERT_EQ(f2.size(), 1);
    ASSERT_EQ(f2.channels->at(0), 65537);
    ASSERT_EQ(f2.series->at(0).at<float>(0), 1.0f);
    ASSERT_EQ(f2.series->at(0).at<float>(1), 2.0f);
    ASSERT_EQ(f2.series->at(0).at<float>(2), 3.0f);
}

/// @brief shallow_copy should produce a frame with identical channel keys and data.
TEST(FrameShallowCopy, ReadsMatchOriginal) {
    auto f = Frame(2);
    f.emplace(1, Series(std::vector<float>{1.0f, 2.0f, 3.0f}));
    f.emplace(2, Series(std::vector<double>{4.0, 5.0}));
    auto copy = f.shallow_copy();
    ASSERT_EQ(copy.size(), 2);
    ASSERT_EQ(copy.channels->at(0), 1);
    ASSERT_EQ(copy.channels->at(1), 2);
    ASSERT_EQ(copy.series->at(0).at<float>(0), 1.0f);
    ASSERT_EQ(copy.series->at(0).at<float>(1), 2.0f);
    ASSERT_EQ(copy.series->at(0).at<float>(2), 3.0f);
    ASSERT_EQ(copy.series->at(1).at<double>(0), 4.0);
    ASSERT_EQ(copy.series->at(1).at<double>(1), 5.0);
}

/// @brief each series in a shallow-copied frame should share its data buffer.
TEST(FrameShallowCopy, SeriesShareBuffers) {
    auto f = Frame(3);
    f.emplace(1, Series(std::vector<float>{1.0f}));
    f.emplace(2, Series(std::vector<int32_t>{2}));
    f.emplace(3, Series(std::vector<double>{3.0}));
    auto copy = f.shallow_copy();
    for (size_t i = 0; i < 3; i++)
        ASSERT_EQ(f.series->at(i).data(), copy.series->at(i).data());
}

/// @brief shallow_copy should deep-copy the channel keys vector.
TEST(FrameShallowCopy, ChannelKeysAreIndependent) {
    auto f = Frame(2);
    f.emplace(1, Series(std::vector<float>{1.0f}));
    f.emplace(2, Series(std::vector<float>{2.0f}));
    auto copy = f.shallow_copy();
    ASSERT_NE(f.channels.get(), copy.channels.get());
    f.emplace(3, Series(std::vector<float>{3.0f}));
    ASSERT_EQ(copy.size(), 2);
    ASSERT_EQ(f.size(), 3);
}

/// @brief mutating a series in the copy should not affect the original frame.
TEST(FrameShallowCopy, MutateCopySeriesDoesNotAffectOriginal) {
    auto f = Frame(1);
    f.emplace(1, Series(std::vector<float>{10.0f, 20.0f, 30.0f}));
    auto copy = f.shallow_copy();
    copy.series->at(0).set<float>(0, 999.0f);
    ASSERT_EQ(f.series->at(0).at<float>(0), 10.0f);
    ASSERT_EQ(copy.series->at(0).at<float>(0), 999.0f);
}

/// @brief the shallow copy should survive after the original is destroyed.
TEST(FrameShallowCopy, CopySurvivesOriginalDestruction) {
    Frame copy;
    {
        auto f = Frame(2);
        f.emplace(1, Series(std::vector<float>{1.0f, 2.0f}));
        f.emplace(2, Series(std::vector<int32_t>{3, 4}));
        copy = f.shallow_copy();
    }
    ASSERT_EQ(copy.size(), 2);
    ASSERT_EQ(copy.series->at(0).at<float>(0), 1.0f);
    ASSERT_EQ(copy.series->at(0).at<float>(1), 2.0f);
    ASSERT_EQ(copy.series->at(1).at<int32_t>(0), 3);
    ASSERT_EQ(copy.series->at(1).at<int32_t>(1), 4);
}

/// @brief shallow_copy of an empty frame should produce an empty frame.
TEST(FrameShallowCopy, EmptyFrame) {
    auto f = Frame(0);
    auto copy = f.shallow_copy();
    ASSERT_TRUE(copy.empty());
    ASSERT_EQ(copy.size(), 0);
}

/// @brief shallow_copy of a default-constructed frame should produce an empty frame.
TEST(FrameShallowCopy, DefaultConstructedFrame) {
    Frame f;
    auto copy = f.shallow_copy();
    ASSERT_TRUE(copy.empty());
    ASSERT_EQ(copy.size(), 0);
}

/// @brief multiple shallow copies from the same frame should all share buffers.
TEST(FrameShallowCopy, MultipleShallowCopies) {
    auto f = Frame(1);
    f.emplace(1, Series(std::vector<float>{1.0f, 2.0f}));
    auto c1 = f.shallow_copy();
    auto c2 = f.shallow_copy();
    auto c3 = f.shallow_copy();
    ASSERT_EQ(f.series->at(0).data(), c1.series->at(0).data());
    ASSERT_EQ(f.series->at(0).data(), c2.series->at(0).data());
    ASSERT_EQ(f.series->at(0).data(), c3.series->at(0).data());
}

/// @brief mutating one shallow copy should not affect sibling copies.
TEST(FrameShallowCopy, MutateOneCopyDoesNotAffectSiblings) {
    auto f = Frame(1);
    f.emplace(1, Series(std::vector<float>{1.0f}));
    auto c1 = f.shallow_copy();
    auto c2 = f.shallow_copy();
    c1.series->at(0).set<float>(0, 999.0f);
    ASSERT_EQ(f.series->at(0).at<float>(0), 1.0f);
    ASSERT_EQ(c2.series->at(0).at<float>(0), 1.0f);
    ASSERT_EQ(c1.series->at(0).at<float>(0), 999.0f);
}

/// @brief shallow_copy should work with mixed data types.
TEST(FrameShallowCopy, MixedDataTypes) {
    auto f = Frame(4);
    f.emplace(1, Series(std::vector<float>{1.0f}));
    f.emplace(2, Series(std::vector<int64_t>{2}));
    f.emplace(3, Series(std::vector<uint8_t>{3}));
    f.emplace(4, Series(std::vector<std::string>{"hello"}));
    auto copy = f.shallow_copy();
    ASSERT_EQ(copy.size(), 4);
    ASSERT_EQ(copy.series->at(0).at<float>(0), 1.0f);
    ASSERT_EQ(copy.series->at(1).at<int64_t>(0), 2);
    ASSERT_EQ(copy.series->at(2).at<uint8_t>(0), 3);
    ASSERT_EQ(copy.series->at(3).at<std::string>(0), "hello");
    for (size_t i = 0; i < 4; i++)
        ASSERT_EQ(f.series->at(i).data(), copy.series->at(i).data());
}

/// @brief iterating a shallow copy should yield the same data as the original.
TEST(FrameShallowCopy, IterationMatchesOriginal) {
    auto f = Frame(3);
    f.emplace(10, Series(std::vector<float>{1.0f}));
    f.emplace(20, Series(std::vector<float>{2.0f}));
    f.emplace(30, Series(std::vector<float>{3.0f}));
    auto copy = f.shallow_copy();
    size_t count = 0;
    for (auto [key, series]: copy) {
        ASSERT_EQ(series.at<float>(0), static_cast<float>(key) / 10.0f);
        count++;
    }
    ASSERT_EQ(count, 3);
}

/// @brief simulates the bus broadcast pattern: one frame, N shallow copies.
TEST(FrameShallowCopy, BusBroadcastPattern) {
    auto source = Frame(2);
    source.emplace(1, Series(std::vector<float>{1.0f, 2.0f, 3.0f}));
    source.emplace(2, Series(std::vector<double>{4.0, 5.0}));

    std::vector<Frame> subscribers;
    subscribers.reserve(10);
    for (int i = 0; i < 10; i++)
        subscribers.push_back(source.shallow_copy());

    for (size_t i = 0; i < 2; i++)
        ASSERT_EQ(source.series->at(i).data(), subscribers[0].series->at(i).data());

    for (auto &sub: subscribers) {
        ASSERT_EQ(sub.size(), 2);
        ASSERT_EQ(sub.series->at(0).at<float>(0), 1.0f);
        ASSERT_EQ(sub.series->at(0).at<float>(1), 2.0f);
        ASSERT_EQ(sub.series->at(0).at<float>(2), 3.0f);
        ASSERT_EQ(sub.series->at(1).at<double>(0), 4.0);
        ASSERT_EQ(sub.series->at(1).at<double>(1), 5.0);
    }
}

/// @brief returns a timestamp series of the given stamps.
Series stamps(const std::vector<std::int64_t> &v) {
    return Series(v, TIMESTAMP_T);
}

/// @brief returns a frame with one channel and the time of groups 0 and 1.
Frame frame_with_times() {
    auto f = Frame(1);
    f.emplace(65537, Series(std::vector<float>{1, 2}));
    f.emplace_time(0, stamps({10, 20}));
    f.emplace_time(1, stamps({30, 40}));
    return f;
}

/// @brief asserts that f holds the times of frame_with_times.
void expect_times(const Frame &f) {
    ASSERT_NE(f.times, nullptr);
    ASSERT_EQ(f.times->size(), 2);
    ASSERT_EQ(f.times->at(0).group, 0);
    ASSERT_EQ(f.times->at(0).series.at<std::int64_t>(1), 20);
    ASSERT_EQ(f.times->at(1).group, 1);
    ASSERT_EQ(f.times->at(1).series.at<std::int64_t>(0), 30);
}

/// @brief it should add the time of a group without adding a channel.
TEST(FrameTimes, EmplaceTime) {
    const auto f = frame_with_times();
    expect_times(f);
    ASSERT_EQ(f.size(), 1);
    ASSERT_EQ(f.length(), 2);
    ASSERT_FALSE(f.contains(0));
}

/// @brief it should allocate the times of a default constructed frame.
TEST(FrameTimes, EmplaceTimeOnDefaultConstructed) {
    Frame f;
    ASSERT_EQ(f.times, nullptr);
    f.emplace_time(3, stamps({1}));
    ASSERT_EQ(f.times->size(), 1);
    ASSERT_EQ(f.times->at(0).group, 3);
    ASSERT_TRUE(f.empty());
}

/// @brief it should keep the times of a frame with no time null.
TEST(FrameTimes, NullUntilFirstTime) {
    auto f = Frame(1);
    f.emplace(1, Series(std::vector<float>{1}));
    ASSERT_EQ(f.times, nullptr);
    ASSERT_EQ(f.deep_copy().times, nullptr);
    ASSERT_EQ(f.shallow_copy().times, nullptr);
}

/// @brief it should deep copy each time into its own buffer.
TEST(FrameTimes, DeepCopy) {
    const auto f = frame_with_times();
    const auto copy = f.deep_copy();
    expect_times(copy);
    ASSERT_NE(f.times->at(0).series.data(), copy.times->at(0).series.data());
}

/// @brief it should share the buffer of each time in a shallow copy.
TEST(FrameTimes, ShallowCopy) {
    const auto f = frame_with_times();
    const auto copy = f.shallow_copy();
    expect_times(copy);
    ASSERT_EQ(f.times->at(1).series.data(), copy.times->at(1).series.data());
    copy.times->push_back(GroupTime{.group = 2, .series = stamps({1})});
    ASSERT_EQ(f.times->size(), 2);
}

/// @brief it should carry the times through the move constructor.
TEST(FrameTimes, MoveConstructor) {
    auto f = frame_with_times();
    const Frame moved(std::move(f));
    expect_times(moved);
    // NOLINTNEXTLINE(bugprone-use-after-move): pins the state a move leaves.
    ASSERT_EQ(f.times, nullptr);
}

/// @brief it should carry the times through move assignment and replace those it
/// overwrites.
TEST(FrameTimes, MoveAssignment) {
    auto f = frame_with_times();
    auto target = Frame(1);
    target.emplace_time(7, stamps({1}));
    target = std::move(f);
    expect_times(target);
    // NOLINTNEXTLINE(bugprone-use-after-move): pins the state a move leaves.
    ASSERT_EQ(f.times, nullptr);
}

/// @brief it should drop the times on clear, and take new ones after.
TEST(FrameTimes, ClearAndReuse) {
    auto f = frame_with_times();
    f.clear();
    ASSERT_TRUE(f.times->empty());
    ASSERT_TRUE(f.empty());
    f.emplace_time(1, stamps({5}));
    ASSERT_EQ(f.times->size(), 1);
    ASSERT_EQ(f.times->at(0).group, 1);
}

/// @brief it should show each time with its group in the stream output.
TEST(FrameTimes, Ostream) {
    auto f = Frame(1);
    f.emplace_time(2, stamps({5}));
    std::stringstream ss;
    ss << f;
    ASSERT_EQ(
        ss.str(),
        "Frame{\n time 2: Series(type: timestamp, size: 1, cap: 1, data: [5 ]), \n}"
    );
}

/// @brief it should throw in to_proto on a frame with time by group, which has no clock
/// outside a writer, and keep working once clear drops the time.
TEST(FrameTimes, ToProtoThrows) {
    auto f = Frame();
    f.emplace_time(0, stamps({1}));
    ASSERT_THROW(static_cast<void>(f.to_proto()), std::runtime_error);
    f.clear();
    ASSERT_EQ(f.to_proto().keys_size(), 0);
}

/// @brief returns a series of v whose clock is clock.
Series clocked(Series s, const std::uint32_t clock) {
    s.clock = clock;
    return s;
}

/// @brief returns a frame of a local writer: channels 1 and 2 in group 0, channel 3
/// in group 1, and the time of both groups.
Frame grouped_frame() {
    auto f = Frame(3);
    f.writer = 9;
    f.groups = std::make_unique<std::vector<std::uint32_t>>();
    f.emplace(1, Series(std::vector<float>{1, 2}));
    f.emplace(2, Series(std::vector<float>{3, 4}));
    f.emplace(3, Series(std::vector<float>{5}));
    *f.groups = {0, 0, 1};
    f.emplace_time(0, stamps({10, 20}));
    f.emplace_time(1, stamps({30}));
    return f;
}

/// @brief it should give a series that a frame with groups takes NO_GROUP.
TEST(FrameGroups, EmplaceAddsNoGroup) {
    auto f = grouped_frame();
    f.emplace(4, Series(std::vector<float>{6}));
    ASSERT_EQ(f.groups->size(), 4);
    ASSERT_EQ(f.groups->at(3), NO_GROUP);
    auto plain = Frame(1);
    plain.emplace(1, Series(std::vector<float>{6}));
    ASSERT_EQ(plain.groups, nullptr);
}

/// @brief it should carry the writer and the groups through each copy and move.
TEST(FrameGroups, CopiesAndMoves) {
    const auto f = grouped_frame();
    const auto deep = f.deep_copy();
    ASSERT_EQ(deep.writer, 9);
    ASSERT_EQ(*deep.groups, (std::vector<std::uint32_t>{0, 0, 1}));
    const auto shallow = f.shallow_copy();
    ASSERT_EQ(shallow.writer, 9);
    ASSERT_EQ(*shallow.groups, (std::vector<std::uint32_t>{0, 0, 1}));
    auto source = grouped_frame();
    Frame moved(std::move(source));
    ASSERT_EQ(moved.writer, 9);
    ASSERT_EQ(moved.groups->size(), 3);
    Frame target;
    target = std::move(moved);
    ASSERT_EQ(target.writer, 9);
    ASSERT_EQ(target.groups->size(), 3);
}

/// @brief it should empty the groups on clear and keep them in step after.
TEST(FrameGroups, ClearAndReuse) {
    auto f = grouped_frame();
    f.clear();
    ASSERT_TRUE(f.groups->empty());
    f.emplace(5, Series(std::vector<float>{1}));
    ASSERT_EQ(f.groups->size(), 1);
}

/// @brief it should keep the time of a group that still has a channel.
TEST(FrameKeep, KeepsTheTimeOfAGroupWithAChannelLeft) {
    const auto f = grouped_frame();
    const auto kept = f.keep([](const std::uint32_t k) { return k != 2; });
    ASSERT_EQ(*kept.channels, (std::vector<std::uint32_t>{1, 3}));
    ASSERT_EQ(*kept.groups, (std::vector<std::uint32_t>{0, 1}));
    ASSERT_EQ(kept.writer, 9);
    ASSERT_EQ(kept.times->size(), 2);
    ASSERT_EQ(kept.series->at(0).data(), f.series->at(0).data());
}

/// @brief it should drop the time of a group whose last channel goes.
TEST(FrameKeep, DropsTheTimeOfAGroupWithNoChannelLeft) {
    const auto f = grouped_frame();
    const auto kept = f.keep([](const std::uint32_t k) { return k == 3; });
    ASSERT_EQ(*kept.channels, (std::vector<std::uint32_t>{3}));
    ASSERT_EQ(kept.times->size(), 1);
    ASSERT_EQ(kept.times->at(0).group, 1);
    ASSERT_EQ(kept.times->at(0).series.at<std::int64_t>(0), 30);
}

/// @brief it should keep in place the series, groups, writer, and times that the
/// copying keep keeps, and share the data of each series.
TEST(FrameKeep, KeepsInPlaceWhatTheCopyingKeepKeeps) {
    const auto keep = [](const std::uint32_t k) { return k != 2; };
    const auto copied = grouped_frame().keep(keep);
    auto source = grouped_frame();
    const auto *data = source.series->at(2).data();
    const auto *series = source.series.get();
    const auto *channels = source.channels.get();
    const auto kept = std::move(source).keep(keep);
    ASSERT_EQ(kept.series.get(), series);
    ASSERT_EQ(kept.channels.get(), channels);
    ASSERT_EQ(*kept.channels, *copied.channels);
    ASSERT_EQ(*kept.groups, *copied.groups);
    ASSERT_EQ(kept.writer, copied.writer);
    ASSERT_EQ(kept.times->size(), copied.times->size());
    for (size_t i = 0; i < kept.times->size(); i++)
        ASSERT_EQ(kept.times->at(i).group, copied.times->at(i).group);
    ASSERT_EQ(kept.series->at(1).data(), data);
}

/// @brief it should drop in place the time of a group whose last channel goes.
TEST(FrameKeep, DropsInPlaceTheTimeOfAGroupWithNoChannelLeft) {
    const auto kept = grouped_frame().keep([](const std::uint32_t k) {
        return k == 3;
    });
    ASSERT_EQ(*kept.channels, (std::vector<std::uint32_t>{3}));
    ASSERT_EQ(*kept.groups, (std::vector<std::uint32_t>{1}));
    ASSERT_EQ(kept.times->size(), 1);
    ASSERT_EQ(kept.times->at(0).group, 1);
}

/// @brief it should hold room for more series past its size without a change to what
/// it holds.
TEST(FrameShallowCopy, HoldsRoomPastItsSize) {
    const auto f = grouped_frame();
    const auto copy = f.shallow_copy(2);
    ASSERT_EQ(*copy.channels, *f.channels);
    ASSERT_EQ(*copy.groups, *f.groups);
    ASSERT_EQ(copy.writer, f.writer);
    ASSERT_EQ(copy.series->size(), f.size());
    ASSERT_GE(copy.series->capacity(), f.size() + 2);
    ASSERT_GE(copy.channels->capacity(), f.size() + 2);
    ASSERT_GE(copy.groups->capacity(), f.size() + 2);
    ASSERT_EQ(copy.series->at(0).data(), f.series->at(0).data());
}

/// @brief it should keep a time with no group while a kept series names its clock.
TEST(FrameKeep, KeepsATimeByClock) {
    auto f = Frame(2);
    f.emplace(1, clocked(Series(std::vector<float>{1}), 7));
    f.emplace(2, clocked(Series(std::vector<float>{2}), 8));
    f.times = std::make_unique<std::vector<GroupTime>>();
    f.times->push_back(GroupTime{.series = clocked(stamps({5}), 7)});
    f.times->push_back(GroupTime{.series = clocked(stamps({6}), 8)});
    const auto kept = f.keep([](const std::uint32_t k) { return k == 2; });
    ASSERT_EQ(kept.groups, nullptr);
    ASSERT_EQ(kept.times->size(), 1);
    ASSERT_EQ(kept.times->at(0).series.clock, 8);
}

/// @brief it should hold the time of an index that another series names as its clock,
/// and keep the index among the channels.
TEST(FrameIndexTimes, AddsAnIndexThatTimesAnotherSeries) {
    auto f = Frame(3);
    f.emplace(1, clocked(Series(std::vector<float>{1}), 2));
    f.emplace(2, clocked(stamps({5}), 2));
    f.emplace(3, clocked(stamps({6}), 3));
    f.add_index_times();
    ASSERT_EQ(f.size(), 3);
    ASSERT_EQ(f.times->size(), 1);
    ASSERT_EQ(f.times->at(0).group, NO_GROUP);
    ASSERT_EQ(f.times->at(0).series.clock, 2);
    ASSERT_EQ(f.times->at(0).series.data(), f.series->at(1).data());
}

/// @brief it should hold no time for an index read alone.
TEST(FrameIndexTimes, AddsNoTimeForAnIndexAlone) {
    auto f = Frame(1);
    f.emplace(2, clocked(stamps({5}), 2));
    f.add_index_times();
    ASSERT_EQ(f.times, nullptr);
}

/// @brief it should decode the time of an index from the proto form, and send a time
/// whose clock is no channel under its clock.
TEST(FrameIndexTimes, ProtoRoundTrip) {
    pb::Frame pb;
    pb.add_keys(1);
    *pb.add_series() = clocked(Series(std::vector<float>{1}), 2).to_proto();
    pb.add_keys(2);
    *pb.add_series() = clocked(stamps({5}), 2).to_proto();
    const auto f = ASSERT_NIL_P(Frame::from_proto(pb));
    ASSERT_EQ(f.size(), 2);
    ASSERT_EQ(f.times->size(), 1);
    ASSERT_EQ(f.to_proto().keys_size(), 2);
    const auto kept = f.keep([](const std::uint32_t k) { return k == 1; });
    const auto out = kept.to_proto();
    ASSERT_EQ(out.keys_size(), 2);
    ASSERT_EQ(out.keys(1), 2);
}

/// @brief it should find the time of a group among the times of a frame.
TEST(FrameTime, FindsTheTimeOfAGroup) {
    Frame fr;
    fr.emplace_time(0, Series(std::vector{Timestamp(1)}));
    fr.emplace_time(2, Series(std::vector{Timestamp(5), Timestamp(6)}));
    const auto *t = std::as_const(fr).time(2);
    ASSERT_NE(t, nullptr);
    ASSERT_EQ(t->size(), 2);
    ASSERT_EQ(t->at<std::int64_t>(0), 5);
    ASSERT_EQ(fr.time(2), &(*fr.times)[1].series);
}

/// @brief it should return null for a group that the frame holds no time for.
TEST(FrameTime, GivesNullForAMissedGroup) {
    Frame fr;
    fr.emplace_time(0, Series(std::vector{Timestamp(1)}));
    ASSERT_EQ(std::as_const(fr).time(1), nullptr);
    ASSERT_EQ(fr.time(1), nullptr);
}

/// @brief it should return null for a frame with no times.
TEST(FrameTime, GivesNullForAFrameWithNoTimes) {
    Frame fr;
    ASSERT_EQ(std::as_const(fr).time(0), nullptr);
    ASSERT_EQ(fr.time(0), nullptr);
}

/// @brief it should have times with no series, and have none after a keep that leaves
/// no series of their clock.
TEST(FrameTime, HasTimesWithNoSeries) {
    Frame fr;
    ASSERT_FALSE(fr.has_times());
    Series time(std::vector{Timestamp(1)});
    time.clock = 9;
    fr.emplace_time(NO_GROUP, std::move(time));
    ASSERT_TRUE(fr.has_times());
    ASSERT_TRUE(fr.empty());
    ASSERT_FALSE(fr.keep([](const std::uint32_t) { return true; }).has_times());
}
}
