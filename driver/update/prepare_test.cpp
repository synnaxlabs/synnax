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
#include <memory>
#include <string>
#include <thread>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/defer/defer.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/http/testutil/server.h"
#include "driver/update/prepare.h"

namespace driver::update {
namespace {
const Release RELEASE{.version = "0.63.0", .platform = "linux"};

std::string read(const std::filesystem::path &path) {
    std::ifstream file(path, std::ios::binary);
    EXPECT_TRUE(file.good()) << path;
    return {std::istreambuf_iterator<char>(file), {}};
}

/// @brief a Core that serves the content "driver" as a release, with statements that
/// the Core's own release.Sign made with throwaway keys.
class PrepareTest : public testing::Test {
protected:
    std::filesystem::path dir;
    Keys keys;
    std::vector<http::testutil::Route> routes;
    std::unique_ptr<http::testutil::Server> server;
    Source source;
    x::breaker::Breaker breaker{x::breaker::Config{.name = "prepare_test"}};

    void SetUp() override {
        this->dir = std::filesystem::path(testing::TempDir()) /
                    testing::UnitTest::GetInstance()->current_test_info()->name();
        std::filesystem::remove_all(this->dir);
        this->breaker.start();
        const std::filesystem::path testdata = "driver/update/testdata";
        const auto read_key = [&testdata](const std::string &name) {
            auto key = read(testdata / name);
            if (key.ends_with('\n')) key.pop_back();
            return key;
        };
        this->keys.ed25519["1"] = read_key("ed25519.pub");
        this->keys.mldsa["1"] = read_key("mldsa.pub");
        for (const std::string extension: {"", ".ed25519", ".mldsa"}) {
            const auto name = RELEASE.name() + extension;
            this->routes.push_back(
                {.path = "/driver/update/" + name,
                 .response_body = extension.empty() ? "driver" : read(testdata / name),
                 .content_type = "application/octet-stream"}
            );
        }
    }

    void TearDown() override {
        this->breaker.stop();
        if (this->server != nullptr) this->server->stop();
    }

    void serve(http::testutil::ServerConfig config = {}) {
        config.routes = this->routes;
        this->server = std::make_unique<http::testutil::Server>(config);
        ASSERT_NIL(this->server->start());
        this->source.url = this->server->base_url();
    }

    x::errors::Error run() {
        return prepare(this->source, RELEASE, this->dir, this->breaker, this->keys)
            .second;
    }

