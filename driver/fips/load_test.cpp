// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdlib>
#include <filesystem>
#include <fstream>
#include <functional>
#include <iostream>
#include <memory>
#include <string>

#include "gtest/gtest.h"

#include "x/cpp/env/env.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/fips/fips.h"
#include "openssl/evp.h"
#include "openssl/provider.h"

namespace driver::fips {
namespace {
/// @returns the provider that OpenSSL uses for a digest, or "none".
std::string provider_of(const char *digest) {
    const std::unique_ptr<EVP_MD, decltype(&EVP_MD_free)> md(
        EVP_MD_fetch(nullptr, digest, nullptr),
        &EVP_MD_free
    );
    if (md == nullptr) return "none";
    return OSSL_PROVIDER_get0_name(EVP_MD_get0_provider(md.get()));
}

/// @brief load changes the whole process, so each spec runs it in a process that ends.
class LoadDeathTest : public testing::Test {
protected:
    Module module;

    void SetUp() override {
        const auto *info = testing::UnitTest::GetInstance()->current_test_info();
        const auto root = std::filesystem::path(testing::TempDir()) / "load" /
                          info->name();
        std::filesystem::create_directories(root);
        this->module = ASSERT_NIL_P(setup(
            root,
            std::filesystem::absolute(x::env::load<std::string>("OPENSSL_PROGRAM", ""))
        ));
    }

    /// @brief runs before, then load, prints the result, and ends the process.
    [[noreturn]] void print_load(const std::function<void()> &before) const {
        before();
        const auto [name, err] = load(this->module);
        if (err)
            std::cerr << err << std::endl;
        else
            std::cerr << name << " sha256=" << provider_of("SHA256")
                      << " md5=" << provider_of("MD5") << std::endl;
        std::exit(0);
    }

    /// @brief expects load to print a line that matches expected.
    void expect_prints(
        const std::string &expected,
        const std::function<void()> &before = [] {}
    ) const {
        EXPECT_EXIT(this->print_load(before), testing::ExitedWithCode(0), expected);
    }
};
}

/// @brief it should make the process use only the module, and return its version. This
/// holds after setup ran in the same process.
TEST_F(LoadDeathTest, UsesOnlyModule) {
    expect_prints("OpenSSL FIPS Provider 3.5.9 sha256=fips md5=none", [this] {
        const auto err = setup(this->module.dir.parent_path(), "unused").second;
        if (err) std::cerr << err << std::endl;
    });
}

/// @brief it should ignore the OpenSSL settings of the computer.
TEST_F(LoadDeathTest, IgnoresSystemSettings) {
    const auto config = this->module.dir.parent_path() / "openssl.cnf";
    std::ofstream(config) << "openssl_conf = init\n[init]\nproviders = providers\n"
                             "[providers]\ndefault = default_sect\n"
                             "[default_sect]\nactivate = 1\n";
    expect_prints("sha256=fips md5=none", [&config] {
        x::env::set("OPENSSL_CONF", config.string());
    });
}

/// @brief it should refuse a module whose self-test fails.
TEST_F(LoadDeathTest, RefusesFailedSelfTest) {
    std::ofstream(this->module.config, std::ios::app)
        << "\n[fips_sect]\nmodule-mac = 00:11\n";
    expect_prints("driver.fips.load.*failed to load the FIPS module.*self test");
}

/// @brief it should refuse a module file that is missing.
TEST_F(LoadDeathTest, RefusesMissingModule) {
    std::filesystem::remove(this->module.file);
    expect_prints("driver.fips.load.*failed to load the FIPS module");
}

/// @brief it should refuse to go on when the process has used other cryptography.
TEST_F(LoadDeathTest, RefusesAfterOtherCryptography) {
    expect_prints("used OpenSSL before it loaded the FIPS module", [] {
        provider_of("SHA256");
    });
}
}
