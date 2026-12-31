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
#include <random>
#include <string>

#ifndef _WIN32
#include <unistd.h>
#endif

#include "x/cpp/fs/fs.h"
#include "x/cpp/kv/kv.h"
#include "x/cpp/testutil/testutil.h"

namespace x::kv {
class JSONTest : public ::testing::Test {
protected:
    std::string temp_path;

    void SetUp() override {
        const auto temp_dir = std::filesystem::temp_directory_path();
        temp_path = (temp_dir /
                     ("json_test_" + std::to_string(std::random_device()())) /
                     "test.json")
                        .string();
    }

    /// @returns the config of a file at temp_path that only its owner can read and
    /// write.
    [[nodiscard]] JSONFileConfig file_config() const {
        JSONFileConfig config;
        config.path = this->temp_path;
        config.dir_mode = std::filesystem::perms::owner_all;
        config.file_mode = std::filesystem::perms::owner_read |
                           std::filesystem::perms::owner_write;
        return config;
    }

    void TearDown() override {
        try {
            std::filesystem::remove_all(std::filesystem::path(temp_path).parent_path());
        } catch (const std::filesystem::filesystem_error &e) {
            std::cerr << "Cleanup failed: " << e.what() << std::endl;
        }
    }
};

/// @brief it should create a new JSON file when it does not exist.
TEST_F(JSONTest, CreateNewFile) {
    auto config = this->file_config();

    auto kv = ASSERT_NIL_P(JSONFile::open_file(config));
    ASSERT_TRUE(std::filesystem::exists(temp_path));
}

/// @brief it should open a file named without a directory.
TEST_F(JSONTest, OpenBareFilename) {
    const auto dir = std::filesystem::path(temp_path).parent_path();
    std::filesystem::create_directories(dir);
    struct CwdGuard {
        std::filesystem::path previous = std::filesystem::current_path();
        ~CwdGuard() { std::filesystem::current_path(previous); }
    } guard;
    std::filesystem::current_path(dir);
    JSONFileConfig config;
    config.path = "bare.json";
    auto kv = ASSERT_NIL_P(JSONFile::open_file(config));
    ASSERT_TRUE(std::filesystem::exists(dir / "bare.json"));
}

/// @brief it should correctly set, get, and delete key-value pairs.
TEST_F(JSONTest, SetGetDelete) {
    auto config = this->file_config();

    auto kv = ASSERT_NIL_P(JSONFile::open_file(config));

    ASSERT_NIL(kv->set("key1", "value1"));

    // Test get
    std::string value;
    ASSERT_NIL(kv->get("key1", value));
    ASSERT_OCCURRED_AS(kv->get("nonexistent", value), errors::NOT_FOUND);

    // Test delete
    ASSERT_NIL(kv->del("key1"));

    // Verify key was deleted
    ASSERT_OCCURRED_AS(kv->get("key1", value), errors::NOT_FOUND);

    // Test delete non-existent key (should not error)
    ASSERT_NIL(kv->del("nonexistent"));
}

/// @brief it should persist data across multiple file instances.
TEST_F(JSONTest, Persistence) {
    auto config = this->file_config();
    {
        const auto kv = ASSERT_NIL_P(JSONFile::open_file(config));
        ASSERT_NIL(kv->set("persistent", "data"));
    }
    {
        const auto kv = ASSERT_NIL_P(JSONFile::open_file(config));
        std::string value;
        ASSERT_NIL(kv->get("persistent", value));
        ASSERT_EQ(value, "data");
    }
}

/// @brief it should keep the mode of an existing file when it opens and writes it.
TEST_F(JSONTest, ExistingFileMode) {
#ifdef _WIN32
    GTEST_SKIP() << "Windows files have no POSIX mode";
#endif
    auto config = this->file_config();
    const auto mode = std::filesystem::perms::owner_read |
                      std::filesystem::perms::owner_write |
                      std::filesystem::perms::others_read;
    config.file_mode = mode;
    ASSERT_NIL_P(JSONFile::open_file(config));
    config.file_mode = std::filesystem::perms::owner_read |
                       std::filesystem::perms::owner_write;
    const auto kv = ASSERT_NIL_P(JSONFile::open_file(config));
    ASSERT_NIL(kv->set("key", "value"));
    ASSERT_EQ(
        std::filesystem::status(temp_path).permissions() & std::filesystem::perms::all,
        mode
    );
}

/// @brief it should replace a link at the path without writing through it.
TEST_F(JSONTest, WriteReplacesLink) {
#ifdef _WIN32
    GTEST_SKIP() << "Windows needs privileges to make a link";
#endif
    auto config = this->file_config();
    const auto kv = ASSERT_NIL_P(JSONFile::open_file(config));
    const auto target = std::filesystem::path(temp_path).parent_path() / "target.json";
    std::ofstream(target) << "target";
    std::filesystem::remove(temp_path);
    std::filesystem::create_symlink(target, temp_path);
    ASSERT_NIL(kv->set("key", "value"));
    ASSERT_FALSE(std::filesystem::is_symlink(temp_path));
    std::ifstream file(target);
    std::string content;
    file >> content;
    ASSERT_EQ(content, "target");
}

/// @brief it should keep the old file when it cannot write in the directory.
TEST_F(JSONTest, WriteInReadOnlyDirectoryKeepsFile) {
#ifdef _WIN32
    GTEST_SKIP() << "Windows directories have no POSIX mode";
#else
    if (geteuid() == 0) GTEST_SKIP() << "root writes in any directory";
#endif
    auto config = this->file_config();
    const auto kv = ASSERT_NIL_P(JSONFile::open_file(config));
    ASSERT_NIL(kv->set("key", "first"));
    const auto dir = std::filesystem::path(temp_path).parent_path();
    std::filesystem::permissions(
        dir,
        std::filesystem::perms::owner_read | std::filesystem::perms::owner_exec
    );
    const auto err = kv->set("key", "second");
    std::filesystem::permissions(dir, std::filesystem::perms::owner_all);
    ASSERT_OCCURRED_AS(err, x::fs::FS_ERROR);
    const auto reopened = ASSERT_NIL_P(JSONFile::open_file(config));
    std::string value;
    ASSERT_NIL(reopened->get("key", value));
    ASSERT_EQ(value, "first");
}

/// @brief it should refuse to open a link at the path.
TEST_F(JSONTest, OpenRefusesLink) {
#ifdef _WIN32
    GTEST_SKIP() << "Windows reads through the path";
#endif
    const auto dir = std::filesystem::path(temp_path).parent_path();
    std::filesystem::create_directories(dir);
    std::ofstream(dir / "target.json") << "{}";
    std::filesystem::create_symlink(dir / "target.json", temp_path);
    auto config = this->file_config();
    auto [kv, err] = JSONFile::open_file(config);
    ASSERT_NE(err.message().find("failed to open file"), std::string::npos);
}

/// @brief it should give the position of a syntax error, and not the text of the file.
TEST_F(JSONTest, OpenHidesTextOfInvalidFile) {
    const auto dir = std::filesystem::path(temp_path).parent_path();
    std::filesystem::create_directories(dir);
    std::ofstream(temp_path) << "{\n\"password\": \"hunter2";
    auto [kv, err] = JSONFile::open_file(this->file_config());
    ASSERT_TRUE(err.message().contains("failed to parse JSON")) << err;
    ASSERT_TRUE(err.message().contains("line 2, column 21")) << err;
    ASSERT_FALSE(err.message().contains("hunter2")) << err;
}

/// @brief it should refuse to open a file that holds JSON other than an object.
TEST_F(JSONTest, OpenRefusesNonObject) {
    const auto dir = std::filesystem::path(temp_path).parent_path();
    std::filesystem::create_directories(dir);
    std::ofstream(temp_path) << "[]";
    auto [kv, err] = JSONFile::open_file(this->file_config());
    ASSERT_NE(err.message().find("not a JSON object"), std::string::npos);
}
}
