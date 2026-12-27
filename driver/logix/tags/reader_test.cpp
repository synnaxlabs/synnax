// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <cstddef>
#include <cstdint>
#include <numeric>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/telem/sample_value.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/errors/errors.h"
#include "driver/logix/address/address.h"
#include "driver/logix/connection/batch.h"
#include "driver/logix/connection/connection.h"
#include "driver/logix/errors/errors.h"
#include "driver/logix/tags/reader.h"
#include "driver/logix/testutil/controller.h"

namespace driver::logix::tags {
namespace {
using testutil::Service;
using x::telem::SampleValue;
using Clock = std::chrono::steady_clock;

const std::string MISSING = "the controller has no tag or array element of this name";
const std::string PAST_END = "the index is past the end of the array";

/// @brief a simulated controller and the readers of its tags.
class ReaderTest : public testing::Test {
protected:
    testutil::Controller controller;
    connection::Batch batch;
    connection::Groups groups;
    /// @brief how far the clock of each reader is ahead of the host's clock.
    std::chrono::milliseconds ahead{0};
    std::string path = "1,0";

    void SetUp() override { this->controller.start(); }

    Reader reader(const std::vector<std::string> &names) {
        std::vector<address::Address> addresses;
        addresses.reserve(names.size());
        for (const auto &name: names)
            addresses.push_back(address::parse(name).first);
        return {
            addresses,
            connection::Config{
                .host = "127.0.0.1",
                .port = this->controller.port(),
                .path = this->path,
            },
            this->batch,
            this->groups.take(4),
            [this] { return Clock::now() + this->ahead; }
        };
    }

    /// @brief asserts that a read gives each address its expected value.
    static void
    expect_values(Reader &reader, const std::vector<SampleValue> &expected) {
        ASSERT_NIL(reader.read());
        ASSERT_EQ(reader.results().size(), expected.size());
        for (std::size_t i = 0; i < expected.size(); i++) {
            SCOPED_TRACE(i);
            EXPECT_NIL(reader.results()[i].error);
            EXPECT_EQ(reader.results()[i].value, expected[i]);
        }
    }

    /// @brief asserts that the last read refused the address at i with the text.
    static void
    expect_refused(const Reader &reader, const std::size_t i, const std::string &text) {
        const auto &err = reader.results()[i].error;
        EXPECT_TRUE(err.matches(errors::REFUSED)) << err;
        EXPECT_EQ(err.data(), text);
    }

