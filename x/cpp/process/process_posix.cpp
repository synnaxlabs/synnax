// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <array>
#include <cerrno>
#include <string_view>
#include <system_error>

#include <fcntl.h>
#include <spawn.h>
#include <sys/wait.h>
#include <unistd.h>

#include "x/cpp/process/process.h"

// NOLINTNEXTLINE(cppcoreguidelines-avoid-non-const-global-variables): POSIX has it.
extern char **environ;

namespace x::process {
namespace {
errors::Error system_error(const std::string &action, const int code) {
    return {PROCESS_ERROR, action + ": " + std::generic_category().message(code)};
}

std::vector<std::string>
environment(const std::map<std::string, std::optional<std::string>> &changes) {
    std::vector<std::string> vars;
    for (char **var = environ; *var != nullptr; var++) {
        const std::string entry(*var);
        if (!changes.contains(entry.substr(0, entry.find('=')))) vars.push_back(entry);
    }
    for (const auto &[name, value]: changes)
        if (value) vars.push_back(name + "=" + *value);
    return vars;
}

/// @brief returns the null-terminated list of pointers that posix_spawn reads.
std::vector<char *> pointers(std::vector<std::string> &values) {
    std::vector<char *> list;
    list.reserve(values.size() + 1);
    for (auto &value: values)
        list.push_back(value.data());
    list.push_back(nullptr);
    return list;
}

errors::Error read_all(const int fd, std::string &output) {
    std::array<char, 4096> buf{};
    while (true) {
        const auto n = read(fd, buf.data(), buf.size());
        if (n > 0)
            output.append(buf.data(), n);
        else if (n == 0)
            return errors::NIL;
        else if (errno != EINTR)
            return system_error("failed to read from the process", errno);
    }
}
}

std::pair<Result, errors::Error> run(const Config &cfg) {
    std::vector<std::string> args{cfg.program.string()};
    args.insert(args.end(), cfg.args.begin(), cfg.args.end());
    auto vars = environment(cfg.env);

    std::array<int, 2> fds{};
    if (pipe(fds.data()) != 0)
        return {{}, system_error("failed to create a pipe", errno)};
    for (const int fd: fds)
        fcntl(fd, F_SETFD, FD_CLOEXEC);

    posix_spawn_file_actions_t actions{};
    posix_spawn_file_actions_init(&actions);
    posix_spawn_file_actions_addopen(&actions, STDIN_FILENO, "/dev/null", O_RDONLY, 0);
    posix_spawn_file_actions_adddup2(&actions, fds[1], STDOUT_FILENO);
    posix_spawn_file_actions_adddup2(&actions, fds[1], STDERR_FILENO);
    if (!cfg.dir.empty())
        posix_spawn_file_actions_addchdir_np(&actions, cfg.dir.c_str());
    pid_t pid = 0;
    const int spawned = posix_spawn(
        &pid,
        cfg.program.c_str(),
        &actions,
        nullptr,
        pointers(args).data(),
        pointers(vars).data()
    );
    posix_spawn_file_actions_destroy(&actions);
    // The read ends only when no process holds the write end.
    close(fds[1]);
    if (spawned != 0) {
        close(fds[0]);
        return {{}, system_error("failed to start " + cfg.program.string(), spawned)};
    }

    Result result;
    const auto read_err = read_all(fds[0], result.output);
    close(fds[0]);
    int status = 0;
    while (waitpid(pid, &status, 0) < 0)
        if (errno != EINTR)
            return {{}, system_error("failed to wait for the process", errno)};
    result.code = WIFEXITED(status) ? WEXITSTATUS(status) : 128 + WTERMSIG(status);
    return {result, read_err};
}
}
