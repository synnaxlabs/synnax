// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>

#include "gtest/gtest.h"
#include <openssl/conf.h>
#include <openssl/crypto.h>
#include <openssl/provider.h>
#include <openssl/x509.h>
#include <openssl/x509_vfy.h>

#include "x/cpp/env/env.h"

namespace x::x509 {
/// @brief it should read its folders from the registry key of Synnax.
TEST(OpenSSLFoldersTest, RegistryContext) {
    EXPECT_STREQ(OPENSSL_info(OPENSSL_INFO_WINDOWS_CONTEXT), "Synnax");
}

/// @brief it should have no default folders without the registry key.
TEST(OpenSSLFoldersTest, NoDefaultFolders) {
    EXPECT_EQ(X509_get_default_cert_area(), nullptr);
    EXPECT_EQ(X509_get_default_cert_dir(), nullptr);
    EXPECT_EQ(X509_get_default_cert_file(), nullptr);
    EXPECT_EQ(OPENSSL_info(OPENSSL_INFO_MODULES_DIR), nullptr);
}

/// @brief it should load the default config when there is no config file.
TEST(OpenSSLFoldersTest, LoadDefaultConfig) {
    ASSERT_EQ(env::unset("OPENSSL_CONF"), 0);
    const auto free_path = [](char *path) { OPENSSL_free(path); };
    const std::unique_ptr<char, decltype(free_path)> path(
        CONF_get1_default_config_file(),
        free_path
    );
    EXPECT_STREQ(path.get(), "");
    EXPECT_EQ(OSSL_LIB_CTX_load_config(nullptr, nullptr), 1);
}

/// @brief it should accept the default certificate paths when there are none.
TEST(OpenSSLFoldersTest, SetDefaultCertificatePaths) {
    const std::unique_ptr<X509_STORE, decltype(&X509_STORE_free)> store(
        X509_STORE_new(),
        X509_STORE_free
    );
    ASSERT_NE(store, nullptr);
    EXPECT_EQ(X509_STORE_set_default_paths(store.get()), 1);
}

/// @brief it should return an error for a provider that does not exist.
TEST(OpenSSLFoldersTest, LoadMissingProvider) {
    EXPECT_EQ(OSSL_PROVIDER_try_load(nullptr, "synnax-missing", 1), nullptr);
}
}
