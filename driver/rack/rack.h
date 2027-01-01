// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once
#include "driver/arc/arc.h"
#include "driver/rack/key/key.h"

#ifdef _WIN32
#include <windows.h>
#include <winsock2.h>
#endif

#include <algorithm>
#include <chrono>
#include <cmath>
#include <condition_variable>
#include <filesystem>
#include <functional>
#include <iterator>
#include <memory>
#include <mutex>
#include <optional>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/auth/auth.h"
#include "client/cpp/errors/errors.h"
#include "client/cpp/rack/types.gen.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/args/args.h"
#include "x/cpp/log/log.h"
#include "x/cpp/telem/size.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/thread/rt/rt.h"
#include "x/cpp/uuid/uuid.h"

#ifndef SYNNAX_NILINUXRT
#include "driver/modbus/modbus.h"
#endif

#include "driver/bypass/outage.h"
#include "driver/common/common.h"
#include "driver/common/sample_clock.h"
#include "driver/ethercat/ethercat.h"
#include "driver/file/file.h"
#include "driver/http/http.h"
#include "driver/labjack/names.h"
#include "driver/log/log.h"
#include "driver/logix/names.h"
#include "driver/opcua/opcua.h"
#include "driver/rack/status/status.h"
#include "driver/serial/serial.h"
#include "driver/spool/drainer.h"
#include "driver/spool/spool.h"
#include "driver/task/task.h"
#include "driver/tcp/tcp.h"
#include "driver/udp/udp.h"
#include "driver/update/prepare.h"
#include "driver/update/updater.h"
#include "driver/websocket/websocket.h"

namespace driver::rack {
/// @brief the persisted state file or its directory cannot be used safely, such as
/// when either is a symbolic link.
inline const x::errors::Error STATE_ERROR = x::errors::SY.sub("driver").sub("state");
/// @brief the Core is now another cluster, or became compatible with this Driver. The
/// Driver must start again to load it.
inline const x::errors::Error CORE_CHANGED = x::errors::SY.sub("driver").sub(
    "core_changed"
);
/// @brief the Core now runs another minor than this Driver, which started on a
/// compatible Core.
inline const x::errors::Error NEEDS_UPDATE = x::errors::SY.sub("driver").sub(
    "needs_update"
);

/// @brief the Driver stops, and its service starts it again.
inline const x::errors::Error RESTARTING = x::errors::SY.sub("driver").sub(
    "restarting"
);
/// @brief the message of the rack status from the login of a Driver process until its
/// first heartbeat. Only this status of a rack has the loading variant.
const std::string STARTING_MSG = "Driver is starting";

/// @brief the message of the rack status while the Core runs another minor.
const std::string NEEDS_UPDATE_MSG = "Driver needs an update";

/// @returns what a person does about a Core that runs another minor than the Driver.
/// @param updatable whether the Driver can replace itself.
/// @param failure why the Driver could not update itself, if it tried.
[[nodiscard]] std::string update_advice(
    bool updatable,
    const std::optional<update::Failure> &failure = std::nullopt
);

/// @brief returns true when this Driver can work with a Core of the given version.
using Compatible = std::function<bool(const std::string &core_version)>;

/// @brief the directory in the state directory that holds OPC UA certificates. The
/// Linux service user owns it.
const std::string OPCUA_STATE_DIR = "opcua";

/// @brief the directory in the state directory that holds the files the Driver writes
/// as it runs. The Linux service user owns it.
const std::string DATA_DIR = "data";

/// @brief the directory in the data directory that holds the outbox.
const std::string OUTBOX_DIR = "outbox";

/// @brief the directory in the data directory that holds the spool.
const std::string SPOOL_DIR = "spool";

/// @brief the message of the rack status when the spool cannot open.
const std::string SPOOL_FAILURE_MSG = "Failed to open spool";

/// @brief returns the warning of a spool in dir that err kept from opening.
status::Health
spool_failure(const std::filesystem::path &dir, const x::errors::Error &err);

/// @brief returns the warning of a spool in dir whose drainer lost frames, segments,
/// or samples of deleted or uncontrolled channels, or whose segments the spool set
/// aside. It also describes the cut bytes of segments that a crash or a power loss
/// damaged, so this warning keeps them.
status::Health spool_lost(
    const std::filesystem::path &dir,
    const spool::Losses &lost,
    const std::vector<spool::BadSegment> &bad,
    std::uint64_t cut
);

/// @brief returns the warning of a spool in dir that cut bytes of segments that a
/// crash or a power loss damaged.
status::Health spool_cut(const std::filesystem::path &dir, std::uint64_t bytes);

/// @brief the message of the rack status when the outbox cannot open.
const std::string OUTBOX_FAILURE_MSG = "Failed to open outbox";

/// @brief the message of the rack status when the outbox cannot send.
const std::string OUTBOX_STUCK_MSG = "Outbox stuck";

/// @brief the message of the rack status when the outbox fails to write to its disk.
const std::string OUTBOX_WRITE_MSG = "Failed to write to outbox";

/// @brief the message of the rack status when the outbox deleted calls of another
/// cluster.
const std::string OUTBOX_LOST_MSG = "Dropped Arc statuses and range changes";

/// @brief the message of the rack status when the Arc status keys file has a fault.
const std::string KEYS_WARNING_MSG = "Fault in Arc status keys file";

/// @brief returns the warning of status keys at path that err kept from loading or
/// from removing their temp files.
status::Health
keys_warning(const std::filesystem::path &path, const x::errors::Error &err);

/// @brief returns the warning of an outbox in dir whose first call failed with err for
/// stuck_after.
status::Health outbox_stuck(
    const std::filesystem::path &dir,
    const x::telem::TimeSpan &stuck_after,
    const x::errors::Error &err
);

/// @brief returns the warning of an outbox in dir that failed to write a call to its
/// disk with err.
status::Health
outbox_write_failed(const std::filesystem::path &dir, const x::errors::Error &err);

/// @brief returns the warning of an outbox that deleted calls of another cluster.
status::Health outbox_lost(std::uint64_t calls);

/// @brief returns the error that tells the user why the outbox in dir cannot open and
/// what to do. It matches err.
x::errors::Error
outbox_failure(const std::filesystem::path &dir, const x::errors::Error &err);

/// @brief the flag that selects the state of the computer, which the Driver service
/// reads, over the state of the user.
const std::string MACHINE_STATE_FLAG = "--machine-state";

/// @brief the shortest keepalive time that a Core accepts. A Core closes a connection
/// that pings more often.
const x::telem::TimeSpan MIN_KEEPALIVE_TIME = 5 * x::telem::SECOND;

/// @brief the longest keepalive time or timeout. gRPC takes them as an int of
/// milliseconds.
const x::telem::TimeSpan MAX_KEEPALIVE = 24 * x::telem::DAY;

struct RemoteInfo {
    /// @brief a saved rack that still needs enrollment. It is saved again only while
    /// the Driver cannot enroll it.
    synnax::rack::Key rack_key = 0;
    x::uuid::UUID cluster_key;

