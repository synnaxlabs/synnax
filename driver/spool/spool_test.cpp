// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
#include <filesystem>
#include <fstream>
#include <functional>
#include <initializer_list>
#include <iterator>
#include <limits>
#include <map>
#include <memory>
#include <set>
#include <span>
#include <string>
#include <thread>
#include <unordered_map>
#include <vector>

#ifndef _WIN32
#include <unistd.h>
#endif

#include "absl/crc/crc32c.h"
#include "gtest/gtest.h"

#include "x/cpp/fs/fs.h"
#include "x/cpp/fs/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/journal/journal.h"
#include "driver/spool/spool.h"
#include "driver/spool/spool.pb.h"

namespace driver::spool {
namespace {
const std::filesystem::path TESTDATA = "driver/spool/testdata";

std::string read_file(const std::filesystem::path &path) {
    std::ifstream f(path, std::ios::binary);
    return {std::istreambuf_iterator<char>(f), std::istreambuf_iterator<char>()};
}

void append_file(const std::filesystem::path &path, const std::string &data) {
    std::ofstream f(path, std::ios::binary | std::ios::app);
    f.write(data.data(), static_cast<std::streamsize>(data.size()));
}

/// @brief the byte size of the close record that ends a closed segment.
constexpr std::uint64_t CLOSE_RECORD_SIZE = journal::RECORD_PREFIX_SIZE + 8;

/// @brief removes the close record from the end of the segment at path, as a crash
/// before the writer closed leaves it.
/// @returns false when the segment does not end with a close record.
bool unseal(const std::filesystem::path &path) {
    if (!std::filesystem::exists(path)) return false;
    const auto data = read_file(path);
    if (data.size() < journal::HEADER_SIZE + CLOSE_RECORD_SIZE) return false;
    const auto pos = data.size() - CLOSE_RECORD_SIZE;
    std::string expected("\x08\x00\x00\x00", 4);
    if (data.substr(pos, 4) != expected || data[pos + 8] != '\x03') return false;
    for (std::size_t i = 0; i < 8; i++)
        if (static_cast<unsigned char>(data[pos + 9 + i]) != ((pos >> (8 * i)) & 0xFF))
            return false;
    std::filesystem::resize_file(path, pos);
    return true;
}

/// @brief appends a record that passes its checksum to the segment at path, after the
/// frames of a segment that a crash left without a close record.
void append_record(const std::filesystem::path &path, const journal::Record &record) {
    unseal(path);
    auto writer = ASSERT_NIL_P(
        journal::Writer::open({.path = path, .magic = SEGMENT_MAGIC})
    );
    ASSERT_NIL(writer->write(record));
    ASSERT_NIL(writer->close());
}

/// @brief reads every record of the segment at path.
std::vector<journal::Record> read_records(const std::filesystem::path &path) {
    auto reader = ASSERT_NIL_P(
        journal::Reader::open(
            {.path = path, .magic = SEGMENT_MAGIC, .types = {1, 2, 3}}
        )
    );
    EXPECT_EQ(reader->header.version, journal::VERSION);
    std::vector<journal::Record> records;
    while (auto record = ASSERT_NIL_P(reader->next()))
        records.push_back(std::move(*record));
    EXPECT_EQ(reader->cut(), 0);
    return records;
}

/// @brief sets the format version of the segment at path, with a valid checksum.
void set_version(const std::filesystem::path &path, const std::uint16_t version) {
    auto data = read_file(path);
    data[8] = static_cast<char>(version);
    data[9] = static_cast<char>(version >> 8);
    const auto end = journal::HEADER_SIZE - 4;
    auto crc = static_cast<std::uint32_t>(absl::ComputeCrc32c(data.substr(0, end)));
    for (auto i = end; i < journal::HEADER_SIZE; i++, crc >>= 8)
        data[i] = static_cast<char>(crc);
    std::ofstream(path, std::ios::binary | std::ios::trunc)
        .write(data.data(), static_cast<std::streamsize>(data.size()));
}

x::uuid::UUID uuid_of(const std::uint8_t first) {
    std::array<std::uint8_t, 16> bytes{};
    for (std::size_t i = 0; i < bytes.size(); i++)
        bytes[i] = static_cast<std::uint8_t>(first + i);
    return x::uuid::UUID(bytes);
}

/// @brief returns a valid header for channels 1 and 2, after edit changes it.
std::string header_payload(const std::function<void(pb::Header &)> &edit) {
    pb::Header pb;
    pb.set_cluster(std::string(16, '\x01'));
    pb.set_task(std::string(16, '\x02'));
    for (const std::uint32_t ch: {1, 2}) {
        pb.add_channels(ch);
        pb.add_indexes(0);
        pb.add_data_types("float32");
    }
    edit(pb);
    return pb.SerializeAsString();
}

x::telem::Frame frame_of(const float value) {
    return {1, x::telem::Series(std::vector<float>{value})};
}

float value_of(const x::telem::Frame &frame) {
    return frame.series->at(0).at<float>(0);
}

Header header_of(const std::uint32_t channel) {
    return Header{
        .cluster = x::uuid::create(),
        .channels = {channel, channel + 1},
        .indexes = {0, 0},
        .data_types = {x::telem::FLOAT32_T, x::telem::FLOAT32_T},
        .subject = {.key = "writer", .name = "Writer", .group = 3},
        .task = x::uuid::create(),
        .rack = 5,
        .created = x::telem::Timestamp(42),
        .version = "0.62.0",
    };
}

/// @brief the header of the v1 fixture.
Header v1_header() {
    return Header{
        .cluster = uuid_of(0x01),
        .channels = {1, 2, 3},
        .indexes = {1, 1, 1},
        .data_types = {x::telem::TIMESTAMP_T, x::telem::FLOAT32_T, x::telem::STRING_T},
        .subject = {.key = "writer", .name = "Writer", .group = 3},
        .task = uuid_of(0x11),
        .rack = 65537,
        .created = x::telem::Timestamp(1700000000000000000),
        .version = "0.62.0",
    };
}

/// @brief the frame of the v1 fixture.
x::telem::Frame v1_frame() {
    x::telem::Frame frame(3);
    frame.emplace(
        1,
        x::telem::Series(std::vector<std::int64_t>{10, 20}, x::telem::TIMESTAMP_T)
    );
    auto values = x::telem::Series(std::vector<float>{1.5, 2.5});
    values.alignment = x::telem::Alignment(2, 5);
    values.time_range = x::telem::TimeRange(10, 21);
    frame.emplace(2, std::move(values));
    frame.emplace(3, x::telem::Series(std::vector<std::string>{"a", "bc"}));
    return frame;
}

void expect_header_eq(const Header &actual, const Header &expected) {
    EXPECT_EQ(actual.cluster, expected.cluster);
    EXPECT_EQ(actual.channels, expected.channels);
    EXPECT_EQ(actual.indexes, expected.indexes);
    EXPECT_EQ(actual.data_types, expected.data_types);
    EXPECT_EQ(actual.subject.key, expected.subject.key);
    EXPECT_EQ(actual.subject.name, expected.subject.name);
    EXPECT_EQ(actual.subject.group, expected.subject.group);
    EXPECT_EQ(actual.task, expected.task);
    EXPECT_EQ(actual.rack, expected.rack);
    EXPECT_EQ(actual.created, expected.created);
    EXPECT_EQ(actual.version, expected.version);
    EXPECT_EQ(actual.time_groups, expected.time_groups);
}

/// @brief a header for channels 1, 2, and 3, whose indexes are not among them, with
/// each channel in its own time group.
Header grouped_header() {
    return Header{
        .cluster = uuid_of(0x01),
        .channels = {1, 2, 3},
        .indexes = {0, 0, 0},
        .data_types = {x::telem::FLOAT32_T, x::telem::FLOAT32_T, x::telem::FLOAT32_T},
        .subject = {.key = "writer", .name = "Writer", .group = 3},
        .task = uuid_of(0x11),
        .rack = 5,
        .created = x::telem::Timestamp(42),
        .version = "0.63.0",
        .time_groups = {{1}, {2}, {3}},
    };
}

x::telem::Series stamps(const std::vector<std::int64_t> &values) {
    return x::telem::Series(values, x::telem::TIMESTAMP_T);
}

std::vector<std::int64_t> time_values(const x::telem::Frame &fr, const std::size_t i) {
    return fr.times->at(i).series.values<std::int64_t>();
}

void expect_v1_frame(const x::telem::Frame &frame) {
    ASSERT_EQ(*frame.channels, (std::vector<std::uint32_t>{1, 2, 3}));
    const auto &times = frame.series->at(0);
    EXPECT_EQ(times.data_type(), x::telem::TIMESTAMP_T);
    EXPECT_EQ(times.values<std::int64_t>(), (std::vector<std::int64_t>{10, 20}));
    const auto &values = frame.series->at(1);
    EXPECT_EQ(values.data_type(), x::telem::FLOAT32_T);
    EXPECT_EQ(values.values<float>(), (std::vector<float>{1.5, 2.5}));
    EXPECT_EQ(values.alignment, x::telem::Alignment(2, 5));
    EXPECT_EQ(values.time_range.start, x::telem::Timestamp(10));
    EXPECT_EQ(values.time_range.end, x::telem::Timestamp(21));
    const auto &strings = frame.series->at(2);
    EXPECT_EQ(strings.data_type(), x::telem::STRING_T);
    EXPECT_EQ(strings.strings(), (std::vector<std::string>{"a", "bc"}));
}
}

class SpoolTest : public ::testing::Test {
protected:
    std::filesystem::path dir;

    void SetUp() override {
        this->dir = std::filesystem::temp_directory_path() /
                    ("spool_test_" + x::uuid::create().to_string());
    }

    void TearDown() override { std::filesystem::remove_all(this->dir); }

    [[nodiscard]] std::unique_ptr<Spool>
    open_spool(const std::uint64_t cap = DEFAULT_CAP) const {
        return ASSERT_NIL_P(Spool::open(Config{.dir = this->dir, .cap = cap}));
    }

    void write_frames(Spool &spool, const Header &header, const int count) const {
        const auto writer = ASSERT_NIL_P(spool.open_writer(header));
        for (int i = 0; i < count; i++)
            ASSERT_NIL(writer->write(frame_of(static_cast<float>(i))));
    }

    /// @brief opens a spool, and expects it to set aside the segment file name with an
    /// error that matches cause.
    void
    expect_set_aside(const std::string &name, const x::errors::Error &cause) const {
        const auto spool = this->open_spool();
        ASSERT_TRUE(spool->segments().empty());
        const auto bad = spool->bad_segments();
        ASSERT_EQ(bad.size(), 1);
        EXPECT_EQ(bad[0].path, this->dir / (name + ".bad"));
        EXPECT_TRUE(bad[0].cause.matches(cause));
        EXPECT_TRUE(is_bad(bad[0].cause));
        EXPECT_FALSE(std::filesystem::exists(this->dir / name));
        EXPECT_TRUE(std::filesystem::exists(bad[0].path));
    }

    /// @brief writes a segment with one frame, and returns its path.
    [[nodiscard]] std::filesystem::path write_segment() const {
        const auto spool = this->open_spool();
        this->write_frames(*spool, header_of(1), 1);
        return this->dir / "0.seg";
    }
};

/// @brief it should read a v1 segment, so every later Driver can read it.
TEST_F(SpoolTest, ReadsV1Segment) {
    std::filesystem::create_directories(this->dir);
    std::filesystem::copy_file(TESTDATA / "v1_segment.bin", this->dir / "0.seg");
    const auto spool = this->open_spool();
    ASSERT_EQ(spool->segments(), std::vector<std::uint64_t>{0});
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    expect_header_eq(reader->header, v1_header());
    const auto read = ASSERT_NIL_P(reader->read());
    const auto &frame = read.value();
    expect_v1_frame(frame);
    EXPECT_TRUE(reader->dropped().empty());
    // A segment with no time groups takes its time from index channels.
    EXPECT_EQ(frame.times, nullptr);
    EXPECT_EQ(frame.groups, nullptr);
    EXPECT_EQ(first_timestamp(reader->header, frame), x::telem::Timestamp(10));
    EXPECT_EQ(end_timestamp(reader->header, frame), x::telem::Timestamp(21));
    ASSERT_FALSE(ASSERT_NIL_P(reader->read()).has_value());
}

/// @brief it should write the same records as the v1 segment.
TEST_F(SpoolTest, WritesV1Segment) {
    {
        const auto spool = this->open_spool();
        ASSERT_NIL(ASSERT_NIL_P(spool->open_writer(v1_header()))->write(v1_frame()));
    }
    const auto expected = read_records(TESTDATA / "v1_segment.bin");
    const auto actual = read_records(this->dir / "0.seg");
    ASSERT_EQ(actual.size(), expected.size());
    pb::Header expected_header, actual_header;
    ASSERT_TRUE(expected_header.ParseFromString(expected[0].payload));
    ASSERT_TRUE(actual_header.ParseFromString(actual[0].payload));
    EXPECT_EQ(actual[0].type, expected[0].type);
    EXPECT_EQ(actual_header.SerializeAsString(), expected_header.SerializeAsString());
    pb::Frame expected_frame, actual_frame;
    ASSERT_TRUE(expected_frame.ParseFromString(expected[1].payload));
    ASSERT_TRUE(actual_frame.ParseFromString(actual[1].payload));
    EXPECT_EQ(actual[1].type, expected[1].type);
    EXPECT_EQ(actual_frame.SerializeAsString(), expected_frame.SerializeAsString());
}

/// @brief it should read back every header field and the frames after a reopen.
TEST_F(SpoolTest, ReadsBackAfterReopen) {
    const auto header = header_of(1);
    {
        const auto spool = this->open_spool();
        this->write_frames(*spool, header, 3);
    }
    const auto spool = this->open_spool();
    const auto segments = spool->segments();
    ASSERT_EQ(segments.size(), 1);
    const auto reader = ASSERT_NIL_P(spool->open_reader(segments[0]));
    expect_header_eq(reader->header, header);
    for (int i = 0; i < 3; i++) {
        const auto frame = ASSERT_NIL_P(reader->read());
        ASSERT_EQ(value_of(frame.value()), static_cast<float>(i));
    }
    ASSERT_FALSE(ASSERT_NIL_P(reader->read()).has_value());
}

/// @brief it should rebuild each series from the data types of the header.
TEST_F(SpoolTest, RoundTripsFrame) {
    {
        const auto spool = this->open_spool();
        ASSERT_NIL(ASSERT_NIL_P(spool->open_writer(v1_header()))->write(v1_frame()));
    }
    const auto spool = this->open_spool();
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    const auto frame = ASSERT_NIL_P(reader->read());
    expect_v1_frame(frame.value());
}

/// @brief it should not write the data type of each series to the segment.
TEST_F(SpoolTest, OmitsDataTypesFromFrames) {
    const auto spool = this->open_spool();
    this->write_frames(*spool, header_of(1), 3);
    const auto segment = read_file(this->dir / "0.seg");
    std::size_t count = 0;
    for (auto i = segment.find("float32"); i != std::string::npos;
         i = segment.find("float32", i + 1))
        count++;
    ASSERT_EQ(count, 2);
}

/// @brief it should read back the time of each time group of a frame, with the group
/// of each series.
TEST_F(SpoolTest, RoundTripsTheTimesOfTimeGroups) {
    {
        const auto spool = this->open_spool();
        const auto writer = ASSERT_NIL_P(spool->open_writer(grouped_header()));
        x::telem::Frame fr(2);
        fr.emplace(1, x::telem::Series(std::vector<float>{1, 2}));
        fr.emplace(3, x::telem::Series(std::vector<float>{3}));
        fr.emplace_time(0, stamps({10, 20}));
        fr.emplace_time(2, stamps({15}));
        ASSERT_NIL(writer->write(fr));
    }
    const auto spool = this->open_spool();
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    expect_header_eq(reader->header, grouped_header());
    const auto fr = ASSERT_NIL_P(reader->read()).value();
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{1, 3}));
    ASSERT_NE(fr.groups, nullptr);
    EXPECT_EQ(*fr.groups, (std::vector<std::uint32_t>{0, 2}));
    ASSERT_NE(fr.times, nullptr);
    ASSERT_EQ(fr.times->size(), 2);
    EXPECT_EQ(fr.times->at(0).group, 0);
    EXPECT_EQ(fr.times->at(0).series.data_type(), x::telem::TIMESTAMP_T);
    EXPECT_EQ(time_values(fr, 0), (std::vector<std::int64_t>{10, 20}));
    EXPECT_EQ(fr.times->at(1).group, 2);
    EXPECT_EQ(time_values(fr, 1), (std::vector<std::int64_t>{15}));
}

