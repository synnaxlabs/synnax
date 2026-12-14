// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <filesystem>
#include <fstream>
#include <iterator>
#include <random>
#include <string>
#include <vector>

#ifdef _WIN32
#include <chrono>
#include <thread>

#include <windows.h>
#endif

#ifndef _WIN32
#include <csignal>

#include <sys/resource.h>
#include <sys/stat.h>
#include <unistd.h>
#endif

#include "gtest/gtest.h"

#include "x/cpp/fs/file.h"
#include "x/cpp/testutil/testutil.h"

namespace x::fs {
namespace {
using std::filesystem::perms;

const auto MODE = perms::owner_read | perms::owner_write | perms::group_read |
                  perms::others_read;

#ifndef _WIN32
perms mode_of(const std::filesystem::path &path) {
    return std::filesystem::status(path).permissions() & perms::all;
}
#endif

std::string read_file(const std::filesystem::path &path) {
    std::ifstream f(path, std::ios::binary);
    return {std::istreambuf_iterator<char>(f), std::istreambuf_iterator<char>()};
}
}

class FileTest : public ::testing::Test {
protected:
    std::filesystem::path dir;

    void SetUp() override {
        std::random_device rd;
        this->dir = std::filesystem::temp_directory_path() /
                    ("fs_file_test_" + std::to_string(rd()));
        std::filesystem::create_directories(this->dir);
    }