    /// @brief checks that a prepare that failed left nothing.
    void expect_empty() const { EXPECT_TRUE(std::filesystem::is_empty(this->dir)); }
};
}

/// @brief it should name the file of each platform as its release does.
TEST(ReleaseTest, NamesFile) {
    ASSERT_EQ(
        (Release{.version = "0.63.0", .platform = "nilinuxrt"}.name()),
        "synnax-driver-v0.63.0-nilinuxrt"
    );
    ASSERT_EQ(
        (Release{.version = "0.63.0", .platform = "windows"}.name()),
        "synnax-driver-v0.63.0-windows.exe"
    );
}

/// @brief it should check both signatures of what it got, and then start it. The
/// content is no program, so only the start fails.
TEST_F(PrepareTest, StartsAfterSignatures) {
    this->serve();
    ASSERT_OCCURRED_AS(this->run(), START_ERROR);
    this->expect_empty();
}

/// @brief it should download from a Core that accepts ML-KEM-1024 only, as one with
/// --key-exchange=cnsa2 does.
TEST_F(PrepareTest, ReachesMLKEM1024Core) {
    const std::string cert = "driver/http/testutil/test_cert.pem";
    this->serve({
        .secure = true,
        .cert_path = cert,
        .key_path = "driver/http/testutil/test_key.pem",
        .key_exchange_groups = "MLKEM1024",
    });
    this->source.tls.certificate_authority = read(cert);
    // Only the start fails, so the download went through.
    ASSERT_OCCURRED_AS(this->run(), START_ERROR);
}

/// @brief it should refuse a file that its signatures do not name, before a start.
TEST_F(PrepareTest, RefusesChangedFile) {
    this->routes[0].response_body = "changed";
    this->serve();
    ASSERT_OCCURRED_AS(this->run(), SIGNATURE_ERROR);
    this->expect_empty();
}

/// @brief it should tell the person how a Core gets a release that it does not have.
TEST_F(PrepareTest, NamesMissingRelease) {
    this->routes.clear();
    this->serve();
    const auto err = this->run();
    ASSERT_OCCURRED_AS(err, DOWNLOAD_ERROR);
    ASSERT_TRUE(err.data().contains("synnax driver add")) << err;
    this->expect_empty();
}

/// @brief it should point at the log of a Core that could not get the release.
TEST_F(PrepareTest, NamesFailureOfCore) {
    this->routes[0].status_code = 502;
    this->serve();
    const auto err = this->run();
    ASSERT_OCCURRED_AS(err, DOWNLOAD_ERROR);
    ASSERT_TRUE(err.data().contains("HTTP status 502")) << err;
    this->expect_empty();
}

/// @brief it should not fill the disk with a signature file.
TEST_F(PrepareTest, RefusesLargeSignature) {
    this->routes[2].response_body = std::string(64 << 10, 'a');
    this->serve();
    const auto err = this->run();
    ASSERT_OCCURRED_AS(err, DOWNLOAD_ERROR);
    ASSERT_TRUE(err.data().contains("too large")) << err;
    this->expect_empty();
}

/// @brief it should give up a Core that does not answer in time.
TEST_F(PrepareTest, EndsWithoutAnswer) {
    this->routes[0].delay = x::telem::SECOND * 3;
    this->source.answer_timeout = std::chrono::milliseconds(100);
    this->serve();
    const auto err = this->run();
    ASSERT_OCCURRED_AS(err, DOWNLOAD_ERROR);
    ASSERT_TRUE(err.data().contains("it stopped sending")) << err;
    this->expect_empty();
}

/// @brief it should end when the Driver stops.
TEST_F(PrepareTest, EndsOnStop) {
    this->routes[0].delay = x::telem::SECOND * 3;
    this->serve();
    std::thread stopper([this] {
        while (this->server->received_requests().empty())
            std::this_thread::yield();
        this->breaker.stop();
    });
    const x::defer::defer join([&stopper] { stopper.join(); });
    const auto err = this->run();
    ASSERT_OCCURRED_AS(err, DOWNLOAD_ERROR);
    ASSERT_TRUE(err.data().contains("the Driver stops")) << err;
}

#ifndef _WIN32
namespace {
/// @brief a script in the place of a release, which prints what the version command of
/// a Driver prints.
class ProveTest : public testing::Test {
protected:
    x::breaker::Breaker breaker{x::breaker::Config{.name = "prove_test"}};

    void SetUp() override { this->breaker.start(); }
    void TearDown() override { this->breaker.stop(); }

    x::errors::Error run(const std::string &body) {
        const auto
            binary = std::filesystem::path(testing::TempDir()) /
                     testing::UnitTest::GetInstance()->current_test_info()->name();
        std::ofstream(binary) << "#!/bin/sh\n" << body << "\n";
        std::filesystem::permissions(
            binary,
            std::filesystem::perms::owner_exec,
            std::filesystem::perm_options::add
        );
        return prove(binary, "0.63.0", this->breaker, std::chrono::milliseconds(2000));
    }
};
}

/// @brief it should accept a program that prints the version, wherever it logs.
TEST_F(ProveTest, AcceptsVersion) {
    ASSERT_NIL(this->run(
        "[ \"$1 $2\" = 'version --no-color' ] && echo 'I1227 Synnax Driver v0.63.0' >&2"
    ));
}

/// @brief it should refuse a program with another version, a candidate included.
TEST_F(ProveTest, RefusesAnotherVersion) {
    ASSERT_OCCURRED_AS(this->run("echo 'Synnax Driver v0.62.0'"), START_ERROR);
    ASSERT_OCCURRED_AS(this->run("echo 'Synnax Driver v0.63.0-rc.1'"), START_ERROR);
}

/// @brief it should show what a program that cannot run here prints.
TEST_F(ProveTest, ShowsWhatItPrints) {
    const auto err = this->run("echo 'libz.so: not found' >&2; exit 127");
    ASSERT_OCCURRED_AS(err, START_ERROR);
    ASSERT_TRUE(err.data().contains("libz.so: not found")) << err;
}
#endif
}
