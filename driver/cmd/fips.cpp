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
#include <utility>

#include "absl/log/log.h"

#include "x/cpp/args/args.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/fs/fs.h"
#include "x/cpp/os/os.h"
#include "x/cpp/process/process.h"

#include "driver/cmd/fips.h"
#include "driver/daemon/daemon.h"
#include "driver/fips/fips.h"
#include "driver/rack/rack.h"
#include "openssl/crypto.h"

namespace driver::cmd {
namespace {
/// @brief the validation of the module that the Driver holds.
const std::string CERTIFICATE = "NIST certificate 5586";

std::pair<fips::Module, x::errors::Error>
set_up_module(const std::filesystem::path &state_dir) {
    const auto [program, err] = x::process::executable();
    if (err) return {{}, err};
    // It runs the openssl command of this Driver.
    return fips::setup(state_dir, program);
}
}

x::errors::Error choose_cryptography(x::args::Parser &args) {
    const auto [mode, mode_err] = rack::Config::load_fips(args);
    if (mode_err) return mode_err;
    if (!mode.enabled.value_or(false)) {
        // Neither mode reads the OpenSSL settings of the computer.
        OPENSSL_init_crypto(OPENSSL_INIT_NO_LOAD_CONFIG, nullptr);
        return x::errors::NIL;
    }
    const auto refuse = [&mode](const x::errors::Error &err, const std::string &fix) {
        return x::errors::Error(
            err,
            "cannot run in FIPS mode, which " + mode.source +
                " turned on: " + err.data() + fix
        );
    };
    const auto [module, setup_err] = set_up_module(mode.state_dir);
    if (setup_err) {
        const bool service = setup_err.matches(fips::SETUP_ERROR) &&
                             daemon::installed();
        return refuse(
            setup_err,
            service ? ". Run synnax-driver install --fips as an administrator" : ""
        );
    }
    const auto [name, load_err] = fips::load(module);
    if (load_err) return refuse(load_err, "");
    LOG(INFO) << "FIPS mode is on, set by " << mode.source << ". The Driver uses "
              << name << " (" << CERTIFICATE << ") from " << module.file;
    // A file that does not read counts as a system that NIST did not test.
    if (x::os::get() == x::os::LINUX_NAME &&
        !fips::tested_on(x::fs::read_file("/etc/os-release").first))
        LOG(WARNING) << "NIST tested this module only on Ubuntu and Debian, not on "
                        "this Linux system";
    return x::errors::NIL;
}

x::errors::Error install_fips(x::args::Parser &args) {
    // The service reads the same file, and it can set the mode.
    if (auto err = daemon::load_env()) return err;
    const auto given = args.toggle("fips");
    if (args.error()) return args.error();
    // Saved first, so after a failed setup the service refuses to start.
    if (given)
        if (auto err = rack::Config::save_fips(args, *given)) return err;
    const auto [mode, err] = rack::Config::load_fips(args);
    if (err || !mode.enabled.value_or(false)) return err;
    return set_up_module(mode.state_dir).second;
}
}