/// @brief it should write the time groups of the header and the times of each frame in
/// the wire format of the record messages.
TEST_F(SpoolTest, WritesTimesInTheFormatOfTheRecordMessages) {
    {
        const auto spool = this->open_spool();
        const auto writer = ASSERT_NIL_P(spool->open_writer(grouped_header()));
        x::telem::Frame fr(2);
        fr.emplace(1, x::telem::Series(std::vector<float>{1}));
        fr.emplace(2, x::telem::Series(std::vector<float>{2}));
        fr.emplace_time(0, stamps({10}));
        auto second = stamps({20, 30});
        second.alignment = x::telem::Alignment(1, 7);
        second.time_range = x::telem::TimeRange(20, 31);
        fr.emplace_time(1, std::move(second));
        ASSERT_NIL(writer->write(fr));
    }
    const auto records = read_records(this->dir / "0.seg");
    pb::Header header;
    ASSERT_TRUE(header.ParseFromString(records[0].payload));
    ASSERT_EQ(header.time_groups_size(), 3);
    EXPECT_EQ(header.time_groups(2).keys(0), 3);
    pb::Frame frame;
    ASSERT_TRUE(frame.ParseFromString(records[1].payload));
    ASSERT_EQ(frame.times_size(), 2);
    EXPECT_EQ(frame.times(0).group(), 0);
    EXPECT_EQ(frame.times(0).series().data().size(), 8);
    EXPECT_EQ(frame.times(1).group(), 1);
    EXPECT_EQ(frame.times(1).series().data().size(), 16);
    EXPECT_EQ(frame.times(1).series().alignment(), x::telem::Alignment(1, 7).uint64());
    EXPECT_EQ(frame.times(1).series().start(), 20);
    EXPECT_EQ(frame.times(1).series().end(), 31);
}

/// @brief it should refuse a header with a channel in two time groups or a time group
/// with no channel.
TEST_F(SpoolTest, RefusesTimeGroupsThatAreNotValid) {
    const auto spool = this->open_spool();
    auto shared = grouped_header();
    shared.time_groups = {{1, 2}, {2}};
    const auto shared_err = spool->open_writer(shared).second;
    ASSERT_OCCURRED_AS(shared_err, BASE_ERROR);
    EXPECT_EQ(shared_err.data(), "header has channel 2 in two time groups");
    auto empty = grouped_header();
    empty.time_groups = {{1}, {}};
    const auto empty_err = spool->open_writer(empty).second;
    ASSERT_OCCURRED_AS(empty_err, BASE_ERROR);
    EXPECT_EQ(empty_err.data(), "header has time group 1 with no channel");
}

/// @brief it should set aside a segment whose header has a channel in two time groups.
TEST_F(SpoolTest, SetsAsideHeaderWithAChannelInTwoTimeGroups) {
    std::filesystem::create_directories(this->dir);
    append_record(
        this->dir / "0.seg",
        {.type = 1, .payload = header_payload([](pb::Header &h) {
                        h.add_time_groups()->add_keys(1);
                        h.add_time_groups()->add_keys(1);
                    })}
    );
    this->expect_set_aside("0.seg", CORRUPT);
}

/// @brief it should reject a time whose group is not a time group of the header, a
/// second time of one group, and a time that is not timestamps.
TEST_F(SpoolTest, RejectsATimeThatDoesNotMatchTheHeader) {
    const auto spool = this->open_spool();
    const auto writer = ASSERT_NIL_P(spool->open_writer(grouped_header()));
    const auto write = [&](const std::uint32_t group, x::telem::Series time) {
        x::telem::Frame fr(1);
        fr.emplace(1, x::telem::Series(std::vector<float>{1}));
        fr.emplace_time(group, std::move(time));
        if (group == 0) fr.emplace_time(0, stamps({1}));
        return writer->write(fr);
    };
    const auto outside = write(3, stamps({1}));
    ASSERT_OCCURRED_AS(outside, MISMATCH);
    EXPECT_EQ(outside.data(), "time of group 3 is not a time group of the header");
    const auto none = write(x::telem::NO_GROUP, stamps({1}));
    ASSERT_OCCURRED_AS(none, MISMATCH);
    EXPECT_EQ(none.data(), "time of group none is not a time group of the header");
    const auto twice = write(0, stamps({1}));
    ASSERT_OCCURRED_AS(twice, MISMATCH);
    EXPECT_EQ(twice.data(), "frame has two times of group 0");
    const auto floats = write(1, x::telem::Series(std::vector<float>{1}));
    ASSERT_OCCURRED_AS(floats, MISMATCH);
    EXPECT_EQ(floats.data(), "time of group 1 has data type float32, not timestamp");
    const auto plain = ASSERT_NIL_P(spool->open_writer(header_of(1)));
    x::telem::Frame fr(1);
    fr.emplace(1, x::telem::Series(std::vector<float>{1}));
    fr.emplace_time(0, stamps({1}));
    ASSERT_OCCURRED_AS(plain->write(fr), MISMATCH);
}

/// @brief it should fail on a frame whose time names a position outside the time
/// groups of the header.
TEST_F(SpoolTest, FailsOnFrameWithTimeOutsideTheHeader) {
    {
        const auto spool = this->open_spool();
        const auto writer = ASSERT_NIL_P(spool->open_writer(grouped_header()));
        ASSERT_NIL(writer->write(frame_of(1)));
    }
    pb::Frame frame;
    frame.add_channels(1);
    frame.add_series()->set_data(std::string(4, '\0'));
    auto *time = frame.add_times();
    time->set_group(3);
    time->mutable_series()->set_data(std::string(8, '\0'));
    append_record(
        this->dir / "0.seg",
        {.type = 2, .payload = frame.SerializeAsString()}
    );
    const auto spool = this->open_spool();
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
    const auto err = reader->read().second;
    ASSERT_OCCURRED_AS(err, CORRUPT);
    EXPECT_EQ(err.data(), "time of group 3 is not a time group of the header");
}

/// @brief it should take the first and end times of a frame from the times of its
/// groups before the time ranges of its series.
TEST_F(SpoolTest, TakesTheTimesOfAFrameFromItsTimeGroups) {
    x::telem::Frame fr(1);
    auto values = x::telem::Series(std::vector<float>{1, 2});
    values.time_range = x::telem::TimeRange(1, 100);
    fr.emplace(1, std::move(values));
    fr.emplace_time(0, stamps({30, 40}));
    fr.emplace_time(2, stamps({20, 25}));
    EXPECT_EQ(first_timestamp(grouped_header(), fr), x::telem::Timestamp(20));
    EXPECT_EQ(end_timestamp(grouped_header(), fr), x::telem::Timestamp(41));
}

/// @brief it should remove the dropped channels from the time groups, and the groups
/// that lose every channel, and map each group to its new position.
TEST_F(SpoolTest, PresentRemovesTimeGroupsThatLoseEveryChannel) {
    const auto header = grouped_header();
    const auto kept = present(header, {2});
    EXPECT_EQ(kept.channels, (std::vector<std::uint32_t>{1, 3}));
    EXPECT_EQ(kept.time_groups, (std::vector<std::vector<std::uint32_t>>{{1}, {3}}));
    EXPECT_EQ(
        group_map(header, kept),
        (std::vector<std::uint32_t>{0, x::telem::NO_GROUP, 1})
    );
    auto pair = grouped_header();
    pair.time_groups = {{1, 2}, {3}};
    const auto partial = present(pair, {2});
    EXPECT_EQ(partial.time_groups, (std::vector<std::vector<std::uint32_t>>{{1}, {3}}));
    EXPECT_EQ(group_map(pair, partial), (std::vector<std::uint32_t>{0, 1}));
}

/// @brief it should move the times and the groups of a frame to their positions in a
/// header with fewer time groups, leave out the time of a removed group, and leave
/// the frame unchanged.
TEST_F(SpoolTest, RemapsTheTimesOfThreeGroups) {
    x::telem::Frame fr(2);
    fr.emplace(1, x::telem::Series(std::vector<float>{1}));
    fr.emplace(3, x::telem::Series(std::vector<float>{3}));
    fr.groups = std::make_unique<std::vector<std::uint32_t>>(
        std::vector<std::uint32_t>{0, 2}
    );
    fr.emplace_time(0, stamps({10}));
    fr.emplace_time(1, stamps({20}));
    fr.emplace_time(2, stamps({30}));
    const auto out = remap(fr, {0, x::telem::NO_GROUP, 1});
    ASSERT_EQ(out.times->size(), 2);
    EXPECT_EQ(out.times->at(0).group, 0);
    EXPECT_EQ(time_values(out, 0), (std::vector<std::int64_t>{10}));
    EXPECT_EQ(out.times->at(1).group, 1);
    EXPECT_EQ(time_values(out, 1), (std::vector<std::int64_t>{30}));
    EXPECT_EQ(*out.groups, (std::vector<std::uint32_t>{0, 1}));
    EXPECT_EQ(fr.times->size(), 3);
    EXPECT_EQ(*fr.groups, (std::vector<std::uint32_t>{0, 2}));
}

/// @brief it should keep the time of each group that keeps a channel when it strips
/// orphaned channels.
TEST_F(SpoolTest, StripKeepsTheTimeOfGroupsThatKeepAChannel) {
    x::telem::Frame fr(2);
    fr.emplace(1, x::telem::Series(std::vector<float>{1}));
    fr.emplace(2, x::telem::Series(std::vector<float>{2, 3}));
    fr.groups = std::make_unique<std::vector<std::uint32_t>>(
        std::vector<std::uint32_t>{0, 1}
    );
    fr.emplace_time(0, stamps({10}));
    fr.emplace_time(1, stamps({20, 30}));
    EXPECT_EQ(strip({2}, fr), 2);
    EXPECT_EQ(*fr.channels, std::vector<std::uint32_t>{1});
    ASSERT_EQ(fr.times->size(), 1);
    EXPECT_EQ(fr.times->at(0).group, 0);
}

/// @brief it should reject a frame with a channel that is not in the header.
TEST_F(SpoolTest, RejectsFrameWithUnknownChannel) {
    const auto spool = this->open_spool();
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
    ASSERT_MATCHES(
        writer->write({7, x::telem::Series(std::vector<float>{1})}),
        MISMATCH
    );
    ASSERT_NIL(writer->write(frame_of(1)));
}

/// @brief it should reject a series with another data type than the header.
TEST_F(SpoolTest, RejectsFrameWithWrongDataType) {
    const auto spool = this->open_spool();
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
    ASSERT_MATCHES(
        writer->write({1, x::telem::Series(std::vector<double>{1})}),
        MISMATCH
    );
}

/// @brief it should give back the channels that the authority filter dropped from
/// each frame, in the dropped field of the frame record.
TEST_F(SpoolTest, KeepsTheDroppedChannelsOfEachFrame) {
    {
        const auto spool = this->open_spool();
        const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
        ASSERT_NIL(writer->write(frame_of(1), {2}));
        ASSERT_NIL(writer->write(frame_of(2)));
        ASSERT_NIL(writer->close());
    }
    const auto records = read_records(this->dir / "0.seg");
    pb::Frame record;
    ASSERT_TRUE(record.ParseFromString(records[1].payload));
    ASSERT_EQ(record.dropped_size(), 1);
    EXPECT_EQ(record.dropped(0), 2);
    const auto spool = this->open_spool();
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    EXPECT_EQ(value_of(ASSERT_NIL_P(reader->read()).value()), 1);
    EXPECT_EQ(reader->dropped(), std::vector<std::uint32_t>{2});
    EXPECT_EQ(value_of(ASSERT_NIL_P(reader->read()).value()), 2);
    EXPECT_TRUE(reader->dropped().empty());
}

/// @brief it should reject a dropped channel that is not in the header or that is in
/// the frame.
TEST_F(SpoolTest, RejectsADroppedChannelThatDoesNotMatch) {
    const auto spool = this->open_spool();
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
    ASSERT_MATCHES(writer->write(frame_of(1), {7}), MISMATCH);
    ASSERT_MATCHES(writer->write(frame_of(1), {1}), MISMATCH);
    ASSERT_NIL(writer->write(frame_of(1), {2}));
}

/// @brief it should fail on a frame whose dropped channel is not in the header.
TEST_F(SpoolTest, FailsOnFrameWithUnknownDroppedChannel) {
    const auto path = this->write_segment();
    pb::Frame frame;
    frame.add_channels(1);
    frame.add_series()->set_data(std::string(4, '\0'));
    frame.add_dropped(9);
    append_record(path, {.type = 2, .payload = frame.SerializeAsString()});
    const auto spool = this->open_spool();
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
    ASSERT_OCCURRED_AS_P(reader->read(), CORRUPT);
}

/// @brief it should read the dropped channels of a frame whose record does not pack
/// them.
TEST_F(SpoolTest, ReadsUnpackedDroppedChannels) {
    const auto path = this->write_segment();
    pb::Frame frame;
    frame.add_channels(1);
    frame.add_series()->set_data(std::string(4, '\0'));
    auto payload = frame.SerializeAsString();
    // Field 3 as a varint: the tag 0x18 and channel 2.
    payload += std::string("\x18\x02", 2);
    append_record(path, {.type = 2, .payload = payload});
    const auto spool = this->open_spool();
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
    ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
    EXPECT_EQ(reader->dropped(), std::vector<std::uint32_t>{2});
}

/// @brief it should reject a header without a data type for each channel.
TEST_F(SpoolTest, RejectsInvalidHeader) {
    const auto spool = this->open_spool();
    auto header = header_of(1);
    header.data_types.pop_back();
    ASSERT_OCCURRED_AS_P(spool->open_writer(header), BASE_ERROR);
    ASSERT_TRUE(spool->segments().empty());
}

/// @brief it should list a segment after close, and refuse later frames.
TEST_F(SpoolTest, ClosesWriter) {
    const auto spool = this->open_spool();
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
    ASSERT_NIL(writer->write(frame_of(1)));
    ASSERT_NIL(writer->close());
    ASSERT_EQ(spool->segments().size(), 1);
    ASSERT_MATCHES(writer->write(frame_of(2)), BASE_ERROR);
    ASSERT_NIL(writer->close());
}

