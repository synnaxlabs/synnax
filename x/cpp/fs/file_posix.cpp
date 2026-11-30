// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cerrno>
#include <cstdio>
#include <random>
#include <string>
#include <system_error>

#include <fcntl.h>
#include <sys/file.h>
#include <sys/stat.h>
#include <unistd.h>

#include "x/cpp/fs/file.h"

namespace x::fs {
namespace {
x::errors::Error errno_error(const std::string &msg) {
    return x::errors::Error(
        FS_ERROR,
        msg + ": " + std::generic_category().message(errno)
    );
}

/// @brief fsync on macOS does not flush the drive cache, so it needs F_FULLFSYNC. Some
/// file systems do not support F_FULLFSYNC, and only get fsync.
int full_sync(const int fd) {
#ifdef __APPLE__
    if (fcntl(fd, F_FULLFSYNC) == 0) return 0;
    if (errno != ENOTSUP && errno != EINVAL && errno != ENOTTY) return -1;
#endif
    return fsync(fd);
}

x::errors::Error write_all(const int fd, std::string_view data) {
    while (!data.empty()) {
        const auto n = ::write(fd, data.data(), data.size());
        if (n < 0 && errno == EINTR) continue;
        if (n < 0) return errno_error("failed to write");
        data.remove_prefix(static_cast<std::size_t>(n));
    }
    return x::errors::NIL;
}

/// @brief gives fd the owner and mode of the regular file at target, if one exists.
x::errors::Error
keep_owner_and_mode(const int fd, const std::filesystem::path &target) {
    struct stat old{};
    if (lstat(target.c_str(), &old) != 0) {
        if (errno == ENOENT) return x::errors::NIL;
        return errno_error("failed to read " + target.string());
    }
    if (!S_ISREG(old.st_mode)) return x::errors::NIL;
    struct stat st{};
    if (fstat(fd, &st) != 0) return errno_error("failed to read temp file");
    // fchown can clear the setuid and setgid bits, so it goes before fchmod.
    if ((st.st_uid != old.st_uid || st.st_gid != old.st_gid) &&
        fchown(fd, old.st_uid, old.st_gid) != 0)
        return errno_error("failed to keep the owner of " + target.string());
    if (fchmod(fd, old.st_mode & 07777) != 0)
        return errno_error("failed to keep the mode of " + target.string());
    return x::errors::NIL;
}

x::errors::Error write_temp(
    const std::filesystem::path &tmp,
    const std::filesystem::path &target,
    const std::string_view data,
    const std::filesystem::perms mode
) {
    const int fd = ::open(
        tmp.c_str(),
        O_WRONLY | O_CREAT | O_EXCL | O_NOFOLLOW | O_CLOEXEC,
        static_cast<mode_t>(mode)
    );
    if (fd < 0) return errno_error("failed to create " + tmp.string());
    auto err = keep_owner_and_mode(fd, target);
    if (!err) err = write_all(fd, data);
    if (!err && full_sync(fd) != 0) err = errno_error("failed to sync");
    close(fd);
    return err;
}
}

File::File(const std::intptr_t handle): handle(handle) {}

File::~File() {
    close(static_cast<int>(this->handle));
}

std::pair<std::unique_ptr<File>, x::errors::Error>
File::open(const std::filesystem::path &path) {
    const int fd = ::open(
        path.c_str(),
        O_WRONLY | O_CREAT | O_APPEND | O_CLOEXEC,
        0644
    );
    if (fd < 0) return {nullptr, errno_error("failed to open " + path.string())};
    return {std::unique_ptr<File>(new File(fd)), x::errors::NIL};
}

x::errors::Error File::write(const std::string_view data) const {
    return write_all(static_cast<int>(this->handle), data);
}

x::errors::Error File::truncate(const std::uint64_t size) const {
    if (ftruncate(static_cast<int>(this->handle), static_cast<off_t>(size)) != 0)
        return errno_error("failed to truncate");
    return x::errors::NIL;
}

x::errors::Error File::sync() const {
    if (full_sync(static_cast<int>(this->handle)) != 0)
        return errno_error("failed to sync");
    return x::errors::NIL;
}

x::errors::Error File::lock() const {
    if (flock(static_cast<int>(this->handle), LOCK_EX | LOCK_NB) == 0)
        return x::errors::NIL;
    if (errno == EWOULDBLOCK) return LOCKED;
    return errno_error("failed to lock");
}

x::errors::Error sync_dir(const std::filesystem::path &dir) {
    const int fd = ::open(dir.c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC);
    if (fd < 0) return errno_error("failed to open " + dir.string());
    auto err = full_sync(fd) == 0 ? x::errors::NIL
                                  : errno_error("failed to sync " + dir.string());
    close(fd);
    return err;
}

x::errors::Error
replace(const std::filesystem::path &from, const std::filesystem::path &to) {
    if (std::rename(from.c_str(), to.c_str()) != 0)
        return errno_error("failed to rename " + from.string());
    return x::errors::NIL;
}

x::errors::Error create(
    const std::filesystem::path &path,
    const std::string_view data,
    const std::filesystem::perms mode
) {
    auto tmp = path;
    tmp += ".tmp." + std::to_string(std::random_device()());
    auto err = write_temp(tmp, path, data, mode);
    if (!err) err = replace(tmp, path);
    if (err) {
        std::error_code ec;
        std::filesystem::remove(tmp, ec);
        return err;
    }
    const auto dir = path.parent_path();
    return sync_dir(dir.empty() ? "." : dir);
}
}
