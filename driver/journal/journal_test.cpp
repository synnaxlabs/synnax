// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
#include <cstdint>
#include <filesystem>
#include <fstream>
#include <iterator>
#include <memory>
#include <random>
#include <string>
#include <thread>
#include <vector>

#ifdef _WIN32
#include <windows.h>
#else
#include <csignal>

#include <sys/resource.h>
#endif

#include "absl/crc/crc32c.h"
#include "gtest/gtest.h"

#include "x/cpp/fs/file.h"
#include "x/cpp/fs/fs.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/journal/journal.h"

namespace driver::journal {
namespace {
const Magic SEGMENT = {'S', 'Y', 'T', 'E', 'S', 'T', 'S', 'G'};
const Magic OTHER = {'S', 'Y', 'T', 'E', 'S', 'T', 'O', 'F'};
const Magic OFFSET = {'S', 'Y', 'T', 'E', 'S', 'T', 'O', 'F'};
const std::filesystem::path TESTDATA = "driver/journal/testdata";

std::string read_file(const std::filesystem::path &path) {
    std::ifstream f(path, std::ios::binary);
    return {std::istreambuf_iterator<char>(f), std::istreambuf_iterator<char>()};
}

void write_file(const std::filesystem::path &path, const std::string &data) {
    std::ofstream f(path, std::ios::binary | std::ios::trunc);
    f.write(data.data(), static_cast<std::streamsize>(data.size()));
}

void append_file(const std::filesystem::path &path, const std::string &data) {
    std::ofstream f(path, std::ios::binary | std::ios::app);
    f.write(data.data(), static_cast<std::streamsize>(data.size()));
}

/// @brief returns the little-endian bytes of value.
std::string le32(const std::uint32_t value) {
    std::string buf;
    for (int i = 0; i < 4; i++)
        buf.push_back(static_cast<char>(value >> (8 * i)));
    return buf;
}

/// @brief returns the little-endian bytes of value.
std::string le64(const std::uint64_t value) {
    std::string buf;
    for (int i = 0; i < 8; i++)
        buf.push_back(static_cast<char>(value >> (8 * i)));
    return buf;
}

/// @brief the byte size of one slot of an offset file.
constexpr std::uint64_t OFFSET_SLOT_SIZE = RECORD_PREFIX_SIZE + 24;
/// @brief the byte size of an offset file.
constexpr std::uint64_t OFFSET_FILE_SIZE = HEADER_SIZE + 2 * OFFSET_SLOT_SIZE;

/// @brief inverts the byte at pos of the file at path.
void flip_byte(const std::filesystem::path &path, const std::size_t pos) {
    auto data = read_file(path);
    data[pos] = static_cast<char>(~data[pos]);
    write_file(path, data);
}

/// @returns the sequence number in the slot at index of the offset file at path.
std::uint64_t slot_seq(const std::filesystem::path &path, const std::uint64_t index) {
    const auto data = read_file(path);
    const auto start = HEADER_SIZE + index * OFFSET_SLOT_SIZE + RECORD_PREFIX_SIZE;
    std::uint64_t seq = 0;
    for (std::uint64_t i = 0; i < 8; i++)
        seq |= static_cast<std::uint64_t>(static_cast<std::uint8_t>(data[start + i]))
            << (8 * i);
    return seq;
}

/// @brief returns the checksum salt of the file at path.
std::uint32_t salt_of(const std::filesystem::path &path) {
    const auto data = read_file(path);
    std::uint32_t salt = 0;
    for (int i = 0; i < 4; i++)
        salt |= static_cast<std::uint32_t>(static_cast<std::uint8_t>(data[12 + i]))
             << (8 * i);
    return salt;
}

/// @brief encodes a record with a valid checksum for salt, which the writer would
/// refuse.
std::string
encode(const std::uint32_t salt, const std::uint8_t type, const std::string &payload) {
    std::string len(4, '\0');
    len[0] = static_cast<char>(payload.size());
    const auto crc = static_cast<std::uint32_t>(absl::ExtendCrc32c(
        absl::crc32c_t{salt},
        len + static_cast<char>(type) + payload
    ));
    return len + le32(crc) + static_cast<char>(type) + payload;
}

/// @brief commits offset through a new OffsetFile at path.
x::errors::Error commit_offset(
    const std::filesystem::path &path,
    const Magic &magic,
    const Offset &offset,
    const x::fs::OnCreate &on_create = x::fs::no_create_hook
) {
    auto [file, err] = OffsetFile::open(path, magic, on_create);
    if (err) return err;
    return file->commit(offset);
}

/// @returns the offset of a new OffsetFile at path.
std::pair<std::optional<Offset>, x::errors::Error>
read_offset(const std::filesystem::path &path, const Magic &magic) {
    auto [file, err] = OffsetFile::open(path, magic);
    if (err) return {std::nullopt, err};
    return {file->offset(), x::errors::NIL};
}

/// @brief encodes an offset slot with a valid checksum for salt.
std::string offset_slot(
    const std::uint32_t salt,
    const std::uint64_t seq,
    const std::uint64_t segment,
    const std::uint64_t pos
) {
    return encode(salt, 1, le64(seq) + le64(segment) + le64(pos));
}

/// @brief writes the file start of the file at path with version and flags, and a valid
/// checksum.
void set_header(
    const std::filesystem::path &path,
    const std::uint16_t version,
    const std::uint16_t flags
) {
    auto data = read_file(path);
    data[8] = static_cast<char>(version);
    data[9] = static_cast<char>(version >> 8);
    data[10] = static_cast<char>(flags);
    data[11] = static_cast<char>(flags >> 8);
    const auto crc = static_cast<std::uint32_t>(
        absl::ComputeCrc32c(data.substr(0, HEADER_SIZE - 4))
    );
    data.replace(HEADER_SIZE - 4, 4, le32(crc));
    write_file(path, data);
}

/// @brief sets the max_payload of the file start of data, with a valid checksum.
void set_max_payload(std::string &data, const std::uint32_t max_payload) {
    data.replace(24, 4, le32(max_payload));
    const auto crc = static_cast<std::uint32_t>(
        absl::ComputeCrc32c(data.substr(0, HEADER_SIZE - 4))
    );
    data.replace(HEADER_SIZE - 4, 4, le32(crc));
}

std::vector<Record> read_all(Reader &reader) {
    std::vector<Record> records;
    while (true) {
        auto record = ASSERT_NIL_P(reader.next());
        if (!record) return records;
        records.push_back(std::move(*record));
    }
}
}

#ifndef _WIN32
/// @brief makes each write of the process past limit bytes of a file fail with EFBIG
/// until it is destroyed.
class FileSizeLimit {
    rlimit prev{};
    void (*prev_handler)(int);

public:
    explicit FileSizeLimit(const rlim_t limit): prev_handler(signal(SIGXFSZ, SIG_IGN)) {
        getrlimit(RLIMIT_FSIZE, &this->prev);
        const rlimit next{.rlim_cur = limit, .rlim_max = this->prev.rlim_max};
        setrlimit(RLIMIT_FSIZE, &next);
    }

    FileSizeLimit(const FileSizeLimit &) = delete;
    FileSizeLimit &operator=(const FileSizeLimit &) = delete;

    ~FileSizeLimit() {
        setrlimit(RLIMIT_FSIZE, &this->prev);
        signal(SIGXFSZ, this->prev_handler);
    }
};
#endif

class JournalTest : public ::testing::Test {
protected:
    std::filesystem::path dir;
    std::filesystem::path path;

    void SetUp() override {
        std::random_device rd;
        this->dir = std::filesystem::temp_directory_path() /
                    ("journal_test_" + std::to_string(rd()));
        std::filesystem::create_directories(this->dir);
        this->path = this->dir / "0.seg";
    }

    void TearDown() override { std::filesystem::remove_all(this->dir); }

    void write(const std::vector<Record> &records) const {
        auto writer = ASSERT_NIL_P(
            Writer::open({.path = this->path, .magic = SEGMENT})
        );
        for (const auto &record: records)
            ASSERT_NIL(writer->write(record));
        ASSERT_NIL(writer->close());
    }