/// @brief it should keep the segments of a held writer out of segments() until each
/// is shared, and list them all after a reopen.
TEST_F(SpoolTest, HoldsSegmentsUntilShared) {
    {
        const auto spool = this->open_spool();
        const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1), true));
        ASSERT_NIL(writer->write(frame_of(1)));
        ASSERT_NIL(writer->close());
        ASSERT_EQ(writer->segments(), std::vector<std::uint64_t>{0});
        ASSERT_TRUE(spool->segments().empty());
        const auto reader = ASSERT_NIL_P(spool->open_reader(0));
        ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
        this->write_frames(*spool, header_of(1), 1);
        ASSERT_EQ(spool->segments(), std::vector<std::uint64_t>{1});
        spool->share(0);
        ASSERT_EQ(spool->segments(), (std::vector<std::uint64_t>{0, 1}));
    }
    {
        const auto spool = this->open_spool();
        const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1), true));
        ASSERT_NIL(writer->write(frame_of(1)));
    }
    ASSERT_EQ(this->open_spool()->segments().size(), 3);
}

/// @brief it should sync a held writer at sync_bytes unless it is buffered, which
/// syncs only when its segment ends.
TEST_F(SpoolTest, SyncsAHeldWriterUnlessBuffered) {
    auto syncs = std::make_shared<int>(0);
    const auto spool = ASSERT_NIL_P(
        Spool::open({
            .dir = this->dir,
            .sync_bytes = 1,
            .on_sync = [syncs](const x::errors::Error &err) {
                ++*syncs;
                return err;
            },
        })
    );
    // The first write opens the segment file, which syncs it.
    const auto held = ASSERT_NIL_P(spool->open_writer(header_of(1), true));
    ASSERT_NIL(held->write(frame_of(0)));
    *syncs = 0;
    for (int i = 1; i < 4; i++)
        ASSERT_NIL(held->write(frame_of(static_cast<float>(i))));
    EXPECT_EQ(*syncs, 3);
    const auto buffered = ASSERT_NIL_P(spool->open_writer(header_of(1), true, true));
    ASSERT_NIL(buffered->write(frame_of(0)));
    *syncs = 0;
    for (int i = 1; i < 4; i++)
        ASSERT_NIL(buffered->write(frame_of(static_cast<float>(i))));
    EXPECT_EQ(*syncs, 0);
}

/// @brief it should reject a header with a data type it does not know.
TEST_F(SpoolTest, RejectsUnknownDataType) {
    const auto spool = this->open_spool();
    auto header = header_of(1);
    header.data_types[0] = x::telem::DataType("complex128");
    ASSERT_OCCURRED_AS_P(spool->open_writer(header), BASE_ERROR);
}

/// @brief it should fail to remove a segment that is not closed.
TEST_F(SpoolTest, RejectsRemoveOfOpenSegment) {
    const auto spool = this->open_spool();
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
    ASSERT_NIL(writer->write(frame_of(1)));
    ASSERT_MATCHES(spool->remove(0), BASE_ERROR);
}

/// @brief it should list a segment only after its writer closes.
TEST_F(SpoolTest, ListsClosedSegmentsOnly) {
    const auto spool = this->open_spool();
    auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
    ASSERT_NIL(writer->write(frame_of(1)));
    ASSERT_NIL(writer->sync_if_due());
    ASSERT_TRUE(spool->segments().empty());
    writer.reset();
    ASSERT_EQ(spool->segments().size(), 1);
}

/// @brief it should list segments in the order their writers opened.
TEST_F(SpoolTest, ListsSegmentsInOrder) {
    {
        const auto spool = this->open_spool();
        auto first = ASSERT_NIL_P(spool->open_writer(header_of(1)));
        auto second = ASSERT_NIL_P(spool->open_writer(header_of(2)));
        auto third = ASSERT_NIL_P(spool->open_writer(header_of(3)));
        ASSERT_NIL(third->write({3, x::telem::Series(std::vector<float>{3})}));
        ASSERT_NIL(first->write({1, x::telem::Series(std::vector<float>{1})}));
        ASSERT_NIL(second->write({2, x::telem::Series(std::vector<float>{2})}));
    }
    const auto spool = this->open_spool();
    const auto segments = spool->segments();
    ASSERT_EQ(segments.size(), 3);
    for (std::uint32_t i = 0; i < segments.size(); i++) {
        const auto reader = ASSERT_NIL_P(spool->open_reader(segments[i]));
        ASSERT_EQ(reader->header.channels[0], i + 1);
    }
}

/// @brief it should refuse and count every frame after the cap is reached.
TEST_F(SpoolTest, RefusesAndCountsFramesPastCap) {
    const auto spool = this->open_spool(300);
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
    ASSERT_NIL(writer->write(frame_of(1)));
    x::errors::Error err;
    while (!err)
        err = writer->write(frame_of(2));
    ASSERT_MATCHES(err, FULL);
    err = writer->write(frame_of(3));
    ASSERT_MATCHES(err, FULL);
    ASSERT_EQ(spool->refused(), 2);
}

/// @brief it should give the latest end of the frames that it kept, and leave out a
/// refused frame.
TEST_F(SpoolTest, GivesTheEndOfTheFramesItKept) {
    const auto spool = this->open_spool(300);
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
    ASSERT_FALSE(writer->end().has_value());
    const auto ranged = [](const float value, const std::int64_t end) {
        auto series = x::telem::Series(value);
        series.time_range = {x::telem::Timestamp(end - 1), x::telem::Timestamp(end)};
        return x::telem::Frame(1, std::move(series));
    };
    ASSERT_NIL(writer->write(ranged(1, 30)));
    ASSERT_NIL(writer->write(ranged(2, 20)));
    ASSERT_EQ(writer->end(), x::telem::Timestamp(30));
    x::errors::Error err;
    while (!err)
        err = writer->write(ranged(3, 50));
    ASSERT_MATCHES(err, FULL);
    ASSERT_MATCHES(writer->write(ranged(4, 90)), FULL);
    ASSERT_EQ(writer->end(), x::telem::Timestamp(50));
}

/// @brief it should refuse a frame larger than the cap as too large, not as full.
TEST_F(SpoolTest, RefusesFrameLargerThanCap) {
    const auto spool = this->open_spool(300);
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
    const x::telem::Frame large(1, x::telem::Series(std::vector<float>(100)));
    const auto err = writer->write(large);
    ASSERT_MATCHES(err, TOO_LARGE);
    ASSERT_FALSE(err.matches(FULL));
    ASSERT_FALSE(writer->kept_last());
    ASSERT_MATCHES(writer->write(frame_of(1)), TOO_LARGE);
    ASSERT_EQ(spool->refused(), 2);
    ASSERT_NIL(ASSERT_NIL_P(spool->open_writer(header_of(1)))->write(frame_of(1)));
}

/// @brief it should start a new segment when a frame would make one larger than
/// segment_bytes, and keep the frames in order across segments.
TEST_F(SpoolTest, StartsNewSegmentAtSegmentBytes) {
    std::uint64_t one = 0;
    {
        const auto spool = this->open_spool();
        this->write_frames(*spool, header_of(1), 1);
        one = std::filesystem::file_size(this->dir / "0.seg");
        ASSERT_NIL(spool->remove(0));
    }
    const auto header = header_of(1);
    {
        const auto spool = ASSERT_NIL_P(
            Spool::open(Config{.dir = this->dir, .segment_bytes = one})
        );
        this->write_frames(*spool, header, 3);
        ASSERT_EQ(spool->segments(), (std::vector<std::uint64_t>{0, 1, 2}));
    }
    const auto spool = this->open_spool();
    float expected = 0;
    for (const auto key: spool->segments()) {
        EXPECT_EQ(
            std::filesystem::file_size(this->dir / (std::to_string(key) + ".seg")),
            one
        );
        const auto reader = ASSERT_NIL_P(spool->open_reader(key));
        expect_header_eq(reader->header, header);
        const auto frame = ASSERT_NIL_P(reader->read());
        EXPECT_EQ(value_of(frame.value()), expected++);
        ASSERT_FALSE(ASSERT_NIL_P(reader->read()).has_value());
    }
}

/// @brief it should refuse a frame larger than max_payload before it starts a new
/// segment, so the segment of the writer stays open.
TEST_F(SpoolTest, RefusesTooLargeFrameBeforeNewSegment) {
    std::uint64_t one = 0;
    {
        const auto spool = this->open_spool();
        this->write_frames(*spool, header_of(1), 1);
        one = std::filesystem::file_size(this->dir / "0.seg");
        ASSERT_NIL(spool->remove(0));
    }
    const auto spool = ASSERT_NIL_P(
        Spool::open(Config{.dir = this->dir, .segment_bytes = one, .max_payload = 1024})
    );
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
    ASSERT_NIL(writer->write(frame_of(0)));
    const x::telem::Frame large(1, x::telem::Series(std::vector<float>(256)));
    ASSERT_MATCHES(writer->write(large), TOO_LARGE);
    EXPECT_TRUE(spool->segments().empty());
    ASSERT_NIL(writer->close());
    EXPECT_EQ(spool->segments(), std::vector<std::uint64_t>{0});
}

/// @brief it should free the space of each drained segment while a writer keeps
/// writing.
TEST_F(SpoolTest, FreesSpaceOfDrainedSegments) {
    std::uint64_t one = 0;
    {
        const auto spool = this->open_spool();
        this->write_frames(*spool, header_of(1), 1);
        one = std::filesystem::file_size(this->dir / "0.seg");
        ASSERT_NIL(spool->remove(0));
    }
    const auto spool = ASSERT_NIL_P(
        Spool::open(Config{.dir = this->dir, .cap = 2 * one, .segment_bytes = one})
    );
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
    for (int i = 0; i < 10; i++) {
        ASSERT_NIL(writer->write(frame_of(static_cast<float>(i))));
        for (const auto key: spool->segments())
            ASSERT_NIL(spool->remove(key));
    }
}

/// @brief it should count the bytes of every file it writes against the cap.
TEST_F(SpoolTest, CountsSegmentBytesExactly) {
    std::uint64_t size = 0;
    {
        const auto spool = this->open_spool();
        this->write_frames(*spool, header_of(1), 3);
        size = std::filesystem::file_size(this->dir / "0.seg");
        ASSERT_NIL(spool->remove(0));
    }
    const auto capped = this->open_spool(size);
    this->write_frames(*capped, header_of(1), 3);
    ASSERT_MATCHES(
        ASSERT_NIL_P(capped->open_writer(header_of(1)))->write(frame_of(1)),
        FULL
    );
}

/// @brief it should accept frames again after a removed segment frees space.
TEST_F(SpoolTest, AcceptsFramesAfterRemove) {
    const auto spool = this->open_spool(300);
    {
        const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
        while (!writer->write(frame_of(1))) {}
    }
    ASSERT_NIL(spool->remove(spool->segments()[0]));
    ASSERT_TRUE(spool->segments().empty());
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
    ASSERT_NIL(writer->write(frame_of(1)));
}

/// @brief it should remove a segment whose first write fails, and fail later writes.
TEST_F(SpoolTest, RemovesSegmentOfFailedWrite) {
    const auto spool = this->open_spool(1000);
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
    std::filesystem::create_directory(this->dir / "0.seg");
    auto err = writer->write(frame_of(1));
    ASSERT_MATCHES(err, x::fs::FS_ERROR);
    const auto again = writer->write(frame_of(2));
    ASSERT_EQ(again.data(), err.data());
    ASSERT_FALSE(std::filesystem::exists(this->dir / "0.seg"));
    ASSERT_NIL(ASSERT_NIL_P(spool->open_writer(header_of(1)))->write(frame_of(1)));
    ASSERT_EQ(spool->refused(), 2);
}

/// @brief it should refuse frames that would leave less than min_free on the disk.
TEST_F(SpoolTest, RefusesFramesBelowMinFree) {
    const auto spool = ASSERT_NIL_P(
        Spool::open(Config{.dir = this->dir, .min_free = UINT64_MAX})
    );
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
    ASSERT_MATCHES(writer->write(frame_of(1)), FULL);
    ASSERT_FALSE(writer->kept_last());
    ASSERT_MATCHES(writer->write(frame_of(2)), FULL);
    ASSERT_EQ(spool->refused(), 2);
    ASSERT_FALSE(std::filesystem::exists(this->dir / "0.seg"));
}

/// @brief it should check the free space again within 64 MB of new frames after a
/// remove lowers the bytes it holds.
TEST_F(SpoolTest, ChecksFreeSpaceAfterRemove) {
    auto free = std::make_shared<std::uint64_t>(1000ULL * 1000 * 1000 * 1000);
    const auto spool = ASSERT_NIL_P(
        Spool::open(
            Config{
                .dir = this->dir,
                .min_free = 0,
                .available = [free](const std::filesystem::path &) {
                    return std::pair{*free, x::errors::NIL};
                },
            }
        )
    );
    const x::telem::Frame frame(1, x::telem::Series(std::vector<float>(250000)));
    {
        const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
        for (int i = 0; i < 70; i++)
            ASSERT_NIL(writer->write(frame));
    }
    ASSERT_NIL(spool->remove(0));
    *free = 0;
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
    int written = 0;
    while (!writer->write(frame))
        written++;
    ASSERT_LT(written, 64);
    ASSERT_MATCHES(writer->write(frame), FULL);
}

/// @brief it should stop a writer and count its frames when the free space is not
/// known.
TEST_F(SpoolTest, FailsWriterWhenFreeSpaceUnknown) {
    const auto spool = ASSERT_NIL_P(
        Spool::open(
            Config{
                .dir = this->dir,
                .available = [](const std::filesystem::path &) {
                    return std::pair<std::uint64_t, x::errors::Error>{
                        0,
                        x::errors::Error(BASE_ERROR, "no disk")
                    };
                },
            }
        )
    );
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
    ASSERT_MATCHES(writer->write(frame_of(1)), BASE_ERROR);
    ASSERT_MATCHES(writer->write(frame_of(2)), BASE_ERROR);
    ASSERT_EQ(spool->refused(), 2);
    ASSERT_FALSE(std::filesystem::exists(this->dir / "0.seg"));
}

/// @brief it should refuse and count a frame larger than the record limit, and every
/// frame after it.
TEST_F(SpoolTest, RefusesFrameLargerThanRecordLimit) {
    const auto spool = this->open_spool();
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
    const x::telem::Frame large(
        1,
        x::telem::Series(std::vector<float>(journal::MAX_PAYLOAD / sizeof(float) + 1))
    );
    ASSERT_MATCHES(writer->write(large), TOO_LARGE);
    ASSERT_MATCHES(writer->write(frame_of(1)), TOO_LARGE);
    ASSERT_EQ(spool->refused(), 2);
    ASSERT_FALSE(std::filesystem::exists(this->dir / "0.seg"));
}

/// @brief it should refuse and count a frame larger than the max_payload of the config,
/// and every frame after it.
TEST_F(SpoolTest, RefusesFrameLargerThanMaxPayload) {
    const auto spool = ASSERT_NIL_P(
        Spool::open(Config{.dir = this->dir, .max_payload = 1024})
    );
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
    const x::telem::Frame large(1, x::telem::Series(std::vector<float>(256)));
    ASSERT_MATCHES(writer->write(large), TOO_LARGE);
    ASSERT_MATCHES(writer->write(frame_of(1)), TOO_LARGE);
    ASSERT_EQ(spool->refused(), 2);
    ASSERT_FALSE(std::filesystem::exists(this->dir / "0.seg"));
    ASSERT_NIL(ASSERT_NIL_P(spool->open_writer(header_of(1)))->write(frame_of(1)));
}

