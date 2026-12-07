// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/// @brief NI Linux Real-Time does not support systemd, so we use a traditional init
/// script instead.

#include <filesystem>
#include <fstream>
#include <sstream>

#include "absl/log/log.h"
#include <fcntl.h>
#include <pwd.h>
#include <signal.h>
#include <sys/stat.h>
#include <unistd.h>

#include "x/cpp/env/env.h"

#include "driver/daemon/common.h"
#include "driver/daemon/daemon.h"

namespace fs = std::filesystem;

namespace driver::daemon {
const std::string INIT_SCRIPT_PATH = "/etc/init.d/synnax-driver";
const std::string BINARY_PATH = "/usr/local/bin/synnax-driver";
const std::string DRIVER_PID_FILE = "/var/run/synnax-driver/synnax-driver.pid";

auto INIT_SCRIPT_TEMPLATE = R"###(#!/bin/sh
### BEGIN INIT INFO
# Provides:          synnax-driver
# Required-Start:    $network $local_fs $ni_rseries
# Required-Stop:     $network $local_fs $ni_rseries
# Default-Start:     2 3 4 5
# Default-Stop:      0 1 6
# Short-Description: Synnax Driver Service
# Description:       Synnax Driver Service for data acquisition and control
### END INIT INFO

NAME="synnax-driver"
PRETTY_NAME="Synnax Driver"
DAEMON="/usr/local/bin/$NAME"
DAEMON_USER="synnax"
PIDFILE="(pid_file)"
LOGFILE="/var/log/$NAME.log"
ENV_FILE="/etc/synnax/driver.env"
START_CMD="start -s --disable-stdin-stop"
HEALTH_CHECK_DELAY_SECONDS=2

# The command, then the arguments that start and supervise pass to the Driver
COMMAND="$1"
ADDITIONAL_ARGS=""
if [ "$#" -gt 1 ]; then
    shift
    ADDITIONAL_ARGS="$@"
fi

# Color codes
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m' # No Color

# Exit if executable not installed. This is an impossible condition.
[ -x "$DAEMON" ] || exit 0

log_message() {
    # First argument is the message
    # Second argument (optional) is the color
    COLOR=${2:-$BLUE}
    echo -e "${COLOR}$1${NC}" | tee -a $LOGFILE
}

VERSIONED_NAME=$($DAEMON version)

do_start() {
    # Check if the Driver is already running using the official PID.
    log_message "Starting $VERSIONED_NAME at $(date)" "$BLUE"
    log_message "PID file location: $PIDFILE" "$BLUE"

    # Ensure PID directory exists with correct permissions
    PID_DIR=$(dirname "$PIDFILE")
    mkdir -p "$PID_DIR"
    chmod 755 "$PID_DIR"

    if [ -f "$PIDFILE" ]; then
        PID=$(cat "$PIDFILE")
        if kill -0 "$PID" 2>/dev/null; then
            log_message "$PRETTY_NAME is already running (PID: $PID)" "$YELLOW"
            return 1
        else
            rm -f "$PIDFILE"
        fi
    fi

    if [ -f "$ENV_FILE" ]; then
        set -a
        . "$ENV_FILE"
        set +a
    fi

    # Add debug logging
    log_message "Starting daemon with command: $DAEMON $START_CMD $ADDITIONAL_ARGS" "$BLUE"
    log_message "Running as user: $(whoami)" "$BLUE"

    # The PID file holds the supervisor, so a stop ends the supervisor and the Driver.
    start-stop-daemon --start --background \
        --make-pidfile --pidfile $PIDFILE \
        --startas /bin/bash -- "/etc/init.d/$NAME" supervise $ADDITIONAL_ARGS

    # Wait for health check period
    sleep $HEALTH_CHECK_DELAY_SECONDS

    # The PID file holds the supervisor, which outlives a Driver that fails at once.
    if [ -f "$PIDFILE" ] && pgrep -P "$(cat "$PIDFILE")" -x "$NAME" > /dev/null; then
        log_message "Process started successfully" "$GREEN"
        return 0
    else
        log_message "Process failed to start" "$RED"
        return 1
    fi
}

do_stop() {
    log_message "Stopping $VERSIONED_NAME at $(date)" "$BLUE"
    if [ ! -f "$PIDFILE" ]; then
        log_message "$PRETTY_NAME is not currently running" "$YELLOW"
        return 0
    fi

    PID=$(cat "$PIDFILE")
    if ! kill -0 "$PID" 2>/dev/null; then
        log_message "Removing stale PID file" "$YELLOW"
        rm -f "$PIDFILE"
        return 0
    fi
    log_message "Stopping $PRETTY_NAME with PID $PID" "$BLUE"
    GROUP=$(ps -o pgid= -p "$PID" | tr -d ' ')

    start-stop-daemon --stop --pidfile $PIDFILE --retry 30
    RETVAL=$?
    # A Driver that takes longer than the timeout to stop outlives its supervisor, in
    # the supervisor's process group.
    [ -n "$GROUP" ] && kill -KILL -- "-$GROUP" 2>/dev/null
    if [ $RETVAL -eq 0 ]; then
        rm -f $PIDFILE
        log_message "$PRETTY_NAME stopped successfully" "$GREEN"
    else
        log_message "Failed to stop $PRETTY_NAME" "$RED"
    fi
    return $RETVAL
}

# Read-only, so any user can run it: it never writes the log, and it checks /proc
# because kill -0 fails for a user that does not own the root process.
do_status() {
    if [ -f "$PIDFILE" ]; then
        PID=$(cat "$PIDFILE")
        if [ -n "$PID" ] && [ -d "/proc/$PID" ]; then
            echo -e "${GREEN}$PRETTY_NAME is running (PID: $PID)${NC}"
            return 0
        else
            echo -e "${RED}$PRETTY_NAME is not running (stale PID file)${NC}"
            return 1
        fi
    else
        echo -e "${RED}$PRETTY_NAME is not running${NC}"
        return 3
    fi
}

# Starts the Driver again 5 s after it fails, as the systemd service does on Linux, and
# does not start it when 3 starts fall in the last 60 s. A stop ends the Driver, then
# the loop.
do_supervise() {
    trap 'kill -TERM "$CHILD" 2>/dev/null; wait "$CHILD"; exit 0' TERM INT
    STARTS=""
    while true; do
        $DAEMON $START_CMD $ADDITIONAL_ARGS >> $LOGFILE 2>&1 &
        CHILD=$!
        STARTS="$STARTS $(date +%s)"
        wait "$CHILD"
        CODE=$?
        [ "$CODE" -eq 0 ] && exit 0
        log_message "$PRETTY_NAME exited with code $CODE. Starting it in 5 s." "$YELLOW"
        sleep 5
        NOW=$(date +%s)
        RECENT=""
        for T in $STARTS; do
            [ $((NOW - T)) -lt 60 ] && RECENT="$RECENT $T"
        done
        STARTS="$RECENT"
        if [ "$(echo $STARTS | wc -w)" -ge 3 ]; then
            log_message "$PRETTY_NAME started 3 times in 60 s. Not starting it." "$RED"
            exit 1
        fi
    done
}

case "$COMMAND" in
    start)
        do_start
        ;;
    supervise)
        do_supervise
        ;;
    stop)
        do_stop
        ;;
    restart)
        do_stop
        do_start
        ;;
    status)
        do_status
        ;;
    *)
        echo -e "${RED}Usage: $0 {start|stop|restart|status}${NC}"
        exit 1
        ;;