    template<typename Parser>
    void override(Parser &p) {
        this->rack_key = p.field("rack_key", this->rack_key);
        auto [ck, ck_err] = x::uuid::UUID::parse(
            p.field("cluster_key", this->cluster_key.to_string())
        );
        if (ck_err)
            p.field_err("cluster_key", ck_err);
        else
            this->cluster_key = ck;
    }

    [[nodiscard]] x::json::json to_json() const {
        x::json::json j = {{"cluster_key", this->cluster_key.to_string()}};
        if (this->rack_key != 0) j["rack_key"] = this->rack_key;
        return j;
    }
};

/// @brief how the Driver retries a transient Core error.
struct RetryConfig {
    /// @brief how long the Driver retries a transient Core error before its first run.
    /// It then exits. Zero retries with no limit. After the first run, it retries with
    /// no limit.
    x::telem::TimeSpan startup_timeout = 3 * x::telem::HOUR;

    template<typename Parser>
    void override(Parser &p) {
        const auto startup_timeout = x::telem::span_field(
            p,
            "startup_timeout",
            this->startup_timeout,
            x::telem::SECOND
        );
        if (startup_timeout < x::telem::TimeSpan::ZERO())
            p.field_err("startup_timeout", "must be zero or more seconds");
        else
            this->startup_timeout = startup_timeout;
    }
};

/// @brief returns the integrations that this platform's build adds to the ones every
/// build has. Each platform defines it in its own source.
std::vector<std::string> platform_integrations();

/// @brief returns the integrations that this build runs. A config runs each of them
/// unless it names its own.
inline std::vector<std::string> built_integrations() {
    std::vector<std::string> integrations = {
        opcua::INTEGRATION_NAME,
        arc::INTEGRATION_NAME,
        ethercat::INTEGRATION_NAME,
        http::INTEGRATION_NAME,
        file::INTEGRATION_NAME,
        logix::INTEGRATION_NAME,
        serial::INTEGRATION_NAME,
        tcp::INTEGRATION_NAME,
        udp::INTEGRATION_NAME,
        websocket::INTEGRATION_NAME
    };
    std::ranges::copy(platform_integrations(), std::back_inserter(integrations));
#ifndef SYNNAX_NILINUXRT
    integrations.push_back(labjack::INTEGRATION_NAME);
    integrations.push_back(modbus::INTEGRATION_NAME);
#endif
    return integrations;
}

/// @brief checks the integrations that field of parser names, or fallback when the
/// field is not set. A value that is no integration binds an error that lists the valid
/// values. An integration that this build does not run binds an error that lists the
/// supported ones, unless ignore_unbuilt is true: then it is left out, with a warning
/// if warn is true. Returns the values that this build runs.
template<typename Parser>
std::vector<std::string> check_integrations(
    Parser &parser,
    const std::string &field,
    const std::vector<std::string> &fallback,
    const bool ignore_unbuilt = false,
    const bool warn = true
) {
    const auto values = parser.field(field, fallback);
    const auto built = built_integrations();
    const auto join = [](const auto &list) {
        std::string joined;
        for (const auto &i: list) {
            if (!joined.empty()) joined += ", ";
            joined += i;
        }
        return joined;
    };
    std::vector<std::string> runs;
    for (const auto &v: values)
        if (!::synnax::rack::is_integration(v))
            parser.field_err(
                field,
                "\"" + v + "\" is not an integration. Valid: " +
                    join(::synnax::rack::INTEGRATION_VALUES)
            );
        else if (std::ranges::find(built, v) != built.end())
            runs.push_back(v);
        else if (ignore_unbuilt) {
            if (warn)
                LOG(WARNING) << "[driver] ignoring the " << v << " integration in "
                             << field << ", which this Driver does not support";
        } else
            parser.field_err(
                field,
                "this Driver does not support the \"" + v +
                    "\" integration. Supported: " + join(built)
            );
    return runs;
}

/// @brief ends the Core calls of a Driver that stops. A null canceler ends none.
struct Cancelers {
    /// @brief ends each call as the stop begins, so the tasks stop at once.
    std::shared_ptr<freighter::Canceler> calls;
    /// @brief ends the calls that a stop gives time to finish: the last task statuses,
    /// the send of the outbox in progress, an enrollment, and the logout.
    std::shared_ptr<freighter::Canceler> closing;
};

/// @brief how long a stop gives the calls of Cancelers::closing.
const x::telem::TimeSpan CLOSING_TIME = 3 * x::telem::SECOND;
/// @brief the least time that a stop gives the calls of Cancelers::closing once the
/// tasks stopped.
const x::telem::TimeSpan MIN_CLOSING_TIME = 1 * x::telem::SECOND;

/// @brief returns when a stop that began at stop ends the calls of Cancelers::closing,
/// given when its tasks stopped.
std::chrono::steady_clock::time_point closing_deadline(
    std::chrono::steady_clock::time_point stop,
    std::chrono::steady_clock::time_point tasks_stopped
);

/// @brief the configuration information necessary for running the driver. See
/// resolve for the sources it loads, in increasing order of priority.
struct Config {
    /// @brief the rack the driver runs as. It is the subject of the driver's API key.
    synnax::rack::Rack rack;
    /// @brief important info used to determine the identity of the driver when
    /// connecting to a cluster. This is cached on the local file system to compare
    /// and contrast.
    RemoteInfo remote_info;
    /// @brief timing options for tasks in the driver.
    common::TimingConfig timing;
    /// @brief configuration for the task manager.
    task::ManagerConfig manager;
    /// @brief how the Driver retries a transient Core error.
    RetryConfig retry;
    /// @brief how tasks hold frames for the Core while it is slow or unreachable.
    bypass::OutageConfig outage;
    /// @brief settings of the Arc integration.
    arc::Config arc;
    /// @brief connection parameters to the Synnax cluster.
    synnax::Config connection;
    /// @brief what ends the Core calls of the Driver as it stops. Set by load.
    Cancelers cancelers;
    /// @brief the settings of the outbox. The rack sets its directory and client.
    outbox::Config outbox;
    /// @brief the settings of the spool. The rack sets its directory.
    spool::Config spool;
    /// @brief the encoded frame bytes that the drainer of the spool sends to the Core
    /// before each commit.
    std::uint64_t spool_commit_size = spool::DEFAULT_COMMIT_BYTES;
    /// @brief the most status names whose key the Driver keeps across restarts.
    std::size_t status_keys = arc::status::DEFAULT_MAX_KEYS;
    /// @brief whether the API key in connection came from the persisted state, where
    /// the Driver can save the key that replaces it.
    bool api_key_persisted = false;
    /// @brief settings for the renewal of the API key.
    key::Config key_renewal;
    /// @brief the list of integrations enabled for the driver.
    std::vector<std::string> integrations;
    /// @brief the state directory of the Driver. Integrations keep their own files,
    /// such as certificates, inside it.
    std::filesystem::path state_dir;
    /// @brief the folder of the rack's file secrets and certificate keys. Empty when
    /// none is set. The file browser gives only the names of what it holds.
    std::filesystem::path secrets_dir;
    /// @brief the version of the Core when it runs another minor than this Driver. The
    /// Driver then starts no tasks. Set by load_remote.
    std::optional<std::string> incompatible_core_version;
    /// @brief what a person does about a Core that runs another minor. Set by
    /// Rack::run.
    std::string update_advice = rack::update_advice(false);
    /// @brief the error that kept the outbox from opening, from outbox_failure. The
    /// rack status reports it. Set by Rack::run.
    x::errors::Error outbox_err;
    /// @brief the warning of a spool that failed to open or lost frames, which the
    /// rack status reports.
    std::shared_ptr<status::Alert> spool_alert = std::make_shared<status::Alert>();
    /// @brief what the rack status needs while the rack holds the Core calls of tasks.
    /// Rack::run sets its client.
    status::Hold hold;
    /// @brief the warning of a stuck outbox, which the rack status reports.
    std::shared_ptr<status::Alert> outbox_alert = std::make_shared<status::Alert>();
    /// @brief the warning of an outbox that holds calls a failed write left only in
    /// memory, which the rack status reports.
    std::shared_ptr<status::Alert>
        outbox_write_alert = std::make_shared<status::Alert>();
    /// @brief the warning of an outbox that deleted calls of another cluster, which the
    /// rack status reports.
    std::shared_ptr<status::Alert>
        outbox_lost_alert = std::make_shared<status::Alert>();
    /// @brief the warning of a fault in the status keys file, which the rack status
    /// reports until a key saves.
    std::shared_ptr<status::Alert> keys_alert = std::make_shared<status::Alert>();
    /// @brief the warning of an API key that expires soon or failed to renew, which
    /// the rack status reports.
    std::shared_ptr<status::Alert> api_key_alert = std::make_shared<status::Alert>();
    /// @brief the keys of resolved Arc status sets, or the error that kept them from
    /// loading. Set by open_outbox, which removes their temp files only once it holds
    /// the outbox lock.
    std::pair<std::shared_ptr<arc::status::Keys>, x::errors::Error> status_keys_store;