/// @brief it should call on_create with each file it creates.
TEST_F(SpoolTest, CallsOnCreate) {
    auto created = std::make_shared<std::vector<std::string>>();
    {
        const auto spool = ASSERT_NIL_P(
            Spool::open(
                Config{
                    .dir = this->dir,
                    .on_create = [created](const std::filesystem::path &path) {
                        created->push_back(path.filename().string());
                        return x::errors::NIL;
                    },
                }
            )
        );
        this->write_frames(*spool, header_of(1), 1);
        const auto reader = ASSERT_NIL_P(spool->open_reader(0));
        ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
        ASSERT_NIL(reader->commit());
    }
    ASSERT_EQ(created->size(), 3);
    EXPECT_EQ(created->at(0), "LOCK");
    EXPECT_TRUE(created->at(1).starts_with("0.seg"));
    EXPECT_TRUE(created->at(2).starts_with("0.offset"));
}

/// @brief it should move the offset after each read, and start a later reader at an
/// offset that it commits.
TEST_F(SpoolTest, StartsALaterReaderAtACommittedOffset) {
    const auto spool = this->open_spool();
    this->write_frames(*spool, header_of(1), 3);
    {
        const auto reader = ASSERT_NIL_P(spool->open_reader(0));
        const auto start = reader->offset();
        ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
        const auto first = reader->offset();
        EXPECT_GT(first, start);
        ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
        EXPECT_GT(reader->offset(), first);
        ASSERT_NIL(reader->commit(first));
    }
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    EXPECT_EQ(value_of(ASSERT_NIL_P(reader->read()).value()), 1.0f);
}

/// @brief it should refuse a writer whose header is larger than max_payload.
TEST_F(SpoolTest, RefusesWriterWithHeaderLargerThanMaxPayload) {
    const auto spool = ASSERT_NIL_P(
        Spool::open(Config{.dir = this->dir, .max_payload = 16})
    );
    ASSERT_OCCURRED_AS_P(spool->open_writer(header_of(1)), TOO_LARGE);
    ASSERT_TRUE(spool->segments().empty());
}

/// @brief it should reject a header that lists a channel twice.
TEST_F(SpoolTest, RejectsHeaderWithDuplicateChannel) {
    const auto spool = this->open_spool();
    auto header = header_of(1);
    header.channels[1] = 1;
    ASSERT_OCCURRED_AS_P(spool->open_writer(header), BASE_ERROR);
}

/// @brief it should reject a header with an index that is not one of its channels.
TEST_F(SpoolTest, RejectsHeaderWithUnknownIndex) {
    const auto spool = this->open_spool();
    auto header = header_of(1);
    header.indexes[1] = 9;
    ASSERT_OCCURRED_AS_P(spool->open_writer(header), BASE_ERROR);
}

/// @brief it should fail to open a reader on a segment that is not closed.
TEST_F(SpoolTest, RejectsReaderOfOpenSegment) {
    const auto spool = this->open_spool();
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
    ASSERT_NIL(writer->write(frame_of(1)));
    ASSERT_OCCURRED_AS_P(spool->open_reader(0), BASE_ERROR);
}

/// @brief it should fail to commit a read offset after the segment is removed.
TEST_F(SpoolTest, RejectsCommitAfterRemove) {
    const auto spool = this->open_spool();
    this->write_frames(*spool, header_of(1), 1);
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
    ASSERT_FALSE(ASSERT_NIL_P(reader->read()).has_value());
    ASSERT_NIL(spool->remove(0));
    ASSERT_MATCHES(reader->commit(), BASE_ERROR);
    ASSERT_FALSE(std::filesystem::exists(this->dir / "0.offset"));
}

/// @brief it should mark the frames up to the read offset as sent for every reader of
/// the segment, until the segment is removed.
TEST_F(SpoolTest, MarksSentFramesUntilRemove) {
    const auto spool = this->open_spool();
    this->write_frames(*spool, header_of(1), 3);
    {
        const auto reader = ASSERT_NIL_P(spool->open_reader(0));
        ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
        ASSERT_FALSE(reader->sent(reader->offset()));
        reader->mark_sent();
        ASSERT_TRUE(reader->sent(reader->offset()));
    }
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
    ASSERT_TRUE(reader->sent(reader->offset()));
    ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
    ASSERT_FALSE(reader->sent(reader->offset()));
    ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
    ASSERT_FALSE(ASSERT_NIL_P(reader->read()).has_value());
    ASSERT_NIL(spool->remove(0));
    this->write_frames(*spool, header_of(1), 1);
    const auto next = ASSERT_NIL_P(spool->open_reader(1));
    ASSERT_FALSE(next->sent(0));
}

/// @brief it should hold the shared segments whose header matches and that no reader
/// has open.
TEST_F(SpoolTest, ClaimsTheSegmentsThatMatch) {
    const auto spool = this->open_spool();
    const auto mine = header_of(1);
    this->write_frames(*spool, mine, 1);
    this->write_frames(*spool, header_of(1), 1);
    this->write_frames(*spool, mine, 1);
    this->write_frames(*spool, mine, 1);
    const auto open = ASSERT_NIL_P(spool->open_reader(3));
    const auto keys = spool->claim([&](const Header &h) {
        return h.task == mine.task;
    });
    ASSERT_EQ(keys, (std::vector<std::uint64_t>{0, 2}));
    ASSERT_EQ(spool->segments(), (std::vector<std::uint64_t>{1, 3}));
    ASSERT_TRUE(spool->claim([](const Header &) { return true; }).size() == 1);
}

/// @brief it should refuse a shared reader on a claimed segment, and never claim a
/// segment that a shared reader has open.
TEST_F(SpoolTest, KeepsClaimsAndSharedReadersApart) {
    const auto spool = this->open_spool();
    this->write_frames(*spool, header_of(1), 1);
    this->write_frames(*spool, header_of(1), 1);
    const auto all = [](const Header &) { return true; };
    {
        const auto reader = ASSERT_NIL_P(spool->open_shared_reader(1));
        ASSERT_EQ(spool->claim(all), (std::vector<std::uint64_t>{0}));
    }
    ASSERT_OCCURRED_AS_P(spool->open_shared_reader(0), HELD);
    ASSERT_NIL_P(spool->open_reader(0));
    spool->share(0);
    ASSERT_NIL_P(spool->open_shared_reader(0));
}

/// @brief it should return NOT_FOUND for a reader of a removed segment.
TEST_F(SpoolTest, RejectsReaderOfRemovedSegment) {
    const auto spool = this->open_spool();
    this->write_frames(*spool, header_of(1), 1);
    ASSERT_NIL(spool->remove(0));
    ASSERT_OCCURRED_AS_P(spool->open_reader(0), NOT_FOUND);
    ASSERT_OCCURRED_AS_P(spool->open_shared_reader(0), NOT_FOUND);
}

/// @brief it should let a claim take its segment while another claim reads the header
/// of that segment.
TEST_F(SpoolTest, KeepsConcurrentClaimsApart) {
    const auto spool = this->open_spool();
    const auto a = header_of(1);
    const auto b = header_of(1);
    this->write_frames(*spool, a, 1);
    this->write_frames(*spool, b, 1);
    std::vector<std::uint64_t> claimed_by_b;
    const auto claimed_by_a = spool->claim([&](const Header &h) {
        if (h.task == b.task)
            claimed_by_b = spool->claim([&](const Header &inner) {
                return inner.task == b.task;
            });
        return h.task == a.task;
    });
    ASSERT_EQ(claimed_by_a, (std::vector<std::uint64_t>{0}));
    ASSERT_EQ(claimed_by_b, (std::vector<std::uint64_t>{1}));
    ASSERT_TRUE(spool->segments().empty());
}

/// @brief it should leave no read offset when a commit races the remove of its segment.
TEST_F(SpoolTest, LeavesNoOffsetWhenCommitRacesRemove) {
    const auto spool = this->open_spool();
    for (int i = 0; i < 50; i++) {
        this->write_frames(*spool, header_of(1), 1);
        const auto key = spool->segments()[0];
        const auto reader = ASSERT_NIL_P(spool->open_reader(key));
        ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
        x::errors::Error remove_err;
        std::thread remover([&] { remove_err = spool->remove(key); });
        const auto commit_err = reader->commit();
        remover.join();
        ASSERT_NIL(remove_err);
        if (commit_err) { ASSERT_MATCHES(commit_err, BASE_ERROR); }
        ASSERT_FALSE(
            std::filesystem::exists(this->dir / (std::to_string(key) + ".offset"))
        );
    }
}

/// @brief it should never send a committed frame again when a reader opens while its
/// segment is removed.
TEST_F(SpoolTest, SendsNoCommittedFrameWhenOpenRacesRemove) {
    const auto spool = this->open_spool();
    for (int i = 0; i < 50; i++) {
        this->write_frames(*spool, header_of(1), 2);
        const auto key = spool->segments()[0];
        {
            const auto reader = ASSERT_NIL_P(spool->open_reader(key));
            ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
            ASSERT_NIL(reader->commit());
        }
        x::errors::Error remove_err;
        std::thread remover([&] { remove_err = spool->remove(key); });
        auto [reader, err] = spool->open_reader(key);
        remover.join();
        ASSERT_NIL(remove_err);
        if (err) continue;
        const auto [frame, r_err] = reader->read();
        if (r_err || !frame) continue;
        EXPECT_EQ(value_of(*frame), 1);
    }
}

/// @brief it should keep every commit when readers of the same segment open at the same
/// time.
TEST_F(SpoolTest, KeepsCommitsWhileReadersOpen) {
    const auto spool = this->open_spool();
    this->write_frames(*spool, header_of(1), 1);
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
    std::atomic<bool> done = false;
    std::thread opener([&] {
        while (!done)
            ASSERT_NIL_P(spool->open_reader(0));
    });
    for (int i = 0; i < 200; i++)
        ASSERT_NIL(reader->commit());
    done = true;
    opener.join();
}

/// @brief it should resume a reader from the committed offset after a reopen.
TEST_F(SpoolTest, ResumesFromCommittedOffset) {
    {
        const auto spool = this->open_spool();
        this->write_frames(*spool, header_of(1), 3);
        const auto reader = ASSERT_NIL_P(spool->open_reader(spool->segments()[0]));
        ASSERT_NIL_P(reader->read());
        ASSERT_NIL(reader->commit());
        ASSERT_NIL_P(reader->read());
    }
    const auto spool = this->open_spool();
    const auto reader = ASSERT_NIL_P(spool->open_reader(spool->segments()[0]));
    const auto frame = ASSERT_NIL_P(reader->read());
    ASSERT_EQ(value_of(frame.value()), 1);
}

/// @brief it should keep the last commit of any reader of a segment.
TEST_F(SpoolTest, KeepsLastCommitOfTwoReaders) {
    {
        const auto spool = this->open_spool();
        this->write_frames(*spool, header_of(1), 3);
        const auto reader = ASSERT_NIL_P(spool->open_reader(0));
        ASSERT_NIL_P(reader->read());
        ASSERT_NIL(reader->commit());
    }
    {
        const auto spool = this->open_spool();
        const auto ahead = ASSERT_NIL_P(spool->open_reader(0));
        const auto behind = ASSERT_NIL_P(spool->open_reader(0));
        for (int i = 0; i < 2; i++) {
            ASSERT_NIL_P(ahead->read());
            ASSERT_NIL(ahead->commit());
        }
        ASSERT_NIL(behind->commit());
    }
    const auto spool = this->open_spool();
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    const auto frame = ASSERT_NIL_P(reader->read());
    ASSERT_EQ(value_of(frame.value()), 1);
}

#ifndef _WIN32
/// @brief it should count each frame in the buffer of a held segment as refused when
/// the write of the buffer fails, and remove the segment when no frame is left.
TEST_F(SpoolTest, RefusesTheBufferedFramesOfAFailedWrite) {
    const auto spool = this->open_spool();
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1), true, true));
    const x::telem::Frame frame{1, x::telem::Series(std::vector<float>(25000, 1.5f))};
    int written = 0;
    x::errors::Error err;
    {
        x::fs::FileSizeLimit limit(journal::HEADER_SIZE);
        for (; written < 20 && !err; written++)
            err = writer->write(frame);
    }
    ASSERT_OCCURRED_AS(err, x::fs::FS_ERROR);
    EXPECT_GT(written, 1);
    EXPECT_EQ(spool->refused(), written);
    EXPECT_EQ(writer->lost(), written - 1);
    EXPECT_FALSE(std::filesystem::exists(this->dir / "0.seg"));
    ASSERT_NIL(writer->close());
    EXPECT_TRUE(spool->segments().empty());
}
#endif

#ifndef _WIN32
/// @brief it should commit from an open reader after a remove of its segment fails.
/// Windows cannot put a directory at the name of a removed file that a reader holds.
TEST_F(SpoolTest, CommitsAfterFailedRemove) {
    const auto spool = this->open_spool();
    this->write_frames(*spool, header_of(1), 2);
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    ASSERT_NIL_P(reader->read());
    std::filesystem::remove(this->dir / "0.seg");
    std::filesystem::create_directories(this->dir / "0.seg" / "child");
    ASSERT_OCCURRED_AS(spool->remove(0), x::fs::FS_ERROR);
    ASSERT_NIL(reader->commit());
    std::filesystem::remove_all(this->dir / "0.seg");
}
#endif

/// @brief it should read a segment as fully read when its offset is at or past the
/// close record that recover writes.
TEST_F(SpoolTest, ReadsOffsetAtCloseRecordAsFullyRead) {
    for (const std::uint64_t past: {0, 1}) {
        const auto path = this->write_segment();
        const auto close = std::filesystem::file_size(path) - CLOSE_RECORD_SIZE;
        ASSERT_NIL(ASSERT_NIL_P(
                       journal::OffsetFile::open(this->dir / "0.offset", OFFSET_MAGIC)
        )
                       ->commit({.segment = 0, .pos = close + past}));
        ASSERT_TRUE(unseal(path));
        const auto spool = this->open_spool();
        const auto reader = ASSERT_NIL_P(spool->open_reader(0));
        ASSERT_FALSE(ASSERT_NIL_P(reader->read()).has_value());
        ASSERT_NIL(spool->remove(0));
    }
}

/// @brief it should fail to open a reader with the read offset of another segment.
TEST_F(SpoolTest, RejectsOffsetOfOtherSegment) {
    const auto path = this->write_segment();
    ASSERT_NIL(
        ASSERT_NIL_P(journal::OffsetFile::open(this->dir / "0.offset", OFFSET_MAGIC))
            ->commit({.segment = 1, .pos = std::filesystem::file_size(path)})
    );
    const auto spool = this->open_spool();
    ASSERT_OCCURRED_AS_P(spool->open_reader(0), CORRUPT);
}

/// @brief it should fail to open a reader with a read offset inside the header.
TEST_F(SpoolTest, RejectsOffsetInHeader) {
    static_cast<void>(this->write_segment());
    ASSERT_NIL(
        ASSERT_NIL_P(journal::OffsetFile::open(this->dir / "0.offset", OFFSET_MAGIC))
            ->commit({.segment = 0, .pos = journal::HEADER_SIZE})
    );
    const auto spool = this->open_spool();
    ASSERT_OCCURRED_AS_P(spool->open_reader(0), CORRUPT);
}

/// @brief it should sync each segment it keeps when it opens, before any reader commits
/// past bytes that a power loss can still take.
TEST_F(SpoolTest, SyncsSegmentsAtOpen) {
    {
        const auto spool = this->open_spool();
        this->write_frames(*spool, header_of(1), 1);
        this->write_frames(*spool, header_of(1), 1);
    }
    ASSERT_TRUE(unseal(this->dir / "0.seg"));
    ASSERT_TRUE(unseal(this->dir / "1.seg"));
    auto syncs = std::make_shared<int>(0);
    const auto spool = ASSERT_NIL_P(
        Spool::open(
            Config{
                .dir = this->dir,
                .on_sync = [syncs](const x::errors::Error &err) {
                    ++*syncs;
                    return err;
                },
            }
        )
    );
    EXPECT_EQ(*syncs, 4);
    EXPECT_EQ(spool->segments().size(), 2);
}