    void TearDown() override { std::filesystem::remove_all(this->dir); }
};

/// @brief it should keep a directory with files through the default directory sync
/// of a Disk, and remove a file through its default remove.
TEST_F(FileTest, DiskSyncsADirectoryAndRemovesAFile) {
    const auto path = this->dir / "file";
    std::ofstream(path) << "data";
    const x::fs::Disk disk;
    ASSERT_NIL(disk.sync_dir(this->dir));
    ASSERT_TRUE(std::filesystem::exists(path));
    ASSERT_NIL(disk.remove(path));
    ASSERT_FALSE(std::filesystem::exists(path));
    ASSERT_TRUE(std::filesystem::exists(this->dir));
}

/// @brief it should append data after the data already in the file.
TEST_F(FileTest, AppendsAndSyncs) {
    const auto path = this->dir / "a";
    {
        const auto file = ASSERT_NIL_P(File::open(path));
        ASSERT_NIL(file->write("ab"));
        ASSERT_NIL(file->sync());
    }
    {
        const auto file = ASSERT_NIL_P(File::open(path));
        ASSERT_NIL(file->write("cd"));
        ASSERT_NIL(file->sync());
    }
    EXPECT_EQ(read_file(path), "abcd");
}

/// @brief it should create a file that holds the data and leave no temp file.
TEST_F(FileTest, CreatesFile) {
    const auto path = this->dir / "a";
    ASSERT_NIL(create(path, "first", MODE));
    EXPECT_EQ(read_file(path), "first");
    EXPECT_EQ(
        std::distance(
            std::filesystem::directory_iterator(this->dir),
            std::filesystem::directory_iterator()
        ),
        1
    );
}

/// @brief it should replace the data of an existing file.
TEST_F(FileTest, CreateReplacesFile) {
    const auto path = this->dir / "a";
    ASSERT_NIL(create(path, "first", MODE));
    ASSERT_NIL(create(path, "second", MODE));
    EXPECT_EQ(read_file(path), "second");
}

/// @brief it should create a file from a path with no directory.
TEST_F(FileTest, CreatesFileInWorkingDirectory) {
    const auto cwd = std::filesystem::current_path();
    std::filesystem::current_path(this->dir);
    const auto err = create("a", "data", MODE);
    std::filesystem::current_path(cwd);
    ASSERT_NIL(err);
    EXPECT_EQ(read_file(this->dir / "a"), "data");
}

/// @brief it should cut the file and append after the new end.
TEST_F(FileTest, TruncatesAndAppendsAtNewEnd) {
    const auto path = this->dir / "a";
    const auto file = ASSERT_NIL_P(File::open(path));
    ASSERT_NIL(file->write("abcd"));
    ASSERT_NIL(file->truncate(2));
    ASSERT_NIL(file->write("x"));
    ASSERT_NIL(file->sync());
    EXPECT_EQ(read_file(path), "abx");
}

/// @brief it should rename a file over an existing file.
TEST_F(FileTest, ReplaceOverwritesTarget) {
    ASSERT_NIL(create(this->dir / "a", "a", MODE));
    ASSERT_NIL(create(this->dir / "b", "b", MODE));
    ASSERT_NIL(replace(this->dir / "a", this->dir / "b"));
    EXPECT_FALSE(std::filesystem::exists(this->dir / "a"));
    EXPECT_EQ(read_file(this->dir / "b"), "a");
}

/// @brief it should sync a directory.
TEST_F(FileTest, SyncsDirectory) {
    ASSERT_NIL(sync_dir(this->dir));
}

/// @brief it should refuse a second lock until the first holder closes the file.
TEST_F(FileTest, LockIsExclusive) {
    const auto path = this->dir / "LOCK";
    auto first = ASSERT_NIL_P(File::open(path));
    ASSERT_NIL(first->lock());
    const auto second = ASSERT_NIL_P(File::open(path));
    ASSERT_OCCURRED_AS(second->lock(), LOCKED);
    first.reset();
    ASSERT_NIL(second->lock());
}

/// @brief it should let another handle read a file while it is locked.
TEST_F(FileTest, LockDoesNotBlockReads) {
    const auto path = this->dir / "a";
    const auto file = ASSERT_NIL_P(File::open(path));
    ASSERT_NIL(file->write("data"));
    ASSERT_NIL(file->lock());
    EXPECT_EQ(read_file(path), "data");
}

/// @brief it should remove its temp file when it fails.
TEST_F(FileTest, CreateRemovesTempFileOnFailure) {
    const auto path = this->dir / "a";
    std::filesystem::create_directories(path / "child");
    ASSERT_OCCURRED_AS(create(path, "data", MODE), FS_ERROR);
    EXPECT_EQ(
        std::distance(
            std::filesystem::directory_iterator(this->dir),
            std::filesystem::directory_iterator()
        ),
        1
    );
}

#ifndef _WIN32
/// @brief it should give a new file the mode that the caller asks for.
TEST_F(FileTest, CreateSetsModeOfNewFile) {
    const auto path = this->dir / "a";
    ASSERT_NIL(create(path, "data", perms::owner_read | perms::owner_write));
    EXPECT_EQ(mode_of(path), perms::owner_read | perms::owner_write);
}

/// @brief it should keep the mode of the file that it replaces.
TEST_F(FileTest, CreateKeepsModeOfReplacedFile) {
    const auto path = this->dir / "a";
    ASSERT_NIL(create(path, "first", perms::owner_read | perms::owner_write));
    const auto mode = perms::owner_read | perms::owner_write | perms::group_read;
    std::filesystem::permissions(path, mode);
    ASSERT_NIL(create(path, "second", perms::owner_read | perms::owner_write));
    EXPECT_EQ(mode_of(path), mode);
    EXPECT_EQ(read_file(path), "second");
}

/// @brief it should keep the group of the file that it replaces.
TEST_F(FileTest, CreateKeepsGroupOfReplacedFile) {
    const auto path = this->dir / "a";
    ASSERT_NIL(create(path, "first", MODE));
    struct stat st{};
    ASSERT_EQ(stat(path.c_str(), &st), 0);
    gid_t groups[64];
    const int n = getgroups(64, groups);
    gid_t other = st.st_gid;
    for (int i = 0; i < n; i++)
        if (groups[i] != st.st_gid) other = groups[i];
    if (other == st.st_gid) GTEST_SKIP() << "the process is in only one group";
    ASSERT_EQ(chown(path.c_str(), static_cast<uid_t>(-1), other), 0);
    ASSERT_NIL(create(path, "second", MODE));
    ASSERT_EQ(stat(path.c_str(), &st), 0);
    EXPECT_EQ(st.st_gid, other);
}

/// @brief it should replace a link at the path without writing through it.
TEST_F(FileTest, CreateReplacesLinkWithoutFollowingIt) {
    const auto target = this->dir / "target";
    ASSERT_NIL(create(target, "target", MODE));
    const auto path = this->dir / "a";
    std::filesystem::create_symlink(target, path);
    ASSERT_NIL(create(path, "data", MODE));
    EXPECT_FALSE(std::filesystem::is_symlink(path));
    EXPECT_EQ(read_file(path), "data");
    EXPECT_EQ(read_file(target), "target");
}

/// @brief it should keep the old file and remove its temp file when a write fails
/// part of the way through.
TEST_F(FileTest, CreateKeepsOldFileWhenWriteFails) {
    const auto path = this->dir / "a";
    ASSERT_NIL(create(path, "first", MODE));
    rlimit previous{};
    ASSERT_EQ(getrlimit(RLIMIT_FSIZE, &previous), 0);
    const auto handler = std::signal(SIGXFSZ, SIG_IGN);
    rlimit limit = previous;
    limit.rlim_cur = 4;
    ASSERT_EQ(setrlimit(RLIMIT_FSIZE, &limit), 0);
    const auto err = create(path, "second", MODE);
    setrlimit(RLIMIT_FSIZE, &previous);
    std::signal(SIGXFSZ, handler);
    ASSERT_OCCURRED_AS(err, FS_ERROR);
    EXPECT_EQ(read_file(path), "first");
    EXPECT_EQ(
        std::distance(
            std::filesystem::directory_iterator(this->dir),
            std::filesystem::directory_iterator()
        ),
        1
    );
}

/// @brief it should fail a write in place past the file size limit of the process.
TEST_F(FileTest, WriteAtFailsPastFileSizeLimit) {
    const auto path = this->dir / "a";
    ASSERT_NIL(create(path, "abcd", MODE));
    const auto file = ASSERT_NIL_P(File::open_rw(path));
    rlimit previous{};
    ASSERT_EQ(getrlimit(RLIMIT_FSIZE, &previous), 0);
    const auto handler = std::signal(SIGXFSZ, SIG_IGN);
    rlimit limit = previous;
    limit.rlim_cur = 4;
    ASSERT_EQ(setrlimit(RLIMIT_FSIZE, &limit), 0);
    const auto err = file->write_at(4, "e");
    setrlimit(RLIMIT_FSIZE, &previous);
    std::signal(SIGXFSZ, handler);
    ASSERT_OCCURRED_AS(err, FS_ERROR);
    EXPECT_EQ(read_file(path), "abcd");
}

/// @brief it should keep the old file when it cannot create the temp file.
TEST_F(FileTest, CreateKeepsOldFileInReadOnlyDirectory) {
    if (geteuid() == 0) GTEST_SKIP() << "root writes in any directory";
    const auto path = this->dir / "a";
    ASSERT_NIL(create(path, "first", MODE));
    std::filesystem::permissions(this->dir, perms::owner_read | perms::owner_exec);
    const auto err = create(path, "second", MODE);
    std::filesystem::permissions(this->dir, perms::owner_all);
    ASSERT_OCCURRED_AS(err, FS_ERROR);
    EXPECT_EQ(read_file(path), "first");
}
#endif

/// @brief it should read bytes at a position, and fewer at the end of the file.
TEST_F(FileTest, ReadsAtPosition) {
    const auto path = this->dir / "a";
    ASSERT_NIL(create(path, "abcdef", MODE));
    const auto file = ASSERT_NIL_P(File::open_read(path));
    std::string buf(4, '\0');
    EXPECT_EQ(ASSERT_NIL_P(file->read(2, buf.data(), buf.size())), 4);
    EXPECT_EQ(buf, "cdef");
    EXPECT_EQ(ASSERT_NIL_P(file->read(4, buf.data(), buf.size())), 2);
    EXPECT_EQ(ASSERT_NIL_P(file->size()), 6);
}

/// @brief it should write over bytes at a position and read them back.
TEST_F(FileTest, WritesAtPosition) {
    const auto path = this->dir / "a";
    ASSERT_NIL(create(path, "abcdef", MODE));
    const auto file = ASSERT_NIL_P(File::open_rw(path));
    ASSERT_NIL(file->write_at(2, "XY"));
    ASSERT_NIL(file->write_at(5, "Zq"));
    ASSERT_NIL(file->sync());
    std::string buf(7, '\0');
    EXPECT_EQ(ASSERT_NIL_P(file->read(0, buf.data(), buf.size())), 7);
    EXPECT_EQ(buf, "abXYeZq");
}

/// @brief it should create a file for writes in place only when no file is at the
/// path.
TEST_F(FileTest, CreatesFileForWritesInPlace) {
    const auto path = this->dir / "a";
    const auto file = ASSERT_NIL_P(File::create_rw(path));
    ASSERT_NIL(file->write_at(0, "ab"));
    ASSERT_NIL(file->sync());
    EXPECT_EQ(read_file(path), "ab");
    ASSERT_OCCURRED_AS_P(File::create_rw(path), EXISTS);
    EXPECT_EQ(read_file(path), "ab");
}

/// @brief it should fail to open a file for writes in place when no file is at the
/// path.
TEST_F(FileTest, OpenRwFailsWithoutFile) {
    ASSERT_OCCURRED_AS_P(File::open_rw(this->dir / "a"), FS_ERROR);
    EXPECT_FALSE(std::filesystem::exists(this->dir / "a"));
}

/// @brief it should let other handles replace and remove a file open for reading.
TEST_F(FileTest, ReadDoesNotBlockReplaceOrRemove) {
    const auto path = this->dir / "a";
    ASSERT_NIL(create(path, "old", MODE));
    const auto file = ASSERT_NIL_P(File::open_read(path));
    ASSERT_NIL(create(path, "new", MODE));
    const auto second = ASSERT_NIL_P(File::open_read(path));
    std::filesystem::remove(path);
    EXPECT_FALSE(std::filesystem::exists(path));
}

/// @brief it should create a file only when no file is at the path.
TEST_F(FileTest, CreatesOnlyNewFile) {
    const auto path = this->dir / "a";
    ASSERT_NIL(create_new(path, "first", MODE));
    ASSERT_OCCURRED_AS(create_new(path, "second", MODE), EXISTS);
    EXPECT_EQ(read_file(path), "first");
    EXPECT_EQ(
        std::distance(
            std::filesystem::directory_iterator(this->dir),
            std::filesystem::directory_iterator()
        ),
        1
    );
}

/// @brief it should report a file that a replace took the name of.
TEST_F(FileTest, ReportsReplacedFile) {
    const auto path = this->dir / "a";
    ASSERT_NIL(create(path, "old", MODE));
    const auto file = ASSERT_NIL_P(File::open_read(path));
    EXPECT_FALSE(ASSERT_NIL_P(file->removed()));
    ASSERT_NIL(create(path, "new", MODE));
    EXPECT_TRUE(ASSERT_NIL_P(file->removed()));
}

/// @brief it should remove only the temp files of the path.
TEST_F(FileTest, RemovesTempFiles) {
    const auto path = this->dir / "a";
    ASSERT_NIL(create(path, "data", MODE));
    std::ofstream(this->dir / "a.tmp.1") << "x";
    std::ofstream(this->dir / "b.tmp.1") << "x";
    ASSERT_NIL(remove_temps(path));
    EXPECT_FALSE(std::filesystem::exists(this->dir / "a.tmp.1"));
    EXPECT_TRUE(std::filesystem::exists(this->dir / "b.tmp.1"));
    EXPECT_TRUE(std::filesystem::exists(path));
}

/// @brief it should remove a file.
TEST_F(FileTest, RemovesFile) {
    const auto path = this->dir / "file";
    std::ofstream(path) << "x";
    ASSERT_NIL(x::fs::remove(path));
    EXPECT_FALSE(std::filesystem::exists(path));
}

/// @brief it should fail to remove a directory that holds a file.
TEST_F(FileTest, RemoveFailsForANonEmptyDirectory) {
    const auto sub = this->dir / "sub";
    std::filesystem::create_directories(sub);
    std::ofstream(sub / "file") << "x";
    ASSERT_OCCURRED_AS(x::fs::remove(sub), FS_ERROR);
    EXPECT_TRUE(std::filesystem::exists(sub / "file"));
}

/// @brief it should fail to lock a directory that does not exist.
TEST_F(FileTest, DirectoryLockFailsWithoutTheDirectory) {
    ASSERT_OCCURRED_AS_P(Lock::open(this->dir / "missing"), FS_ERROR);
}

/// @brief it should refuse a second lock on a directory until the first releases.
TEST_F(FileTest, DirectoryLockIsExclusive) {
    auto lock = ASSERT_NIL_P(Lock::open(this->dir));
    ASSERT_OCCURRED_AS_P(Lock::open(this->dir), LOCKED);
    lock.reset();
    ASSERT_NIL_P(Lock::open(this->dir));
}

/// @brief it should call on_create with a new lock file.
TEST_F(FileTest, DirectoryLockCallsOnCreateForANewFile) {
    std::vector<std::filesystem::path> created;
    const auto lock = ASSERT_NIL_P(Lock::open(this->dir, [&](const auto &p) {
        created.push_back(p);
        return x::errors::NIL;
    }));
    ASSERT_EQ(created.size(), 1);
    EXPECT_EQ(created[0], this->dir / "LOCK");
}

/// @brief it should not call on_create with a lock file that already exists.
TEST_F(FileTest, DirectoryLockSkipsOnCreateForAnExistingFile) {
    ASSERT_NIL_P(Lock::open(this->dir));
    bool called = false;
    const auto lock = ASSERT_NIL_P(Lock::open(this->dir, [&](const auto &) {
        called = true;
        return x::errors::NIL;
    }));
    EXPECT_FALSE(called);
}

/// @brief it should fail and remove a new lock file when on_create fails.
TEST_F(FileTest, DirectoryLockRemovesFileWhenOnCreateFails) {
    const auto failed = x::errors::Error(FS_ERROR, "chown failed");
    ASSERT_OCCURRED_AS_P(
        Lock::open(this->dir, [&](const auto &) { return failed; }),
        FS_ERROR
    );
    EXPECT_FALSE(std::filesystem::exists(this->dir / "LOCK"));
}

#ifdef _WIN32
/// @brief opens path the way a virus scanner can: with no delete sharing.
HANDLE hold(const std::filesystem::path &path) {
    return CreateFileW(
        path.c_str(),
        GENERIC_READ,
        FILE_SHARE_READ,
        nullptr,
        OPEN_EXISTING,
        FILE_ATTRIBUTE_NORMAL,
        nullptr
    );
}

/// @brief it should wait for another process to close a target that it holds with no
/// delete sharing.
TEST_F(FileTest, ReplaceWaitsForHeldTarget) {
    ASSERT_NIL(create(this->dir / "a", "a", MODE));
    ASSERT_NIL(create(this->dir / "b", "b", MODE));
    const auto h = hold(this->dir / "b");
    ASSERT_NE(h, INVALID_HANDLE_VALUE);
    std::thread release([h] {
        std::this_thread::sleep_for(std::chrono::milliseconds(100));
        CloseHandle(h);
    });
    const auto err = replace(this->dir / "a", this->dir / "b");
    release.join();
    ASSERT_NIL(err);
    EXPECT_EQ(read_file(this->dir / "b"), "a");
}

/// @brief it should wait for another process to close a source that it holds with no
/// delete sharing.
TEST_F(FileTest, ReplaceWaitsForHeldSource) {
    ASSERT_NIL(create(this->dir / "a", "a", MODE));
    const auto h = hold(this->dir / "a");
    ASSERT_NE(h, INVALID_HANDLE_VALUE);
    std::thread release([h] {
        std::this_thread::sleep_for(std::chrono::milliseconds(100));
        CloseHandle(h);
    });
    const auto err = replace(this->dir / "a", this->dir / "b");
    release.join();
    ASSERT_NIL(err);
    EXPECT_EQ(read_file(this->dir / "b"), "a");
}

/// @brief it should wait for another process to close a source that rename_new moves.
TEST_F(FileTest, RenameNewWaitsForHeldSource) {
    ASSERT_NIL(create(this->dir / "a", "a", MODE));
    const auto h = hold(this->dir / "a");
    ASSERT_NE(h, INVALID_HANDLE_VALUE);
    std::thread release([h] {
        std::this_thread::sleep_for(std::chrono::milliseconds(100));
        CloseHandle(h);
    });
    const auto err = rename_new(this->dir / "a", this->dir / "b");
    release.join();
    ASSERT_NIL(err);
    EXPECT_EQ(read_file(this->dir / "b"), "a");
}

/// @brief it should fail at once, with no wait, when the target is read-only.
TEST_F(FileTest, ReplaceFailsAtOnceForReadOnlyTarget) {
    ASSERT_NIL(create(this->dir / "a", "a", MODE));
    ASSERT_NIL(create(this->dir / "b", "b", MODE));
    std::filesystem::permissions(
        this->dir / "b",
        perms::owner_write | perms::group_write | perms::others_write,
        std::filesystem::perm_options::remove
    );
    const auto start = std::chrono::steady_clock::now();
    const auto err = replace(this->dir / "a", this->dir / "b");
    const auto elapsed = std::chrono::steady_clock::now() - start;
    std::filesystem::permissions(
        this->dir / "b",
        perms::owner_write,
        std::filesystem::perm_options::add
    );
    ASSERT_OCCURRED_AS(err, FS_ERROR);
    EXPECT_LT(elapsed, std::chrono::milliseconds(500));
    EXPECT_EQ(read_file(this->dir / "b"), "b");
}

/// @brief it should fail when another process holds the target past the timeout.
TEST_F(FileTest, ReplaceFailsWhenTargetStaysHeld) {
    ASSERT_NIL(create(this->dir / "a", "a", MODE));
    ASSERT_NIL(create(this->dir / "b", "b", MODE));
    const auto h = hold(this->dir / "b");
    ASSERT_NE(h, INVALID_HANDLE_VALUE);
    const auto err = replace(this->dir / "a", this->dir / "b");
    CloseHandle(h);
    ASSERT_OCCURRED_AS(err, FS_ERROR);
    EXPECT_EQ(read_file(this->dir / "b"), "b");
}
#endif
}