    /// @brief returns a new task factory to use for creating tasks in the task manager.
    /// Give it the same client as the task manager. With an incompatible Core, the
    /// factory runs only the rack status, which reports the mismatch, and refuses every
    /// other task.
    [[nodiscard]] std::unique_ptr<task::Factory> new_factory(
        const std::shared_ptr<synnax::Synnax> &client,
        const std::shared_ptr<x::thread::rt::Manager> &rt_manager
    ) const;

    /// @brief returns a new Synnax client using the stored connection parameters.
    /// @param middleware runs on the calls of the client.
    /// @param login the auth of another client, whose session the new one shares. Null
    /// logs in with the connection.
    [[nodiscard]] std::shared_ptr<synnax::Synnax> new_client(
        const std::vector<std::shared_ptr<freighter::Middleware>> &middleware = {},
        const std::shared_ptr<synnax::auth::Middleware> &login = nullptr
    ) const {
        return std::make_shared<synnax::Synnax>(this->connection, middleware, login);
    }

    /// @brief whether the Driver logs in to the Core as its rack: a standalone Driver
    /// with an API key. Only then does it send its log lines and take updates. An
    /// embedded Driver uses the log and the release of its Core.
    [[nodiscard]] bool logs_in_as_rack() const {
        return !this->rack.embedded && !this->connection.api_key.empty();
    }

