// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <string>

#include "gtest/gtest.h"
#include <openssl/conf.h>
#include <openssl/crypto.h>
#include <openssl/x509.h>

#include "x/cpp/env/env.h"

namespace x::x509 {
namespace {
/// @brief the folder that holds OpenSSL's config file and default certificates.
const std::string DEFAULT_FOLDER = R"(C:\Program Files\Common Files\SSL\)";
}

/// @brief it should find the default certificates in the Program Files folder.
TEST(OpenSSLFoldersTest, Certificates) {
    EXPECT_EQ(X509_get_default_cert_area(), DEFAULT_FOLDER);
    EXPECT_EQ(X509_get_default_cert_dir(), DEFAULT_FOLDER + "certs");
    EXPECT_EQ(X509_get_default_cert_file(), DEFAULT_FOLDER + "cert.pem");
}

/// @brief it should find the config file in the Program Files folder.
TEST(OpenSSLFoldersTest, ConfigFile) {
    ASSERT_EQ(env::unset("OPENSSL_CONF"), 0);
    const auto free_path = [](char *path) { OPENSSL_free(path); };
    const std::unique_ptr<char, decltype(free_path)> path(
        CONF_get1_default_config_file(),
        free_path
    );
    ASSERT_NE(path, nullptr);
    EXPECT_TRUE(std::string(path.get()).starts_with(DEFAULT_FOLDER)) << path.get();
}

/// @brief it should find engines and providers in the Program Files folder.
TEST(OpenSSLFoldersTest, Libraries) {
    const std::string dir = R"(C:\Program Files\OpenSSL\lib\)";
    EXPECT_EQ(OPENSSL_info(OPENSSL_INFO_ENGINES_DIR), dir + "engines-3");
    EXPECT_EQ(OPENSSL_info(OPENSSL_INFO_MODULES_DIR), dir + "ossl-modules");
}
}
