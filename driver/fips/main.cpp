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
#include <iostream>
#include <string>
#include <string_view>
#include <tuple>

#include "gmock/gmock.h"
#include "gtest/gtest.h"

#include "x/cpp/process/process.h"

#include "driver/fips/fips.h"

extern "C" int openssl_main(int argc, char *argv[]);

/// Runs the specs of a test program with the FIPS module loaded, as the Driver runs in
/// FIPS mode.
int main(int argc, char *argv[]) {
    // The setup of the module runs this program again, as it runs the Driver.
    if (argc > 1 && std::string_view(argv[1]) == "openssl")
        std::exit(openssl_main(argc - 1, argv + 1));
    testing::InitGoogleMock(&argc, argv);
    auto [program, err] = x::process::executable();
    driver::fips::Module module;
    if (!err)
        std::tie(module, err) = driver::fips::setup(
            std::filesystem::path(testing::TempDir()),
            program
        );
    std::string name;
    if (!err) std::tie(name, err) = driver::fips::load(module);
    if (err) {
        std::cerr << err << std::endl;
        return 1;
    }
    std::cout << "using " << name << std::endl;
    return RUN_ALL_TESTS();
}