    /// @brief returns where the Driver downloads its releases: the Core of the
    /// connection, checked against the same certificates.
    [[nodiscard]] std::pair<update::Source, x::errors::Error> update_source() const;

    /// @brief returns true if the integration with the given name is enabled.
    [[nodiscard]] bool integration_enabled(const std::string &i) const;

    friend std::ostream &operator<<(std::ostream &os, const Config &cfg) {
        os << "configuration:\n"
           << cfg.connection << "\n"
           << cfg.timing << "\n"
           << cfg.manager << "\n"
           << "  " << x::log::SHALE() << "keepalive time" << x::log::RESET() << ": "
           << x::telem::TimeSpan(cfg.connection.keepalive.time).seconds() << "s\n"
           << "  " << x::log::SHALE() << "keepalive timeout" << x::log::RESET() << ": "
           << x::telem::TimeSpan(cfg.connection.keepalive.timeout).seconds() << "s\n"
           << "  " << x::log::SHALE() << "outbox size" << x::log::RESET() << ": "
           << cfg.outbox.max_bytes << " bytes\n"
           << "  " << x::log::SHALE() << "outbox send timeout" << x::log::RESET()
           << ": " << cfg.outbox.send_timeout.seconds() << "s\n"
           << "  " << x::log::SHALE() << "outbox stuck after" << x::log::RESET() << ": "
           << cfg.outbox.stuck_after.seconds() << "s\n"
           << cfg.key_renewal << "\n"
           << "  " << x::log::SHALE() << "spool size" << x::log::RESET() << ": "
           << cfg.spool.cap << " bytes\n"
           << cfg.outage << "\n"
           << "  " << x::log::SHALE() << "enabled integrations" << x::log::RESET()
           << ": ";
        for (size_t i = 0; i < cfg.integrations.size(); ++i) {
            os << cfg.integrations[i];
            if (i < cfg.integrations.size() - 1) os << ", ";
        }
        return os;
    }

