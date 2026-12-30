// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cerrno>
#include <csignal>
#include <system_error>

#include <fcntl.h>
#include <spawn.h>
#include <sys/wait.h>
#include <unistd.h>

#include "driver/update/process.h"

// NOLINTBEGIN(readability-redundant-declaration,cppcoreguidelines-avoid-non-const-global-variables):
// no header of macOS declares it.
extern char **environ;
// NOLINTEND(readability-redundant-declaration,cppcoreguidelines-avoid-non-const-global-variables)

namespace driver::update {
namespace {
constexpr auto POLL_INTERVAL = std::chrono::milliseconds(20);

x::errors::Error failed(const std::filesystem::path &program, const std::string &why) {
    return x::errors::Error(
        x::errors::UNEXPECTED,
        "failed to start " + program.string() + ": " + why
    );
}
}

std::pair<int, x::errors::Error> run_program(
    const std::filesystem::path &program,
    const std::vector<std::string> &args,
    const std::filesystem::path &output,
    const std::chrono::milliseconds timeout,
    x::breaker::Breaker &breaker
) {
    std::vector<std::string> words{program.string()};
    words.insert(words.end(), args.begin(), args.end());
    std::vector<char *> argv;
    argv.reserve(words.size() + 1);
    for (auto &word: words)
        argv.push_back(word.data());
    argv.push_back(nullptr);

    posix_spawn_file_actions_t actions;
    if (const int err = posix_spawn_file_actions_init(&actions); err != 0)
        return {0, failed(program, std::generic_category().message(err))};
    int err = posix_spawn_file_actions_addopen(
        &actions,
        STDOUT_FILENO,
        output.c_str(),
        O_WRONLY | O_CREAT | O_TRUNC,
        S_IRUSR | S_IWUSR
    );
    if (err == 0)
        err = posix_spawn_file_actions_adddup2(&actions, STDOUT_FILENO, STDERR_FILENO);
    pid_t pid = 0;
    if (err == 0)
        err = posix_spawn(
            &pid,
            program.c_str(),
            &actions,
            nullptr,
            argv.data(),
            environ
        );
    posix_spawn_file_actions_destroy(&actions);
    if (err != 0) return {0, failed(program, std::generic_category().message(err))};

    const auto deadline = std::chrono::steady_clock::now() + timeout;
    int status = 0;
    while (true) {
        const pid_t done = waitpid(pid, &status, WNOHANG);
        if (done == pid) break;
        if (done < 0 && errno != EINTR)
            return {0, failed(program, std::generic_category().message(errno))};
        const bool stopped = !breaker.running();
        if (stopped || std::chrono::steady_clock::now() > deadline) {
            kill(pid, SIGKILL);
            while (waitpid(pid, &status, 0) < 0 && errno == EINTR) {}
            return {0, failed(program, stopped ? "the Driver stops" : "it hangs")};
        }
        breaker.wait_for(POLL_INTERVAL);
    }
    return {WIFEXITED(status) ? WEXITSTATUS(status) : -1, x::errors::NIL};
}
}
