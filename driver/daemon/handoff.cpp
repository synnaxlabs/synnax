// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cerrno>
#include <ctime>
#include <fstream>
#include <sstream>
#include <system_error>
#include <utility>

#include "absl/log/log.h"
#include <fcntl.h>
#include <sys/stat.h>
#include <unistd.h>

#include "x/cpp/uuid/uuid.h"

#include "driver/daemon/common.h"
#include "driver/daemon/handoff.h"
#include "driver/update/updater.h"

namespace fs = std::filesystem;

namespace driver::daemon::handoff {
namespace {
/// @brief the second line of an answer when the new binary is in place. Any other line
/// is a refusal, and the reason comes after it.
const std::string INSTALLED = "installed";
const std::string REFUSED = "refused";

constexpr auto POLL_INTERVAL = std::chrono::milliseconds(50);
constexpr std::time_t MAX_TRIGGER_AGE = 60;
/// @brief far above the size of an ML-DSA signature file, about 6.5 kB.
constexpr std::size_t MAX_TEXT_SIZE = 32 << 10;

const std::string NAME_PREFIX = "synnax-driver-v";
const std::string NAME_SUFFIX = "-linux";

/// @brief a small file that another user can have written.
struct Text {
    std::string data;
    std::time_t modified = 0;
};

/// @returns the file at path, or ENOENT in the second value when there is none.
std::pair<Text, int> read_text(const fs::path &path) {
    const int fd = open(path.c_str(), O_RDONLY | O_NOFOLLOW | O_NONBLOCK | O_CLOEXEC);
    if (fd < 0) return {{}, errno};
    Text text;
    struct stat st{};
    int code = 0;
    if (fstat(fd, &st) != 0)
        code = errno;
    else if (!S_ISREG(st.st_mode))
        code = EINVAL;
    text.modified = st.st_mtime;
    char buf[4096];
    while (code == 0) {
        const auto n = read(fd, buf, sizeof(buf));
        if (n < 0) code = errno;
        if (n <= 0) break;
        text.data.append(buf, static_cast<std::size_t>(n));
        if (text.data.size() > MAX_TEXT_SIZE) code = EFBIG;
    }
    close(fd);
    return {std::move(text), code};
}

x::errors::Error code_error(const std::string &action, const int code) {
    return x::errors::Error(
        INSTALL_ERROR,
        action + ": " + std::generic_category().message(code)
    );
}

/// @brief writes the file at path in one step, so a reader never finds half of it.
x::errors::Error write_text(const fs::path &path, const std::string &data) {
    auto tmp = path;
    tmp += ".tmp";
    {
        std::ofstream out(tmp, std::ios::trunc);
        out << data;
        out.close();
        if (!out)
            return x::errors::Error(INSTALL_ERROR, "failed to write " + tmp.string());
    }
    std::error_code ec;
    fs::permissions(tmp, static_cast<fs::perms>(0644), ec);
    if (!ec) fs::rename(tmp, path, ec);
    if (ec)
        return x::errors::Error(
            INSTALL_ERROR,
            "failed to write " + path.string() + ": " + ec.message()
        );
    return x::errors::NIL;
}

/// @brief splits the first line from the lines after it.
std::pair<std::string, std::string> split_line(const std::string &text) {
    const auto end = text.find('\n');
    if (end == std::string::npos) return {text, ""};
    return {text.substr(0, end), text.substr(end + 1)};
}

x::errors::Error
install_checked(const Paths &paths, const update::Keys &keys, const std::string &name) {
    if (name.size() <= NAME_PREFIX.size() + NAME_SUFFIX.size() ||
        !name.starts_with(NAME_PREFIX) || !name.ends_with(NAME_SUFFIX) ||
        name.contains('/'))
        return x::errors::Error(
            INSTALL_ERROR,
            "the file is not a Driver release for this computer"
        );
    const auto path = paths.staged / name;
    const auto [ed25519, ed25519_code] = read_text(path.string() + ".ed25519");
    if (ed25519_code != 0)
        return code_error("failed to read the Ed25519 signature", ed25519_code);
    const auto [mldsa, mldsa_code] = read_text(path.string() + ".mldsa");
    if (mldsa_code != 0)
        return code_error("failed to read the ML-DSA signature", mldsa_code);
    // The check reads the copy, which the service user cannot change after it.
    return install_binary(
        path,
        paths.binary,
        geteuid(),
        getegid(),
        [&](const fs::path &copy) {
            const auto [hash, err] = update::sha512(copy);
            if (err) return err;
            return update::verify(
                keys,
                ed25519.data,
                mldsa.data,
                {
                    .file = name,
                    .version = name.substr(
                        NAME_PREFIX.size(),
                        name.size() - NAME_PREFIX.size() - NAME_SUFFIX.size()
                    ),
                    .sha512 = hash,
                }
            );
        }
    );
}
}

x::errors::Error clear(const Paths &paths) {
    std::error_code ec;
    fs::remove(paths.trigger, ec);
    if (!ec) fs::remove_all(paths.staged, ec);
    if (ec)
        return x::errors::Error(
            INSTALL_ERROR,
            "failed to delete an old update: " + ec.message()
        );
    return x::errors::NIL;
}

x::errors::Error install(
    const Paths &paths,
    const std::string &name,
    x::breaker::Breaker &breaker,
    const Timeouts &timeouts
) {
    // The answer repeats it, so an old answer never counts.
    const auto token = x::uuid::create().to_string();
    if (auto err = write_text(paths.trigger, token + "\n" + name + "\n")) return err;
    auto deadline = std::chrono::steady_clock::now() + timeouts.start;
    bool taken = false;
    while (true) {
        if (const auto [text, code] = read_text(paths.answer); code == 0) {
            const auto [answered, rest] = split_line(text.data);
            const auto [outcome, reason] = split_line(rest);
            if (answered == token && outcome == INSTALLED) return x::errors::NIL;
            if (answered == token) return x::errors::Error(INSTALL_ERROR, reason);
        }
        const bool stopped = !breaker.running();
        const bool late = std::chrono::steady_clock::now() >= deadline;
        if (!taken && (late || stopped)) {
            // The job takes the trigger with a delete too, so only one of the two gets
            // it. After this delete, the job installs nothing.
            std::error_code ec;
            if (fs::remove(paths.trigger, ec))
                return x::errors::Error(
                    INSTALL_ERROR,
                    stopped
                        ? "the Driver stopped"
                        : "the update service of this computer did not start. Check "
                          "`systemctl status synnax-driver-update.path`"
                );
            if (ec)
                return x::errors::Error(
                    update::UNKNOWN_OUTCOME,
                    "failed to end the update: " + ec.message()
                );
            // The job has the trigger, so the Driver can no longer give up.
            taken = true;
            deadline = std::chrono::steady_clock::now() + timeouts.answer;
        } else if (taken && (late || stopped))
            return x::errors::Error(
                update::UNKNOWN_OUTCOME,
                "the update service of this computer started but did not answer"
            );
        breaker.wait_for(POLL_INTERVAL);
    }
}

x::errors::Error serve(const Paths &paths, const update::Keys &keys) {
    const auto [text, code] = read_text(paths.trigger);
    if (code == ENOENT) return x::errors::NIL;
    if (unlink(paths.trigger.c_str()) != 0) {
        // The Driver gave up first.
        if (errno == ENOENT) return x::errors::NIL;
        return code_error("failed to take the trigger", errno);
    }
    if (code != 0) return code_error("failed to read the trigger", code);
    const auto [token, rest] = split_line(text.data);
    const auto age = std::time(nullptr) - text.modified;
    auto err = age > MAX_TRIGGER_AGE || age < -MAX_TRIGGER_AGE
                 ? x::errors::Error(
                       INSTALL_ERROR,
                       "the Driver asked for the update too long ago"
                   )
                 : install_checked(paths, keys, split_line(rest).first);
    if (const auto write_err = write_text(
            paths.answer,
            token + "\n" + (err ? REFUSED + "\n" + err.data() : INSTALLED + "\n")
        )) {
        LOG(ERROR) << "failed to answer the Driver: " << write_err;
        if (!err) return write_err;
    }
    return err;
}
}