    /// @brief builds the configuration from defaults, persisted state, the config file,
    /// the environment, and command line arguments, each overriding the last. Does not
    /// reach the Core. On error, returns the configuration built so far.
    static std::pair<Config, x::errors::Error>
    resolve(x::args::Parser &parser, x::breaker::Breaker &breaker) {
        rack::Config cfg{
            .connection =
                {
                    .host = "localhost",
                    .port = 9090,
                    .username = "",
                    .password = "",
                },
            .integrations = built_integrations(),
        };
        VLOG(1) << "loading configuration from persisted state";
        if (const auto err = cfg.load_persisted_state(parser)) return {cfg, err};
        // A key from a later source wins, and the Driver cannot save a new key there.
        const auto persisted_key = cfg.connection.api_key;
        cfg.connection.api_key.clear();
        VLOG(1) << "loading configuration from config file";
        if (const auto err = cfg.load_config_file(parser, breaker)) return {cfg, err};
        VLOG(1) << "loading configuration from environment";
        if (const auto err = cfg.load_env()) return {cfg, err};
        VLOG(1) << "loading configuration from command line";
        if (const auto err = cfg.load_args(parser)) return {cfg, err};
        if (const auto err = cfg.validate_outbox()) return {cfg, err};
        if (cfg.connection.api_key.empty() && !persisted_key.empty()) {
            cfg.connection.api_key = persisted_key;
            cfg.api_key_persisted = true;
        }
        cfg.resolve_credentials(breaker.retry_count() == 0);
        return {cfg, x::errors::NIL};
    }

    /// @brief makes the API key win over a username and password, warning when it
    /// drops them if warn is true. Without a key, a missing username defaults to
    /// "synnax".
    void resolve_credentials(const bool warn) {
        auto &conn = this->connection;
        if (!conn.api_key.empty()) {
            if (warn && (!conn.username.empty() || !conn.password.empty()))
                LOG(WARNING) << "an API key is set, so the username and password "
                                "are ignored. Remove them from the configuration";
            conn.username.clear();
            conn.password.clear();
            return;
        }
        if (conn.username.empty()) conn.username = "synnax";
    }

    /// @brief builds the configuration as resolve does, then enrolls the Driver when it
    /// has no API key, and loads its rack from the Core. Returns a validation error
    /// when there is no API key and no password to enroll with.
    /// @param cancelers ends the Core calls of the load, and of each client that the
    /// configuration then creates.
    static std::pair<Config, x::errors::Error> load(
        x::args::Parser &parser,
        x::breaker::Breaker &breaker,
        const Cancelers &cancelers = {}
    ) {
        auto [cfg, err] = resolve(parser, breaker);
        if (err) return {cfg, err};
        cfg.cancelers = cancelers;
        cfg.connection.canceler = cancelers.calls;
        if (breaker.retry_count() == 0) LOG(INFO) << cfg;
        if (cfg.connection.api_key.empty()) {
            if (cfg.connection.password.empty())
                return {
                    cfg,
                    x::errors::Error(
                        x::errors::VALIDATION,
                        "No credentials were given. Run 'synnax-driver login', or give "
                        "an API key or a username and password. Set the password with "
                        "--password, SYNNAX_DRIVER_PASSWORD, or connection.password in "
                        "the config file."
                    )
                };
            err = cfg.enroll();
            if (err && cfg.rack.key != 0 &&
                err.matches(synnax::auth::ERR_ACCESS_DENIED))
                LOG(WARNING) << "Failed to enroll Driver. " << err.data()
                             << " Until then, the Driver logs in with the password.";
            else if (err)
                return {cfg, err};
            else {
                if (err = save_api_key(parser, cfg.connection); err) return {cfg, err};
                cfg.api_key_persisted = true;
                LOG(INFO) << x::log::GREEN() << "enrolled rack " << cfg.rack.name
                          << " and saved its API key" << x::log::RESET();
            }
        }
        err = cfg.load_remote();
        if (err) return {cfg, err};
        LOG(INFO) << x::log::BLUE() << "successfully reached cluster at "
                  << cfg.connection.address() << ". Continuing with Driver startup"
                  << x::log::RESET();
        LOG(INFO) << "remote info" << "\n"
                  << x::log::SHALE() << "  rack: " << x::log::RESET() << cfg.rack.name
                  << " (" << cfg.rack.key << ")\n"
                  << x::log::SHALE() << "  cluster: " << x::log::RESET()
                  << cfg.remote_info.cluster_key;
        VLOG(1) << "saving remote info";
        err = Config::save_remote_info(parser, cfg.remote_info);
        VLOG(1) << "saved remote info";
        return {cfg, err};
    }

    /// @brief permanently saves connection parameters to the persisted state file.
    static x::errors::Error
    save_conn_params(x::args::Parser &args, const synnax::Config &conn_params);

    /// @brief saves the connection and its API key to the persisted state file, without
    /// a username or password.
    static x::errors::Error
    save_api_key(x::args::Parser &args, const synnax::Config &conn);

    /// @brief permanently saves the remote info to the persisted state file.
    static x::errors::Error
    save_remote_info(x::args::Parser &args, const RemoteInfo &remote_info);

    static x::errors::Error clear_persisted_state(x::args::Parser &args);

    /// @brief sets the owner and mode of the persisted state without opening it. Only
    /// root commands call it. First, on Linux, it moves the state file from the path of
    /// older Drivers. Without root, it changes no owner or mode. As root on Linux, it
    /// gives the state to the service user. With a --state-file, it changes only that
    /// file. Skips state that does not exist. On Windows, it creates the state
    /// directory for LocalSystem and the administrators alone, and returns an error
    /// when another user owns it.
    static x::errors::Error secure_persisted_state(x::args::Parser &args);