/// @brief it should keep the frames of a held segment when only the disk sync at its
/// close fails, as they are in the file.
TEST_F(SpoolTest, KeepsTheFramesOfAFailedCloseSync) {
    const auto spool = ASSERT_NIL_P(
        Spool::open(
            Config{
                .dir = this->dir,
                .on_sync = [](const x::errors::Error &) {
                    return x::errors::Error("test.disk", "disk failed");
                },
            }
        )
    );
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1), true, true));
    ASSERT_NIL(writer->write(frame_of(1)));
    ASSERT_NIL(writer->write(frame_of(2)));
    ASSERT_OCCURRED_AS(writer->close(), x::errors::Error("test.disk", ""));
    EXPECT_EQ(writer->lost(), 0);
    EXPECT_EQ(spool->refused(), 0);
    ASSERT_EQ(writer->segments(), std::vector<std::uint64_t>{0});
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    EXPECT_EQ(value_of(ASSERT_NIL_P(reader->read()).value()), 1);
    EXPECT_EQ(value_of(ASSERT_NIL_P(reader->read()).value()), 2);
}

#ifndef _WIN32
/// @brief it should count only the buffered frames of the current segment as lost when
/// the write of its buffer fails after a rollover.
TEST_F(SpoolTest, LosesOnlyTheBufferedFramesOfTheCurrentSegment) {
    std::uint64_t two = 0;
    {
        const auto spool = this->open_spool();
        this->write_frames(*spool, header_of(1), 2);
        two = std::filesystem::file_size(this->dir / "0.seg");
        ASSERT_NIL(spool->remove(0));
    }
    const auto spool = ASSERT_NIL_P(
        Spool::open(Config{.dir = this->dir, .segment_bytes = two})
    );
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1), true, true));
    // The third frame starts a new segment.
    for (int i = 1; i <= 3; i++)
        ASSERT_NIL(writer->write(frame_of(i)));
    ASSERT_EQ(writer->segments().size(), 1);
    x::errors::Error err;
    {
        x::fs::FileSizeLimit limit(journal::HEADER_SIZE);
        err = writer->close();
    }
    ASSERT_OCCURRED_AS(err, x::fs::FS_ERROR);
    EXPECT_EQ(writer->lost(), 1);
    EXPECT_EQ(spool->refused(), 1);
}
#endif

#ifndef _WIN32
/// @brief it should count the buffered frames of a held segment as lost, and remove
/// the segment, when the write of the buffer at its close fails.
TEST_F(SpoolTest, LosesTheBufferedFramesOfAFailedClose) {
    const auto spool = this->open_spool();
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1), true, true));
    ASSERT_NIL(writer->write(frame_of(1)));
    ASSERT_NIL(writer->write(frame_of(2)));
    x::errors::Error err;
    {
        x::fs::FileSizeLimit limit(journal::HEADER_SIZE);
        err = writer->close();
    }
    ASSERT_OCCURRED_AS(err, x::fs::FS_ERROR);
    EXPECT_EQ(writer->lost(), 2);
    EXPECT_EQ(spool->refused(), 2);
    EXPECT_TRUE(writer->segments().empty());
    EXPECT_TRUE(spool->segments().empty());
    EXPECT_FALSE(std::filesystem::exists(this->dir / "0.seg"));
}
#endif

/// @brief it should not rewrite a closed segment when it opens.
TEST_F(SpoolTest, KeepsClosedSegmentsAtOpen) {
    const auto path = this->write_segment();
    const auto data = read_file(path);
    auto syncs = std::make_shared<int>(0);
    const auto spool = ASSERT_NIL_P(
        Spool::open(
            Config{
                .dir = this->dir,
                .on_sync = [syncs](const x::errors::Error &err) {
                    ++*syncs;
                    return err;
                },
            }
        )
    );
    EXPECT_EQ(*syncs, 0);
    EXPECT_EQ(read_file(path), data);
}

/// @brief it should sync the frames of a segment before it writes the close record,
/// so a power loss cannot keep the close record and lose a frame before it.
TEST_F(SpoolTest, SyncsFramesBeforeCloseRecord) {
    const auto path = this->dir / "0.seg";
    auto synced = std::make_shared<std::vector<std::uint64_t>>();
    const auto spool = ASSERT_NIL_P(
        Spool::open(
            Config{
                .dir = this->dir,
                .on_sync = [path, synced](const x::errors::Error &err) {
                    synced->push_back(std::filesystem::file_size(path));
                    return err;
                },
            }
        )
    );
    this->write_frames(*spool, header_of(1), 2);
    const auto size = std::filesystem::file_size(path);
    ASSERT_GE(synced->size(), 2);
    EXPECT_EQ(synced->at(synced->size() - 2), size - CLOSE_RECORD_SIZE);
    EXPECT_EQ(synced->back(), size);
}

/// @brief it should end each closed segment with a close record.
TEST_F(SpoolTest, EndsClosedSegmentWithCloseRecord) {
    const auto records = read_records(this->write_segment());
    ASSERT_EQ(records.size(), 3);
    EXPECT_EQ(records[2].type, 3);
}

/// @brief it should add a close record to a segment that a crash left without one.
TEST_F(SpoolTest, ClosesRecoveredSegment) {
    const auto path = this->write_segment();
    ASSERT_TRUE(unseal(path));
    append_file(path, std::string("\x40\x00\x00", 3));
    const auto spool = this->open_spool();
    EXPECT_EQ(spool->cut(), 3);
    const auto records = read_records(path);
    ASSERT_EQ(records.size(), 3);
    EXPECT_EQ(records[2].type, 3);
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
    ASSERT_FALSE(ASSERT_NIL_P(reader->read()).has_value());
}

/// @brief it should read damage in a closed segment as CORRUPT, so the drainer sets it
/// aside, also where a crash could leave damage in a segment without a close record.
TEST_F(SpoolTest, ReadsDamageInClosedSegmentAsCorrupt) {
    const auto path = this->write_segment();
    auto data = read_file(path);
    // The last byte of the frame payload, just before the close record.
    const auto i = data.size() - CLOSE_RECORD_SIZE - 1;
    data[i] = static_cast<char>(data[i] ^ 0xFF);
    std::ofstream(path, std::ios::binary | std::ios::trunc)
        .write(data.data(), static_cast<std::streamsize>(data.size()));
    const auto spool = this->open_spool();
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    const auto [frame, err] = reader->read();
    ASSERT_MATCHES(err, journal::CORRUPT);
    EXPECT_TRUE(is_bad(err));
    EXPECT_EQ(spool->cut(), 0);
}

/// @brief it should set aside a closed segment whose header is damaged, and not
/// remove it as a segment that a crash left without a header.
TEST_F(SpoolTest, SetsAsideClosedSegmentWithDamagedHeader) {
    const auto path = this->write_segment();
    auto data = read_file(path);
    const auto i = journal::HEADER_SIZE + journal::RECORD_PREFIX_SIZE;
    data[i] = static_cast<char>(data[i] ^ 0xFF);
    std::ofstream(path, std::ios::binary | std::ios::trunc)
        .write(data.data(), static_cast<std::streamsize>(data.size()));
    this->expect_set_aside("0.seg", journal::CORRUPT);
    EXPECT_EQ(read_file(this->dir / "0.seg.bad"), data);
}

/// @brief it should fail on a close record before the end of a segment.
TEST_F(SpoolTest, FailsOnCloseRecordBeforeEnd) {
    const auto path = this->write_segment();
    append_record(path, {.type = 3, .payload = std::string(8, '\0')});
    append_record(path, {.type = 2, .payload = ""});
    const auto spool = this->open_spool();
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
    ASSERT_OCCURRED_AS_P(reader->read(), CORRUPT);
}

#ifndef _WIN32
/// @brief it should return the error of a segment that fails to read, not set it aside.
TEST_F(SpoolTest, ReturnsReadErrorOfSegment) {
    if (geteuid() == 0) GTEST_SKIP() << "root reads any file";
    const auto path = this->write_segment();
    std::filesystem::permissions(path, std::filesystem::perms::owner_write);
    const auto err = Spool::open(Config{.dir = this->dir}).second;
    std::filesystem::permissions(path, std::filesystem::perms::owner_all);
    ASSERT_OCCURRED_AS(err, x::fs::FS_ERROR);
    EXPECT_FALSE(is_bad(err));
    EXPECT_TRUE(std::filesystem::exists(path));
}
#endif

/// @brief it should count a segment of an older version as bad, since recover cannot
/// append a close record to it.
TEST_F(SpoolTest, CountsOldVersionAsBad) {
    EXPECT_TRUE(is_bad(x::errors::Error(journal::OLD_VERSION, "")));
}

/// @brief it should cut a damaged tail from a segment when it opens.
TEST_F(SpoolTest, CutsDamagedTailAtOpen) {
    const auto path = this->write_segment();
    const auto size = std::filesystem::file_size(path);
    append_file(path, std::string("\x40\x00\x00", 3));
    const auto spool = this->open_spool();
    EXPECT_EQ(spool->cut(), 3);
    EXPECT_EQ(std::filesystem::file_size(path), size);
}

/// @brief it should count the cut bytes of a segment once across readers.
TEST_F(SpoolTest, CountsCutOnce) {
    const auto path = this->write_segment();
    append_file(path, std::string("\x40\x00\x00", 3));
    const auto spool = this->open_spool();
    for (int i = 0; i < 2; i++) {
        const auto reader = ASSERT_NIL_P(spool->open_reader(0));
        while (ASSERT_NIL_P(reader->read()).has_value()) {}
    }
    ASSERT_EQ(spool->cut(), 3);
}

/// @brief it should delete a removed segment from disk.
TEST_F(SpoolTest, RemovesSegment) {
    {
        const auto spool = this->open_spool();
        this->write_frames(*spool, header_of(1), 1);
        const auto reader = ASSERT_NIL_P(spool->open_reader(spool->segments()[0]));
        ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
        ASSERT_FALSE(ASSERT_NIL_P(reader->read()).has_value());
        ASSERT_NIL(reader->commit());
        ASSERT_NIL(spool->remove(spool->segments()[0]));
    }
    ASSERT_FALSE(std::filesystem::exists(this->dir / "0.seg"));
    ASSERT_FALSE(std::filesystem::exists(this->dir / "0.offset"));
    ASSERT_TRUE(this->open_spool()->segments().empty());
}

/// @brief it should stop listing a segment whose file a failed remove deleted, so no
/// reader fails on the missing file and the bytes of the segment are free.
TEST_F(SpoolTest, ForgetsSegmentWhoseFileAFailedRemoveDeleted) {
    bool failing = false;
    const auto spool = ASSERT_NIL_P(
        Spool::open({
            .dir = this->dir,
            .disk = {
                .remove = [&failing](const std::filesystem::path &path) {
                    if (const auto err = x::fs::remove(path)) return err;
                    if (!failing) return x::errors::NIL;
                    return x::errors::Error(
                        x::fs::FS_ERROR,
                        "failed to sync directory"
                    );
                },
            },
        })
    );
    this->write_frames(*spool, header_of(1), 1);
    this->write_frames(*spool, header_of(1), 1);
    failing = true;
    ASSERT_OCCURRED_AS(spool->remove(0), x::fs::FS_ERROR);
    ASSERT_FALSE(std::filesystem::exists(this->dir / "0.seg"));
    ASSERT_FALSE(spool->is_closed(0));
    ASSERT_TRUE(spool->is_closed(1));
    ASSERT_EQ(spool->segments(), std::vector<std::uint64_t>{1});
    ASSERT_OCCURRED_AS_P(spool->open_reader(0), NOT_FOUND);
}

/// @brief it should stop listing a segment whose file a failed set-aside renamed, and
/// report it as set aside.
TEST_F(SpoolTest, ForgetsSegmentWhoseFileAFailedSetAsideRenamed) {
    bool failing = false;
    const auto spool = ASSERT_NIL_P(
        Spool::open({
            .dir = this->dir,
            .disk = {
                .sync_dir = [&failing](const std::filesystem::path &dir) {
                    if (failing)
                        return x::errors::Error(
                            x::fs::FS_ERROR,
                            "failed to sync directory"
                        );
                    return x::fs::sync_dir(dir);
                },
            },
        })
    );
    this->write_frames(*spool, header_of(1), 1);
    this->write_frames(*spool, header_of(1), 1);
    failing = true;
    ASSERT_OCCURRED_AS(spool->set_aside(0, CORRUPT), x::fs::FS_ERROR);
    failing = false;
    ASSERT_FALSE(std::filesystem::exists(this->dir / "0.seg"));
    ASSERT_EQ(spool->segments(), std::vector<std::uint64_t>{1});
    ASSERT_OCCURRED_AS_P(spool->open_reader(0), NOT_FOUND);
    const auto bad = spool->bad_segments();
    ASSERT_EQ(bad.size(), 1);
    EXPECT_EQ(bad[0].path, this->dir / "0.seg.bad");
}

/// @brief it should hold the directory, so a second spool cannot open it.
TEST_F(SpoolTest, LocksDirectory) {
    const auto spool = this->open_spool();
    ASSERT_OCCURRED_AS_P(
        Spool::open(Config{.dir = this->dir, .cap = DEFAULT_CAP}),
        x::fs::LOCKED
    );
}

/// @brief it should end the segment at a record that a crash cut off.
TEST_F(SpoolTest, EndsAtCutOffRecord) {
    const auto path = this->write_segment();
    append_file(path, std::string("\x40\x00\x00", 3));
    const auto spool = this->open_spool();
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
    ASSERT_FALSE(ASSERT_NIL_P(reader->read()).has_value());
    ASSERT_EQ(spool->cut(), 3);
}

/// @brief it should end the segment at a zero-filled tail that a power loss can leave.
TEST_F(SpoolTest, EndsAtZeroFilledTail) {
    const auto path = this->write_segment();
    append_file(path, std::string(16, '\0'));
    const auto spool = this->open_spool();
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
    ASSERT_FALSE(ASSERT_NIL_P(reader->read()).has_value());
    ASSERT_EQ(spool->cut(), 16);
}

/// @brief it should fail on a record that passes its checksum but is not a frame.
TEST_F(SpoolTest, FailsOnUndecodableFrame) {
    const auto path = this->write_segment();
    append_record(path, {.type = 2, .payload = "\xff\xff"});
    const auto spool = this->open_spool();
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
    ASSERT_OCCURRED_AS_P(reader->read(), CORRUPT);
}

/// @brief it should return a read error again on every later read, and not skip to the
/// frames after the bad record.
TEST_F(SpoolTest, RepeatsReadError) {
    const auto path = this->write_segment();
    append_record(path, {.type = 2, .payload = "\xff\xff"});
    pb::Frame frame;
    frame.add_channels(1);
    frame.add_series()->set_data(std::string(4, '\0'));
    append_record(path, {.type = 2, .payload = frame.SerializeAsString()});
    const auto spool = this->open_spool();
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
    for (int i = 0; i < 3; i++)
        ASSERT_OCCURRED_AS_P(reader->read(), CORRUPT);
    ASSERT_NIL(reader->commit());
    const auto again = ASSERT_NIL_P(spool->open_reader(0));
    ASSERT_OCCURRED_AS_P(again->read(), CORRUPT);
}

