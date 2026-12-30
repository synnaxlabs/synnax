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
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/args/args.h"
#include "x/cpp/env/env.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/cmd/fips.h"
#include "openssl/ssl.h"

namespace driver::cmd {
/// @brief it should ignore the OpenSSL settings of the computer in the normal mode.
/// OpenSSL reads them once per process, so this spec has a program of its own.
TEST(NormalModeTest, IgnoresOpenSSLSettings) {
    const auto dir = std::filesystem::path(testing::TempDir()) / "normal_mode";
    std::filesystem::remove_all(dir);
    std::filesystem::create_directories(dir);
    const auto settings = dir / "openssl.cnf";
    std::ofstream(settings) << "openssl_conf = init\n"
                               "[init]\nssl_conf = ssl\n"
                               "[ssl]\nsystem_default = limits\n"
                               "[limits]\nMinProtocol = TLSv1.3\n";
    ASSERT_EQ(x::env::set("OPENSSL_CONF", settings.string()), 0);

    x::args::Parser args(
        std::vector<std::string>{
            "driver",
            "--fips=false",
            "--state-file",
            (dir / "state.json").string(),
        }
    );
    ASSERT_NIL(choose_cryptography(args));

    SSL_CTX *ctx = SSL_CTX_new(TLS_client_method());
    ASSERT_NE(ctx, nullptr);
    EXPECT_EQ(SSL_CTX_get_min_proto_version(ctx), 0);
    SSL_CTX_free(ctx);
}
}