esac

exit 0
)###";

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
    const passwd *user = getpwnam("synnax");
    const bool failed = user == nullptr || fchmod(fd, 0644) != 0 ||
                        fchown(fd, user->pw_uid, user->pw_gid) != 0;
    close(fd);
    if (failed) return x::errors::Error("failed to set PID file permissions");
    LOG(INFO) << "PID directory and file permissions set";

    return x::errors::NIL;
}

bool installed() {
    return fs::exists(INIT_SCRIPT_PATH);
}

x::errors::Error load_env() {
    return x::env::load_file(ENV_FILE);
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

    // Create log file with proper permissions
    LOG(INFO) << "Creating log file";
    std::ofstream log_file("/var/log/synnax-driver.log");
    if (!log_file) return x::errors::Error("failed to create log file");
    log_file.close();

    if (chmod("/var/log/synnax-driver.log", 0644) != 0)
        return x::errors::Error("failed to set log file permissions");

    if (system("chown synnax:synnax /var/log/synnax-driver.log") != 0)
        return x::errors::Error("failed to set log file ownership");

    // Update the init script template to reference the new PID file location.
    // We expect the template to contain the marker "(pid_file)" and we replace it.
    std::string init_script = INIT_SCRIPT_TEMPLATE;
    const std::string old_pid_reference = "(pid_file)"; // Marker in the template.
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

    // Note: We intentionally don't remove the binary or user
    // in case there are existing configurations or data we want to preserve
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
    // Get current process PID, so we don't kill ourselves.
    pid_t current_pid = getpid();
    // Use pgrep to find all synnax-driver processes
    FILE *pipe = popen("pgrep -x synnax-driver", "r");
    if (!pipe) return x::errors::Error("failed to execute pgrep command");

    std::vector<pid_t> pids;
    char buffer[128];
    while (fgets(buffer, sizeof(buffer), pipe)) {
        pid_t pid = std::stoi(buffer);
        // Don't include current process in the list
        if (pid != current_pid) { pids.push_back(pid); }
    }
    pclose(pipe);

    // Get the "official" PID from the PID file using the new PID location.
    pid_t official_pid = 0;
    std::ifstream pid_file(DRIVER_PID_FILE);
    if (pid_file) {
        pid_file >> official_pid;
        pid_file.close();
    }

    // Kill stranded processes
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
    // Check for stranded processes before stopping
    if (auto err = check_stranded_processes()) return err;
    // Check if service is running first using the new PID file path
    if (!fs::exists(DRIVER_PID_FILE)) {
        LOG(INFO) << "service is not currently running";
        return x::errors::NIL;
    }

    if (system("/etc/init.d/synnax-driver stop") != 0) {
        return x::errors::Error("failed to stop service");
    }
    return x::errors::NIL;
}

x::errors::Error restart_service() {
    LOG(INFO) << "restarting service";
    // Check for stranded processes before restart
    if (auto err = check_stranded_processes()) return err;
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
