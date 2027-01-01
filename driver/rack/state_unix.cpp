// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cerrno>
#include <cstdlib>
#include <filesystem>
#include <string>
#include <system_error>

#include <fcntl.h>
#include <pwd.h>
#include <sys/stat.h>
#include <unistd.h>

#include "driver/rack/rack.h"
#include "driver/rack/state.h"

namespace fs = std::filesystem;

namespace driver::rack::state {
namespace {
/// @brief a descriptor that closes itself.
struct FD {
    int fd;

    explicit FD(const int fd): fd(fd) {}
    FD(const FD &) = delete;
    FD &operator=(const FD &) = delete;

    ~FD() {
        if (this->fd >= 0) close(this->fd);
    }
};

x::errors::Error errno_error(const std::string &action) {
    return x::errors::Error(
        STATE_ERROR,
        action + ": " + std::generic_category().message(errno)
    );
}

/// @brief writes all of data to fd, retrying short writes.
bool write_all(const int fd, const char *data, size_t size) {
    while (size > 0) {
        const auto n = write(fd, data, size);
        if (n < 0) return false;
        data += n;
        size -= static_cast<size_t>(n);
    }
    return true;
}

/// @brief replaces a state file that another user owns with a copy this process owns,
/// so its mode can be made owner-only.
x::errors::Error take_state_file(const int dir_fd, const std::string &name) {
    FD src{openat(dir_fd, name.c_str(), O_RDONLY | O_NOFOLLOW | O_CLOEXEC)};
    if (src.fd < 0) {
        if (errno == ENOENT) return x::errors::NIL;
        return errno_error("failed to open state file");
    }
    struct stat st{};
    if (fstat(src.fd, &st) != 0) return errno_error("failed to read state file");
    if (st.st_uid == geteuid()) return x::errors::NIL;
    const auto tmp = name + ".tmp";
    unlinkat(dir_fd, tmp.c_str(), 0);
    FD dst{openat(
        dir_fd,
        tmp.c_str(),
        O_WRONLY | O_CREAT | O_EXCL | O_NOFOLLOW | O_CLOEXEC,
        S_IRUSR | S_IWUSR
    )};
    if (dst.fd < 0) return errno_error("failed to take over state file");
    char buf[4096];
    ssize_t n = 0;
    while ((n = read(src.fd, buf, sizeof(buf))) > 0)
        if (!write_all(dst.fd, buf, static_cast<size_t>(n))) break;
    if (n != 0 || fsync(dst.fd) != 0 ||
        renameat(dir_fd, tmp.c_str(), dir_fd, name.c_str()) != 0) {
        auto err = errno_error("failed to take over state file");
        unlinkat(dir_fd, tmp.c_str(), 0);
        return err;
    }
    return x::errors::NIL;
}

/// @brief the directory of the state file in the state directory on Linux.
const std::string FILE_DIR = "state";

/// @brief creates the directory name in the state directory if it is missing and gives
/// it to the service user alone. Root never writes in it.
x::errors::Error
give_dir(const int dir_fd, const std::string &name, const passwd &user) {
    if (mkdirat(dir_fd, name.c_str(), S_IRWXU) != 0 && errno != EEXIST)
        return errno_error("failed to create " + name + " directory");
    FD sub{
        openat(dir_fd, name.c_str(), O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC)
    };
    if (sub.fd < 0) return errno_error("failed to open " + name + " directory");
    if (fchown(sub.fd, user.pw_uid, user.pw_gid) != 0 || fchmod(sub.fd, S_IRWXU) != 0)
        return errno_error("failed to give " + name + " directory to the service user");
    return x::errors::NIL;
}

/// @brief gives the state directory of the computer to root, with read access for the
/// service user, and gives the OPC UA directory and the directory of the state file in
/// it to the service user. The service can then replace its files but cannot put a
/// link next to bin/. Skips a missing state directory.
x::errors::Error give_state_dirs(const passwd &user) {
    FD dir{
        open(machine_dir().c_str(), O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC)
    };
    if (dir.fd < 0) {
        if (errno == ENOENT) return x::errors::NIL;
        return errno_error("failed to open state directory");
    }
    // Other users may pass through to run the service binary in bin/.
    if (fchown(dir.fd, 0, user.pw_gid) != 0 ||
        fchmod(dir.fd, S_IRWXU | S_IRGRP | S_IXGRP | S_IXOTH) != 0)
        return errno_error("failed to secure state directory");
    if (auto err = give_dir(dir.fd, OPCUA_STATE_DIR, user)) return err;
    return give_dir(dir.fd, FILE_DIR, user);
}

std::string user_name(const uid_t uid) {
    const passwd *user = getpwuid(uid);
    return user != nullptr ? std::string(user->pw_name) : std::to_string(uid);
}

/// @brief returns whether the Driver may write its API key to a file that uid owns:
/// its own file, or, as root, the file that root gives to the Linux service user.
bool trusted_owner(const uid_t uid) {
    const auto self = geteuid();
    if (uid == self) return true;
    if (self != 0) return false;
    const passwd *service_user = getpwnam("synnax");
    return service_user != nullptr && uid == service_user->pw_uid;
}
}

fs::path machine_dir() {
#ifdef __APPLE__
    return "/Library/Application Support/synnax-driver";
#else
    return "/var/lib/synnax-driver";
#endif
}

fs::path machine_file_dir() {
#ifdef __linux__
    return machine_dir() / FILE_DIR;
#else
    return machine_dir();
#endif
}

std::pair<x::fs::OnCreate, x::errors::Error>
owner_hook(const fs::path &dir, const bool root) {
    if (!root) return {x::fs::no_create_hook, x::errors::NIL};
    struct stat st{};
    if (stat(dir.c_str(), &st) != 0)
        return {nullptr, errno_error("failed to read the owner of " + dir.string())};
    return {
        [uid = st.st_uid, gid = st.st_gid](const fs::path &path) {
            if (lchown(path.c_str(), uid, gid) != 0)
                return errno_error("failed to give " + path.string() + " to its owner");
            return x::errors::NIL;
        },
        x::errors::NIL
    };
}

std::pair<x::fs::OnCreate, x::errors::Error> owner_hook(const fs::path &dir) {
    return owner_hook(dir, geteuid() == 0);
}

fs::path user_dir() {
#ifdef __APPLE__
    const char *home = std::getenv("HOME");
    if (const char *sudo_user = std::getenv("SUDO_USER"))
        if (const passwd *user = getpwnam(sudo_user)) home = user->pw_dir;
    if (home != nullptr)
        return fs::path(home) / "Library" / "Application Support" / "synnax-driver";
#endif
    return {};
}

bool sudo() {
    if (geteuid() != 0) return false;
    const char *sudo_user = std::getenv("SUDO_USER");
    if (sudo_user == nullptr) return false;
    const passwd *user = getpwnam(sudo_user);
    return user == nullptr || user->pw_uid != 0;
}

x::errors::Error prepare(const fs::path &path) {
    FD dir{open(
        path.parent_path().c_str(),
        O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC
    )};
    if (dir.fd < 0) {
        if (errno == ENOENT) return x::errors::NIL;
        return errno_error("failed to open state directory");
    }
    FD file{openat(dir.fd, path.filename().c_str(), O_RDONLY | O_NOFOLLOW | O_CLOEXEC)};
    if (file.fd < 0) {
        if (errno == ENOENT) return x::errors::NIL;
        return errno_error("failed to open state file");
    }
    struct stat st{};
    if (fstat(file.fd, &st) != 0) return errno_error("failed to read state file");
    if (!trusted_owner(st.st_uid)) {
        const auto owner = user_name(st.st_uid);
        const auto fix = geteuid() == 0
                           ? "Run the Driver as " + owner + ", or delete the file"
                           : "Run 'chown " + user_name(geteuid()) + " " +
                                 path.string() + "', then start the Driver again";
        return x::errors::Error(
            STATE_ERROR,
            owner + " owns the state file " + path.string() + ". " + fix
        );
    }
    if ((st.st_mode & (S_IRGRP | S_IROTH)) != 0)
        return x::errors::Error(
            STATE_ERROR,
            "other users can read the API key in " + path.string() +
                ". Run 'chmod 600 " + path.string() +
                "', then start the Driver again. In Kubernetes, set "
                "fsGroupChangePolicy to OnRootMismatch or remove fsGroup"
        );
    return x::errors::NIL;
}

/// @brief opens the state directory and file without following links, so a link put
/// in their place is refused. A file that does not exist yet is skipped. Only root
/// changes a mode or owner, and only a dedicated directory changes. On Linux, a
/// dedicated path is in machine_file_dir, and root gives the state to the service user
/// with give_state_dirs. Without a service user, root makes that directory owner-only
/// and takes the file.
x::errors::Error secure(const fs::path &path, const bool dedicated) {
    const bool root = geteuid() == 0;
    const passwd *service_user = nullptr;
#ifdef __linux__
    if (root) service_user = getpwnam("synnax");
#endif
    if (dedicated && service_user != nullptr)
        if (auto err = give_state_dirs(*service_user)) return err;
    FD dir{open(
        path.parent_path().c_str(),
        O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC
    )};
    if (dir.fd < 0) {
        if (errno == ENOENT) return x::errors::NIL;
        return errno_error("failed to open state directory");
    }
    if (dedicated && root && service_user == nullptr) {
        struct stat st{};
        if (fstat(dir.fd, &st) != 0)
            return errno_error("failed to read state directory");
        if (st.st_uid == 0 && fchmod(dir.fd, S_IRWXU) != 0)
            return errno_error("failed to secure state directory");
        if (auto err = take_state_file(dir.fd, path.filename().string())) return err;
    }
    FD file{openat(dir.fd, path.filename().c_str(), O_RDONLY | O_NOFOLLOW | O_CLOEXEC)};
    if (file.fd < 0) {
        if (errno == ENOENT) return x::errors::NIL;
        return errno_error("failed to open state file");
    }
    if (service_user == nullptr) return x::errors::NIL;
    // The service user can put a hard link to any file in its directory.
    struct stat st{};
    if (fstat(file.fd, &st) != 0) return errno_error("failed to read state file");
    if (!S_ISREG(st.st_mode) || st.st_nlink != 1 ||
        (st.st_uid != 0 && st.st_uid != service_user->pw_uid))
        return x::errors::Error(
            STATE_ERROR,
            "refused to give " + path.string() + " to the service user"
        );
    if (fchown(file.fd, service_user->pw_uid, service_user->pw_gid) != 0 ||
        fchmod(file.fd, S_IRUSR | S_IWUSR) != 0)
        return errno_error("failed to give state file to the service user");
    return x::errors::NIL;
}
}
