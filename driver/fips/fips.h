// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <filesystem>
#include <string>
#include <utility>

#include "x/cpp/errors/errors.h"

#include "driver/errors/errors.h"

namespace driver::fips {
inline const x::errors::Error BASE_ERROR = driver::errors::BASE_ERROR.sub("fips");
/// @brief the Driver holds no FIPS module for this system.
inline const x::errors::Error UNSUPPORTED = BASE_ERROR.sub("unsupported");
/// @brief the module failed to unpack or to set up.
inline const x::errors::Error SETUP_ERROR = BASE_ERROR.sub("setup");
/// @brief OpenSSL refused the module, such as after a failed self-test.
inline const x::errors::Error LOAD_ERROR = BASE_ERROR.sub("load");

/// @brief the paths of a module that is ready to load.
struct Module {
    /// @brief the folder where OpenSSL finds the provider named fips.
    std::filesystem::path dir;
    /// @brief the library file of the module.
    std::filesystem::path file;
    /// @brief the fipsmodule.cnf of this computer, which holds the section fips_sect.
    std::filesystem::path config;
};

/// @brief makes sure that the OpenSSL FIPS module is unpacked and set up in a folder of
/// its own under dir. Does only what is missing or damaged, so later calls are fast.
/// Several processes can call it with the same dir at the same time.
/// @param dir the folder to use, which it creates. Several versions of the Driver can
/// share it.
/// @param program the absolute path of the program that has the openssl command, which
/// runs the setup in a second process.
std::pair<Module, x::errors::Error>
setup(const std::filesystem::path &dir, const std::filesystem::path &program);

/// @brief makes every use of OpenSSL in this process use only the module, until the
/// process ends. Call it once, before any other thread uses OpenSSL. After an error,
/// OpenSSL has no working cryptography, so the process must not go on.
/// @param module a module that setup returned.
/// @returns the name and version of the module.
std::pair<std::string, x::errors::Error> load(const Module &module);

/// @brief returns whether the validation of the module covers a Linux system.
/// @param os_release the content of its /etc/os-release.
bool tested_on(const std::string &os_release);
}
