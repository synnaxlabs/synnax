// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <filesystem>
#include <optional>
#include <string>
#include <utility>

#include "absl/log/log.h"

#include "x/cpp/env/env.h"
#include "x/cpp/json/json.h"
#include "x/cpp/kv/kv.h"

#include "driver/rack/rack.h"
#include "driver/rack/state.h"

namespace fs = std::filesystem;

namespace driver::rack {
constexpr auto PERSISTED_STATE_FILE_PERMISSIONS = fs::perms::owner_read |
                                                  fs::perms::owner_write;

constexpr auto PERSISTED_STATE_DIR_PERMISSIONS = fs::perms::owner_all;

namespace {
const std::string STATE_FILE = "persisted-state.json";
/// @brief the key of the FIPS mode in the state file.
const std::string FIPS_KEY = "fips";

/// @brief returns the saved connection with the secure field of Drivers before 0.63
/// replaced by insecure, its inverse, so the Driver does not warn about a field that
/// the user did not write.
std::string upgrade_conn_params(const std::string &conn) {
    auto j = x::json::json::parse(conn, nullptr, false);
    if (!j.is_object() || !j.contains("secure")) return conn;
    if (!j.contains("insecure") && j["secure"].is_boolean())
        j["insecure"] = !j["secure"].get<bool>();
    j.erase("secure");
    return j.dump();
}
}

std::pair<std::string, x::errors::Error>
get_persisted_state_path(x::args::Parser &parser) {
    auto p_path = parser.field<std::string>("--state-file", "");
    // A bare filename has no parent directory to open.
    if (!p_path.empty()) return {fs::absolute(p_path).string(), x::errors::NIL};
    const auto dir = state::user_dir();
    if (dir.empty() || parser.flag(MACHINE_STATE_FLAG))
        return {(state::machine_file_dir() / STATE_FILE).string(), x::errors::NIL};
    // Root never writes in the home of the user that ran sudo.
    if (state::sudo())
        return {
            "",
            x::errors::Error(
                STATE_ERROR,
                "Run synnax-driver without sudo. Sudo is needed only while the Driver "
                "service is installed"
            )
        };
    return {(dir / STATE_FILE).string(), x::errors::NIL};
}

namespace {
/// @brief moves the state file of the computer from machine_dir, where older Drivers
/// kept it, to machine_file_dir. Needs root on Linux.
x::errors::Error migrate_machine_state(x::args::Parser &parser, const fs::path &path) {
    const auto dir = state::machine_file_dir();
    if (!parser.field<std::string>("--state-file", "").empty() ||
        path.parent_path() != dir || dir == state::machine_dir())
        return x::errors::NIL;
    return state::migrate(state::machine_dir() / STATE_FILE, path);
}
}

x::errors::Error rack::Config::secure_persisted_state(x::args::Parser &args) {
    const auto [path, err] = get_persisted_state_path(args);
    if (err) return err;
    if (auto m_err = migrate_machine_state(args, path)) return m_err;
    return state::secure(path, args.field<std::string>("--state-file", "").empty());
}

x::errors::Error rack::Config::move_user_state(x::args::Parser &args) {
    const auto user_dir = state::user_dir();
    if (user_dir.empty() || !args.field<std::string>("--state-file", "").empty())
        return x::errors::NIL;
    const auto machine_dir = state::machine_dir();
    const auto from = user_dir / STATE_FILE;
    const auto to = state::machine_file_dir() / STATE_FILE;
    std::error_code from_ec;
    std::error_code to_ec;
    const bool move = fs::exists(from, from_ec) && !fs::exists(to, to_ec);
    if (from_ec || to_ec)
        return x::errors::Error(
            STATE_ERROR,
            "failed to find the saved login: " + (from_ec ? from_ec : to_ec).message()
        );
    if (!move) return x::errors::NIL;
    LOG(INFO) << "moving the saved login from " << user_dir << " to " << machine_dir;
    std::error_code ec;
    fs::create_directories(machine_dir, ec);
    if (ec)
        return x::errors::Error(
            STATE_ERROR,
            "failed to create state directory: " + ec.message()
        );
    // Secured before the copy, so the key is never readable by other users.
    if (auto err = state::secure(to, true)) return err;
    fs::copy_file(from, to, ec);
    if (ec)
        return x::errors::Error(
            STATE_ERROR,
            "failed to copy the saved login: " + ec.message()
        );
    // OPC UA servers trust the client certificate in this directory.
    const auto opcua = user_dir / OPCUA_STATE_DIR;
    if (fs::exists(opcua, ec))
        fs::copy(
            opcua,
            machine_dir / OPCUA_STATE_DIR,
            fs::copy_options::recursive | fs::copy_options::skip_symlinks |
                fs::copy_options::skip_existing,
            ec
        );
    if (ec)
        return x::errors::Error(
            STATE_ERROR,
            "failed to copy the OPC UA certificates: " + ec.message()
        );
    if (auto err = state::secure(to, true)) return err;
    fs::remove(from, ec);
    if (!ec) fs::remove_all(opcua, ec);
    if (ec)
        return x::errors::Error(
            STATE_ERROR,
            "failed to remove the saved login: " + ec.message()
        );
    return x::errors::NIL;
}

std::pair<std::shared_ptr<x::kv::KV>, x::errors::Error>
open_kv(x::args::Parser &parser) {
    const auto [path, path_err] = get_persisted_state_path(parser);
    if (path_err) return {nullptr, path_err};
    const auto dir = fs::path(path).parent_path();
    std::error_code dir_ec;
    std::error_code file_ec;
    const bool dir_existed = fs::exists(dir, dir_ec);
    const bool file_existed = fs::exists(path, file_ec);
    if (dir_ec || file_ec)
        return {
            nullptr,
            x::errors::Error(
                STATE_ERROR,
                "failed to find state file: " + (dir_ec ? dir_ec : file_ec).message()
            )
        };
    if (auto err = migrate_machine_state(parser, path)) return {nullptr, err};
    if (auto err = state::prepare(path)) return {nullptr, err};
    auto [kv, err] = x::kv::JSONFile::open_file(
        x::kv::JSONFileConfig{
            .path = path,
            .dir_mode = PERSISTED_STATE_DIR_PERMISSIONS,
            .file_mode = PERSISTED_STATE_FILE_PERMISSIONS,
        }
    );
    if (err) return {kv, err};
    // State that this run created or moved is not the operator's, so root gives it to
    // the Linux service user, as login does.
    if (parser.field<std::string>("--state-file", "").empty() && !file_existed)
        if (auto sec_err = state::secure(path, !dir_existed)) return {nullptr, sec_err};
    return {kv, x::errors::NIL};
}

x::errors::Error rack::Config::load_persisted_state(x::args::Parser &args) {
    const auto [path, path_err] = get_persisted_state_path(args);
    if (path_err) return path_err;
    // On Linux, the state file has its own directory in the state directory.
    const auto dir = fs::path(path).parent_path();
    this->state_dir = dir == state::machine_file_dir() ? state::machine_dir() : dir;
    auto [kv, open_err] = open_kv(args);
    if (open_err) return open_err;

    std::string conn = "{}";
    const auto c_err = kv->get("conn_params", conn);
    if (c_err && !c_err.matches(x::errors::NOT_FOUND)) return c_err;
    auto conn_parser = x::json::Parser(upgrade_conn_params(conn));
    this->connection.override(conn_parser);

    std::string remote_info = "{}";
    const auto r_err = kv->get("remote_info", remote_info);
    if (r_err && !r_err.matches(x::errors::NOT_FOUND)) return r_err;
    auto remote_parser = x::json::Parser(remote_info);
    this->remote_info.override(remote_parser);

    return x::errors::NIL;
}

x::errors::Error rack::Config::save_conn_params(
    x::args::Parser &args,
    const synnax::Config &conn_params
) {
    auto [kv, err] = open_kv(args);
    if (err) return err;
    return kv->set("conn_params", conn_params.to_json().dump());
}

x::errors::Error
rack::Config::save_api_key(x::args::Parser &args, const synnax::Config &conn) {
    auto [kv, err] = open_kv(args);
    if (err) return err;
    auto params = conn.to_json();
    params.erase("username");
    params.erase("password");
    return kv->set("conn_params", params.dump());
}

x::errors::Error
rack::Config::save_remote_info(x::args::Parser &args, const RemoteInfo &remote_info) {
    auto [kv, err] = open_kv(args);
    if (err) return err;
    return kv->set("remote_info", remote_info.to_json().dump());
}

std::pair<FIPSMode, x::errors::Error> rack::Config::load_fips(x::args::Parser &args) {
    Config cfg;
    if (auto err = cfg.load_persisted_state(args)) return {{}, err};
    auto [kv, kv_err] = open_kv(args);
    if (kv_err) return {{}, kv_err};
    FIPSMode mode{.state_dir = cfg.state_dir};
    std::string saved;
    const auto get_err = kv->get(FIPS_KEY, saved);
    if (get_err && !get_err.matches(x::errors::NOT_FOUND)) return {{}, get_err};
    if (!get_err) {
        mode.enabled = saved == "true";
        mode.source = "synnax-driver install";
    }
    x::env::Parser env(ENV_PREFIX);
    if (const auto value = env.field("fips", std::optional<bool>())) {
        mode.enabled = value;
        mode.source = ENV_PREFIX + "FIPS";
    }
    if (env.error()) return {{}, env.error()};
    if (const auto value = args.toggle("fips")) {
        mode.enabled = value;
        mode.source = "--fips";
    }
    return {mode, args.error()};
}

x::errors::Error rack::Config::save_fips(x::args::Parser &args, const bool enabled) {
    auto [kv, err] = open_kv(args);
    if (err) return err;
    return kv->set(FIPS_KEY, enabled ? "true" : "false");
}

x::errors::Error rack::Config::clear_persisted_state(x::args::Parser &args) {
    auto [kv, err] = open_kv(args);
    if (err) return err;
    if (const auto d1_err = kv->del("conn_params")) return d1_err;
    if (const auto d2_err = kv->del("remote_info")) return d2_err;
    return x::errors::NIL;
}
}