    /// @brief moves the state and OPC UA certificates of the user to the state of the
    /// computer, which the service reads, unless that state exists. Does nothing on
    /// Linux or with a --state-file argument. Requires admin rights.
    static x::errors::Error move_user_state(x::args::Parser &args);

    /// @brief loads the persisted state file, at the --state-file path or the default
    /// state path.
    [[nodiscard]] x::errors::Error load_persisted_state(x::args::Parser &args);

    [[nodiscard]] x::errors::Error
    load_config_file(x::args::Parser &args, x::breaker::Breaker &breaker);

    [[nodiscard]] x::errors::Error load_env();

    /// @brief reads the settings of the outage section, or of the environment, from
    /// p.
    template<typename Parser>
    void override_outage(Parser &p) {
        const auto span = [&p](const std::string &name, const x::telem::TimeSpan &def) {
            const auto s = x::telem::span_field(p, name, def, x::telem::SECOND);
            if (s > x::telem::TimeSpan::ZERO()) return s;
            p.field_err(name, "must be greater than 0");
            return def;
        };
        const auto size = [&p](const std::string &name, const std::uint64_t def) {
            const auto s = x::telem::size_field(
                p,
                name,
                x::telem::Size(static_cast<std::int64_t>(def))
            );
            if (s.bytes() > 0) return static_cast<std::uint64_t>(s.bytes());
            p.field_err(name, "must be greater than 0");
            return def;
        };
        const auto count = [&p](const std::string &name, const std::size_t def) {
            const auto n = p.field(name, static_cast<int64_t>(def));
            if (n <= 0) p.field_err(name, "must be greater than 0");
            return static_cast<std::size_t>(n);
        };
        const auto keepalive = [&p, &span](
                                   const std::string &name,
                                   std::chrono::milliseconds &value,
                                   const x::telem::TimeSpan min,
                                   const std::string &min_err
                               ) {
            const auto v = span(name, x::telem::TimeSpan(value));
            if (v < min)
                p.field_err(name, min_err);
            else if (v > MAX_KEEPALIVE)
                p.field_err(name, "must be at most 24 days");
            else
                value = std::chrono::duration_cast<std::chrono::milliseconds>(
                    v.chrono()
                );
        };
        keepalive(
            "keepalive_time",
            this->connection.keepalive.time,
            MIN_KEEPALIVE_TIME,
            "must be at least 5s, as the Core closes a connection that pings more "
            "often"
        );
        keepalive(
            "keepalive_timeout",
            this->connection.keepalive.timeout,
            x::telem::MILLISECOND,
            "must be at least 1ms"
        );
        this->outbox.max_bytes = size("outbox_size", this->outbox.max_bytes);
        this->outbox.max_calls = count("outbox_max_calls", this->outbox.max_calls);
        this->outbox.max_open_ranges = count(
            "outbox_max_open_ranges",
            this->outbox.max_open_ranges
        );
        this->outbox.max_ends_when_full = count(
            "outbox_max_ends_when_full",
            this->outbox.max_ends_when_full
        );
        const auto max_payload = size("outbox_max_payload", this->outbox.max_payload);
        if (max_payload > journal::MAX_PAYLOAD)
            p.field_err(
                "outbox_max_payload",
                "must be at most " + std::to_string(journal::MAX_PAYLOAD)
            );
        this->outbox.max_payload = static_cast<std::uint32_t>(
            std::min<std::uint64_t>(max_payload, journal::MAX_PAYLOAD)
        );
        const auto share = p.field("outbox_compact_share", this->outbox.compact_share);
        // Double literals, so clang-tidy does not read the bounds as integer bounds.
        if (!std::isfinite(share) || share <= 0.0 || share >= 1.0)
            p.field_err(
                "outbox_compact_share",
                "must be greater than 0 and less than 1"
            );
        this->outbox.compact_share = share;
        this->outbox.segment_calls = count(
            "outbox_segment_calls",
            this->outbox.segment_calls
        );
        this->outbox.send_timeout = span(
            "outbox_send_timeout",
            this->outbox.send_timeout
        );
        this->outbox.retry.base_interval = span(
            "outbox_retry_interval",
            this->outbox.retry.base_interval
        );
        this->outbox.retry.max_interval = span(
            "outbox_max_retry_interval",
            this->outbox.retry.max_interval
        );
        this->outbox.sync_interval = span(
            "outbox_sync_interval",
            this->outbox.sync_interval
        );
        this->outbox.stuck_after = span("outbox_stuck_after", this->outbox.stuck_after);
        this->status_keys = count("outbox_status_keys", this->status_keys);
        this->spool.cap = size("spool_size", this->spool.cap);
        this->spool.min_free = size("spool_min_free", this->spool.min_free);
        this->spool.segment_bytes = size(
            "spool_segment_size",
            this->spool.segment_bytes
        );
        this->spool.sync_bytes = size("spool_sync_size", this->spool.sync_bytes);
        this->spool.sync_interval = span(
            "spool_sync_interval",
            this->spool.sync_interval
        );
        this->spool_commit_size = size("spool_commit_size", this->spool_commit_size);
    }

