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
#include <string>

#include "gtest/gtest.h"
#include <sys/stat.h>
#include <unistd.h>

#include "x/cpp/testutil/testutil.h"

#include "driver/daemon/common.h"

namespace fs = std::filesystem;

namespace driver::daemon {
namespace {
std::string read(const fs::path &path) {
    std::ifstream f(path, std::ios::binary);
    return {std::istreambuf_iterator<char>(f), std::istreambuf_iterator<char>()};
}

void write(const fs::path &path, const std::string &data) {
    std::ofstream f(path, std::ios::binary);
    f << data;
}

class InstallBinaryTest : public ::testing::Test {
protected:
    fs::path dir;

    void SetUp() override {
        this->dir = fs::temp_directory_path() /
                    ("install_binary_test_" + std::to_string(getpid()));
        fs::remove_all(this->dir);
        fs::create_directories(this->dir);
    }

    void TearDown() override { fs::remove_all(this->dir); }
};
}

/// @brief it should copy the binary into a new directory and make it executable.
TEST_F(InstallBinaryTest, CopiesBinary) {
    write(this->dir / "src", "binary");
    const auto dst = this->dir / "bin" / "dst";
    ASSERT_NIL(install_binary(this->dir / "src", dst, getuid(), getgid()));
    EXPECT_EQ(read(dst), "binary");
    EXPECT_EQ(fs::status(dst).permissions(), static_cast<fs::perms>(0755));
}

/// @brief it should install a binary over itself.
TEST_F(InstallBinaryTest, InstallsOverItself) {
    const auto dst = this->dir / "dst";
    write(dst, "binary");
    ASSERT_NIL(install_binary(dst, dst, getuid(), getgid()));
    EXPECT_EQ(read(dst), "binary");
}

/// @brief it should say why it cannot open the binary, and keep the installed one.
TEST_F(InstallBinaryTest, KeepsInstalledBinaryWhenSourceIsMissing) {
    write(this->dir / "dst", "binary");
    const auto
        err = install_binary(this->dir / "src", this->dir / "dst", getuid(), getgid());
    ASSERT_OCCURRED_AS(err, INSTALL_ERROR);
    EXPECT_EQ(err.data(), "failed to open binary: No such file or directory");
    EXPECT_EQ(read(this->dir / "dst"), "binary");
}

/// @brief it should not write through a link at the path of its temporary copy.
TEST_F(InstallBinaryTest, DoesNotFollowLink) {
    write(this->dir / "src", "binary");
    write(this->dir / "target", "target");
    fs::create_symlink(
        this->dir / "target",
        this->dir / ("dst." + std::to_string(getpid()) + ".tmp")
    );
    ASSERT_NIL(
        install_binary(this->dir / "src", this->dir / "dst", getuid(), getgid())
    );
    EXPECT_EQ(read(this->dir / "target"), "target");
    EXPECT_EQ(read(this->dir / "dst"), "binary");
}

/// @brief it should keep the old binary when the check refuses the copy.
TEST_F(InstallBinaryTest, ChecksCopy) {
    write(this->dir / "src", "new");
    const auto dst = this->dir / "bin" / "dst";
    fs::create_directories(dst.parent_path());
    write(dst, "old");
    const auto check = [&](const fs::path &copy) {
        EXPECT_EQ(copy.parent_path(), dst.parent_path());
        EXPECT_EQ(read(copy), "new");
        return x::errors::Error(INSTALL_ERROR, "refused");
    };
    EXPECT_EQ(
        install_binary(this->dir / "src", dst, getuid(), getgid(), check).data(),
        "refused"
    );
    EXPECT_EQ(read(dst), "old");
    EXPECT_EQ(
        std::distance(
            fs::directory_iterator(dst.parent_path()),
            fs::directory_iterator()
        ),
        1
    );
}

/// @brief it should refuse a source that is not a file, without a wait.
TEST_F(InstallBinaryTest, RefusesPipe) {
    const auto src = this->dir / "src";
    ASSERT_EQ(mkfifo(src.c_str(), 0600), 0);
    ASSERT_OCCURRED_AS(
        install_binary(src, this->dir / "dst", getuid(), getgid()),
        INSTALL_ERROR
    );
    EXPECT_FALSE(fs::exists(this->dir / "dst"));
}
}
