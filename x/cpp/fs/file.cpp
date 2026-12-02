// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <random>
#include <string>
#include <system_error>
#include <vector>

#include "x/cpp/fs/file.h"
#include "x/cpp/fs/temp.h"

namespace x::fs {
namespace {
const std::string TEMP_INFIX = ".tmp.";

std::filesystem::path temp_path(const std::filesystem::path &path) {
    auto tmp = path;
    tmp += TEMP_INFIX + std::to_string(std::random_device()());
    return tmp;
}

x::errors::Error sync_parent(const std::filesystem::path &path) {
    const auto dir = path.parent_path();
    return sync_dir(dir.empty() ? "." : dir);
}
}

x::errors::Error create(
    const std::filesystem::path &path,
    const std::string_view data,
    const std::filesystem::perms mode,
    const OnCreate &on_create
) {
    const auto tmp = temp_path(path);
    auto err = temp::write(tmp, path, data, mode, on_create);
    if (!err) err = replace(tmp, path);
    if (err) {
        std::error_code ec;
        std::filesystem::remove(tmp, ec);
        return err;
    }
    return sync_parent(path);
}

x::errors::Error create_new(
    const std::filesystem::path &path,
    const std::string_view data,
    const std::filesystem::perms mode,
    const OnCreate &on_create
) {
    const auto tmp = temp_path(path);
    auto err = temp::write(tmp, path, data, mode, on_create);
    if (!err) err = rename_new(tmp, path);
    if (err) {
        std::error_code ec;
        // A concurrent create of path removes the temp files of the others.
        if (!err.matches(EXISTS) && !std::filesystem::exists(tmp, ec) &&
            std::filesystem::exists(path, ec))
            return x::errors::Error(EXISTS, path.string());
        std::filesystem::remove(tmp, ec);
        return err;
    }
    return sync_parent(path);
}

x::errors::Error remove_temps(const std::filesystem::path &path) {
    const auto dir = path.parent_path().empty() ? std::filesystem::path(".")
                                                : path.parent_path();
    const auto prefix = path.filename().string() + TEMP_INFIX;
    std::error_code ec;
    std::vector<std::filesystem::path> temps;
    std::filesystem::directory_iterator it(dir, ec);
    for (; !ec && it != std::filesystem::directory_iterator(); it.increment(ec))
        if (it->path().filename().string().starts_with(prefix))
            temps.push_back(it->path());
    if (ec)
        return x::errors::Error(
            FS_ERROR,
            "failed to list " + dir.string() + ": " + ec.message()
        );
    for (const auto &temp: temps)
        std::filesystem::remove(temp, ec);
    return x::errors::NIL;
}
}
