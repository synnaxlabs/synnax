// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <charconv>
#include <cstdlib>
#include <tuple>

#include "absl/log/log.h"

#include "client/cpp/connection/checker.h"
#include "freighter/cpp/grpc/grpc.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/fs/fs.h"
#include "x/cpp/os/os.h"

#include "driver/curl/curl.h"
#include "driver/rack/rack.h"
#include "driver/version/version.h"

namespace driver::rack {
namespace {
const std::string API_KEY_NAME = "synnax-driver";

/// @brief returns the cluster key that a connectivity check reports, or the error of a
/// check that did not reach the Core.
std::pair<x::uuid::UUID, x::errors::Error>
parse_cluster_key(const synnax::connection::State &state) {
    if (state.status != synnax::connection::Status::CONNECTED)
        return {x::uuid::UUID(), state.error};
    return x::uuid::UUID::parse(state.cluster_key);
}

/// @brief returns the key of the rack that the subject names, and false when the
/// subject is not a rack.
std::pair<synnax::rack::Key, bool> parse_rack_key(const synnax::resource::ID &subject) {
    synnax::rack::Key key = 0;
    const auto *end = subject.key.data() + subject.key.size();
    if (subject.type != synnax::rack::TYPE_RESOURCE_ID.type ||
        std::from_chars(subject.key.data(), end, key).ptr != end)
        return {0, false};
    return {key, true};
}

/// @brief returns the rack that the API key logs in as and the cluster key of the Core
/// of conn. The rack key is 0 when the Core rejects the key or the key logs in as
/// another subject.
std::pair<RemoteInfo, x::errors::Error>
retrieve_key_rack(synnax::Config conn, const std::string &api_key) {
    conn.api_key = api_key;
    conn.username.clear();
    conn.password.clear();
    const auto client = synnax::Synnax(conn);
    if (const auto err = client.auth->authenticate()) {
        if (err.matches(synnax::auth::ERR_INVALID_CREDENTIALS))
            return {RemoteInfo{}, x::errors::NIL};
        return {RemoteInfo{}, err};
    }
    const auto [rack_key, is_rack] = parse_rack_key(
        client.auth->current_session().subject
    );
    if (!is_rack) return {RemoteInfo{}, x::errors::NIL};
    const auto [cluster_key, err] = parse_cluster_key(client.connectivity->check());
    return {RemoteInfo{.rack_key = rack_key, .cluster_key = cluster_key}, err};
}

std::pair<synnax::rack::Rack, x::errors::Error>
create_rack(const synnax::Synnax &client) {
    const auto [host_name, ok] = x::os::get_hostname();
    return client.racks.create(host_name);
}
}

x::errors::Error Config::enroll() {
    const auto client = synnax::Synnax(this->connection);
    if (const auto err = client.auth->authenticate()) return err;
    const auto [cluster_key, key_err] = parse_cluster_key(client.connectivity->check());
    if (key_err) return key_err;
    // A stop waits for these calls, as one that it cuts could leave a rack or a key
    // that nothing uses.
    auto creator_cfg = this->connection;
    creator_cfg.canceler = this->cancelers.closing;
    const auto creator = synnax::Synnax(creator_cfg, {}, client.auth);
    std::pair<synnax::rack::Rack, x::errors::Error> res;
    bool created = false;
    if (this->remote_info.rack_key != 0 &&
        this->remote_info.cluster_key == cluster_key) {
        res = client.racks.retrieve(this->remote_info.rack_key);
        if (res.second.matches(x::errors::NOT_FOUND)) {
            LOG(INFO) << "rack " << this->remote_info.rack_key
                      << " not found. Creating a new rack";
            res = create_rack(creator);
            created = true;
        }
    } else {
        res = create_rack(creator);
        created = true;
    }
    if (res.second) return res.second;
    auto [key, create_err] = creator.api_keys.create(
        API_KEY_NAME,
        synnax::rack::resource_id(res.first.key)
    );
    if (create_err) {
        // A retry creates another rack, so remove the one no key logs in as.
        if (created)
            if (const auto del_err = creator.racks.del(res.first.key))
                LOG(WARNING) << "failed to remove rack " << res.first.key << ": "
                             << del_err;
        if (!create_err.matches(synnax::auth::ERR_ACCESS_DENIED)) return create_err;
        if (!created) this->rack = res.first;
        return x::errors::Error(
            create_err,
            "User " + this->connection.username +
                " cannot create an API key for rack " + std::to_string(res.first.key) +
                ". Run synnax-driver login as a user that can create and update "
                "racks, or create an API key for the rack in the Console and set it "
                "as api_key in the Driver configuration."
        );
    }
    this->rack = res.first;
    this->remote_info = {.rack_key = 0, .cluster_key = cluster_key};
    this->connection.api_key = key.token;
    this->connection.username.clear();
    this->connection.password.clear();
    return x::errors::NIL;
}

std::pair<Config, x::errors::Error>
Config::log_in(x::args::Parser &args, const synnax::Config &conn) {
    Config cfg;
    if (auto err = cfg.load_persisted_state(args)) return {cfg, err};
    const auto &saved = cfg.connection;
    if (!saved.api_key.empty()) {
        // Each client applies the TLS environment, so the comparison does too.
        auto conn_pair = conn;
        if (auto err = conn_pair.override_tls_default()) return {cfg, err};
        auto saved_pair = saved;
        if (auto err = saved_pair.override_tls_default()) return {cfg, err};
        const auto [conn_tls, conn_err] = conn_pair.tls();
        if (conn_err) return {cfg, conn_err};
        const auto [saved_tls, saved_err] = saved_pair.tls();
        if (saved_err) return {cfg, saved_err};
        // Only the Core that issued the saved key may receive it, and never in
        // plaintext when the key was saved with TLS.
        if (saved.host == conn.host && saved.port == conn.port &&
            (conn_tls.enabled || !saved_tls.enabled)) {
            const auto [info, err] = retrieve_key_rack(conn, saved.api_key);
            if (err) return {cfg, err};
            if (info.rack_key != 0) cfg.remote_info = info;
        } else
            LOG(WARNING) << "the saved API key is for " << saved.address()
                         << (saved_tls.enabled ? " with TLS" : "")
                         << ", so login does not send it to " << conn.address()
                         << " and does not keep the rack of that key";
    }
    cfg.connection = conn;
    if (auto err = cfg.enroll()) return {cfg, err};
    if (auto err = save_api_key(args, cfg.connection)) return {cfg, err};
    return {cfg, save_remote_info(args, cfg.remote_info)};
}

x::errors::Error Config::load_remote() {
    const auto client = synnax::Synnax(this->connection);
    if (const auto err = client.auth->authenticate()) return err;
    const auto core = client.connectivity->check();
    const auto [cluster_key, key_err] = parse_cluster_key(core);
    if (key_err) return key_err;
    const auto subject = client.auth->current_session().subject;
    synnax::rack::Key rack_key = this->remote_info.rack_key;
    bool is_rack = true;
    if (!this->connection.api_key.empty())
        std::tie(rack_key, is_rack) = parse_rack_key(subject);
    if (!is_rack)
        return x::errors::Error(
            x::errors::VALIDATION,
            "the API key logs in as " + subject.type + " " + subject.key +
                ", not a rack. Run 'synnax-driver login' to create a key for a rack"
        );
    auto [rack, err] = client.racks.retrieve(rack_key);
    if (err) return err;
    this->rack = rack;
    this->rack.version = driver::version::get();
    this->remote_info.cluster_key = cluster_key;
    if (!synnax::connection::versions_compatible(
            driver::version::get(),
            core.node_version
        ))
        this->incompatible_core_version = core.node_version;
    // A config can name an integration that this build leaves out.
    const auto built = built_integrations();
    this->rack.integrations.clear();
    for (const auto &i: this->integrations)
        if (std::ranges::find(built, i) != built.end())
            this->rack.integrations.push_back(i);
    // Written before the integrations, so no client that sees them takes the running
    // status of the last Driver process for this one.
    synnax::rack::Status starting{
        .name = this->rack.name,
        .variant = synnax::status::VARIANT_LOADING,
        .message = STARTING_MSG,
        .description = "The Driver does not take commands yet.",
        .time = x::telem::Timestamp::now(),
        .details = synnax::rack::StatusDetails{.running = false},
        .owner = synnax::rack::resource_id(this->rack.key),
    };
    if (const auto status_err = client.statuses.set(starting)) return status_err;
    return client.racks.dispatch(
        this->rack.key,
        {
            synnax::rack::set({.path = {"version"}, .value = driver::version::get()}),
            synnax::rack::set(
                {.path = {"integrations"}, .value = this->rack.integrations}
            ),
        }
    );
}

namespace {
/// @returns CORE_CHANGED when core is not cluster, or the error of the check that gave
/// core.
x::errors::Error
match_cluster(const synnax::connection::State &core, const x::uuid::UUID &cluster) {
    const auto [cluster_key, err] = parse_cluster_key(core);
    if (err) return err;
    if (cluster_key == cluster) return x::errors::NIL;
    return x::errors::Error(
        CORE_CHANGED,
        "the Core is now cluster " + cluster_key.to_string() + ", not " +
            cluster.to_string() +
            ". The Driver stops so that it can start again on the new cluster"
    );
}
}

x::errors::Error
check_cluster(const synnax::Synnax &client, const x::uuid::UUID &cluster) {
    return match_cluster(client.connectivity->check(), cluster);
}

x::errors::Error
Config::check_core(const synnax::Synnax &client, const Compatible &compatible) const {
    const auto core = client.connectivity->check();
    if (const auto err = match_cluster(core, this->remote_info.cluster_key)) return err;
    const bool incompatible = !compatible(core.node_version);
    if (incompatible == this->incompatible_core_version.has_value())
        return x::errors::NIL;
    if (incompatible)
        return x::errors::Error(
            NEEDS_UPDATE,
            "Core " + core.node_version + " runs another minor than Driver " +
                std::string(driver::version::get()) + "."
        );
    return x::errors::Error(
        CORE_CHANGED,
        "the Core now runs version " + core.node_version +
            ". The Driver stops so that it can start again for this version"
    );
}

std::string
update_advice(const bool updatable, const std::optional<update::Failure> &failure) {
    std::string advice = updatable
                           ? "Right-click the Driver in the Devices toolbar of "
                             "the Console, and select Update or restart."
                           : "Install the Driver release that matches the Core, "
                             "then restart the Driver.";
    if (!failure.has_value()) return advice;
    return failure->message + ": " + failure->description + " " + advice;
}

std::pair<update::Source, x::errors::Error> Config::update_source() const {
    // The client applies the same default to its own copy.
    auto conn = this->connection;
    if (const auto err = conn.override_tls_default()) return {{}, err};
    const auto [tls, tls_err] = conn.tls();
    if (tls_err) return {{}, tls_err};
    update::Source source{
        .url = (tls.enabled ? "https://" : "http://") +
               curl::authority(conn.host, conn.port),
    };
    auto roots = tls.ca_cert;
    if (const auto *const path = std::getenv(
            freighter::grpc::priv::ROOTS_FILE_ENV.c_str()
        );
        roots.empty() && path != nullptr)
        roots = path;
    if (!tls.enabled || roots.empty()) return {source, x::errors::NIL};
    auto [pem, err] = x::fs::read_file(roots);
    source.tls.certificate_authority = std::move(pem);
    return {source, err};
}
}
