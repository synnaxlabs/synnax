// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <array>
#include <filesystem>
#include <fstream>
#include <iterator>
#include <memory>
#include <string>
#include <thread>

#ifdef _WIN32
#include <windows.h>
#else
#include <sys/stat.h>
#endif

#include "gtest/gtest.h"

#include "x/cpp/env/env.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/fips/fips.h"
#include "openssl/evp.h"
#include "openssl/provider.h"

namespace driver::fips {
namespace {
std::filesystem::path program(const std::string &variable) {
    return std::filesystem::absolute(x::env::load<std::string>(variable, ""));
}

std::string read(const std::filesystem::path &path) {
    std::ifstream in(path, std::ios::binary);
    return {std::istreambuf_iterator<char>(in), {}};
}

void write(const std::filesystem::path &path, const std::string &data) {
    std::ofstream(path, std::ios::binary) << data;
}

class FIPSTest : public testing::Test {
protected:
    std::filesystem::path root;
    std::filesystem::path openssl = program("OPENSSL_PROGRAM");
    std::filesystem::path failing = program("FAILING_PROGRAM");

    void SetUp() override {
        const auto *info = testing::UnitTest::GetInstance()->current_test_info();
        this->root = std::filesystem::path(testing::TempDir()) / "fips" / info->name();
        std::filesystem::remove_all(this->root);
        std::filesystem::create_directories(this->root);
    }