/// @brief it should rename a segment and its read offset when a drainer sets it aside,
/// stop listing it, and keep its key taken after a reopen.
TEST_F(SpoolTest, SetsAsideSegment) {
    const auto path = this->write_segment();
    append_record(path, {.type = 2, .payload = "\xff\xff"});
    {
        const auto spool = this->open_spool();
        auto reader = ASSERT_NIL_P(spool->open_reader(0));
        ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
        ASSERT_NIL(reader->commit());
        const auto [frame, err] = reader->read();
        ASSERT_MATCHES(err, CORRUPT);
        ASSERT_TRUE(is_bad(err));
        reader.reset();
        ASSERT_NIL(spool->set_aside(0, err));
        ASSERT_TRUE(spool->segments().empty());
        const auto bad = spool->bad_segments();
        ASSERT_EQ(bad.size(), 1);
        EXPECT_EQ(bad[0].path, this->dir / "0.seg.bad");
        EXPECT_EQ(bad[0].cause.data(), err.data());
    }
    EXPECT_FALSE(std::filesystem::exists(this->dir / "0.seg"));
    EXPECT_TRUE(std::filesystem::exists(this->dir / "0.seg.bad"));
    EXPECT_FALSE(std::filesystem::exists(this->dir / "0.offset"));
    EXPECT_TRUE(std::filesystem::exists(this->dir / "0.offset.bad"));
    const auto spool = this->open_spool();
    EXPECT_TRUE(spool->segments().empty());
    EXPECT_TRUE(spool->bad_segments().empty());
    this->write_frames(*spool, header_of(1), 1);
    ASSERT_EQ(spool->segments(), std::vector<std::uint64_t>{1});
    EXPECT_TRUE(std::filesystem::exists(this->dir / "0.seg.bad"));
}

/// @brief it should free the bytes of a set-aside segment for new frames.
TEST_F(SpoolTest, AcceptsFramesAfterSetAside) {
    const auto spool = this->open_spool(300);
    {
        const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
        while (!writer->write(frame_of(1))) {}
    }
    ASSERT_NIL(spool->set_aside(0, CORRUPT));
    ASSERT_NIL(ASSERT_NIL_P(spool->open_writer(header_of(1)))->write(frame_of(1)));
}

/// @brief it should never list a segment in both segments() and bad_segments().
TEST_F(SpoolTest, ListsASetAsideSegmentInOneListOnly) {
    const auto spool = this->open_spool();
    constexpr std::size_t count = 50;
    std::atomic done = false;
    std::atomic<std::size_t> both = 0;
    std::thread observer([&] {
        while (!done) {
            const auto bad = spool->bad_segments().size();
            const auto listed = spool->segments().size();
            if (bad + listed > count) both++;
        }
    });
    for (std::size_t i = 0; i < count; i++)
        this->write_frames(*spool, header_of(1), 1);
    std::vector<x::errors::Error> errs;
    errs.reserve(count);
    for (std::uint64_t key = 0; key < count; key++)
        errs.push_back(spool->set_aside(key, CORRUPT));
    done = true;
    observer.join();
    for (const auto &err: errs)
        ASSERT_NIL(err);
    ASSERT_EQ(both, 0);
}

/// @brief it should fail to set aside a segment that is not closed.
TEST_F(SpoolTest, RejectsSetAsideOfOpenSegment) {
    const auto spool = this->open_spool();
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
    ASSERT_NIL(writer->write(frame_of(1)));
    ASSERT_MATCHES(spool->set_aside(0, CORRUPT), BASE_ERROR);
    ASSERT_TRUE(spool->bad_segments().empty());
}

/// @brief it should fail on a frame whose series is not whole samples.
TEST_F(SpoolTest, FailsOnPartialSample) {
    const auto path = this->write_segment();
    // A frame of channel 1 with three data bytes: a float32 needs four.
    const std::string payload("\x0a\x01\x01\x12\x05\x0a\x03\x00\x00\x00", 10);
    append_record(path, {.type = 2, .payload = payload});
    const auto spool = this->open_spool();
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
    ASSERT_OCCURRED_AS_P(reader->read(), CORRUPT);
}

/// @brief it should fail on a variable-length series with a cut-off sample.
TEST_F(SpoolTest, FailsOnPartialVariableSample) {
    {
        const auto spool = this->open_spool();
        ASSERT_NIL(ASSERT_NIL_P(spool->open_writer(v1_header()))->write(v1_frame()));
    }
    // A frame of string channel 3 whose sample says 5 bytes but holds 1.
    const std::string payload(
        "\x0a\x01\x03\x12\x07\x0a\x05\x05\x00\x00\x00"
        "a",
        12
    );
    append_record(this->dir / "0.seg", {.type = 2, .payload = payload});
    const auto spool = this->open_spool();
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
    ASSERT_OCCURRED_AS_P(reader->read(), CORRUPT);
}

/// @brief it should fail on a second header in a segment.
TEST_F(SpoolTest, FailsOnSecondHeader) {
    const auto path = this->write_segment();
    append_record(path, {.type = 1, .payload = ""});
    const auto spool = this->open_spool();
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
    ASSERT_OCCURRED_AS_P(reader->read(), CORRUPT);
}

/// @brief it should fail on a record type it does not know and cannot skip.
TEST_F(SpoolTest, FailsOnUnknownType) {
    const auto path = this->write_segment();
    append_record(path, {.type = 5, .payload = "new"});
    const auto spool = this->open_spool();
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
    ASSERT_OCCURRED_AS_P(reader->read(), journal::UNKNOWN_TYPE);
}

/// @brief it should skip a record type it does not know that has the SKIPPABLE bit.
TEST_F(SpoolTest, SkipsUnknownSkippableType) {
    const auto path = this->write_segment();
    append_record(path, {.type = journal::SKIPPABLE | 5, .payload = "new"});
    const auto spool = this->open_spool();
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
    ASSERT_FALSE(ASSERT_NIL_P(reader->read()).has_value());
}

/// @brief it should set aside a segment whose header passes its checksum but is not
/// valid.
TEST_F(SpoolTest, SetsAsideUndecodableHeader) {
    std::filesystem::create_directories(this->dir);
    append_record(this->dir / "0.seg", {.type = 1, .payload = "\xff\xff"});
    this->expect_set_aside("0.seg", CORRUPT);
}

/// @brief it should set aside a segment with a cluster that is not a UUID.
TEST_F(SpoolTest, SetsAsideHeaderWithShortCluster) {
    std::filesystem::create_directories(this->dir);
    append_record(
        this->dir / "0.seg",
        {.type = 1,
         .payload = header_payload([](pb::Header &h) { h.set_cluster("short"); })}
    );
    this->expect_set_aside("0.seg", CORRUPT);
}

/// @brief it should set aside a segment with a task that is not a UUID.
TEST_F(SpoolTest, SetsAsideHeaderWithShortTask) {
    std::filesystem::create_directories(this->dir);
    append_record(
        this->dir / "0.seg",
        {.type = 1, .payload = header_payload([](pb::Header &h) { h.clear_task(); })}
    );
    this->expect_set_aside("0.seg", CORRUPT);
}

/// @brief it should set aside a segment without a data type for each channel.
TEST_F(SpoolTest, SetsAsideHeaderWithMissingDataType) {
    std::filesystem::create_directories(this->dir);
    append_record(
        this->dir / "0.seg",
        {.type = 1, .payload = header_payload([](pb::Header &h) {
                        h.mutable_data_types()->RemoveLast();
                    })}
    );
    this->expect_set_aside("0.seg", CORRUPT);
}

/// @brief it should fail on a frame with a channel that is not in the header.
TEST_F(SpoolTest, FailsOnFrameWithUnknownChannel) {
    const auto path = this->write_segment();
    pb::Frame frame;
    frame.add_channels(9);
    frame.add_series()->set_data(std::string(4, '\0'));
    append_record(path, {.type = 2, .payload = frame.SerializeAsString()});
    const auto spool = this->open_spool();
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
    ASSERT_OCCURRED_AS_P(reader->read(), CORRUPT);
}

/// @brief it should fail on a frame with more channels than series.
TEST_F(SpoolTest, FailsOnFrameWithMissingSeries) {
    const auto path = this->write_segment();
    pb::Frame frame;
    frame.add_channels(1);
    frame.add_channels(2);
    frame.add_series()->set_data(std::string(4, '\0'));
    append_record(path, {.type = 2, .payload = frame.SerializeAsString()});
    const auto spool = this->open_spool();
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
    ASSERT_OCCURRED_AS_P(reader->read(), CORRUPT);
}

/// @returns a string of the bytes in values.
std::string bytes_of(const std::initializer_list<int> values) {
    std::string out;
    for (const auto v: values)
        out.push_back(static_cast<char>(v));
    return out;
}

/// @brief fields of each wire type that the frame codec does not know: field 9 as a
/// varint, 10 as 8 fixed bytes, 11 as 4 fixed bytes, and 12 as 2 bytes with a length.
const std::string UNKNOWN_FIELDS = bytes_of({0x48, 0x07, 0x51}) +
                                   std::string(8, '\x01') + bytes_of({0x5d}) +
                                   std::string(4, '\x02') + bytes_of({0x62, 0x02}) +
                                   "ab";

/// @brief returns a frame payload for channel 1 with value, with its channel key
/// unpacked and with series_extra after the fields of the series.
std::string
frame_payload(const float value, const std::string &series_extra = UNKNOWN_FIELDS) {
    pb::Series series;
    series.set_data(std::string(reinterpret_cast<const char *>(&value), sizeof(value)));
    const auto bytes = series.SerializeAsString() + series_extra;
    return bytes_of({0x08, 0x01, 0x12}) + static_cast<char>(bytes.size()) + bytes;
}

/// @brief it should read a frame with an unpacked channel key, and skip the fields it
/// does not know, so a later Driver can add fields.
TEST_F(SpoolTest, SkipsFieldsItDoesNotKnow) {
    const auto path = this->write_segment();
    append_record(path, {.type = 2, .payload = frame_payload(7) + UNKNOWN_FIELDS});
    const auto spool = this->open_spool();
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
    const auto frame = ASSERT_NIL_P(reader->read());
    ASSERT_TRUE(frame.has_value());
    EXPECT_EQ(frame.value().channels->at(0), 1);
    EXPECT_EQ(value_of(frame.value()), 7);
}

/// @brief it should fail on a frame field with a wire type that it cannot skip.
TEST_F(SpoolTest, FailsOnFrameFieldOfUnknownWireType) {
    const auto path = this->write_segment();
    append_record(path, {.type = 2, .payload = frame_payload(7) + bytes_of({0x4b})});
    const auto spool = this->open_spool();
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
    ASSERT_OCCURRED_AS_P(reader->read(), CORRUPT);
}

/// @brief it should fail on a series with a fixed field that the payload cuts short.
TEST_F(SpoolTest, FailsOnSeriesWithShortFixedField) {
    const auto path = this->write_segment();
    append_record(
        path,
        {.type = 2, .payload = frame_payload(7, bytes_of({0x51, 0x01, 0x02}))}
    );
    const auto spool = this->open_spool();
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    ASSERT_TRUE(ASSERT_NIL_P(reader->read()).has_value());
    ASSERT_OCCURRED_AS_P(reader->read(), CORRUPT);
}

/// @brief it should set aside a segment file whose name is not a key.
TEST_F(SpoolTest, SetsAsideSegmentWithInvalidName) {
    std::filesystem::create_directories(this->dir);
    append_file(this->dir / "abc.seg", "");
    this->expect_set_aside("abc.seg", CORRUPT);
}

/// @brief it should refuse each setting that is out of its range.
TEST_F(SpoolTest, RefusesInvalidConfig) {
    const std::vector<std::function<void(Config &)>> edits = {
        [](Config &c) { c.dir.clear(); },
        [](Config &c) { c.cap = 0; },
        [](Config &c) { c.sync_bytes = 0; },
        [](Config &c) { c.segment_bytes = 0; },
        [](Config &c) { c.sync_interval = x::telem::TimeSpan(0); },
        [](Config &c) { c.sync_interval = x::telem::TimeSpan(-1); },
        [](Config &c) { c.max_payload = 0; },
        [](Config &c) { c.max_payload = journal::MAX_PAYLOAD + 1; },
        [](Config &c) { c.available = nullptr; },
        [](Config &c) { c.on_create = nullptr; },
        [](Config &c) { c.on_sync = nullptr; },
    };
    for (const auto &edit: edits) {
        Config cfg{.dir = this->dir};
        edit(cfg);
        ASSERT_OCCURRED_AS_P(Spool::open(std::move(cfg)), INVALID_CONFIG);
    }
    ASSERT_FALSE(std::filesystem::exists(this->dir));
}

/// @brief it should report at most the capacity of the disk as free.
TEST_F(SpoolTest, ReportsFreeSpaceWithinDiskCapacity) {
    std::filesystem::create_directories(this->dir);
    const auto available = ASSERT_NIL_P(disk_available(this->dir));
    EXPECT_GT(available, 0);
    EXPECT_LE(available, std::filesystem::space(this->dir).capacity);
}

/// @brief it should fail to get the free space of a directory that does not exist.
TEST_F(SpoolTest, FailsFreeSpaceOfMissingDirectory) {
    ASSERT_OCCURRED_AS_P(disk_available(this->dir / "missing"), BASE_ERROR);
}

/// @brief it should skip the AppleDouble files that macOS writes on FAT volumes.
TEST_F(SpoolTest, SkipsAppleDoubleFiles) {
    std::filesystem::create_directories(this->dir);
    for (const auto *name: {"._0.seg", "._0.offset", "._0.seg.tmp.1"})
        append_file(this->dir / name, "metadata");
    const auto spool = this->open_spool();
    EXPECT_TRUE(spool->segments().empty());
    EXPECT_TRUE(spool->bad_segments().empty());
    for (const auto *name: {"._0.seg", "._0.offset", "._0.seg.tmp.1"})
        EXPECT_TRUE(std::filesystem::exists(this->dir / name)) << name;
}

/// @brief it should set aside a segment whose key is not in the form the spool writes.
TEST_F(SpoolTest, SetsAsideSegmentWithNonCanonicalKey) {
    std::filesystem::create_directories(this->dir);
    std::filesystem::copy_file(TESTDATA / "v1_segment.bin", this->dir / "007.seg");
    this->expect_set_aside("007.seg", CORRUPT);
}

/// @brief it should set aside a segment with a data type that this Driver does not
/// know, and open the other segments.
TEST_F(SpoolTest, SetsAsideSegmentWithUnknownDataType) {
    static_cast<void>(this->write_segment());
    append_record(
        this->dir / "1.seg",
        {.type = 1, .payload = header_payload([](pb::Header &h) {
                        h.set_data_types(0, "complex128");
                    })}
    );
    const auto spool = this->open_spool();
    ASSERT_EQ(spool->segments(), std::vector<std::uint64_t>{0});
    const auto bad = spool->bad_segments();
    ASSERT_EQ(bad.size(), 1);
    EXPECT_EQ(bad[0].path, this->dir / "1.seg.bad");
    EXPECT_TRUE(bad[0].cause.matches(CORRUPT));
}

