// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/// @brief NI Linux Real-Time has no systemd, so the service uses an init script.

#include <cerrno>
#include <filesystem>
#include <fstream>
#include <sstream>

#include "absl/log/log.h"
#include <fcntl.h>
#include <signal.h>
#include <sys/stat.h>
#include <unistd.h>

#include "x/cpp/env/env.h"

#include "driver/daemon/common.h"
#include "driver/daemon/daemon.h"
#include "driver/daemon/init_script.h"

namespace fs = std::filesystem;

namespace driver::daemon {
const std::string INIT_SCRIPT_PATH = "/etc/init.d/synnax-driver";
const std::string BINARY_PATH = "/usr/local/bin/synnax-driver";
const std::string DRIVER_PID_FILE = "/var/run/synnax-driver/synnax-driver.pid";

x::errors::Error setup_pid_file() {
    LOG(INFO) << "Setting up dedicated PID directory and file";
    const std::string pid_dir = "/var/run/synnax-driver";
    const std::string pid_file = pid_dir + "/synnax-driver.pid";

    std::error_code ec;
    if (!fs::exists(pid_dir)) {
        fs::create_directories(pid_dir, ec);
        if (ec)
            return x::errors::Error(
                "failed to create pid directory. try running with sudo: " + ec.message()
            );
        LOG(INFO) << "PID directory created";
    }
    // Set on every call, as the directory may already exist with other modes.
    if (chmod(pid_dir.c_str(), 0755) != 0)
        return x::errors::Error("failed to set PID directory permissions");
    std::string chown_dir_cmd = "chown synnax:synnax " + pid_dir;
    if (system(chown_dir_cmd.c_str()) != 0)
        return x::errors::Error("failed to change owner of PID directory");

    // The entry may be a planted link. Replace anything but a regular file with one
    // name, and never follow a link.
    int fd = open(pid_file.c_str(), O_WRONLY | O_CREAT | O_NOFOLLOW | O_NONBLOCK, 0644);
    struct stat st{};
    if (fd < 0 || fstat(fd, &st) != 0 || !S_ISREG(st.st_mode) || st.st_nlink != 1) {
        if (fd >= 0) close(fd);
        fs::remove(pid_file, ec);
        if (ec) return x::errors::Error("failed to remove PID file: " + ec.message());
        fd = open(pid_file.c_str(), O_WRONLY | O_CREAT | O_EXCL | O_NOFOLLOW, 0644);
        if (fd < 0) return x::errors::Error("failed to create PID file: " + pid_file);
    }
    // start-stop-daemon refuses to stop through a PID file that root does not own.
    const bool failed = fchmod(fd, 0644) != 0 || fchown(fd, 0, 0) != 0;
    close(fd);
    if (failed) return x::errors::Error("failed to set PID file permissions");
    LOG(INFO) << "PID directory and file permissions set";

    return x::errors::NIL;
}

/// @brief gives an existing PID file to root. An older install made synnax its owner,
/// and start-stop-daemon refuses to stop through it.
x::errors::Error own_pid_file() {
    const int fd = open(DRIVER_PID_FILE.c_str(), O_RDONLY | O_NOFOLLOW | O_NONBLOCK);
    if (fd < 0) {
        if (errno == ENOENT) return x::errors::NIL;
        return x::errors::Error("failed to open PID file: " + DRIVER_PID_FILE);
    }
    struct stat st{};
    const bool failed = fstat(fd, &st) != 0 || !S_ISREG(st.st_mode) ||
                        st.st_nlink != 1 || fchown(fd, 0, 0) != 0;
    close(fd);
    if (failed) return x::errors::Error("failed to give PID file to root");
    return x::errors::NIL;
}

bool installed() {
    return fs::exists(INIT_SCRIPT_PATH);
}

x::errors::Error load_env() {
    return x::env::load_file(ENV_FILE);
}

std::string platform() {
    return "nilinuxrt";
}

x::errors::Error can_update() {
    std::error_code ec;
    const auto binary = fs::read_symlink("/proc/self/exe", ec);
    if (ec || !installed() || geteuid() != 0 || binary != BINARY_PATH)
        return x::errors::Error(
            INSTALL_ERROR,
            "The Driver does not run as a service, so nothing starts it again. Run "
            "`synnax-driver install` as root."
        );
    return x::errors::NIL;
}

fs::path update_dir() {
    // Only root can write here, so no user can change a file after its check.
    return "/var/local/synnax-driver/update";
}

x::errors::Error clear_update() {
    std::error_code ec;
    fs::remove_all(update_dir(), ec);
    if (ec)
        return x::errors::Error(
            INSTALL_ERROR,
            "failed to delete an old update: " + ec.message()
        );
    return x::errors::NIL;
}

x::errors::Error
install_update(const fs::path &release, x::breaker::Breaker & /*breaker*/) {
    return install_binary(release, BINARY_PATH, 0, 0);
}

x::errors::Error serve_update() {
    return x::errors::Error(INSTALL_ERROR, "the Driver replaces its own binary here");
}

x::errors::Error install_service() {
    LOG(INFO) << "checking for existing service";
    if (fs::exists(INIT_SCRIPT_PATH)) {
        LOG(INFO) << "existing service found, removing it";
        if (auto err = uninstall_service()) return err;
    }

    if (auto err = create_system_user()) return err;
    if (auto err = create_env_file()) return err;
    if (auto err = install_binary("/proc/self/exe", BINARY_PATH, 0, 0)) return err;

    if (auto err = setup_pid_file()) {
        LOG(ERROR) << "failed to setup PID file: " << err.message();
        return err;
    }

    LOG(INFO) << "Creating log file";
    std::ofstream log_file("/var/log/synnax-driver.log");
    if (!log_file) return x::errors::Error("failed to create log file");
    log_file.close();

    if (chmod("/var/log/synnax-driver.log", 0644) != 0)
        return x::errors::Error("failed to set log file permissions");

    if (system("chown synnax:synnax /var/log/synnax-driver.log") != 0)
        return x::errors::Error("failed to set log file ownership");

    std::string init_script = INIT_SCRIPT_TEMPLATE;
    const std::string old_pid_reference = "(pid_file)";
    const std::string new_pid_reference = DRIVER_PID_FILE;
    auto pos = init_script.find(old_pid_reference);
    if (pos != std::string::npos) {
        init_script.replace(pos, old_pid_reference.length(), new_pid_reference);
    }

    LOG(INFO) << "Creating init script at " << INIT_SCRIPT_PATH;
    std::error_code ec;
    fs::create_directories(fs::path(INIT_SCRIPT_PATH).parent_path(), ec);
    if (ec)
        return x::errors::Error("failed to create init.d directory: " + ec.message());

    std::ofstream init_file(INIT_SCRIPT_PATH);
    if (!init_file) return x::errors::Error("failed to create init script");

    init_file << init_script;
    init_file.close();

    if (chmod(
            INIT_SCRIPT_PATH.c_str(),
            S_IRWXU | S_IRGRP | S_IXGRP | S_IROTH | S_IXOTH
        ) != 0)
        return x::errors::Error("failed to set init script permissions");

    LOG(INFO) << "Configuring service runlevels";
    if (system("update-rc.d synnax-driver defaults") != 0)
        return x::errors::Error("failed to configure service runlevels");

    return x::errors::NIL;
}

x::errors::Error uninstall_service() {
    if (auto err = own_pid_file()) return err;
    // A running supervisor would start the Driver again.
    if (fs::exists(INIT_SCRIPT_PATH) &&
        system((INIT_SCRIPT_PATH + " stop").c_str()) != 0)
        LOG(WARNING) << "failed to stop the service (may not be running)";
    LOG(INFO) << "Removing service";
    if (int result = system("update-rc.d -f synnax-driver remove"); result != 0)
        LOG(
            WARNING
        ) << "failed to remove service from runlevels (may not be installed)";
    fs::remove(INIT_SCRIPT_PATH);

    // Keep the binary and the user, because existing configuration or data can need
    // them.
    return x::errors::NIL;
}

void update_status(Status status, const std::string &message) {
    std::string status_str;
    switch (status) {
        case Status::INITIALIZING:
            status_str = "Initializing";
            break;
        case Status::READY:
            status_str = "Ready";
            break;
        case Status::RUNNING:
            status_str = "Running";
            break;
        case Status::STOPPING:
            status_str = "Stopping";
            break;
        case Status::ERROR_:
            status_str = "Error";
            break;
    }

    if (!message.empty()) {
        LOG(INFO) << "[daemon] Status: " << status_str << " - " << message;
    } else {
        LOG(INFO) << "[daemon] Status: " << status_str;
    }
}

void notify_watchdog() {
    // No-op for NILinuxRT as it doesn't have native watchdog support
}

int run(const Config &config) {
    update_status(Status::INITIALIZING, "Starting daemon");
    update_status(Status::READY, "Daemon ready");
    int code = 1;
    try {
        code = config.callback();
    } catch (const std::exception &e) {
        update_status(Status::ERROR_, e.what());
        LOG(ERROR) << "Application error: " << e.what();
    }
    update_status(Status::STOPPING, "Stopping daemon");
    return code;
}

namespace {
/// @brief returns the parent of pid, or 0 when /proc does not hold it.
pid_t parent_pid(const pid_t pid) {
    std::ifstream file("/proc/" + std::to_string(pid) + "/stat");
    std::string line;
    if (!std::getline(file, line)) return 0;
    // The process name, in parentheses, can hold spaces and parentheses.
    const auto name_end = line.rfind(')');
    if (name_end == std::string::npos) return 0;
    std::istringstream fields(line.substr(name_end + 1));
    char state = 0;
    pid_t parent = 0;
    fields >> state >> parent;
    return parent;
}
}

x::errors::Error check_stranded_processes() {
    pid_t current_pid = getpid();
    FILE *pipe = popen("pgrep -x synnax-driver", "r");
    if (!pipe) return x::errors::Error("failed to execute pgrep command");

    std::vector<pid_t> pids;
    char buffer[128];
    while (fgets(buffer, sizeof(buffer), pipe)) {
        pid_t pid = std::stoi(buffer);
        if (pid != current_pid) { pids.push_back(pid); }
    }
    pclose(pipe);

    pid_t official_pid = 0;
    std::ifstream pid_file(DRIVER_PID_FILE);
    if (pid_file) {
        pid_file >> official_pid;
        pid_file.close();
    }

    bool found_stranded = false;
    for (pid_t pid: pids) {
        // The PID file holds the supervisor, which runs the Driver of the service.
        const bool supervised = official_pid != 0 && parent_pid(pid) == official_pid;
        if (pid != official_pid && pid != current_pid && !supervised) {
            LOG(WARNING) << "found stranded Driver process with PID: " << pid;
            found_stranded = true;
            if (kill(pid, SIGTERM) != 0) {
                LOG(WARNING) << "failed to terminate process " << pid << ": "
                             << strerror(errno) << ", killing instead.";
                if (kill(pid, SIGKILL) != 0)
                    LOG(ERROR)
                        << "failed to kill process " << pid << ": " << strerror(errno);
            }
        }
    }

    if (found_stranded) LOG(INFO) << "cleaned up stranded processes";

    return x::errors::NIL;
}

x::errors::Error start_service() {
    LOG(INFO) << "starting service";
    if (auto err = check_stranded_processes()) return err;
    if (auto err = setup_pid_file()) return err;
    if (system("/etc/init.d/synnax-driver start") != 0)
        return x::errors::Error("failed to start service");
    return x::errors::NIL;
}

x::errors::Error stop_service() {
    LOG(INFO) << "stopping service";
    if (auto err = check_stranded_processes()) return err;
    if (!fs::exists(DRIVER_PID_FILE)) {
        LOG(INFO) << "service is not currently running";
        return x::errors::NIL;
    }
    if (auto err = own_pid_file()) return err;

    if (system("/etc/init.d/synnax-driver stop") != 0) {
        return x::errors::Error("failed to stop service");
    }
    return x::errors::NIL;
}

x::errors::Error restart_service() {
    LOG(INFO) << "restarting service";
    if (auto err = check_stranded_processes()) return err;
    if (auto err = own_pid_file()) return err;
    if (system("/etc/init.d/synnax-driver restart") != 0)
        return x::errors::Error("failed to restart service");
    return x::errors::NIL;
}

std::string get_log_file_path() {
    return "/var/log/synnax-driver.log";
}

x::errors::Error view_logs() {
    int result = system("tail -f /var/log/synnax-driver.log");
    if (result < 0) return x::errors::Error("Failed to execute tail command");
    const int exit_status = WEXITSTATUS(result);
    const bool was_interrupted = WIFSIGNALED(result) && WTERMSIG(result) == SIGINT;
    if (!was_interrupted && exit_status != 0)
        return x::errors::Error("Failed to view logs");
    return x::errors::NIL;
}

x::errors::Error status() {
    LOG(INFO) << "Checking service status";
    const int result = system("/etc/init.d/synnax-driver status");
    if (result != 0) return x::errors::Error("Service is not running");
    return x::errors::NIL;
}
}
