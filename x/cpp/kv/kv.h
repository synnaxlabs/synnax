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
#include <memory>
#include <string>
#include <utility>

#include "nlohmann/json.hpp"

#include "x/cpp/errors/errors.h"

using nlohmann::json;

namespace x::kv {
class KV {
public:
    virtual ~KV() = default;

    virtual errors::Error set(const std::string &key, const std::string &value) = 0;

    virtual errors::Error get(const std::string &key, std::string &value) = 0;

    virtual errors::Error del(const std::string &key) = 0;
};

/// @brief the configuration for a JSONFileKV.
struct JSONFileConfig {
    /// @brief the path to the file.
    std::filesystem::path path;
    /// @brief the mode to set the directory to if it doesn't exist.
    std::filesystem::perms dir_mode;
    /// @brief the mode to give the file if it doesn't exist. A write replaces the
    /// file atomically, so it needs write access to the directory. On Unix, reads
    /// refuse a link at path, and a write keeps the owner and mode of the file.
    std::filesystem::perms file_mode;
};

/// @brief a KV implementation backed by a JSOn file on-disk.
class JSONFile final : public KV {
    std::filesystem::path path;
    nlohmann::json data;
    std::filesystem::perms file_mode;

public:
    /// @brief opens the key-value store using the provided configuration. If the
    /// file does not exist, it will be created.
    static std::pair<std::shared_ptr<KV>, errors::Error>
    open_file(const JSONFileConfig &config);

    /// @brief implements KV.
    errors::Error set(const std::string &key, const std::string &value) override;

    /// @brief implements KV.
    errors::Error get(const std::string &key, std::string &value) override;

    /// @brief implements KV.
    errors::Error del(const std::string &key) override;

    JSONFile(
        const std::string &path,
        nlohmann::json data,
        std::filesystem::perms file_mode
    );
};
}