/// @brief it should keep a frame whose sync fails, and fail every later write.
TEST_F(SpoolTest, KeepsFrameWhenSyncFails) {
    auto failing = std::make_shared<bool>(false);
    const auto sync_err = x::errors::Error(journal::BASE_ERROR, "disk failed");
    const auto spool = ASSERT_NIL_P(
        Spool::open(
            Config{
                .dir = this->dir,
                .sync_interval = x::telem::TimeSpan(1),
                .on_sync = [failing, sync_err](const x::errors::Error &err) {
                    return *failing ? sync_err : err;
                },
            }
        )
    );
    {
        const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
        ASSERT_NIL(writer->write(frame_of(0)));
        ASSERT_TRUE(writer->kept_last());
        *failing = true;
        ASSERT_MATCHES(writer->write(frame_of(1)), journal::BASE_ERROR);
        ASSERT_TRUE(writer->kept_last());
        ASSERT_MATCHES(writer->write(frame_of(2)), journal::BASE_ERROR);
        ASSERT_FALSE(writer->kept_last());
    }
    ASSERT_EQ(spool->refused(), 1);
    const auto reader = ASSERT_NIL_P(spool->open_reader(0));
    for (int i = 0; i < 2; i++) {
        const auto frame = ASSERT_NIL_P(reader->read());
        ASSERT_EQ(value_of(frame.value()), static_cast<float>(i));
    }
    ASSERT_FALSE(ASSERT_NIL_P(reader->read()).has_value());
    ASSERT_NIL(spool->remove(0));
}

/// @brief it should sync a segment at once when no sync is due, and do nothing before
/// the first write.
TEST_F(SpoolTest, SyncsAtOnceWhenNoSyncIsDue) {
    auto syncs = std::make_shared<int>(0);
    const auto spool = ASSERT_NIL_P(
        Spool::open(
            Config{
                .dir = this->dir,
                .sync_interval = x::telem::HOUR,
                .sync_bytes = std::numeric_limits<std::uint64_t>::max(),
                .on_sync = [syncs](const x::errors::Error &err) {
                    ++*syncs;
                    return err;
                },
            }
        )
    );
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
    ASSERT_EQ(writer->sync_interval(), x::telem::HOUR);
    ASSERT_NIL(writer->sync());
    ASSERT_EQ(*syncs, 0);
    ASSERT_NIL(writer->write(frame_of(0)));
    const auto before = *syncs;
    ASSERT_NIL(writer->sync());
    ASSERT_EQ(*syncs, before + 1);
}

/// @brief it should keep the error of a failed sync, and return it from every later
/// write and sync of the segment.
TEST_F(SpoolTest, KeepsTheErrorOfAFailedSync) {
    auto failing = std::make_shared<bool>(false);
    const auto sync_err = x::errors::Error(journal::BASE_ERROR, "disk failed");
    const auto spool = ASSERT_NIL_P(
        Spool::open(
            Config{
                .dir = this->dir,
                .sync_interval = x::telem::HOUR,
                .sync_bytes = std::numeric_limits<std::uint64_t>::max(),
                .on_sync = [failing, sync_err](const x::errors::Error &err) {
                    return *failing ? sync_err : err;
                },
            }
        )
    );
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
    ASSERT_NIL(writer->write(frame_of(0)));
    *failing = true;
    ASSERT_MATCHES(writer->sync(), journal::BASE_ERROR);
    *failing = false;
    ASSERT_MATCHES(writer->write(frame_of(1)), journal::BASE_ERROR);
    ASSERT_MATCHES(writer->sync(), journal::BASE_ERROR);
}

/// @brief it should return the sync error of a segment end that a new segment starts
/// from close.
TEST_F(SpoolTest, ReturnsSyncErrorOfNewSegmentFromClose) {
    std::uint64_t one = 0;
    {
        const auto spool = this->open_spool();
        this->write_frames(*spool, header_of(1), 1);
        one = std::filesystem::file_size(this->dir / "0.seg");
        ASSERT_NIL(spool->remove(0));
    }
    auto failing = std::make_shared<bool>(false);
    const auto sync_err = x::errors::Error(journal::BASE_ERROR, "disk failed");
    const auto spool = ASSERT_NIL_P(
        Spool::open(
            Config{
                .dir = this->dir,
                .segment_bytes = one,
                .on_sync = [failing, sync_err](const x::errors::Error &err) {
                    return *failing ? sync_err : err;
                },
            }
        )
    );
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1)));
    ASSERT_NIL(writer->write(frame_of(0)));
    *failing = true;
    ASSERT_MATCHES(writer->write(frame_of(1)), journal::BASE_ERROR);
    ASSERT_MATCHES(writer->close(), journal::BASE_ERROR);
}

/// @brief it should remove a segment whose first sync fails before a frame lands.
TEST_F(SpoolTest, RemovesSegmentWhenFirstSyncFails) {
    const auto sync_err = x::errors::Error(journal::BASE_ERROR, "disk failed");
    const auto spool = ASSERT_NIL_P(
        Spool::open(
            Config{
                .dir = this->dir,
                .sync_interval = x::telem::TimeSpan(1),
                .on_sync = [sync_err](const x::errors::Error &) { return sync_err; },
            }
        )
    );
    ASSERT_MATCHES(
        ASSERT_NIL_P(spool->open_writer(header_of(1)))->write(frame_of(0)),
        journal::BASE_ERROR
    );
    ASSERT_TRUE(spool->segments().empty());
    ASSERT_FALSE(std::filesystem::exists(this->dir / "0.seg"));
    ASSERT_EQ(spool->refused(), 1);
}

/// @brief it should set aside a segment that starts with a frame.
TEST_F(SpoolTest, SetsAsideSegmentWithoutHeader) {
    std::filesystem::create_directories(this->dir);
    append_record(this->dir / "0.seg", {.type = 2, .payload = ""});
    this->expect_set_aside("0.seg", CORRUPT);
}

/// @brief it should remove a segment that a crash left with no records.
TEST_F(SpoolTest, RemovesEmptySegment) {
    std::filesystem::create_directories(this->dir);
    {
        auto writer = ASSERT_NIL_P(
            journal::Writer::open({.path = this->dir / "4.seg", .magic = SEGMENT_MAGIC})
        );
        ASSERT_NIL(writer->close());
    }
    ASSERT_TRUE(this->open_spool()->segments().empty());
    ASSERT_FALSE(std::filesystem::exists(this->dir / "4.seg"));
}

/// @brief it should remove a segment whose header a power loss left zero-filled.
TEST_F(SpoolTest, RemovesSegmentWithZeroFilledHeader) {
    std::filesystem::create_directories(this->dir);
    {
        auto writer = ASSERT_NIL_P(
            journal::Writer::open({.path = this->dir / "0.seg", .magic = SEGMENT_MAGIC})
        );
        ASSERT_NIL(writer->close());
    }
    append_file(this->dir / "0.seg", std::string(64, '\0'));
    const auto spool = this->open_spool();
    ASSERT_TRUE(spool->segments().empty());
    ASSERT_EQ(spool->cut(), 64);
    ASSERT_FALSE(std::filesystem::exists(this->dir / "0.seg"));
}

/// @brief it should remove a segment that a crash left with a cut-off file start.
TEST_F(SpoolTest, RemovesSegmentWithCutOffFileStart) {
    std::filesystem::create_directories(this->dir);
    append_file(this->dir / "3.seg", std::string(SEGMENT_MAGIC.data(), 5));
    const auto spool = this->open_spool();
    ASSERT_TRUE(spool->segments().empty());
    ASSERT_EQ(spool->cut(), 5);
    ASSERT_FALSE(std::filesystem::exists(this->dir / "3.seg"));
}

/// @brief it should remove a read offset that has no segment.
TEST_F(SpoolTest, RemovesOrphanOffset) {
    std::filesystem::create_directories(this->dir);
    ASSERT_NIL(
        ASSERT_NIL_P(journal::OffsetFile::open(this->dir / "2.offset", OFFSET_MAGIC))
            ->commit({.segment = 2})
    );
    ASSERT_NIL_P(Spool::open(Config{.dir = this->dir, .cap = DEFAULT_CAP}));
    ASSERT_FALSE(std::filesystem::exists(this->dir / "2.offset"));
}

/// @brief it should remove the temp files that a crash can leave.
TEST_F(SpoolTest, RemovesTempFiles) {
    {
        const auto spool = this->open_spool();
        this->write_frames(*spool, header_of(1), 1);
    }
    for (const auto *name: {"0.offset.tmp.12345", "1.seg.tmp.7"})
        append_file(this->dir / name, "partial");
    const auto spool = this->open_spool();
    ASSERT_FALSE(std::filesystem::exists(this->dir / "0.offset.tmp.12345"));
    ASSERT_FALSE(std::filesystem::exists(this->dir / "1.seg.tmp.7"));
    ASSERT_EQ(spool->segments(), std::vector<std::uint64_t>{0});
}

/// @brief it should set aside a segment and its read offset to the next free names when
/// a crash left files at their set-aside names, and keep those files.
TEST_F(SpoolTest, SetsAsideToNextFreeName) {
    std::filesystem::create_directories(this->dir);
    append_record(this->dir / "0.seg", {.type = 2, .payload = ""});
    ASSERT_NIL(
        ASSERT_NIL_P(journal::OffsetFile::open(this->dir / "0.offset", OFFSET_MAGIC))
            ->commit({.segment = 0})
    );
    append_file(this->dir / "0.seg.bad", "");
    append_file(this->dir / "0.offset.bad", "");
    {
        const auto spool = this->open_spool();
        ASSERT_TRUE(spool->segments().empty());
        const auto bad = spool->bad_segments();
        ASSERT_EQ(bad.size(), 1);
        EXPECT_EQ(bad[0].path, this->dir / "0.seg.bad.1");
    }
    for (const auto *name:
         {"0.seg.bad", "0.seg.bad.1", "0.offset.bad", "0.offset.bad.1"})
        EXPECT_TRUE(std::filesystem::exists(this->dir / name)) << name;
    EXPECT_FALSE(std::filesystem::exists(this->dir / "0.seg"));
    EXPECT_FALSE(std::filesystem::exists(this->dir / "0.offset"));
    const auto spool = this->open_spool();
    EXPECT_TRUE(spool->bad_segments().empty());
    this->write_frames(*spool, header_of(1), 1);
    ASSERT_EQ(spool->segments(), std::vector<std::uint64_t>{1});
}

/// @brief it should keep the key of a segment that only a numbered set-aside file
/// holds.
TEST_F(SpoolTest, KeepsKeyOfNumberedSetAsideSegment) {
    std::filesystem::create_directories(this->dir);
    append_file(this->dir / "4.seg.bad.2", "");
    const auto spool = this->open_spool();
    this->write_frames(*spool, header_of(1), 1);
    ASSERT_EQ(spool->segments(), std::vector<std::uint64_t>{5});
}

/// @brief it should set aside a segment with an unknown format version.
TEST_F(SpoolTest, SetsAsideUnknownVersion) {
    set_version(this->write_segment(), journal::VERSION + 1);
    this->expect_set_aside("0.seg", journal::UNKNOWN_VERSION);
}

/// @brief it should set aside a segment with the magic of another kind of file.
TEST_F(SpoolTest, SetsAsideUnknownMagic) {
    std::filesystem::create_directories(this->dir);
    {
        auto writer = ASSERT_NIL_P(
            journal::Writer::open({.path = this->dir / "0.seg", .magic = OFFSET_MAGIC})
        );
        ASSERT_NIL(writer->close());
    }
    this->expect_set_aside("0.seg", journal::UNKNOWN_MAGIC);
}

/// @brief it should find the first timestamp of a frame in its index channels, or in
/// the time ranges of its series without one.
TEST(FirstTimestampTest, ReadsTheIndexOrTheTimeRange) {
    const Header header{
        .channels = {1, 2},
        .indexes = {1, 1},
        .data_types = {x::telem::TIMESTAMP_T, x::telem::FLOAT32_T},
    };
    x::telem::Frame indexed;
    indexed.emplace(1, x::telem::Series(x::telem::Timestamp(30)));
    indexed.emplace(2, x::telem::Series(1.5f));
    ASSERT_EQ(first_timestamp(header, indexed), x::telem::Timestamp(30));
    x::telem::Frame unindexed;
    auto series = x::telem::Series(1.5f);
    series.time_range.start = x::telem::Timestamp(20);
    unindexed.emplace(2, std::move(series));
    ASSERT_EQ(first_timestamp(header, unindexed), x::telem::Timestamp(20));
    x::telem::Frame bare;
    bare.emplace(2, x::telem::Series(1.5f));
    ASSERT_FALSE(first_timestamp(header, bare).has_value());
}

namespace {
/// @returns frame_of(value) with a time range that starts at time.
x::telem::Frame stamped_at(const float value, const std::int64_t time) {
    auto series = x::telem::Series(std::vector<float>{value});
    series.time_range = {x::telem::Timestamp(time), x::telem::Timestamp(time + 1)};
    x::telem::Frame frame;
    frame.emplace(1, std::move(series));
    return frame;
}
}

/// @brief it should mark the channels of a segment at its first frame for the owner of
/// its writer, give the marks to the claimer and to the drainer, and drop them once it
/// removes or sets aside the segment.
TEST_F(SpoolTest, MarksTheChannelsOfItsSegments) {
    const auto spool = this->open_spool();
    auto &order = spool->order();
    const auto a = order.owner();
    const auto b = order.owner();
    const auto header = header_of(1);
    std::uint64_t first = 0;
    {
        const auto writer = ASSERT_NIL_P(spool->open_writer(header, true, false, a));
        ASSERT_NIL(writer->write(stamped_at(1, 10)));
        ASSERT_NIL(writer->write(stamped_at(2, 20)));
        ASSERT_NIL(writer->close());
        ASSERT_EQ(writer->segments().size(), 1);
        first = writer->segments().front();
    }
    ASSERT_FALSE(order.blocked(a, {1}, x::telem::Timestamp(11)));
    ASSERT_FALSE(order.blocked(b, {1}, x::telem::Timestamp(10)));
    ASSERT_TRUE(order.blocked(b, {1}, x::telem::Timestamp(11)));
    ASSERT_FALSE(order.blocked(b, {2}, x::telem::Timestamp(11)));
    spool->share(first);
    ASSERT_TRUE(order.blocked(a, {1}, x::telem::Timestamp(11)));
    const auto claimed = spool->claim(
        [&](const Header &h) { return h.task == header.task; },
        b
    );
    ASSERT_EQ(claimed, std::vector<std::uint64_t>{first});
    ASSERT_FALSE(order.blocked(b, {1}, x::telem::Timestamp(11)));
    ASSERT_TRUE(order.blocked(a, {1}, x::telem::Timestamp(11)));
    ASSERT_NIL(spool->remove(first));
    ASSERT_TRUE(order.empty());
    {
        const auto writer = ASSERT_NIL_P(spool->open_writer(header, false, false, a));
        ASSERT_NIL(writer->write(stamped_at(3, 30)));
        ASSERT_NIL(writer->close());
    }
    ASSERT_FALSE(order.empty());
    const auto keys = spool->segments();
    ASSERT_EQ(keys.size(), 1);
    ASSERT_NIL(spool->set_aside(keys.front(), x::errors::Error(CORRUPT, "test")));
    ASSERT_TRUE(order.empty());
}

/// @brief it should mark the segments that it opens with for the drainer at their next
/// frame, and give the marks of a claimed segment to the claimer.
TEST_F(SpoolTest, MarksTheSegmentsItOpensWith) {
    const auto header = header_of(1);
    {
        const auto spool = this->open_spool();
        const auto writer = ASSERT_NIL_P(spool->open_writer(header));
        ASSERT_NIL(writer->write(stamped_at(1, 10)));
        ASSERT_NIL(writer->write(stamped_at(2, 20)));
        ASSERT_NIL(writer->close());
        auto reader = ASSERT_NIL_P(spool->open_reader(spool->segments().front()));
        ASSERT_NIL_P(reader->read());
        ASSERT_NIL(reader->commit());
    }
    const auto spool = this->open_spool();
    auto &order = spool->order();
    const auto a = order.owner();
    ASSERT_FALSE(order.blocked(a, {1}, x::telem::Timestamp(20)));
    ASSERT_TRUE(order.blocked(a, {1}, x::telem::Timestamp(21)));
    ASSERT_FALSE(order.first_forwarder({1}).has_value());
    const auto claimed = spool->claim(
        [&](const Header &h) { return h.task == header.task; },
        a
    );
    ASSERT_EQ(claimed.size(), 1);
    ASSERT_FALSE(order.blocked(a, {1}, x::telem::Timestamp(21)));
    ASSERT_EQ(order.first_forwarder({1}), x::telem::Timestamp(20));
}

