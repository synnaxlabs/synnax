// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <iostream>
#include <string>
#include <utility>
#include <vector>

#include "absl/log/globals.h"
#include "absl/log/log.h"

#include "x/cpp/args/args.h"
#include "x/cpp/crash/crash.h"
#include "x/cpp/log/log.h"

#include "driver/cmd/cmd.h"
#include "driver/daemon/daemon.h"
#include "driver/rack/rack.h"

namespace driver::cmd {
// Subcommands are defined in sibling files, one per command.
namespace sub {
int clear(x::args::Parser &args);
int internal_start(x::args::Parser &args);
int log_in(x::args::Parser &args);
[[noreturn]] void openssl(int argc, char *argv[]);
int service_install(x::args::Parser &args);
int service_restart(x::args::Parser &args);
int service_start(x::args::Parser &args);
int service_status(x::args::Parser &args);
int service_stop(x::args::Parser &args);
int service_uninstall(x::args::Parser &args);
int service_view_logs(x::args::Parser &args);
int start(x::args::Parser &args);
int version(x::args::Parser &args);
}

void print_usage() {
    std::cout
        << "Usage: synnax-driver <command> [options]\n"
        << "Commands:\n"
        << "  start                     Start the Driver service\n"
        << "    --standalone/-s         Run in standalone mode (not as a service)\n"
        << "    --debug                 Enable debug logging\n"
        << "    --no-color              Disable color output in logs\n"
        << "    --fips                  Use only cryptography that NIST validated\n"
        << "    --disable-sig-stop      Prevent SIGINT and SIGTERM from stopping the "
           "Driver\n"
        << "    --disable-stdin-stop    Prevent typing 'STOP' into stdin from stopping "
           "the Driver\n"
        << "  status                    Display the Driver's status\n"
        << "  stop                      Stop the Driver\n"
        << "  restart                   Restart the Driver\n"
        << "  login                     Log in to Synnax\n"
        << "    --fips                  Use only cryptography that NIST validated\n"
        << "  install                   Install the Driver as a system service\n"
        << "    --fips                  Run the service in FIPS mode. Turn it off with "
           "--fips=false\n"
        << "  uninstall                 Uninstall the Driver\n"
        << "  logs                      View the Driver's logs\n"
        << "  version                   Display the Driver's version\n"
        << "  clear                     Clear the persisted state\n";
}

int exec(const int argc, char *argv[]) {
    // Runs OpenSSL's own code, which parses its arguments and ends the process.
    // Omitted from the usage text.
    if (argc > 1 && std::string(argv[1]) == "openssl") sub::openssl(argc - 1, argv + 1);
    x::crash::install("synnax-driver");
    // The service reads the state of the computer. While it is installed, and during
    // install, every command uses that state, so a login reaches the service.
    const bool installed = daemon::installed() ||
                           (argc > 1 && std::string(argv[1]) == "install");
    std::vector<std::string> argv_vec;
    argv_vec.reserve(argc + 1);
    for (int i = 0; i < argc; i++) {
        argv_vec.emplace_back(argv[i]);
        // Right after the command, so it is never read as the value of the last option.
        if (installed && i == 1) argv_vec.push_back(rack::MACHINE_STATE_FLAG);
    }
    auto args = x::args::Parser(std::move(argv_vec));
    // Color only when stderr is a terminal so ANSI codes never land in redirected log
    // files (systemd journal, /var/log/synnax-driver.log on NI Linux Real-Time).
    x::log::init(!args.flag("--no-color") && x::log::stderr_is_terminal());
    if (args.flag("--debug")) absl::SetGlobalVLogLevel(2);
    VLOG(1) << "debug logging enabled";
    const std::string command = args.at(1, "command name required");
    if (args.error()) {
        print_usage();
        return 1;
    }
    // The commands do not all read this flag, which the user did not write.
    [[maybe_unused]] const bool machine_state = args.flag(rack::MACHINE_STATE_FLAG);
    const bool standalone = command == "start" && args.flag("--standalone", "-s");
    // A Driver that runs here checks its options after it reads the last of them.
    if (!standalone && command != "internal-start") {
        if (command == "login" || command == "install" || command == "clear")
            args.field("--state-file", "");
        if (command == "login") args.field("--ca-cert", "");
        if (command == "login" || command == "install")
            static_cast<void>(args.toggle("--fips"));
        args.reject_unread();
        if (args.error()) {
            LOG(ERROR) << "invalid arguments: " << args.error();
            if (command == "start")
                LOG(ERROR) << "the options of the Driver need --standalone";
            return 1;
        }
    }
    // The service manager gives the service the environment file. login reads it
    // itself, so its connection check sees the same variables as the service.
    if (command == "login")
        if (const auto err = daemon::load_env()) {
            LOG(ERROR) << err << ". Run login with sudo.";
            return 1;
        }
    if (command == "start") {
        if (standalone) return sub::start(args);
        return sub::service_start(args);
    }
    // Run by the service manager; omitted from the usage text.
    if (command == "internal-start") return sub::internal_start(args);
    if (command == "stop") return sub::service_stop(args);
    if (command == "restart") return sub::service_restart(args);
    if (command == "login") return sub::log_in(args);
    if (command == "install") return sub::service_install(args);
    if (command == "uninstall") return sub::service_uninstall(args);
    if (command == "logs") return sub::service_view_logs(args);
    if (command == "status") return sub::service_status(args);
    if (command == "version") return sub::version(args);
    if (command == "clear") return sub::clear(args);
    print_usage();
    return 1;
}
}
