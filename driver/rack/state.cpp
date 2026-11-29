// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <filesystem>
#include <string>
#include <system_error>

#include "absl/log/log.h"

#include "x/cpp/fs/file.h"

#include "driver/rack/rack.h"
#include "driver/rack/state.h"

namespace fs = std::filesystem;

namespace driver::rack::state {
namespace {
x::errors::Error move_error(const fs::path &from, const std::error_code &ec) {
    return x::errors::Error(
        STATE_ERROR,
        "failed to move the state file " + from.string() + ": " + ec.message() +
            ". Run 'sudo synnax-driver install', then start the Driver again"
    );
}

/// @brief returns whether a file or link exists at path.
std::pair<bool, std::error_code> present(const fs::path &path) {
    std::error_code ec;
    const auto status = fs::symlink_status(path, ec);
    if (ec == std::errc::no_such_file_or_directory) return {false, {}};
    return {!ec && fs::exists(status), ec};
}
}

x::errors::Error migrate(const fs::path &from, const fs::path &to) {
    const auto [from_exists, from_ec] = present(from);
    if (from_ec) return move_error(from, from_ec);
    if (!from_exists) return x::errors::NIL;
    const auto [to_exists, to_ec] = present(to);
    if (to_ec) return move_error(from, to_ec);
    if (to_exists) {
        LOG(WARNING) << "kept the state file " << to << " and left the old one at "
                     << from;
        return x::errors::NIL;
    }
    const auto dir = to.parent_path();
    std::error_code ec;
    if (fs::create_directory(dir, ec)) fs::permissions(dir, fs::perms::owner_all, ec);
    if (ec) return move_error(from, ec);
    fs::rename(from, to, ec);
    if (ec) return move_error(from, ec);
    LOG(INFO) << "moved the state file from " << from << " to " << to;
    if (auto err = x::fs::sync_dir(dir)) return err;
    return x::fs::sync_dir(from.parent_path());
}
}
