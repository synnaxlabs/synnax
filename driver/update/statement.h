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
#include <map>
#include <string>
#include <utility>

#include "x/cpp/errors/errors.h"

namespace driver::update {
/// @brief a release file does not match its signatures.
inline const x::errors::Error SIGNATURE_ERROR = x::errors::SY.sub("driver").sub(
    "update.signature"
);

/// @brief what a signature of a release file states.
struct Statement {
    /// @brief the name of the file in its release, such as synnax-driver-v0.63.0-linux.
    std::string file;
    /// @brief the release version without a "v" prefix, such as 0.63.0.
    std::string version;
    /// @brief the 64 bytes of the SHA-512 hash of the file.
    std::string sha512;
};

/// @brief the public keys that check a release file, as base64 text by key ID.
struct Keys {
    /// @brief the raw Ed25519 public keys.
    std::map<std::string, std::string> ed25519;
    /// @brief the ML-DSA-87 public keys.
    std::map<std::string, std::string> mldsa;
};

/// @returns the keys that sign the Synnax releases.
const Keys &release_keys();

/// @brief checks both signatures of a release file, as the Core does before it serves
/// the file. Each text holds signed statements, one per line. One line of each must be
/// signed by the key that its key ID names, and state want.
/// @returns SIGNATURE_ERROR when a signature does not match.
[[nodiscard]] x::errors::Error verify(
    const Keys &keys,
    const std::string &ed25519,
    const std::string &mldsa,
    const Statement &want
);

/// @returns the 64 bytes of the SHA-512 hash of the file at path.
[[nodiscard]] std::pair<std::string, x::errors::Error>
sha512(const std::filesystem::path &path);
}