/// @brief it should mark the channels of a frame that it keeps after its sync fails.
TEST_F(SpoolTest, MarksFrameKeptWhenSyncFails) {
    auto failing = std::make_shared<bool>(false);
    const auto spool = ASSERT_NIL_P(
        Spool::open(
            Config{
                .dir = this->dir,
                .sync_interval = x::telem::TimeSpan(1),
                .on_sync = [failing](const x::errors::Error &err) {
                    return *failing
                             ? x::errors::Error(journal::BASE_ERROR, "disk failed")
                             : err;
                },
            }
        )
    );
    auto &order = spool->order();
    const auto a = order.owner();
    const auto b = order.owner();
    const auto writer = ASSERT_NIL_P(spool->open_writer(header_of(1), true, false, a));
    ASSERT_NIL(writer->write(stamped_at(1, 10)));
    *failing = true;
    auto series = x::telem::Series(std::vector<float>{2});
    series.time_range = {x::telem::Timestamp(20), x::telem::Timestamp(21)};
    const x::telem::Frame second(2, std::move(series));
    ASSERT_MATCHES(writer->write(second), journal::BASE_ERROR);
    ASSERT_TRUE(writer->kept_last());
    ASSERT_TRUE(order.blocked(b, {2}, x::telem::Timestamp(21)));
}

/// @brief it should find one past the last timestamp of a frame in its index channels,
/// or the end of the time ranges of its series without one.
TEST(EndTimestampTest, ReadsTheIndexOrTheTimeRange) {
    const Header header{
        .channels = {1, 2},
        .indexes = {1, 1},
        .data_types = {x::telem::TIMESTAMP_T, x::telem::FLOAT32_T},
    };
    x::telem::Frame indexed;
    indexed.emplace(
        1,
        x::telem::Series(std::vector{x::telem::Timestamp(30), x::telem::Timestamp(40)})
    );
    indexed.emplace(2, x::telem::Series(std::vector{1.5f, 2.5f}));
    ASSERT_EQ(end_timestamp(header, indexed), x::telem::Timestamp(41));
    x::telem::Frame unindexed;
    auto series = x::telem::Series(1.5f);
    series.time_range = {x::telem::Timestamp(20), x::telem::Timestamp(25)};
    unindexed.emplace(2, std::move(series));
    ASSERT_EQ(end_timestamp(header, unindexed), x::telem::Timestamp(25));
    x::telem::Frame bare;
    bare.emplace(2, x::telem::Series(1.5f));
    ASSERT_FALSE(end_timestamp(header, bare).has_value());
}

/// @brief it should give the distinct indexes of the channels of each time group.
TEST(GroupIndexesTest, ListsTheIndexesOfEachGroup) {
    const std::unordered_map<std::uint32_t, std::uint32_t> known{
        {1, 11},
        {2, 12},
        {3, 11},
        {4, 11},
        {12, 12},
    };
    const auto index_of = [&](const std::uint32_t key) -> std::uint32_t {
        const auto it = known.find(key);
        return it == known.end() ? 0 : it->second;
    };
    EXPECT_EQ(
        group_indexes({{1}, {2, 12}, {3, 4}}, index_of),
        (std::vector<std::vector<std::uint32_t>>{{11}, {12}, {11}})
    );
}

/// @brief it should give no index for a group whose channels have none, and keep the
/// indexes of the other groups.
TEST(GroupIndexesTest, GivesNoIndexForAGroupWithNoIndex) {
    const auto index_of = [](const std::uint32_t key) -> std::uint32_t {
        return key == 2 ? 0 : key + 10;
    };
    EXPECT_EQ(
        group_indexes({{1}, {2}}, index_of),
        (std::vector<std::vector<std::uint32_t>>{{11}, {}})
    );
    EXPECT_TRUE(group_indexes({}, index_of).empty());
}

/// @brief it should list each index that the writer does not hold once, with the
/// first group that it times.
TEST(MissingIndexesTest, ListsEachIndexThatTheWriterDoesNotHoldOnce) {
    const auto missing = missing_indexes({1, 2, 12}, {{11}, {12}, {11, 13}, {}});
    ASSERT_EQ(missing.size(), 2);
    EXPECT_EQ(missing[0].group, 0);
    EXPECT_EQ(missing[0].index, 11);
    EXPECT_EQ(missing[1].group, 2);
    EXPECT_EQ(missing[1].index, 13);
}

/// @brief it should put the time of each group under its indexes, and keep an index
/// series that the frame already holds.
TEST(PlaceTimesTest, PutsTheTimeOfEachGroupUnderItsIndexes) {
    x::telem::Frame fr(3);
    fr.emplace(1, x::telem::Series(1.5f));
    fr.emplace(2, x::telem::Series(2.5f));
    fr.emplace(12, x::telem::Series(x::telem::Timestamp(7)));
    fr.emplace_time(0, x::telem::Series(x::telem::Timestamp(5)));
    fr.emplace_time(1, x::telem::Series(x::telem::Timestamp(6)));
    const auto out = place_times(fr, {{11, 13}, {12}});
    EXPECT_TRUE(out.times == nullptr || out.times->empty());
    EXPECT_EQ(*out.channels, (std::vector<std::uint32_t>{1, 2, 12, 11, 13}));
    EXPECT_EQ(out.at<std::int64_t>(11, 0), 5);
    EXPECT_EQ(out.at<std::int64_t>(13, 0), 5);
    EXPECT_EQ(out.at<std::int64_t>(12, 0), 7);
    EXPECT_EQ(out.at<float>(1, 0), 1.5f);
}

/// @brief it should keep the time of a group with no index.
TEST(PlaceTimesTest, KeepsTheTimeOfAGroupWithNoIndex) {
    x::telem::Frame fr(2);
    fr.emplace(1, x::telem::Series(1.5f));
    fr.emplace(2, x::telem::Series(2.5f));
    fr.emplace_time(0, x::telem::Series(x::telem::Timestamp(5)));
    fr.emplace_time(1, x::telem::Series(x::telem::Timestamp(6)));
    const auto out = place_times(fr, {{11}, {}});
    EXPECT_EQ(*out.channels, (std::vector<std::uint32_t>{1, 2, 11}));
    EXPECT_EQ(out.at<std::int64_t>(11, 0), 5);
    ASSERT_NE(out.times, nullptr);
    ASSERT_EQ(out.times->size(), 1);
    EXPECT_EQ(out.times->at(0).group, 1);
    EXPECT_EQ(out.times->at(0).series.at<std::int64_t>(0), 6);
}

/// @brief it should put the time of a group under an index that it shares with an
/// earlier group, when the frame holds only the time of the later group.
TEST(PlaceTimesTest, PlacesASharedIndexFromTheGroupThatTheFrameHolds) {
    const auto index_of = [](const std::uint32_t key) -> std::uint32_t {
        return key == 1 || key == 3 ? 11 : 0;
    };
    const auto indexes = group_indexes({{1}, {3}}, index_of);
    x::telem::Frame fr(1);
    fr.emplace(3, x::telem::Series(3.5f));
    fr.emplace_time(1, x::telem::Series(x::telem::Timestamp(8)));
    const auto out = place_times(fr, indexes);
    EXPECT_EQ(*out.channels, (std::vector<std::uint32_t>{3, 11}));
    EXPECT_EQ(out.at<std::int64_t>(11, 0), 8);
    EXPECT_TRUE(out.times == nullptr || out.times->empty());
}

/// @brief two groups of one channel each, the first on index 11 and the second with no
/// index, and frames with samples at the same times on both.
class HeldTimesTest : public ::testing::Test {
protected:
    const Header header{
        .channels = {1, 2},
        .indexes = {0, 0},
        .data_types = {x::telem::FLOAT32_T, x::telem::FLOAT32_T},
        .time_groups = {{1}, {2}},
    };
    std::vector<x::telem::Frame> frames;
    std::map<std::uint32_t, std::vector<x::telem::Timestamp>> stored;

    void add_frame(const std::vector<std::int64_t> &times) {
        std::vector<x::telem::Timestamp> at(times.begin(), times.end());
        const std::vector<float> values(times.begin(), times.end());
        auto &fr = this->frames.emplace_back();
        for (std::uint32_t g = 0; g < 2; g++) {
            fr.emplace(g + 1, x::telem::Series(values));
            fr.emplace_time(g, x::telem::Series(at));
        }
    }

    [[nodiscard]] std::vector<ChannelTime> times(const std::size_t frame) const {
        return frame_times(this->header, this->frames.at(frame));
    }

    [[nodiscard]] HeldTimes read() const {
        std::vector<std::vector<ChannelTime>> all;
        all.reserve(this->frames.size());
        for (std::size_t i = 0; i < this->frames.size(); i++)
            all.push_back(this->times(i));
        return ASSERT_NIL_P(
            HeldTimes::read(
                all,
                [](const std::uint32_t key) -> std::uint32_t {
                    return key == 1 ? 11 : 0;
                },
                [this](const std::uint32_t channel, const x::telem::TimeRange) {
                    const auto it = this->stored.find(channel);
                    return std::pair{
                        it == this->stored.end() ? std::vector<x::telem::Timestamp>{}
                                                 : it->second,
                        x::errors::NIL,
                    };
                }
            )
        );
    }

    /// @returns the samples of each run of clock, by run and by part.
    [[nodiscard]] std::vector<std::vector<std::vector<float>>>
    runs(const std::uint32_t clock) const {
        std::vector<std::vector<std::vector<float>>> out;
        for (const auto &run:
             this->read().missing(this->header, this->frames, 0, this->frames.size())) {
            if (run.clock != clock) continue;
            auto &parts = out.emplace_back();
            for (const auto &part: run.parts) {
                EXPECT_EQ(part.samples.size(), 1);
                EXPECT_EQ(part.samples.times->size(), 1);
                EXPECT_EQ(
                    part.samples.times->front().series.at<std::int64_t>(0),
                    part.start.nanoseconds()
                );
                auto &values = parts.emplace_back();
                const auto &series = part.samples.series->front();
                for (std::size_t i = 0; i < series.size(); i++)
                    values.push_back(series.at<float>(static_cast<int>(i)));
            }
        }
        return out;
    }
};

/// @brief it should tell a frame that the Core holds from one that it holds in part, on
/// one clock or for some of its times, and from one that it does not hold.
TEST_F(HeldTimesTest, TellsHowMuchOfAFrameTheCoreHolds) {
    this->add_frame({1, 2});
    this->add_frame({3, 4});
    this->add_frame({5, 6});
    this->add_frame({7, 8});
    for (const auto t: {1, 2, 3, 5, 6}) {
        this->stored[11].emplace_back(t);
        if (t != 5 && t != 6) this->stored[2].emplace_back(t);
    }
    const auto held = this->read();
    EXPECT_EQ(held.part(this->times(0)), HeldPart::ALL);
    EXPECT_EQ(held.part(this->times(1)), HeldPart::SOME);
    EXPECT_EQ(held.part(this->times(2)), HeldPart::SOME);
    EXPECT_EQ(held.part(this->times(3)), HeldPart::NONE);
    EXPECT_EQ(held.part({}), HeldPart::NONE);
}

/// @brief it should join the missing samples of one clock across frames, and end a run
/// at each stored sample, also one between two samples of a frame.
TEST_F(HeldTimesTest, EndsARunAtEachStoredSample) {
    this->add_frame({10, 20, 30});
    this->add_frame({40, 50});
    this->add_frame({60, 70});
    for (const auto t: {10, 45, 60})
        this->stored[11].emplace_back(t);
    EXPECT_EQ(
        this->runs(11),
        (std::vector<std::vector<std::vector<float>>>{{{20, 30}, {40}}, {{50}}, {{70}}})
    );
    EXPECT_EQ(
        this->runs(2),
        (std::vector<std::vector<std::vector<float>>>{
            {{10, 20, 30}, {40, 50}, {60, 70}}
        })
    );
}

/// @brief it should split the samples of a string channel at a stored sample.
TEST_F(HeldTimesTest, SplitsTheSamplesOfAStringChannel) {
    const Header strings{
        .channels = {2},
        .indexes = {0},
        .data_types = {x::telem::STRING_T},
        .time_groups = {{2}},
    };
    auto &fr = this->frames.emplace_back();
    fr.emplace(2, x::telem::Series(std::vector<std::string>{"a", "bc", "", "def"}));
    fr.emplace_time(
        0,
        x::telem::Series(
            std::vector<x::telem::Timestamp>{
                x::telem::Timestamp(10),
                x::telem::Timestamp(20),
                x::telem::Timestamp(30),
                x::telem::Timestamp(40)
            }
        )
    );
    this->stored[2] = {x::telem::Timestamp(20)};
    std::vector<std::vector<std::string>> values;
    const auto held = ASSERT_NIL_P(
        HeldTimes::read(
            {frame_times(strings, fr)},
            [](const std::uint32_t) -> std::uint32_t { return 0; },
            [this](const std::uint32_t channel, const x::telem::TimeRange) {
                return std::pair{this->stored.at(channel), x::errors::NIL};
            }
        )
    );
    for (const auto &run: held.missing(strings, this->frames, 0, 1))
        for (const auto &part: run.parts) {
            const auto &series = part.samples.series->front();
            EXPECT_EQ(series.data_type(), x::telem::STRING_T);
            values.push_back(series.strings());
        }
    EXPECT_EQ(values, (std::vector<std::vector<std::string>>{{"a"}, {"", "def"}}));
}

/// @brief it should write the parts of a refused run one at a time, and return only the
/// frames of the parts that are refused again.
TEST_F(HeldTimesTest, WritesThePartsOfARefusedRunAlone) {
    this->add_frame({10});
    this->add_frame({20});
    this->add_frame({30});
    std::vector<std::vector<std::size_t>> writes;
    const auto lost = ASSERT_NIL_P(write_missing(
        this->read().missing(this->header, this->frames, 0, 3),
        [&](const MissingRun &run, const std::span<MissingRun::Part> parts) {
            if (run.clock != 11) return std::pair{true, x::errors::NIL};
            auto &at = writes.emplace_back();
            at.reserve(parts.size());
            for (const auto &part: parts)
                at.push_back(part.frame);
            return std::pair{parts.size() == 1 && at.front() != 1, x::errors::NIL};
        }
    ));
    EXPECT_EQ(
        writes,
        (std::vector<std::vector<std::size_t>>{{0, 1, 2}, {0}, {1}, {2}})
    );
    EXPECT_EQ(lost, std::set<std::size_t>{1});
}

/// @brief it should stop at an error that is not a refusal.
TEST_F(HeldTimesTest, StopsAtAnErrorThatIsNotARefusal) {
    this->add_frame({10});
    std::size_t writes = 0;
    ASSERT_OCCURRED_AS_P(
        write_missing(
            this->read().missing(this->header, this->frames, 0, 1),
            [&](const MissingRun &, const std::span<MissingRun::Part>) {
                writes++;
                return std::pair{false, x::errors::INTERNAL};
            }
        ),
        x::errors::INTERNAL
    );
    EXPECT_EQ(writes, 1);
}
}