    /// @brief loads the module in an OpenSSL library context of its own, and checks
    /// that it does the cryptography.
    void expect_loads(const Module &module) const {
        const auto config = this->root / "openssl.cnf";
        write(
            config,
            "openssl_conf = init\n[init]\nproviders = providers\n"
            "[providers]\nfips = fips_sect\nbase = base_sect\n"
            "[base_sect]\nactivate = 1\n" +
                read(module.config)
        );
        const std::unique_ptr<OSSL_LIB_CTX, decltype(&OSSL_LIB_CTX_free)> ctx(
            OSSL_LIB_CTX_new(),
            &OSSL_LIB_CTX_free
        );
        ASSERT_EQ(
            OSSL_PROVIDER_set_default_search_path(
                ctx.get(),
                module.dir.string().c_str()
            ),
            1
        );
        ASSERT_EQ(OSSL_LIB_CTX_load_config(ctx.get(), config.string().c_str()), 1);
        ASSERT_EQ(OSSL_PROVIDER_available(ctx.get(), "fips"), 1);
        const std::unique_ptr<EVP_MD, decltype(&EVP_MD_free)> sha256(
            EVP_MD_fetch(ctx.get(), "SHA256", nullptr),
            &EVP_MD_free
        );
        ASSERT_NE(sha256, nullptr);
        EXPECT_STREQ(
            OSSL_PROVIDER_get0_name(EVP_MD_get0_provider(sha256.get())),
            "fips"
        );
        const std::unique_ptr<EVP_MD, decltype(&EVP_MD_free)> md5(
            EVP_MD_fetch(ctx.get(), "MD5", nullptr),
            &EVP_MD_free
        );
        EXPECT_EQ(md5, nullptr);
    }
};
}

/// @brief it should unpack and set up the module so that OpenSSL loads it.
TEST_F(FIPSTest, SetsUpModule) {
    const auto module = ASSERT_NIL_P(setup(this->root, this->openssl));
    expect_loads(module);
}

/// @brief it should not run the setup again when the module is ready.
TEST_F(FIPSTest, SkipsSetupWhenReady) {
    const auto first = ASSERT_NIL_P(setup(this->root, this->openssl));
    const auto second = ASSERT_NIL_P(setup(this->root, this->failing));
    EXPECT_EQ(first.config, second.config);
}

/// @brief it should write a damaged module file again.
TEST_F(FIPSTest, RepairsModule) {
    const auto module = ASSERT_NIL_P(setup(this->root, this->openssl));
    const auto original = read(module.file);
    write(module.file, "damaged");
    ASSERT_NIL_P(setup(this->root, this->openssl));
    EXPECT_TRUE(read(module.file) == original);
    expect_loads(module);
}

/// @brief it should run the setup again when the config is for another module.
TEST_F(FIPSTest, RepairsConfig) {
    const auto module = ASSERT_NIL_P(setup(this->root, this->openssl));
    write(module.config, "[fips_sect]\nactivate = 1\nmodule-mac = 00:11\n");
    ASSERT_NIL_P(setup(this->root, this->openssl));
    expect_loads(module);
}

/// @brief it should work in a folder with a space and a non-ASCII character.
TEST_F(FIPSTest, WorksInAnyFolder) {
    const auto module = ASSERT_NIL_P(
        setup(this->root / u8"a caf\u00e9", this->openssl)
    );
    expect_loads(module);
}

/// @brief it should succeed for each of several callers at the same time.
TEST_F(FIPSTest, AllowsConcurrentCalls) {
    std::array<std::pair<Module, x::errors::Error>, 4> results;
    {
        std::array<std::jthread, results.size()> threads;
        for (std::size_t i = 0; i < threads.size(); i++)
            threads.at(i) = std::jthread([this, &results, i] {
                results.at(i) = setup(this->root, this->openssl);
            });
    }
    for (const auto &[module, err]: results)
        ASSERT_NIL(err);
    expect_loads(results.front().first);
}

/// @brief it should ignore the OpenSSL settings of the computer.
TEST_F(FIPSTest, IgnoresSystemSettings) {
    const auto config = this->root / "broken.cnf";
    write(config, "openssl_conf = [broken");
    x::env::set("OPENSSL_CONF", config.string());
    x::env::set("OPENSSL_WIN32_UTF8", "1");
    const auto result = setup(this->root, this->openssl);
    x::env::unset("OPENSSL_CONF");
    x::env::unset("OPENSSL_WIN32_UTF8");
    const auto module = ASSERT_NIL_P(result);
    expect_loads(module);
}

#ifndef _WIN32
/// @brief it should let the user of the service read what root set up, with the umask
/// that hardened systems give root.
TEST_F(FIPSTest, SharesFiles) {
    using std::filesystem::perms;
    const auto old = umask(077);
    const auto result = setup(this->root, this->openssl);
    umask(old);
    const auto module = ASSERT_NIL_P(result);
    const auto mode = [](const std::filesystem::path &path) {
        return std::filesystem::status(path).permissions();
    };
    EXPECT_EQ(mode(module.dir), perms{0755});
    for (const auto &entry: std::filesystem::directory_iterator(module.dir))
        EXPECT_EQ(mode(entry.path()), perms{0644}) << entry.path();
}
#endif

/// @brief it should return the output of a setup that fails, and leave no config.
TEST_F(FIPSTest, ReturnsSetupFailure) {
    const auto [module, err] = setup(this->root, this->failing);
    ASSERT_OCCURRED_AS(err, SETUP_ERROR);
    EXPECT_NE(err.data().find("exit code 3: the setup broke"), std::string::npos)
        << err.data();
    for (const auto &entry: std::filesystem::recursive_directory_iterator(this->root))
        EXPECT_FALSE(entry.path().filename().string().starts_with("fipsmodule"));
}

/// @brief it should return an error for a program that does not exist.
TEST_F(FIPSTest, ReturnsMissingProgram) {
    ASSERT_OCCURRED_AS_P(setup(this->root, this->root / "missing"), SETUP_ERROR);
}

/// @brief it should return an error for a folder that it cannot create.
TEST_F(FIPSTest, ReturnsUnusableFolder) {
    write(this->root / "file", "");
    ASSERT_OCCURRED_AS_P(setup(this->root / "file", this->openssl), SETUP_ERROR);
}

#ifdef _WIN32
/// @brief it should refuse a folder that the code page of the system cannot encode,
/// because OpenSSL cannot load the module from it.
TEST_F(FIPSTest, RefusesFolderOutsideCodePage) {
    BOOL replaced = FALSE;
    // With the UTF-8 code page this call fails, and replaced stays false.
    WideCharToMultiByte(
        CP_ACP,
        WC_NO_BEST_FIT_CHARS,
        L"\u4e2d",
        1,
        nullptr,
        0,
        nullptr,
        &replaced
    );
    if (replaced == FALSE)
        GTEST_SKIP() << "code page " << GetACP() << " can encode the folder name";
    ASSERT_OCCURRED_AS_P(setup(this->root / L"\u4e2d", this->openssl), SETUP_ERROR);
}
#endif
}