    [[nodiscard]] std::size_t reads() const {
        return this->controller.requests(Service::READ_TAG) +
               this->controller.requests(Service::READ_TAG_FRAGMENTED);
    }
};

/// @returns the whole numbers from 0 to count - 1.
std::vector<std::int32_t> count_to(const std::size_t count) {
    std::vector<std::int32_t> values(count);
    // NOLINTNEXTLINE(modernize-use-ranges): macOS libc++ has no std::ranges::iota.
    std::iota(values.begin(), values.end(), 0);
    return values;
}
}

/// @brief it should read a tag of every type that holds one number.
TEST_F(ReaderTest, EveryType) {
    this->controller.set<bool>("Bool", true);
    this->controller.set<std::int8_t>("Sint", -8);
    this->controller.set<std::int16_t>("Int", -16);
    this->controller.set<std::int32_t>("Dint", -32);
    this->controller.set<std::int64_t>("Lint", -64);
    this->controller.set<std::uint8_t>("Usint", 8);
    this->controller.set<std::uint16_t>("Uint", 16);
    this->controller.set<std::uint32_t>("Udint", 32);
    this->controller.set<std::uint64_t>("Ulint", 64);
    this->controller.set<float>("Real", 2.5F);
    this->controller.set<double>("Lreal", 6.25);
    auto reader = this->reader(
        {"Bool",
         "Sint",
         "Int",
         "Dint",
         "Lint",
         "Usint",
         "Uint",
         "Udint",
         "Ulint",
         "Real",
         "Lreal"}
    );
    expect_values(
        reader,
        {std::uint8_t{1},
         std::int8_t{-8},
         std::int16_t{-16},
         std::int32_t{-32},
         std::int64_t{-64},
         std::uint8_t{8},
         std::uint16_t{16},
         std::uint32_t{32},
         std::uint64_t{64},
         2.5F,
         6.25}
    );
}

/// @brief it should return the value that a tag has at each read.
TEST_F(ReaderTest, CurrentValue) {
    this->controller.set<std::int32_t>("Count", 1);
    auto reader = this->reader({"Count"});
    expect_values(reader, {std::int32_t{1}});
    this->controller.set<std::int32_t>("Count", 2);
    expect_values(reader, {std::int32_t{2}});
}

/// @brief it should read program tags, structure members, and names in another case.
TEST_F(ReaderTest, Names) {
    this->controller.set<float>("Program:Main.Rate", 1.5F);
    this->controller.set<std::int16_t>("Motors[2].Speed", 40);
    auto reader = this->reader({"Program:Main.Rate", "MOTORS[2].speed"});
    expect_values(reader, {1.5F, std::int16_t{40}});
}

/// @brief it should read an integer once for its value and each of its bits.
TEST_F(ReaderTest, Bits) {
    this->controller.set<std::int32_t>("Status", 0b10010);
    auto reader = this->reader({"Status.1", "Status", "status.2", "Status.4"});
    ASSERT_NIL(reader.read());
    this->controller.clear_requests();
    expect_values(
        reader,
        {std::uint8_t{1}, std::int32_t{18}, std::uint8_t{0}, std::uint8_t{1}}
    );
    EXPECT_EQ(this->reads(), 1);
}

/// @brief it should find each element of a BOOL array in its 32-bit word.
TEST_F(ReaderTest, BoolArray) {
    std::vector<bool> flags(96);
    flags[0] = flags[33] = flags[95] = true;
    this->controller.set_bits("Flags", flags);
    auto reader = this->reader({"Flags[33]", "Flags[0]", "Flags[1]", "Flags[95]"});
    ASSERT_NIL(reader.read());
    this->controller.clear_requests();
    expect_values(
        reader,
        {std::uint8_t{1}, std::uint8_t{1}, std::uint8_t{0}, std::uint8_t{1}}
    );
    EXPECT_EQ(this->reads(), 1);
}

/// @brief it should read near elements of an array in one request, and far ones in
/// another.
TEST_F(ReaderTest, Blocks) {
    this->controller.set("Counts", count_to(200));
    auto reader = this->reader(
        {"Counts[22]", "Counts[5]", "Counts[100]", "Counts[5]", "Counts[101].0"}
    );
    ASSERT_NIL(reader.read());
    this->controller.clear_requests();
    expect_values(
        reader,
        {std::int32_t{22},
         std::int32_t{5},
         std::int32_t{100},
         std::int32_t{5},
         std::uint8_t{1}}
    );
    EXPECT_EQ(
        this->controller.paths(),
        (std::vector<std::string>{"counts[5]", "counts[100]"})
    );
}

/// @brief it should read the last dimension of an array in blocks.
TEST_F(ReaderTest, Dimensions) {
    this->controller.set("Grid", count_to(12), {3, 4});
    auto reader = this->reader({"Grid[1,0]", "Grid[1,3]", "Grid[2,1]"});
    expect_values(reader, {std::int32_t{4}, std::int32_t{7}, std::int32_t{9}});
}

/// @brief it should split an array that is larger than one packet.
TEST_F(ReaderTest, LargeArray) {
    constexpr std::size_t COUNT = 3000;
    this->controller.set("Counts", count_to(COUNT));
    std::vector<std::string> names;
    std::vector<SampleValue> expected;
    for (std::size_t i = 0; i < COUNT; i++) {
        names.push_back("Counts[" + std::to_string(i) + "]");
        expected.emplace_back(static_cast<std::int32_t>(i));
    }
    auto reader = this->reader(names);
    ASSERT_NIL(reader.read());
    this->controller.clear_requests();
    expect_values(reader, expected);
    EXPECT_EQ(this->reads(), 4);
    EXPECT_EQ(this->controller.requests(Service::MULTIPLE), 0);
}

/// @brief it should read far more large arrays than fit in one packet.
TEST_F(ReaderTest, ManyLargeArrays) {
    constexpr std::size_t COUNT = 200;
    std::vector<std::string> names;
    std::vector<SampleValue> expected;
    for (std::size_t i = 0; i < COUNT; i++) {
        const auto name = "Counts" + std::to_string(i);
        this->controller.set(name, count_to(900));
        // The gaps between the elements keep the whole array in one request.
        for (std::size_t j = 0; j < 900; j += 15) {
            names.push_back(name + "[" + std::to_string(j) + "]");
            expected.emplace_back(static_cast<std::int32_t>(j));
        }
    }
    auto reader = this->reader(names);
    ASSERT_NIL(reader.read());
    this->controller.clear_requests();
    expect_values(reader, expected);
    EXPECT_EQ(this->reads(), COUNT);
}

/// @brief it should keep reading the other tags when the controller has no tag of a
/// name, or no element at an index.
TEST_F(ReaderTest, Refusals) {
    this->controller.set("Counts", count_to(10));
    auto reader = this->reader(
        {"Counts[0]", "Counts[9]", "Counts[10]", "Counts[12]", "Missing", "Gone[4]"}
    );
    for (int i = 0; i < 2; i++) {
        SCOPED_TRACE(i);
        ASSERT_NIL(reader.read());
        EXPECT_NIL(reader.results()[0].error);
        EXPECT_EQ(reader.results()[0].value, SampleValue(std::int32_t{0}));
        EXPECT_NIL(reader.results()[1].error);
        EXPECT_EQ(reader.results()[1].value, SampleValue(std::int32_t{9}));
        expect_refused(reader, 2, MISSING);
        expect_refused(reader, 3, MISSING);
        expect_refused(reader, 4, MISSING);
        expect_refused(reader, 5, MISSING);
    }
}

/// @brief it should say why it cannot read a tag that is not one number.
TEST_F(ReaderTest, UnsupportedTags) {
    this->controller.set_structure("Motor", 0x1234, {1, 2, 3, 4});
    this->controller.set<float>("Rate", 1.5F);
    auto reader = this->reader({"Motor", "Rate.3", "Rate"});
    ASSERT_NIL(reader.read());
    expect_refused(
        reader,
        0,
        "it is a structure: name one of its members, such as Motor.Speed"
    );
    expect_refused(reader, 1, "it is a REAL, which has no bits: remove the .3");
    EXPECT_NIL(reader.results()[2].error);
    EXPECT_EQ(reader.results()[2].value, SampleValue(1.5F));
}

/// @brief it should ask again for a tag that was missing at first, but not at each
/// read.
TEST_F(ReaderTest, TagAppears) {
    auto reader = this->reader({"Late"});
    ASSERT_NIL(reader.read());
    this->controller.set<std::int32_t>("Late", 3);
    this->controller.clear_requests();
    ASSERT_NIL(reader.read());
    expect_refused(reader, 0, MISSING);
    EXPECT_EQ(this->reads(), 0);
    this->ahead = RETRY_DELAY;
    expect_values(reader, {std::int32_t{3}});
}

/// @brief it should ask again for the type of a tag that no address fits, but not at
/// each read.
TEST_F(ReaderTest, TypeFits) {
    this->controller.set<float>("Rate", 1.5F);
    auto reader = this->reader({"Rate.3"});
    ASSERT_NIL(reader.read());
    this->controller.set<std::int32_t>("Rate", 8);
    this->controller.clear_requests();
    ASSERT_NIL(reader.read());
    expect_refused(reader, 0, "it is a REAL, which has no bits: remove the .3");
    EXPECT_EQ(this->reads(), 0);
    this->ahead = RETRY_DELAY;
    expect_values(reader, {std::uint8_t{1}});
}

/// @brief it should refuse a tag while it is missing, and read it as soon as it is
/// back.
TEST_F(ReaderTest, TagGone) {
    this->controller.set<std::int32_t>("Count", 1);
    auto reader = this->reader({"Count"});
    expect_values(reader, {std::int32_t{1}});
    this->controller.remove("Count");
    ASSERT_NIL(reader.read());
    expect_refused(reader, 0, MISSING);
    this->controller.set<std::int32_t>("Count", 2);
    expect_values(reader, {std::int32_t{2}});
}

/// @brief it should skip one value when a tag changes type, then read the new type.
TEST_F(ReaderTest, TypeChanges) {
    this->controller.set<std::int32_t>("Value", 1);
    this->controller.set("Values", count_to(8));
    auto reader = this->reader({"Value", "Values[1]", "Values[7]"});
    ASSERT_NIL(reader.read());
    this->controller.set<float>("Value", 2.5F);
    this->controller.set(
        "Values",
        std::vector<std::int16_t>{0, 10, 20, 30, 40, 50, 60, 70}
    );
    ASSERT_NIL(reader.read());
    for (std::size_t i = 0; i < 3; i++)
        expect_refused(reader, i, "its type changed on the controller");
    expect_values(reader, {2.5F, std::int16_t{10}, std::int16_t{70}});
}

/// @brief it should keep the elements that are left when a download makes an array
/// smaller.
TEST_F(ReaderTest, ArrayShrinks) {
    this->controller.set("Counts", count_to(10));
    auto reader = this->reader({"Counts[1]", "Counts[2]", "Counts[9]"});
    ASSERT_NIL(reader.read());
    this->controller.set("Counts", count_to(5));
    ASSERT_NIL(reader.read());
    expect_refused(reader, 0, PAST_END);
    ASSERT_NIL(reader.read());
    EXPECT_NIL(reader.results()[0].error);
    EXPECT_NIL(reader.results()[1].error);
    EXPECT_EQ(reader.results()[1].value, SampleValue(std::int32_t{2}));
    expect_refused(reader, 2, MISSING);
}

/// @brief it should fail while the controller is off at the start, then read.
TEST_F(ReaderTest, OffAtStart) {
    this->controller.set<std::int32_t>("Count", 1);
    this->controller.stop();
    auto reader = this->reader({"Count"});
    ASSERT_OCCURRED_AS(reader.read(), errors::UNREACHABLE);
    this->controller.start();
    ASSERT_EVENTUALLY_NIL_WITH_TIMEOUT(
        reader.read(),
        std::chrono::seconds(20),
        std::chrono::milliseconds(10)
    );
    expect_values(reader, {std::int32_t{1}});
}

/// @brief it should fail while the connection is down, then read current values with
/// no old one among them.
TEST_F(ReaderTest, Outage) {
    this->controller.set<std::int32_t>("Count", 1);
    auto reader = this->reader({"Count"});
    expect_values(reader, {std::int32_t{1}});
    this->controller.stop();
    ASSERT_OCCURRED_AS(reader.read(), errors::UNREACHABLE);
    this->controller.set<std::int32_t>("Count", 2);
    this->controller.start();
    ASSERT_EVENTUALLY_NIL_WITH_TIMEOUT(
        reader.read(),
        std::chrono::seconds(20),
        std::chrono::milliseconds(10)
    );
    EXPECT_NIL(reader.results()[0].error);
    EXPECT_EQ(reader.results()[0].value, SampleValue(std::int32_t{2}));
}

/// @brief it should send a new request after a read that gave up, so a late reply never
/// passes for a current value.
TEST_F(ReaderTest, LateReply) {
    this->controller.set<std::int32_t>("Count", 1);
    auto reader = this->reader({"Count"});
    ASSERT_NIL(reader.read());
    this->controller.set_delay(connection::REQUEST_TIMEOUT * 3 / 2);
    ASSERT_OCCURRED_AS(reader.read(), errors::UNREACHABLE);
    this->controller.set_delay(std::chrono::milliseconds(0));
    this->controller.clear_requests();
    ASSERT_NIL(reader.read());
    EXPECT_EQ(this->reads(), 1);
}

/// @brief it should fail with the path when no controller is in the slot, and not blame
/// the tag.
TEST_F(ReaderTest, BadPath) {
    this->controller.set<std::int32_t>("Count", 1);
    this->path = "1,7";
    auto reader = this->reader({"Count"});
    ASSERT_OCCURRED_AS(reader.read(), errors::BAD_PATH);
}

/// @brief it should end a read when the task stops.
TEST_F(ReaderTest, Interrupt) {
    this->controller.set_silent(true);
    auto reader = this->reader({"Count"});
    std::thread other([this] {
        std::this_thread::sleep_for(std::chrono::milliseconds(20));
        this->batch.interrupt();
    });
    EXPECT_TRUE(reader.read().matches(driver::errors::NOMINAL_SHUTDOWN_ERROR));
    other.join();
}

/// @brief it should read many tags over several connections.
TEST_F(ReaderTest, ManyTags) {
    constexpr std::size_t COUNT = connection::TAGS_PER_CONNECTION * 3;
    std::vector<std::string> names;
    std::vector<SampleValue> expected;
    for (std::size_t i = 0; i < COUNT; i++) {
        names.push_back("Tag" + std::to_string(i));
        expected.emplace_back(static_cast<std::int32_t>(i));
        this->controller.set<std::int32_t>(names.back(), static_cast<std::int32_t>(i));
    }
    auto reader = this->reader(names);
    expect_values(reader, expected);
    EXPECT_EQ(this->controller.connections(), 3);
}
}