    [[nodiscard]] std::unique_ptr<Reader>
    open_reader(std::set<std::uint8_t> types = {1}, std::uint64_t pos = 0) const {
        return ASSERT_NIL_P(
            Reader::open(
                {.path = this->path,
                 .magic = SEGMENT,
                 .types = std::move(types),
                 .pos = pos}
            )
        );
    }
};

#ifndef _WIN32
/// @brief it should drop its buffer when the write of it fails, move pos back to before
/// it, and not write it again at close.
TEST_F(JournalTest, DropsTheBufferOfAFailedWrite) {
    auto writer = ASSERT_NIL_P(
        Writer::open({.path = this->path, .magic = SEGMENT, .buffer_bytes = 256})
    );
    ASSERT_NIL(writer->write({.type = 1, .payload = std::string(300, 'a')}));
    const auto flushed = writer->pos();
    ASSERT_EQ(writer->buffered(), 0);
    ASSERT_EQ(std::filesystem::file_size(this->path), flushed);
    ASSERT_NIL(writer->write({.type = 1, .payload = std::string(100, 'b')}));
    ASSERT_EQ(writer->buffered(), 109);
    x::errors::Error err;
    {
        FileSizeLimit limit(flushed);
        err = writer->write({.type = 1, .payload = std::string(200, 'c')});
    }
    ASSERT_OCCURRED_AS(err, x::fs::FS_ERROR);
    EXPECT_EQ(writer->pos(), flushed);
    EXPECT_EQ(writer->buffered(), 0);
    ASSERT_OCCURRED_AS(writer->close(), x::fs::FS_ERROR);
    EXPECT_EQ(std::filesystem::file_size(this->path), flushed);
    const auto reader = this->open_reader();
    const auto first = ASSERT_NIL_P(reader->next());
    ASSERT_TRUE(first.has_value());
    EXPECT_EQ(first.value().payload, std::string(300, 'a'));
    EXPECT_FALSE(ASSERT_NIL_P(reader->next()).has_value());
}
#endif

#ifndef _WIN32
/// @brief it should cut the file back to before its buffer when the write of the
/// buffer stores only part of it, so a reopen does not read the dropped records.
TEST_F(JournalTest, CutsBackAPartWrittenBuffer) {
    auto writer = ASSERT_NIL_P(
        Writer::open({.path = this->path, .magic = SEGMENT, .buffer_bytes = 256})
    );
    ASSERT_NIL(writer->write({.type = 1, .payload = std::string(300, 'a')}));
    const auto flushed = writer->pos();
    ASSERT_NIL(writer->write({.type = 1, .payload = std::string(100, 'b')}));
    const auto buffered = writer->buffered();
    x::errors::Error err;
    {
        FileSizeLimit limit(flushed + buffered + 10);
        err = writer->write({.type = 1, .payload = std::string(200, 'c')});
    }
    ASSERT_OCCURRED_AS(err, x::fs::FS_ERROR);
    EXPECT_EQ(writer->pos(), flushed);
    EXPECT_EQ(std::filesystem::file_size(this->path), flushed);
    ASSERT_OCCURRED_AS(writer->close(), x::fs::FS_ERROR);
    const auto records = read_all(*this->open_reader());
    ASSERT_EQ(records.size(), 1);
    EXPECT_EQ(records[0].payload, std::string(300, 'a'));
}
#endif

/// @brief it should write its buffer at a close.
TEST_F(JournalTest, WritesItsBufferAtAClose) {
    auto writer = ASSERT_NIL_P(
        Writer::open({.path = this->path, .magic = SEGMENT, .buffer_bytes = 256})
    );
    ASSERT_NIL(writer->write({.type = 1, .payload = std::string(10, 'a')}));
    ASSERT_EQ(writer->buffered(), 19);
    ASSERT_NIL(writer->close());
    const auto records = read_all(*this->open_reader());
    ASSERT_EQ(records.size(), 1);
    EXPECT_EQ(records[0].payload, std::string(10, 'a'));
}

/// @brief it should write its buffer when a sync is due.
TEST_F(JournalTest, WritesItsBufferWhenASyncIsDue) {
    auto writer = ASSERT_NIL_P(
        Writer::open(
            {.path = this->path,
             .magic = SEGMENT,
             .sync_interval = x::telem::TimeSpan(0),
             .buffer_bytes = 256}
        )
    );
    ASSERT_NIL(writer->write({.type = 1, .payload = std::string(10, 'a')}));
    EXPECT_EQ(writer->buffered(), 0);
    EXPECT_EQ(std::filesystem::file_size(this->path), writer->pos());
    EXPECT_EQ(writer->synced_pos(), writer->pos());
    ASSERT_NIL(writer->close());
}

/// @brief it should drop the records that a write buffers during a failed sync, as no
/// later sync writes them.
TEST_F(JournalTest, DropsTheBufferOfAWriteDuringAFailedSync) {
    auto during = std::make_shared<Writer *>(nullptr);
    auto writer = ASSERT_NIL_P(
        Writer::open(
            {.path = this->path,
             .magic = SEGMENT,
             .buffer_bytes = 256,
             .on_sync = [during](const x::errors::Error &err) {
                 if (*during == nullptr) return err;
                 EXPECT_NIL((*during)->write({.type = 1, .payload = "b"}));
                 return x::errors::Error("test.disk", "failed");
             }}
        )
    );
    ASSERT_NIL(writer->write({.type = 1, .payload = std::string(10, 'a')}));
    *during = writer.get();
    ASSERT_OCCURRED_AS(writer->sync(), x::errors::Error("test.disk"));
    *during = nullptr;
    EXPECT_EQ(writer->buffered(), 0);
    EXPECT_EQ(writer->pos(), std::filesystem::file_size(this->path));
    ASSERT_OCCURRED_AS(writer->close(), x::errors::Error("test.disk"));
}

/// @brief it should keep records in memory until its buffer fills or a sync, and then
/// write them in one call.
TEST_F(JournalTest, WritesItsBufferAtASync) {
    auto writer = ASSERT_NIL_P(
        Writer::open({.path = this->path, .magic = SEGMENT, .buffer_bytes = 256})
    );
    const auto start = std::filesystem::file_size(this->path);
    ASSERT_NIL(writer->write({.type = 1, .payload = std::string(10, 'a')}));
    ASSERT_NIL(writer->write({.type = 1, .payload = std::string(20, 'b')}));
    EXPECT_EQ(writer->buffered(), 48);
    EXPECT_GT(writer->pos(), start);
    EXPECT_EQ(std::filesystem::file_size(this->path), start);
    ASSERT_NIL(writer->sync());
    EXPECT_EQ(writer->buffered(), 0);
    EXPECT_EQ(std::filesystem::file_size(this->path), writer->pos());
    ASSERT_NIL(writer->close());
    const auto records = read_all(*this->open_reader());
    ASSERT_EQ(records.size(), 2);
    EXPECT_EQ(records[0].payload, std::string(10, 'a'));
    EXPECT_EQ(records[1].payload, std::string(20, 'b'));
}

/// @brief it should sync segments and offset files with the disk it gets.
TEST_F(JournalTest, SyncsWithTheGivenDisk) {
    auto files = std::make_shared<std::atomic<int>>(0);
    auto dirs = std::make_shared<std::atomic<int>>(0);
    const x::fs::Disk disk{
        .sync =
            [files](const x::fs::File &) {
                ++*files;
                return x::errors::NIL;
            },
        .sync_dir =
            [dirs](const std::filesystem::path &) {
                ++*dirs;
                return x::errors::NIL;
            },
    };
    auto writer = ASSERT_NIL_P(
        Writer::open({.path = this->path, .magic = SEGMENT, .disk = disk})
    );
    const auto opened = files->load();
    ASSERT_NIL(writer->write({.type = 1, .payload = "a"}));
    ASSERT_NIL(writer->sync());
    EXPECT_EQ(files->load(), opened + 1);
    ASSERT_NIL(writer->close());
    const auto offset_path = this->dir / "0.offset";
    const auto file = ASSERT_NIL_P(
        OffsetFile::open(offset_path, OFFSET, x::fs::no_create_hook, disk)
    );
    const auto before = files->load();
    const auto dirs_before = dirs->load();
    ASSERT_NIL(file->commit({.segment = 1, .pos = 1}));
    ASSERT_NIL(file->commit({.segment = 1, .pos = 2}));
    EXPECT_EQ(files->load(), before + 2);
    EXPECT_EQ(dirs->load(), dirs_before + 1);
}

/// @brief it should read a v1 segment, which every later Driver must read.
TEST_F(JournalTest, ReadsV1Segment) {
    auto reader = ASSERT_NIL_P(
        Reader::open(
            {.path = TESTDATA / "v1_segment.bin",
             .magic = SEGMENT,
             .types = {1, 3},
             .flags = 0x0100}
        )
    );
    EXPECT_EQ(reader->header.version, 1);
    EXPECT_EQ(reader->header.flags, 0x0102);
    EXPECT_EQ(reader->header.salt, 0x5A17C0DE);
    EXPECT_EQ(reader->header.sync_bytes, 1000000);
    EXPECT_EQ(reader->header.max_payload, 4 * 1024 * 1024);
    const auto records = read_all(*reader);
    ASSERT_EQ(records.size(), 3);
    EXPECT_EQ(records[0].type, 1);
    EXPECT_EQ(records[0].payload, "hello");
    EXPECT_EQ(records[1].type, 1);
    EXPECT_EQ(records[1].payload, "");
    EXPECT_EQ(records[2].type, 3);
    EXPECT_EQ(records[2].payload, std::string("\x00\x01\x02", 3));
    EXPECT_EQ(reader->cut(), 0);
    EXPECT_EQ(reader->pos(), 80);
}

/// @brief it should write the v1 segment format, with a salt of its own.
TEST_F(JournalTest, WritesV1Segment) {
    auto writer = ASSERT_NIL_P(
        Writer::open({.path = this->path, .magic = SEGMENT, .flags = 0x0102})
    );
    ASSERT_NIL(writer->write({.type = 1, .payload = "hello"}));
    ASSERT_NIL(writer->write({.type = 0x82, .payload = "skip"}));
    ASSERT_NIL(writer->write({.type = 1, .payload = ""}));
    ASSERT_NIL(writer->write({.type = 3, .payload = std::string("\x00\x01\x02", 3)}));
    EXPECT_EQ(writer->pos(), HEADER_SIZE + 4 * RECORD_PREFIX_SIZE + 12);
    ASSERT_NIL(writer->close());
    // Each file has its own salt, so only the bytes before it match the fixture.
    const auto written = read_file(this->path);
    const auto fixture = read_file(TESTDATA / "v1_segment.bin");
    EXPECT_EQ(written.size(), fixture.size());
    EXPECT_EQ(written.substr(0, 12), fixture.substr(0, 12));
    EXPECT_EQ(written.substr(16, 12), fixture.substr(16, 12));
    const auto reader = ASSERT_NIL_P(
        Reader::open(
            {.path = this->path, .magic = SEGMENT, .types = {1, 3}, .flags = 0x0100}
        )
    );
    EXPECT_EQ(read_all(*reader).size(), 3);
}

/// @brief it should fail the checksum of a record copied from another file.
TEST_F(JournalTest, RecordFromAnotherFileFailsChecksum) {
    this->write({{.type = 1, .payload = "a"}});
    const auto other = this->dir / "1.seg";
    {
        auto writer = ASSERT_NIL_P(Writer::open({.path = other, .magic = SEGMENT}));
        ASSERT_NIL(writer->write({.type = 1, .payload = "copied"}));
        ASSERT_NIL(writer->close());
    }
    append_file(this->path, read_file(other).substr(HEADER_SIZE));
    const auto reader = this->open_reader();
    EXPECT_EQ(read_all(*reader).size(), 1);
    EXPECT_EQ(reader->cut(), 15);
}

/// @brief it should return CORRUPT for a file start with a flipped bit.
TEST_F(JournalTest, DamagedFileStartIsCorrupt) {
    this->write({});
    auto data = read_file(this->path);
    data[10] = static_cast<char>(data[10] ^ 0x01);
    write_file(this->path, data);
    ASSERT_OCCURRED_AS_P(Reader::open({.path = this->path, .magic = SEGMENT}), CORRUPT);
    ASSERT_OCCURRED_AS_P(Writer::open({.path = this->path, .magic = SEGMENT}), CORRUPT);
}

/// @brief it should refuse an unknown required flag and ignore an unknown other flag.
TEST_F(JournalTest, RefusesUnknownRequiredFlag) {
    this->write({{.type = 1, .payload = "a"}});
    set_header(this->path, VERSION, 0x0001);
    EXPECT_EQ(read_all(*this->open_reader()).size(), 1);
    set_header(this->path, VERSION, 0x0200);
    ASSERT_OCCURRED_AS_P(
        Reader::open({.path = this->path, .magic = SEGMENT}),
        UNKNOWN_FLAG
    );
    ASSERT_OCCURRED_AS_P(
        Writer::open({.path = this->path, .magic = SEGMENT}),
        UNKNOWN_FLAG
    );
    ASSERT_NIL_P(Reader::open({.path = this->path, .magic = SEGMENT, .flags = 0x0200}));
}

/// @brief it should read a v1 offset file, which every later Driver must read.
TEST_F(JournalTest, ReadsV1Offset) {
    const auto offset = ASSERT_NIL_P(read_offset(TESTDATA / "v1_offset.bin", OFFSET));
    EXPECT_EQ(offset.value().segment, 7);
    EXPECT_EQ(offset.value().pos, 42);
}

/// @brief it should write the same bytes as the v1 offset fixture.
TEST_F(JournalTest, WritesV1Offset) {
    const auto offset_path = this->dir / "0.offset";
    ASSERT_NIL(commit_offset(offset_path, OFFSET, {.segment = 7, .pos = 42}));
    // Each file has its own salt, so only the bytes before it match the fixture.
    const auto written = read_file(offset_path);
    const auto fixture = read_file(TESTDATA / "v1_offset.bin");
    EXPECT_EQ(written.size(), fixture.size());
    EXPECT_EQ(written.substr(0, 12), fixture.substr(0, 12));
    EXPECT_EQ(written.substr(16, 12), fixture.substr(16, 12));
    const auto offset = ASSERT_NIL_P(read_offset(offset_path, OFFSET));
    EXPECT_EQ(offset.value().segment, 7);
    EXPECT_EQ(offset.value().pos, 42);
}

/// @brief it should read an offset slot with fields after the offset.
TEST_F(JournalTest, ReadsLongerOffsetSlot) {
    const auto offset_path = this->dir / "0.offset";
    ASSERT_NIL(commit_offset(offset_path, OFFSET, {.segment = 1, .pos = 20}));
    // A later Driver writes a larger max_payload, and so larger slots.
    auto data = read_file(offset_path).substr(0, HEADER_SIZE);
    set_max_payload(data, 32);
    const auto salt = salt_of(offset_path);
    const auto slot = encode(salt, 1, le64(1) + le64(3) + le64(30) + le64(99));
    write_file(offset_path, data + slot + std::string(slot.size(), '\0'));
    const auto offset = ASSERT_NIL_P(read_offset(offset_path, OFFSET));
    EXPECT_EQ(offset.value().segment, 3);
    EXPECT_EQ(offset.value().pos, 30);
}

/// @brief it should append after the records of an existing file.
TEST_F(JournalTest, AppendsAfterReopen) {
    this->write({{.type = 1, .payload = "a"}});
    this->write({{.type = 1, .payload = "b"}});
    const auto reader = this->open_reader();
    const auto records = read_all(*reader);
    ASSERT_EQ(records.size(), 2);
    EXPECT_EQ(records[1].payload, "b");
}

/// @brief it should start reading at a position from an earlier reader.
TEST_F(JournalTest, ReadsFromPosition) {
    this->write({{.type = 1, .payload = "a"}, {.type = 1, .payload = "b"}});
    auto reader = this->open_reader();
    ASSERT_NIL_P(reader->next());
    const auto pos = reader->pos();
    reader = this->open_reader({1}, pos);
    const auto records = read_all(*reader);
    ASSERT_EQ(records.size(), 1);
    EXPECT_EQ(records[0].payload, "b");
}

/// @brief it should refuse a position outside the records of the file.
TEST_F(JournalTest, PositionOutsideFileIsCorrupt) {
    this->write({{.type = 1, .payload = "a"}});
    ASSERT_OCCURRED_AS_P(
        Reader::open({.path = this->path, .magic = SEGMENT, .pos = 1000}),
        CORRUPT
    );
    ASSERT_OCCURRED_AS_P(
        Reader::open({.path = this->path, .magic = SEGMENT, .pos = 4}),
        CORRUPT
    );
}

/// @brief it should cut a record that is cut off at the end of the file.
TEST_F(JournalTest, RecoversCutOffTail) {
    this->write({{.type = 1, .payload = "a"}, {.type = 1, .payload = "b"}});
    const auto size = std::filesystem::file_size(this->path);
    append_file(this->path, std::string("\x10\x00\x00\x00\x01\x02", 6));
    auto reader = this->open_reader();
    EXPECT_EQ(read_all(*reader).size(), 2);
    EXPECT_EQ(reader->cut(), 6);
    EXPECT_EQ(reader->pos(), size);
    reader.reset();
    auto writer = ASSERT_NIL_P(Writer::open({.path = this->path, .magic = SEGMENT}));
    EXPECT_EQ(writer->cut(), 6);
    ASSERT_NIL(writer->write({.type = 1, .payload = "c"}));
    ASSERT_NIL(writer->close());
    reader = this->open_reader();
    const auto records = read_all(*reader);
    ASSERT_EQ(records.size(), 3);
    EXPECT_EQ(records[2].payload, "c");
    EXPECT_EQ(reader->cut(), 0);
}

/// @brief it should cut a zero-filled tail.
TEST_F(JournalTest, RecoversZeroFilledTail) {
    this->write({{.type = 1, .payload = "a"}});
    const auto size = std::filesystem::file_size(this->path);
    append_file(this->path, std::string(4096, '\0'));
    auto reader = this->open_reader();
    EXPECT_EQ(read_all(*reader).size(), 1);
    EXPECT_EQ(reader->cut(), 4096);
    reader.reset();
    auto writer = ASSERT_NIL_P(Writer::open({.path = this->path, .magic = SEGMENT}));
    EXPECT_EQ(writer->pos(), size);
    EXPECT_EQ(writer->cut(), 4096);
    ASSERT_NIL(writer->close());
    EXPECT_EQ(std::filesystem::file_size(this->path), size);
}

/// @brief it should cut at a damaged record in the bytes a crash can leave unsynced,
/// with the valid records after it, as out of order writeback leaves them.
TEST_F(JournalTest, CutsAtHoleBeforeUnsyncedRecords) {
    this->write(
        {{.type = 1, .payload = "abc"},
         {.type = 1, .payload = "def"},
         {.type = 1, .payload = "ghi"}}
    );
    const auto size = std::filesystem::file_size(this->path);
    const auto second = HEADER_SIZE + RECORD_PREFIX_SIZE + 3;
    auto data = read_file(this->path);
    data[second + RECORD_PREFIX_SIZE] = 'x';
    write_file(this->path, data);
    auto reader = this->open_reader();
    EXPECT_EQ(read_all(*reader).size(), 1);
    EXPECT_EQ(reader->cut(), size - second);
    reader.reset();
    auto writer = ASSERT_NIL_P(Writer::open({.path = this->path, .magic = SEGMENT}));
    EXPECT_EQ(writer->cut(), size - second);
    EXPECT_EQ(writer->pos(), second);
    ASSERT_NIL(writer->close());
    EXPECT_EQ(std::filesystem::file_size(this->path), second);
}

/// @brief it should cut at damage in the bytes a crash can leave unsynced, as the file
/// start sets them, and return CORRUPT for damage before them and leave the file
/// unchanged.
TEST_F(JournalTest, DamageBeforeUnsyncedBytesIsCorrupt) {
    constexpr std::uint64_t sync_bytes = 100;
    constexpr std::uint32_t max_payload = 50;
    auto writer = ASSERT_NIL_P(
        Writer::open(
            {.path = this->path,
             .magic = SEGMENT,
             .sync_bytes = sync_bytes,
             .max_payload = max_payload}
        )
    );
    for (int i = 0; i < 10; i++)
        ASSERT_NIL(
            writer->write({.type = 1, .payload = std::string(max_payload, 'a')})
        );
    ASSERT_NIL(writer->close());
    const auto record = RECORD_PREFIX_SIZE + max_payload;
    const auto size = HEADER_SIZE + 10 * record;
    const auto window = sync_bytes + record;
    // The first record that starts in the window, and the record before it.
    const auto last_ok = HEADER_SIZE + (size - window - HEADER_SIZE) / record * record;
    const auto first_bad = last_ok + record;
    auto data = read_file(this->path);
    data[first_bad + RECORD_PREFIX_SIZE] = 'x';
    write_file(this->path, data);
    auto reader = this->open_reader();
    EXPECT_EQ(read_all(*reader).size(), (first_bad - HEADER_SIZE) / record);
    EXPECT_EQ(reader->cut(), size - first_bad);
    data[first_bad + RECORD_PREFIX_SIZE] = 'a';
    data[last_ok + RECORD_PREFIX_SIZE] = 'x';
    write_file(this->path, data);
    reader = this->open_reader();
    for (std::uint64_t pos = HEADER_SIZE; pos < last_ok; pos += record)
        ASSERT_NIL_P(reader->next());
    ASSERT_OCCURRED_AS_P(reader->next(), CORRUPT);
    ASSERT_OCCURRED_AS_P(
        Writer::open({.path = this->path, .magic = SEGMENT, .sync_bytes = UINT64_MAX}),
        CORRUPT
    );
    EXPECT_EQ(read_file(this->path), data);
}

/// @brief it should return CORRUPT for synced damage early in a closed file smaller
/// than MAX_PAYLOAD, and leave the file unchanged.
TEST_F(JournalTest, SyncedDamageInSmallFileIsCorrupt) {
    const auto payload = std::string(std::size_t{1000} * 1000, 'a');
    this->write(std::vector<Record>(10, {.type = 1, .payload = payload}));
    auto data = read_file(this->path);
    data[HEADER_SIZE + RECORD_PREFIX_SIZE + 3] = 'x';
    write_file(this->path, data);
    const auto reader = this->open_reader();
    ASSERT_OCCURRED_AS_P(reader->next(), CORRUPT);
    ASSERT_OCCURRED_AS_P(Writer::open({.path = this->path, .magic = SEGMENT}), CORRUPT);
    EXPECT_EQ(read_file(this->path), data);
}

/// @brief it should cut the crash tail of an earlier writer with larger settings, and
/// then sync and refuse payloads by the smaller values of the file start and the
/// config.
TEST_F(JournalTest, ReopenWithOtherSettingsUsesFileStart) {
    {
        auto writer = ASSERT_NIL_P(
            Writer::open(
                {.path = this->path,
                 .magic = SEGMENT,
                 .sync_bytes = 1000,
                 .max_payload = 100}
            )
        );
        ASSERT_NIL(writer->write({.type = 1, .payload = "a"}));
        ASSERT_NIL(writer->close());
    }
    const auto size = std::filesystem::file_size(this->path);
    const auto salt = salt_of(this->path);
    // Out of order writeback leaves a torn record before valid ones.
    auto tail = encode(salt, 1, std::string(100, 'b'));
    tail[RECORD_PREFIX_SIZE] = 'x';
    for (int i = 0; i < 7; i++)
        tail += encode(salt, 1, std::string(100, 'b'));
    append_file(this->path, tail);
    int syncs = 0;
    const auto count = [&](const x::errors::Error &err) {
        syncs++;
        return err;
    };
    auto writer = ASSERT_NIL_P(
        Writer::open({
            .path = this->path,
            .magic = SEGMENT,
            .sync_interval = x::telem::HOUR,
            .sync_bytes = 1,
            .max_payload = 10,
            .on_sync = count,
        })
    );
    EXPECT_EQ(writer->cut(), tail.size());
    EXPECT_EQ(writer->pos(), size);
    ASSERT_OCCURRED_AS(
        writer->write({.type = 1, .payload = std::string(11, 'd')}),
        TOO_LARGE
    );
    ASSERT_NIL(writer->write({.type = 1, .payload = "e"}));
    EXPECT_EQ(syncs, 2);
    ASSERT_NIL(writer->close());
    writer = ASSERT_NIL_P(
        Writer::open({
            .path = this->path,
            .magic = SEGMENT,
            .sync_interval = x::telem::HOUR,
            .sync_bytes = UINT64_MAX,
            .on_sync = count,
        })
    );
    syncs = 0;
    for (int i = 0; i < 9; i++)
        ASSERT_NIL(writer->write({.type = 1, .payload = std::string(100, 'f')}));
    EXPECT_EQ(syncs, 0);
    ASSERT_NIL(writer->write({.type = 1, .payload = std::string(100, 'f')}));
    EXPECT_EQ(syncs, 1);
}

/// @brief it should return CORRUPT for damage before an end in the config, because
/// those bytes are on the disk.
TEST_F(JournalTest, DamageBeforeEndIsCorrupt) {
    this->write({{.type = 1, .payload = "a"}, {.type = 1, .payload = "b"}});
    const auto size = std::filesystem::file_size(this->path);
    auto data = read_file(this->path);
    data[size - 1] = 'x';
    write_file(this->path, data);
    EXPECT_EQ(read_all(*this->open_reader()).size(), 1);
    const auto reader = ASSERT_NIL_P(
        Reader::open({.path = this->path, .magic = SEGMENT, .types = {1}, .end = size})
    );
    ASSERT_NIL_P(reader->next());
    ASSERT_OCCURRED_AS_P(reader->next(), CORRUPT);
}

/// @brief it should let exactly one of many concurrent writers create a new file, and
/// return LOCKED to the others.
TEST_F(JournalTest, ConcurrentCreateHasOneWinner) {
    constexpr int rounds = 50;
    constexpr int openers = 8;
    for (int round = 0; round < rounds; round++) {
        const auto path = this->dir / (std::to_string(round) + ".seg");
        std::atomic<int> ready = 0;
        std::atomic<int> done = 0;
        std::vector<x::errors::Error> errs(openers);
        std::vector<std::thread> threads;
        threads.reserve(openers);
        for (int i = 0; i < openers; i++)
            threads.emplace_back([&, i] {
                ++ready;
                while (ready < openers) {}
                auto [writer, err] = Writer::open({.path = path, .magic = SEGMENT});
                errs[i] = err;
                ++done;
                // The winner holds the file until every opener has an answer.
                while (done < openers) {}
            });
        for (auto &t: threads)
            t.join();
        int winners = 0;
        for (const auto &err: errs)
            if (!err)
                winners++;
            else
                EXPECT_TRUE(err.matches(x::fs::LOCKED)) << err;
        EXPECT_EQ(winners, 1);
        EXPECT_EQ(std::filesystem::file_size(path), HEADER_SIZE);
    }
}

/// @brief it should call on_create with the file it creates before it writes the file,
/// and fail and remove the file when on_create fails.
TEST_F(JournalTest, CallsOnCreate) {
    std::vector<std::filesystem::path> created;
    const auto record = [&](const std::filesystem::path &p) {
        created.push_back(p);
        EXPECT_EQ(std::filesystem::file_size(p), 0);
        return x::errors::NIL;
    };
    ASSERT_NIL_P(
        Writer::open({.path = this->path, .magic = SEGMENT, .on_create = record})
    );
    ASSERT_EQ(created.size(), 1);
    EXPECT_EQ(created[0].parent_path(), this->dir);
    EXPECT_TRUE(created[0].filename().string().starts_with("0.seg.tmp."));
    ASSERT_NIL_P(
        Writer::open({.path = this->path, .magic = SEGMENT, .on_create = record})
    );
    EXPECT_EQ(created.size(), 1);
    const auto other = this->dir / "1.seg";
    const auto failed = x::errors::Error(BASE_ERROR, "chown failed");
    ASSERT_OCCURRED_AS_P(
        Writer::open(
            {.path = other,
             .magic = SEGMENT,
             .on_create = [&](const std::filesystem::path &) { return failed; }}
        ),
        BASE_ERROR
    );
    EXPECT_FALSE(std::filesystem::exists(other));
    EXPECT_EQ(
        std::distance(
            std::filesystem::directory_iterator(this->dir),
            std::filesystem::directory_iterator()
        ),
        1
    );
}

/// @brief it should treat a file start of zeros as a file with no start.
TEST_F(JournalTest, ZeroFileStartIsEmptyLog) {
    write_file(this->path, std::string(HEADER_SIZE, '\0'));
    const auto reader = this->open_reader();
    EXPECT_FALSE(ASSERT_NIL_P(reader->next()).has_value());
    EXPECT_EQ(reader->cut(), HEADER_SIZE);
    EXPECT_EQ(reader->pos(), 0);
    auto writer = ASSERT_NIL_P(Writer::open({.path = this->path, .magic = SEGMENT}));
    EXPECT_EQ(writer->cut(), HEADER_SIZE);
    EXPECT_EQ(writer->pos(), HEADER_SIZE);
    ASSERT_NIL(writer->write({.type = 1, .payload = "a"}));
    ASSERT_NIL(writer->close());
    EXPECT_EQ(read_all(*this->open_reader()).size(), 1);
}

/// @brief it should cut a damaged last record that has only zeros after it.
TEST_F(JournalTest, RecoversBadChecksumAtEnd) {
    this->write({{.type = 1, .payload = "abc"}, {.type = 1, .payload = "def"}});
    const auto second = HEADER_SIZE + RECORD_PREFIX_SIZE + 3;
    auto data = read_file(this->path);
    data[second + RECORD_PREFIX_SIZE] = 'x';
    write_file(this->path, data + std::string(50, '\0'));
    auto writer = ASSERT_NIL_P(Writer::open({.path = this->path, .magic = SEGMENT}));
    EXPECT_EQ(writer->pos(), second);
    EXPECT_EQ(writer->cut(), data.size() + 50 - second);
}

/// @brief it should read a position at a record that a crash cut off as the end of the
/// file.
TEST_F(JournalTest, PositionAtCutOffRecordIsEnd) {
    this->write({{.type = 1, .payload = "a"}});
    const auto end = std::filesystem::file_size(this->path);
    append_file(
        this->path,
        encode(salt_of(this->path), 1, "bcd").substr(0, RECORD_PREFIX_SIZE + 1)
    );
    const auto reader = this->open_reader({1}, end);
    EXPECT_FALSE(ASSERT_NIL_P(reader->next()).has_value());
    EXPECT_EQ(reader->cut(), RECORD_PREFIX_SIZE + 1);
}

/// @brief it should return an error when the file is shorter than at open.
TEST_F(JournalTest, ShortReadIsError) {
    this->write({{.type = 1, .payload = std::string(std::size_t{100} * 1024, 'a')}});
    const auto reader = this->open_reader();
    std::filesystem::resize_file(this->path, HEADER_SIZE + 20);
    ASSERT_OCCURRED_AS_P(reader->next(), BASE_ERROR);
    EXPECT_EQ(reader->cut(), 0);
}

/// @brief it should read only up to the end of the config.
TEST_F(JournalTest, ReadsUpToEnd) {
    auto writer = ASSERT_NIL_P(Writer::open({.path = this->path, .magic = SEGMENT}));
    ASSERT_NIL(writer->write({.type = 1, .payload = "a"}));
    ASSERT_NIL(writer->sync());
    const auto synced = writer->synced_pos();
    EXPECT_EQ(synced, writer->pos());
    ASSERT_NIL(writer->write({.type = 1, .payload = "b"}));
    EXPECT_EQ(writer->synced_pos(), synced);
    auto reader = ASSERT_NIL_P(
        Reader::open(
            {.path = this->path, .magic = SEGMENT, .types = {1}, .end = synced}
        )
    );
    const auto records = read_all(*reader);
    ASSERT_EQ(records.size(), 1);
    EXPECT_EQ(records[0].payload, "a");
    EXPECT_EQ(reader->cut(), 0);
    ASSERT_OCCURRED_AS_P(
        Reader::open({.path = this->path, .magic = SEGMENT, .end = 1000}),
        CORRUPT
    );
}

/// @brief it should sync on one thread while another thread writes.
TEST_F(JournalTest, SyncsWhileWriting) {
    auto writer = ASSERT_NIL_P(
        Writer::open(
            {.path = this->path,
             .magic = SEGMENT,
             .sync_interval = x::telem::HOUR,
             .sync_bytes = UINT64_MAX}
        )
    );
    std::atomic<bool> done = false;
    std::thread syncer([&] {
        while (!done)
            EXPECT_NIL(writer->sync());
    });
    for (int i = 0; i < 1000; i++)
        ASSERT_NIL(writer->write({.type = 1, .payload = "a"}));
    done = true;
    syncer.join();
    ASSERT_NIL(writer->sync());
    EXPECT_EQ(writer->synced_pos(), writer->pos());
    EXPECT_EQ(read_all(*this->open_reader()).size(), 1000);
}

/// @brief it should read records larger than its read buffer.
TEST_F(JournalTest, ReadsLargeRecords) {
    const auto large = std::string(std::size_t{200} * 1024, 'l');
    this->write(
        {{.type = 1, .payload = "a"},
         {.type = 1, .payload = large},
         {.type = 1, .payload = "b"}}
    );
    const auto reader = this->open_reader();
    const auto records = read_all(*reader);
    ASSERT_EQ(records.size(), 3);
    EXPECT_EQ(records[1].payload, large);
    EXPECT_EQ(records[2].payload, "b");
}

/// @brief it should end the log at a record whose length passes the end of the file.
TEST_F(JournalTest, LengthPastEndEndsLog) {
    this->write({{.type = 1, .payload = "abc"}, {.type = 1, .payload = "def"}});
    auto data = read_file(this->path);
    data[HEADER_SIZE + 3] = 0x01;
    write_file(this->path, data);
    const auto reader = this->open_reader();
    EXPECT_EQ(read_all(*reader).size(), 0);
    EXPECT_EQ(reader->cut(), data.size() - HEADER_SIZE);
}

/// @brief it should return CORRUPT for a valid record with type 0.
TEST_F(JournalTest, TypeZeroIsCorrupt) {
    this->write({});
    append_file(this->path, encode(salt_of(this->path), 0, "a"));
    const auto reader = this->open_reader();
    ASSERT_OCCURRED_AS_P(reader->next(), CORRUPT);
    ASSERT_OCCURRED_AS_P(Writer::open({.path = this->path, .magic = SEGMENT}), CORRUPT);
}

/// @brief it should return CORRUPT for a valid record with only the SKIPPABLE bit.
TEST_F(JournalTest, SkippableTypeZeroIsCorrupt) {
    this->write({});
    append_file(this->path, encode(salt_of(this->path), SKIPPABLE, "a"));
    const auto reader = this->open_reader();
    ASSERT_OCCURRED_AS_P(reader->next(), CORRUPT);
    ASSERT_OCCURRED_AS_P(Writer::open({.path = this->path, .magic = SEGMENT}), CORRUPT);
}

/// @brief it should skip an unknown type that has the SKIPPABLE bit.
TEST_F(JournalTest, SkipsUnknownSkippableType) {
    this->write(
        {{.type = 2 | SKIPPABLE, .payload = "new"}, {.type = 1, .payload = "old"}}
    );
    const auto reader = this->open_reader();
    const auto records = read_all(*reader);
    ASSERT_EQ(records.size(), 1);
    EXPECT_EQ(records[0].payload, "old");
}

/// @brief it should return UNKNOWN_TYPE for an unknown type without the SKIPPABLE bit.
TEST_F(JournalTest, UnknownTypeIsError) {
    this->write({{.type = 2, .payload = "new"}, {.type = 1, .payload = "old"}});
    const auto reader = this->open_reader();
    ASSERT_OCCURRED_AS_P(reader->next(), UNKNOWN_TYPE);
    EXPECT_EQ(reader->pos(), HEADER_SIZE);
    ASSERT_OCCURRED_AS_P(reader->next(), UNKNOWN_TYPE);
}

/// @brief it should refuse a record with type 0 and keep writing.
TEST_F(JournalTest, WriterRejectsTypeZero) {
    auto writer = ASSERT_NIL_P(Writer::open({.path = this->path, .magic = SEGMENT}));
    ASSERT_OCCURRED_AS(writer->write({.type = SKIPPABLE}), BASE_ERROR);
    ASSERT_NIL(writer->write({.type = 1}));
}

/// @brief it should refuse a payload over max_payload and keep writing.
TEST_F(JournalTest, WriterRejectsTooLargePayload) {
    auto writer = ASSERT_NIL_P(
        Writer::open({.path = this->path, .magic = SEGMENT, .max_payload = 10})
    );
    ASSERT_OCCURRED_AS(
        writer->write({.type = 1, .payload = std::string(11, 'a')}),
        TOO_LARGE
    );
    ASSERT_NIL(writer->write({.type = 1, .payload = std::string(10, 'a')}));
}

/// @brief it should refuse a max_payload over MAX_PAYLOAD.
TEST_F(JournalTest, RefusesMaxPayloadOverLimit) {
    ASSERT_OCCURRED_AS_P(
        Writer::open(
            {.path = this->path, .magic = SEGMENT, .max_payload = MAX_PAYLOAD + 1}
        ),
        BASE_ERROR
    );
    EXPECT_FALSE(std::filesystem::exists(this->path));
}

/// @brief it should refuse a write after close.
TEST_F(JournalTest, WriteAfterCloseIsError) {
    auto writer = ASSERT_NIL_P(Writer::open({.path = this->path, .magic = SEGMENT}));
    ASSERT_NIL(writer->close());
    ASSERT_OCCURRED_AS(writer->write({.type = 1}), BASE_ERROR);
}

/// @brief it should refuse a second writer on a file until the first closes.
TEST_F(JournalTest, SecondWriterIsLocked) {
    auto writer = ASSERT_NIL_P(Writer::open({.path = this->path, .magic = SEGMENT}));
    ASSERT_OCCURRED_AS_P(
        Writer::open({.path = this->path, .magic = SEGMENT}),
        x::fs::LOCKED
    );
    ASSERT_NIL(writer->close());
    writer.reset();
    ASSERT_NIL_P(Writer::open({.path = this->path, .magic = SEGMENT}));
}

/// @brief it should return UNKNOWN_MAGIC for the magic of another kind of file.
TEST_F(JournalTest, BadMagicIsUnknownMagic) {
    this->write({});
    ASSERT_OCCURRED_AS_P(
        Reader::open({.path = this->path, .magic = OTHER}),
        UNKNOWN_MAGIC
    );
    ASSERT_OCCURRED_AS_P(
        Writer::open({.path = this->path, .magic = OTHER}),
        UNKNOWN_MAGIC
    );
}

/// @brief it should return UNKNOWN_VERSION for a newer format version.
TEST_F(JournalTest, NewerVersionIsUnknownVersion) {
    this->write({});
    set_header(this->path, 2, 0);
    ASSERT_OCCURRED_AS_P(
        Reader::open({.path = this->path, .magic = SEGMENT}),
        UNKNOWN_VERSION
    );
    ASSERT_OCCURRED_AS_P(
        Writer::open({.path = this->path, .magic = SEGMENT}),
        UNKNOWN_VERSION
    );
}

/// @brief it should return UNKNOWN_VERSION for a newer version with another start
/// layout, whose checksum this reader cannot check.
TEST_F(JournalTest, NewerStartLayoutIsUnknownVersion) {
    this->write({});
    auto data = read_file(this->path);
    data[8] = 2;
    write_file(this->path, data);
    ASSERT_OCCURRED_AS_P(
        Reader::open({.path = this->path, .magic = SEGMENT}),
        UNKNOWN_VERSION
    );
}

/// @brief it should return CORRUPT for a format version of 0.
TEST_F(JournalTest, VersionZeroIsCorrupt) {
    this->write({});
    set_header(this->path, 0, 0);
    ASSERT_OCCURRED_AS_P(Reader::open({.path = this->path, .magic = SEGMENT}), CORRUPT);
}

/// @brief it should refuse a magic of all zeros.
TEST_F(JournalTest, RefusesZeroMagic) {
    ASSERT_OCCURRED_AS_P(Writer::open({.path = this->path}), BASE_ERROR);
    EXPECT_FALSE(std::filesystem::exists(this->path));
    write_file(this->path, std::string(HEADER_SIZE, '\0'));
    ASSERT_OCCURRED_AS_P(Reader::open({.path = this->path}), BASE_ERROR);
}

/// @brief it should create a file whole and remove the temp files of a crash.
TEST_F(JournalTest, CreatesFileWhole) {
    write_file(this->dir / "0.seg.tmp.7", "SYTE");
    auto writer = ASSERT_NIL_P(Writer::open({.path = this->path, .magic = SEGMENT}));
    EXPECT_EQ(writer->synced_pos(), HEADER_SIZE);
    EXPECT_FALSE(std::filesystem::exists(this->dir / "0.seg.tmp.7"));
    EXPECT_EQ(std::filesystem::file_size(this->path), HEADER_SIZE);
}

/// @brief it should let other handles replace and remove a file while it reads.
TEST_F(JournalTest, ReaderDoesNotBlockRemove) {
    this->write({{.type = 1, .payload = "a"}});
    const auto reader = this->open_reader();
    std::filesystem::remove(this->path);
    EXPECT_FALSE(std::filesystem::exists(this->path));
    EXPECT_EQ(ASSERT_NIL_P(reader->next()).value().payload, "a");
}

/// @brief it should write a new file start over a file shorter than one.
TEST_F(JournalTest, WriterReplacesCutOffFileStart) {
    write_file(this->path, "SYTE");
    auto writer = ASSERT_NIL_P(Writer::open({.path = this->path, .magic = SEGMENT}));
    EXPECT_EQ(writer->pos(), HEADER_SIZE);
    EXPECT_EQ(writer->cut(), 4);
    ASSERT_NIL(writer->write({.type = 1, .payload = "a"}));
    ASSERT_NIL(writer->close());
    const auto reader = this->open_reader();
    EXPECT_EQ(read_all(*reader).size(), 1);
}

/// @brief it should cut a last record that fails its checksum, with zeros after it.
TEST_F(JournalTest, RecoversBadChecksumAtTail) {
    this->write({{.type = 1, .payload = "a"}});
    const auto size = std::filesystem::file_size(this->path);
    auto bad = encode(salt_of(this->path), 1, "bc");
    bad[4] = static_cast<char>(bad[4] ^ 0xFF);
    append_file(this->path, bad + std::string(100, '\0'));
    auto writer = ASSERT_NIL_P(Writer::open({.path = this->path, .magic = SEGMENT}));
    EXPECT_EQ(writer->cut(), bad.size() + 100);
    EXPECT_EQ(writer->pos(), size);
}

/// @brief it should return an error for a file that does not exist.
TEST_F(JournalTest, ReaderMissingFileIsError) {
    ASSERT_OCCURRED_AS_P(
        Reader::open({.path = this->dir / "missing", .magic = SEGMENT}),
        x::fs::FS_ERROR
    );
}

/// @brief it should return an error for a file in a directory that does not exist.
TEST_F(JournalTest, WriterMissingDirectoryIsError) {
    ASSERT_OCCURRED_AS_P(
        Writer::open({.path = this->dir / "missing" / "0.seg", .magic = SEGMENT}),
        x::fs::FS_ERROR
    );
}

/// @brief it should read a file start that is cut off as a log with no records.
TEST_F(JournalTest, CutOffFileStartIsEmptyLog) {
    write_file(this->path, "SYTE");
    const auto reader = this->open_reader();
    EXPECT_FALSE(ASSERT_NIL_P(reader->next()).has_value());
    EXPECT_EQ(reader->cut(), 4);
    EXPECT_EQ(reader->pos(), 0);
}

/// @brief it should read the last committed offset, and nothing before a commit.
TEST_F(JournalTest, CommitsAndReopensOffset) {
    const auto offset_path = this->dir / "0.offset";
    EXPECT_FALSE(ASSERT_NIL_P(read_offset(offset_path, OFFSET)).has_value());
    ASSERT_NIL(commit_offset(offset_path, OFFSET, {.segment = 1, .pos = 20}));
    ASSERT_NIL(commit_offset(offset_path, OFFSET, {.segment = 2, .pos = 30}));
    const auto offset = ASSERT_NIL_P(read_offset(offset_path, OFFSET));
    EXPECT_EQ(offset.value().segment, 2);
    EXPECT_EQ(offset.value().pos, 30);
}

/// @brief it should read the slot with the higher sequence number, in either slot.
TEST_F(JournalTest, NewerOffsetSlotWins) {
    const auto offset_path = this->dir / "0.offset";
    ASSERT_NIL(commit_offset(offset_path, OFFSET, {.segment = 1, .pos = 20}));
    const auto start = read_file(offset_path).substr(0, HEADER_SIZE);
    const auto salt = salt_of(offset_path);
    const auto older = offset_slot(salt, 4, 1, 10);
    const auto newer = offset_slot(salt, 5, 2, 20);
    write_file(offset_path, start + newer + older);
    EXPECT_EQ(ASSERT_NIL_P(read_offset(offset_path, OFFSET)).value().segment, 2);
    write_file(offset_path, start + older + newer);
    EXPECT_EQ(ASSERT_NIL_P(read_offset(offset_path, OFFSET)).value().segment, 2);
}

/// @brief it should read the older slot when a crash tore the newer one, and write
/// the next commit over the torn slot.
TEST_F(JournalTest, TornOffsetSlotFallsBackToOlderSlot) {
    const auto offset_path = this->dir / "0.offset";
    ASSERT_NIL(commit_offset(offset_path, OFFSET, {.segment = 1, .pos = 20}));
    ASSERT_NIL(commit_offset(offset_path, OFFSET, {.segment = 2, .pos = 30}));
    flip_byte(offset_path, HEADER_SIZE + OFFSET_SLOT_SIZE + 20);
    auto offset = ASSERT_NIL_P(read_offset(offset_path, OFFSET));
    EXPECT_EQ(offset.value().segment, 1);
    EXPECT_EQ(offset.value().pos, 20);
    ASSERT_NIL(commit_offset(offset_path, OFFSET, {.segment = 3, .pos = 40}));
    offset = ASSERT_NIL_P(read_offset(offset_path, OFFSET));
    EXPECT_EQ(offset.value().segment, 3);
    EXPECT_EQ(slot_seq(offset_path, 1), 2);
    EXPECT_EQ(slot_seq(offset_path, 0), 1);
}

/// @brief it should return CORRUPT to read or commit when no slot is valid.
TEST_F(JournalTest, OffsetWithNoValidSlotIsCorrupt) {
    const auto offset_path = this->dir / "0.offset";
    ASSERT_NIL(commit_offset(offset_path, OFFSET, {.segment = 1, .pos = 20}));
    ASSERT_NIL(commit_offset(offset_path, OFFSET, {.segment = 2, .pos = 30}));
    flip_byte(offset_path, HEADER_SIZE + 20);
    flip_byte(offset_path, HEADER_SIZE + OFFSET_SLOT_SIZE + 20);
    ASSERT_OCCURRED_AS_P(read_offset(offset_path, OFFSET), CORRUPT);
    ASSERT_OCCURRED_AS(
        commit_offset(offset_path, OFFSET, {.segment = 3, .pos = 40}),
        CORRUPT
    );
}

/// @brief it should write each commit to the other slot, in place.
TEST_F(JournalTest, CommitAlternatesOffsetSlots) {
    const auto offset_path = this->dir / "0.offset";
    const auto file = ASSERT_NIL_P(OffsetFile::open(offset_path, OFFSET));
    EXPECT_FALSE(file->offset().has_value());
    for (std::uint64_t seq = 1; seq <= 100; seq++) {
        ASSERT_NIL(file->commit({.segment = seq, .pos = seq}));
        EXPECT_EQ(file->offset().value().segment, seq);
        EXPECT_EQ(slot_seq(offset_path, (seq - 1) % 2), seq);
        const auto offset = ASSERT_NIL_P(read_offset(offset_path, OFFSET));
        EXPECT_EQ(offset.value().segment, seq);
        EXPECT_EQ(std::filesystem::file_size(offset_path), OFFSET_FILE_SIZE);
    }
}

/// @brief it should read an empty offset file as no offset, and commit over it.
TEST_F(JournalTest, EmptyOffsetFileHasNoOffset) {
    const auto offset_path = this->dir / "0.offset";
    write_file(offset_path, "");
    EXPECT_FALSE(ASSERT_NIL_P(read_offset(offset_path, OFFSET)).has_value());
    ASSERT_NIL(commit_offset(offset_path, OFFSET, {.segment = 1, .pos = 20}));
    EXPECT_EQ(std::filesystem::file_size(offset_path), OFFSET_FILE_SIZE);
    EXPECT_EQ(ASSERT_NIL_P(read_offset(offset_path, OFFSET)).value().segment, 1);
}

/// @brief it should commit into the larger slots of a later Driver.
TEST_F(JournalTest, CommitsIntoLongerOffsetSlots) {
    const auto offset_path = this->dir / "0.offset";
    ASSERT_NIL(commit_offset(offset_path, OFFSET, {.segment = 1, .pos = 20}));
    auto data = read_file(offset_path).substr(0, HEADER_SIZE);
    set_max_payload(data, 32);
    const auto salt = salt_of(offset_path);
    const auto slot = encode(salt, 1, le64(1) + le64(3) + le64(30) + le64(99));
    write_file(offset_path, data + slot + std::string(slot.size(), '\0'));
    ASSERT_NIL(commit_offset(offset_path, OFFSET, {.segment = 4, .pos = 40}));
    EXPECT_EQ(ASSERT_NIL_P(read_offset(offset_path, OFFSET)).value().segment, 4);
    ASSERT_NIL(commit_offset(offset_path, OFFSET, {.segment = 5, .pos = 50}));
    EXPECT_EQ(ASSERT_NIL_P(read_offset(offset_path, OFFSET)).value().segment, 5);
    EXPECT_EQ(std::filesystem::file_size(offset_path), HEADER_SIZE + 2 * slot.size());
}

/// @brief it should return an error to read or commit an offset at a directory.
TEST_F(JournalTest, OffsetAtDirectoryIsError) {
    const auto offset_path = this->dir / "0.offset";
    std::filesystem::create_directories(offset_path);
    ASSERT_OCCURRED_AS_P(read_offset(offset_path, OFFSET), x::fs::FS_ERROR);
    ASSERT_OCCURRED_AS(
        commit_offset(offset_path, OFFSET, {.segment = 1, .pos = 20}),
        x::fs::FS_ERROR
    );
}

/// @brief it should return CORRUPT for an offset file that is cut off in a slot.
TEST_F(JournalTest, CutOffOffsetFileIsCorrupt) {
    const auto offset_path = this->dir / "0.offset";
    ASSERT_NIL(commit_offset(offset_path, OFFSET, {.segment = 1, .pos = 20}));
    std::filesystem::resize_file(offset_path, OFFSET_FILE_SIZE - 1);
    ASSERT_OCCURRED_AS_P(read_offset(offset_path, OFFSET), CORRUPT);
    std::filesystem::resize_file(offset_path, HEADER_SIZE - 1);
    ASSERT_OCCURRED_AS_P(read_offset(offset_path, OFFSET), CORRUPT);
}

/// @brief it should return CORRUPT for an offset file whose slots cannot hold an
/// offset.
TEST_F(JournalTest, OffsetWithSmallMaxPayloadIsCorrupt) {
    const auto offset_path = this->dir / "0.offset";
    ASSERT_NIL(commit_offset(offset_path, OFFSET, {.segment = 1, .pos = 20}));
    auto data = read_file(offset_path);
    set_max_payload(data, 16);
    write_file(offset_path, data);
    ASSERT_OCCURRED_AS_P(read_offset(offset_path, OFFSET), CORRUPT);
}

/// @brief it should refuse to commit to a file that is not an offset file.
TEST_F(JournalTest, CommitOffsetToBadMagicIsUnknownMagic) {
    this->write({});
    ASSERT_OCCURRED_AS(
        commit_offset(this->path, OFFSET, {.segment = 1, .pos = 20}),
        UNKNOWN_MAGIC
    );
}

/// @brief it should return UNKNOWN_MAGIC for a file that is not an offset file.
TEST_F(JournalTest, OffsetWithBadMagicIsUnknownMagic) {
    this->write({});
    ASSERT_OCCURRED_AS_P(read_offset(this->path, OFFSET), UNKNOWN_MAGIC);
}

#ifdef _WIN32
/// @brief it should commit an offset while another process holds the file with no
/// delete sharing, as a virus scanner can.
TEST_F(JournalTest, CommitsOffsetWhileFileIsHeld) {
    const auto offset_path = this->dir / "0.offset";
    const auto file = ASSERT_NIL_P(OffsetFile::open(offset_path, OFFSET));
    ASSERT_NIL(file->commit({.segment = 1, .pos = 20}));
    ASSERT_NIL(file->commit({.segment = 2, .pos = 30}));
    const HANDLE h = CreateFileW(
        offset_path.c_str(),
        GENERIC_READ,
        FILE_SHARE_READ | FILE_SHARE_WRITE,
        nullptr,
        OPEN_EXISTING,
        FILE_ATTRIBUTE_NORMAL,
        nullptr
    );
    ASSERT_NE(h, INVALID_HANDLE_VALUE);
    auto err = x::errors::NIL;
    for (std::uint64_t seg = 3; seg <= 10 && !err; seg++)
        err = file->commit({.segment = seg, .pos = 40});
    CloseHandle(h);
    ASSERT_NIL(err);
    EXPECT_EQ(ASSERT_NIL_P(read_offset(offset_path, OFFSET)).value().segment, 10);
}
#endif

/// @brief it should keep committing on its open handle while another handle holds
/// the file open.
TEST_F(JournalTest, CommitsOffsetWhileAnotherHandleIsOpen) {
    const auto offset_path = this->dir / "0.offset";
    const auto file = ASSERT_NIL_P(OffsetFile::open(offset_path, OFFSET));
    ASSERT_NIL(file->commit({.segment = 1, .pos = 20}));
    const auto other = ASSERT_NIL_P(x::fs::File::open_read(offset_path));
    for (std::uint64_t seq = 2; seq <= 10; seq++) {
        ASSERT_NIL(file->commit({.segment = seq, .pos = 20}));
        std::string buf(8, '\0');
        const auto pos = HEADER_SIZE + ((seq - 1) % 2) * OFFSET_SLOT_SIZE +
                         RECORD_PREFIX_SIZE;
        ASSERT_EQ(ASSERT_NIL_P(other->read(pos, buf.data(), buf.size())), 8);
        EXPECT_EQ(buf, le64(seq));
    }
    EXPECT_EQ(ASSERT_NIL_P(read_offset(offset_path, OFFSET)).value().segment, 10);
}

/// @brief it should keep no offset when the first commit fails, and create the file on
/// a later commit.
TEST_F(JournalTest, CommitsAfterAFailedCreate) {
    const auto offset_path = this->dir / "0.offset";
    const auto file = ASSERT_NIL_P(OffsetFile::open(offset_path, OFFSET));
    std::filesystem::create_directories(offset_path);
    ASSERT_OCCURRED_AS(file->commit({.segment = 1, .pos = 20}), x::fs::FS_ERROR);
    EXPECT_FALSE(file->offset().has_value());
    std::filesystem::remove(offset_path);
    ASSERT_NIL(file->commit({.segment = 2, .pos = 30}));
    EXPECT_EQ(ASSERT_NIL_P(read_offset(offset_path, OFFSET)).value().segment, 2);
}

/// @brief it should commit into an empty file that a failed first commit left.
TEST_F(JournalTest, CommitsIntoFileOfFailedCommit) {
    const auto offset_path = this->dir / "0.offset";
    const auto file = ASSERT_NIL_P(OffsetFile::open(offset_path, OFFSET));
    write_file(offset_path, "");
    ASSERT_NIL(file->commit({.segment = 1, .pos = 20}));
    ASSERT_NIL(file->commit({.segment = 2, .pos = 30}));
    EXPECT_EQ(ASSERT_NIL_P(read_offset(offset_path, OFFSET)).value().segment, 2);
}

/// @brief it should remove a new offset file when on_create fails.
TEST_F(JournalTest, CommitRemovesFileWhenOnCreateFails) {
    const auto offset_path = this->dir / "0.offset";
    const auto file = ASSERT_NIL_P(
        OffsetFile::open(offset_path, OFFSET, [](const std::filesystem::path &) {
            return x::errors::Error(BASE_ERROR, "no");
        })
    );
    ASSERT_OCCURRED_AS(file->commit({.segment = 1, .pos = 20}), BASE_ERROR);
    EXPECT_FALSE(std::filesystem::exists(offset_path));
}

/// @brief it should call on_create with a new offset file only.
TEST_F(JournalTest, CommitOffsetCallsOnCreate) {
    std::vector<std::filesystem::path> created;
    const auto record = [&](const std::filesystem::path &p) {
        created.push_back(p);
        return x::errors::NIL;
    };
    const auto offset_path = this->dir / "0.offset";
    ASSERT_NIL(commit_offset(offset_path, OFFSET, {.segment = 1, .pos = 20}, record));
    ASSERT_NIL(commit_offset(offset_path, OFFSET, {.segment = 2, .pos = 30}, record));
    ASSERT_EQ(created.size(), 1);
    EXPECT_EQ(created[0], offset_path);
}

/// @brief it should sync when sync_interval passes or sync_bytes are written.
TEST_F(JournalTest, SyncsByTimeAndBytes) {
    this->write({});
    auto now = x::telem::Timestamp(0);
    int syncs = 0;
    auto writer = ASSERT_NIL_P(
        Writer::open({
            .path = this->path,
            .magic = SEGMENT,
            .sync_bytes = 100,
            .now = [&] { return now; },
            .on_sync =
                [&](const x::errors::Error &err) {
                    syncs++;
                    return err;
                },
        })
    );
    EXPECT_EQ(syncs, 1);
    ASSERT_NIL(writer->write({.type = 1, .payload = "a"}));
    EXPECT_EQ(syncs, 1);
    now = now + x::telem::SECOND;
    ASSERT_NIL(writer->write({.type = 1, .payload = "b"}));
    EXPECT_EQ(syncs, 2);
    ASSERT_NIL(writer->write({.type = 1, .payload = std::string(100, 'c')}));
    EXPECT_EQ(syncs, 3);
    ASSERT_NIL(writer->write({.type = 1, .payload = "d"}));
    ASSERT_NIL(writer->sync_if_due());
    EXPECT_EQ(syncs, 3);
    now = now + x::telem::SECOND;
    ASSERT_NIL(writer->sync_if_due());
    EXPECT_EQ(syncs, 4);
    ASSERT_NIL(writer->sync_if_due());
    EXPECT_EQ(syncs, 4);
    ASSERT_NIL(writer->write({.type = 1, .payload = "e"}));
    ASSERT_NIL(writer->close());
    EXPECT_EQ(syncs, 5);
}

/// @brief it should refuse all later writes and syncs after a sync error.
TEST_F(JournalTest, SyncErrorIsFatal) {
    this->write({});
    const auto injected = x::errors::Error(BASE_ERROR, "disk failed");
    int syncs = 0;
    auto writer = ASSERT_NIL_P(
        Writer::open({
            .path = this->path,
            .magic = SEGMENT,
            .sync_bytes = 1,
            .on_sync = [&](const x::errors::Error &err) {
                return syncs++ == 0 ? err : injected;
            },
        })
    );
    const auto synced = writer->synced_pos();
    ASSERT_OCCURRED_AS(writer->write({.type = 1, .payload = "a"}), BASE_ERROR);
    ASSERT_OCCURRED_AS(writer->write({.type = 1, .payload = "b"}), BASE_ERROR);
    ASSERT_OCCURRED_AS(writer->close(), BASE_ERROR);
    EXPECT_EQ(syncs, 2);
    EXPECT_EQ(writer->synced_pos(), synced);
}
}