    [[nodiscard]] x::errors::Error load_args(x::args::Parser &args);

    /// @brief checks the outbox settings against each other, after every source loads.
    /// @returns VALIDATION when one setting is out of range of another.
    [[nodiscard]] x::errors::Error validate_outbox() const {
        if (this->outbox.retry.base_interval > this->outbox.retry.max_interval)
            return {
                x::errors::VALIDATION,
                "outbox_retry_interval must be at most outbox_max_retry_interval"
            };
        if (this->outbox.max_payload > this->outbox.max_bytes)
            return {
                x::errors::VALIDATION,
                "outbox_max_payload must be at most outbox_size"
            };
        return x::errors::NIL;
    }

    /// @brief logs in with the username and password, then creates an API key for the
    /// saved rack that needs enrollment, or for a new rack when there is none. Sets the
    /// key and the rack, and clears the username and password. Returns
    /// synnax::auth::ERR_ACCESS_DENIED when the user cannot create the key, and sets
    /// the rack only if it was saved.
    [[nodiscard]] x::errors::Error enroll();

    /// @brief enrolls with the given connection and saves its API key. It enrolls the
    /// saved rack, or the rack that the saved API key logs in as, so the Driver keeps
    /// that rack and its tasks. It sends the saved key only to the host and port that
    /// the key was saved with, and with TLS when the key was saved with TLS. Returns
    /// the errors of enroll.
    static std::pair<Config, x::errors::Error>
    log_in(x::args::Parser &args, const synnax::Config &conn);

    /// @brief logs in with the API key and loads the rack it logs in as. Without a key,
    /// it logs in with the password and loads the saved rack. Sets the rack status to
    /// STARTING_MSG, then writes the rack with this Driver's version and integrations.
    /// Records an incompatible Core version. Only for the start of a process: the tasks
    /// of a Driver that reconnects still run.
    [[nodiscard]] x::errors::Error load_remote();

    /// @brief checks the Core again with client, after the Driver lost it.
    /// @param compatible returns true when this Driver can work with a Core of the
    /// given version.
    /// @returns NEEDS_UPDATE when the Core became incompatible,
    /// CORE_CHANGED when the Core is now another cluster or became compatible, or the
    /// error of a check that failed.
    [[nodiscard]] x::errors::Error
    check_core(const synnax::Synnax &client, const Compatible &compatible) const;
};

/// @brief clears the persisted state file, removing all cached information.
x::errors::Error clear_persisted_state();

/// @returns whether the rack waits out err. A run only reopens the task manager stream,
/// which is safe to send twice, so a reconnecting rack also waits out an interrupted
/// error. An enrollment before the first run creates a rack, so it does not.
inline bool waits_out(const x::errors::Error &err, const bool reconnecting) {
    const auto kind = synnax::errors::classify(err);
    return kind == synnax::errors::Kind::TRANSIENT ||
           (reconnecting && kind == synnax::errors::Kind::INTERRUPTED);
}

/// @brief checks that client reaches cluster.
/// @returns CORE_CHANGED when the Core is another cluster, or the error of a check that
/// failed.
x::errors::Error
check_cluster(const synnax::Synnax &client, const x::uuid::UUID &cluster);

/// @brief opens the status keys and the outbox of client in the data directory of cfg,
/// and sets cfg.outbox_err and cfg.status_keys_store. Raises cfg.keys_alert when the
/// keys file has a fault, and cfg.outbox_lost_alert when the outbox deleted calls of
/// another cluster. The outbox sends only while client reaches the cluster of cfg.
/// @returns the outbox, or null when it cannot open. The Driver then runs without it.
std::unique_ptr<outbox::Outbox>
open_outbox(Config &cfg, const std::shared_ptr<synnax::Synnax> &client);

/// @brief the warning that the rack status shows while its task manager waits for the
/// Core. Not safe for concurrent use.
class WaitWarning {
    common::CoreWait wait;
    task::RackWarning warning;

public:
    explicit WaitWarning(const x::telem::TimeSpan delay): wait(delay) {}

    /// @returns the warning to show after a run of the task manager failed with err at
    /// now.
    task::RackWarning
    failed(const x::errors::Error &err, const x::telem::Timestamp now) {
        const auto w = this->wait.failed(err, now);
        this->warning = {.message = w.message, .description = w.description};
        return this->warning;
    }

