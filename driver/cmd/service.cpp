// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "absl/log/log.h"

#include "x/cpp/args/args.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/log/log.h"

#include "driver/cmd/fips.h"
#include "driver/daemon/daemon.h"
#include "driver/rack/rack.h"

namespace driver::cmd::sub {
int start(x::args::Parser &args);

namespace {
int exec_svc_cmd(
    const std::function<x::errors::Error()> &cmd,
    const std::string &action,
    const std::string &past_tense = ""
) {
    if (const auto err = cmd()) {
        LOG(ERROR) << "Failed to " << action << ": " << err;
        return 1;
    }
    if (!past_tense.empty()) {
        LOG(INFO) << x::log::GREEN() << past_tense << " successfully"
                  << x::log::RESET();
    }
    return 0;
}
}

int internal_start(x::args::Parser &args) {
    daemon::Config config;
    config.callback = [&] { return start(args); };
    return daemon::run(config);
}

int service_start(x::args::Parser &args) {
    return exec_svc_cmd(daemon::start_service, "start", "started");
}

int service_stop(x::args::Parser &args) {
    return exec_svc_cmd(daemon::stop_service, "stop", "stopped");
}

int service_restart(x::args::Parser &args) {
    return exec_svc_cmd(daemon::restart_service, "restart", "restarted");
}

int service_install(x::args::Parser &args) {
    const auto install = [&] {
        // Before the service exists, so it never writes to a directory that another
        // user made.
        if (auto err = rack::Config::secure_persisted_state(args)) return err;
        if (auto err = daemon::install_service()) return err;
        if (auto err = rack::Config::move_user_state(args)) return err;
        // After the move, which does nothing when the computer has a state file.
        if (auto err = install_fips(args)) return err;
        return rack::Config::secure_persisted_state(args);
    };
    return exec_svc_cmd(install, "install", "installed");
}

int service_uninstall(x::args::Parser &args) {
    return exec_svc_cmd(daemon::uninstall_service, "uninstall", "uninstalled");
}

int service_view_logs(x::args::Parser &args) {
    return exec_svc_cmd(daemon::view_logs, "view logs");
}

int service_status(x::args::Parser &args) {
    return exec_svc_cmd(daemon::status, "status");
}
}