    /// @returns the warning to show after a run reached the Core at now. It clears once
    /// the run lasts the delay, so a run that fails sooner keeps it without a flicker.
    /// A license warning clears at once.
    task::RackWarning reached(const x::telem::Timestamp now) {
        this->wait.opened(now);
        this->warning.clears_at = this->wait.ends_at();
        return this->warning;
    }
};

/// @brief opens the spool in the data directory of cfg. Raises cfg.spool_alert when it
/// cannot open.
/// @returns the spool, or null when it cannot open. Tasks then drop the frames that the
/// Core cannot take.
std::shared_ptr<spool::Spool> open_spool(const Config &cfg);

/// @brief how the rack waits between its tries to reach the Core. Commands that a Core
/// sends before the rack reaches it again are lost, so the wait stays short however
/// long the outage lasts.
inline const x::breaker::Config DEFAULT_RETRY{
    .name = "driver",
    .base_interval = x::telem::SECOND,
    .max_retries = x::breaker::RETRY_INFINITELY,
    .scale = 1,
    .max_interval = x::telem::SECOND,
    .sparse_logs = true,
};

/// @brief the time between two checks of a Core on another minor.
inline const x::telem::TimeSpan UPDATE_CHECK_INTERVAL = 5 * x::telem::SECOND;

/// @brief rack is the entry point for driver operation. It is responsible for
/// communicating its identity to the Synnax cluster and managing the lifecycle
/// of tasks that are assigned to it.
class Rack {
    std::thread run_thread;
    /// @brief guards task_manager, tasks_stopped, ended, and run_err.
    std::mutex mu;
    /// @brief notified when tasks_stopped or ended changes.
    std::condition_variable cv;
    /// @brief when the run stopped its tasks, or nullopt while they run.
    std::optional<std::chrono::steady_clock::time_point> tasks_stopped;
    /// @brief true once the run ended.
    bool ended = false;
    /// @brief what ends the Core calls of the run. Set by start.
    Cancelers cancelers;
    /// @brief holds the log lines that the Core does not have yet. Null once the loaded
    /// configuration says that the Driver sends none.
    std::unique_ptr<log::Buffer> log = std::make_unique<log::Buffer>();
    std::unique_ptr<task::Manager> task_manager;
    x::breaker::Breaker breaker;
    x::errors::Error run_err = x::errors::NIL;
    /// @brief checks the version of the Core at each check of the Core.
    const Compatible compatible;
    /// @brief the time between two checks of a Core on another minor.
    const x::telem::TimeSpan update_check_interval;
    /// @brief the warning that the rack status shows while the task manager waits.
    WaitWarning wait_warning{task::DEFAULT_CORE_WARNING_DELAY};

    /// @brief shows the warning of err in the rack status once the wait for the Core
    /// has lasted the warning delay, or at once for a license error.
    void warn_while_waiting(const x::errors::Error &err);

    /// @brief records that a task manager run reached the Core. The warning clears
    /// once the run lasts the warning delay.
    void reached_core();

    /// @brief tries once to set the status of the rack with key to stopped. After a
    /// lost Core, the gate of client holds the write, since the Core at that address
    /// can now be another cluster.
    void
    report_stopped(const synnax::status::Client &client, synnax::rack::Key key) const;

    /// @brief returns true if the error cannot be recovered from and the rack
    /// should stop operations and shut down. Calls on_shutdown unless a stop caused
    /// the exit. Waits for a transient error within the retry limit of the breaker,
    /// or with no limit while reconnecting. Waits for no error once expired.
    bool should_exit(
        const x::errors::Error &err,
        const std::function<void()> &on_shutdown,
        bool reconnecting = false,
        bool expired = false
    );

    /// @brief returns the updater of a Driver that logs in as its rack. client reaches
    /// the Core whatever its minor is. The updater reads cfg, which must outlive it.
    std::unique_ptr<update::Updater> new_updater(
        const Config &cfg,
        const std::shared_ptr<synnax::Synnax> &client,
        const std::function<void()> &on_shutdown
    );

    /// @brief ends the run with err, and calls on_shutdown. Does nothing after a stop.
    void end_run(const x::errors::Error &err, const std::function<void()> &on_shutdown);

    /// @brief waits for the run to end, and ends the closing calls once their time is
    /// over.
    void end_closing();

    /// @brief starts the main loop for the rack.
    void run(x::args::Parser &args, const std::function<void()> &on_shutdown);

public:
    /// @brief creates a rack, and starts to collect the log lines of this process for
    /// the Core. The rack backs off from transient Core errors with breaker_config.
    /// Before its first run, it waits within the startup_timeout of its config. After
    /// that, it waits with no limit.
    explicit Rack(const x::breaker::Config &breaker_config = DEFAULT_RETRY);

    /// @brief creates a rack as above that checks the version of the Core with
    /// compatible after each loss of the Core, and again each update_check_interval
    /// while the Core is on another minor.
    Rack(
        const x::breaker::Config &breaker_config,
        Compatible compatible,
        const x::telem::TimeSpan update_check_interval = UPDATE_CHECK_INTERVAL
    ):
        breaker(breaker_config),
        compatible(std::move(compatible)),
        update_check_interval(update_check_interval) {}

    /// @brief destructor ensures thread is properly joined
    ~Rack();

    /// @brief starts the rack.
    /// @param args Parser containing command line arguments
    /// @param on_shutdown Optional callback that will be called if the rack shuts
    /// down prematurely
    void start(x::args::Parser &args, std::function<void()> on_shutdown = nullptr);

    /// @brief stops the rack. The tasks stop at once, whatever the Core does. Frames
    /// and outbox calls that the Core did not take stay on the disk. Returns the error
    /// that stopped the rack before this call, or NIL when the rack was still running.
    x::errors::Error stop();
};
}
