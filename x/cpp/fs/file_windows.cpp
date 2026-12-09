// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <chrono>
#include <cstddef>
#include <cstring>
#include <string>
#include <system_error>
#include <thread>
#include <vector>

#include <windows.h>

#include "x/cpp/fs/file.h"
#include "x/cpp/fs/temp.h"

namespace x::fs {
namespace {
x::errors::Error last_error(const std::string &msg) {
    const auto code = static_cast<int>(GetLastError());
    return x::errors::Error(
        FS_ERROR,
        msg + ": " + std::system_category().message(code)
    );
}

HANDLE to_handle(const std::intptr_t handle) {
    return reinterpret_cast<HANDLE>(handle);
}

/// @brief the lock covers one byte far past the data, so it does not block reads.
OVERLAPPED lock_range() {
    OVERLAPPED overlapped{};
    overlapped.Offset = MAXDWORD;
    overlapped.OffsetHigh = 0x7FFFFFFF;
    return overlapped;
}

constexpr auto RELEASE_TIMEOUT = std::chrono::seconds(2);

/// @brief returns true when code means that another process holds path open with no
/// delete sharing. A directory, a read-only file, or a missing file at path gives the
/// same access-denied code but never clears.
bool held(const DWORD code, const std::filesystem::path &path) {
    if (code == ERROR_SHARING_VIOLATION) return true;
    if (code != ERROR_ACCESS_DENIED) return false;
    const auto attrs = GetFileAttributesW(path.c_str());
    return attrs != INVALID_FILE_ATTRIBUTES &&
           (attrs & (FILE_ATTRIBUTE_DIRECTORY | FILE_ATTRIBUTE_READONLY)) == 0;
}

/// @brief calls op until it returns true, or until it fails with an error that held
/// does not match for path, or until RELEASE_TIMEOUT. Virus scanners and indexers hold
/// a new file open with no delete sharing for a short time, and an open with DELETE
/// access or a rename of that file fails until they close it. Leaves the last error of
/// op for GetLastError.
template<typename Op>
bool wait_for_release(const Op &op, const std::filesystem::path &path) {
    auto wait = std::chrono::milliseconds(1);
    const auto deadline = std::chrono::steady_clock::now() + RELEASE_TIMEOUT;
    while (true) {
        if (op()) return true;
        const auto code = GetLastError();
        if (!held(code, path) || std::chrono::steady_clock::now() + wait > deadline) {
            SetLastError(code);
            return false;
        }
        std::this_thread::sleep_for(wait);
        wait = std::min(wait * 2, std::chrono::milliseconds(100));
    }
}

bool seek_end(const HANDLE h) {
    return SetFilePointerEx(h, LARGE_INTEGER{}, nullptr, FILE_END) != 0;
}
}

File::File(const std::intptr_t handle): handle(handle) {}

File::~File() {
    // Windows releases the lock of a closed handle only after a delay.
    auto overlapped = lock_range();
    UnlockFileEx(to_handle(this->handle), 0, 1, 0, &overlapped);
    CloseHandle(to_handle(this->handle));
}

std::pair<std::unique_ptr<File>, x::errors::Error>
File::open(const std::filesystem::path &path) {
    // FILE_SHARE_DELETE lets other handles rename or remove the file while it is open.
    const HANDLE h = CreateFileW(
        path.c_str(),
        GENERIC_WRITE | FILE_READ_ATTRIBUTES,
        FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE,
        nullptr,
        OPEN_ALWAYS,
        FILE_ATTRIBUTE_NORMAL,
        nullptr
    );
    if (h == INVALID_HANDLE_VALUE)
        return {nullptr, last_error("failed to open " + path.string())};
    if (!seek_end(h)) {
        auto err = last_error("failed to seek " + path.string());
        CloseHandle(h);
        return {nullptr, err};
    }
    return {
        std::unique_ptr<File>(new File(reinterpret_cast<std::intptr_t>(h))),
        x::errors::NIL
    };
}

std::pair<std::unique_ptr<File>, x::errors::Error>
File::open_read(const std::filesystem::path &path) {
    const HANDLE h = CreateFileW(
        path.c_str(),
        GENERIC_READ,
        FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE,
        nullptr,
        OPEN_EXISTING,
        FILE_ATTRIBUTE_NORMAL,
        nullptr
    );
    if (h == INVALID_HANDLE_VALUE)
        return {nullptr, last_error("failed to open " + path.string())};
    return {
        std::unique_ptr<File>(new File(reinterpret_cast<std::intptr_t>(h))),
        x::errors::NIL
    };
}

std::pair<std::unique_ptr<File>, x::errors::Error>
File::open_rw(const std::filesystem::path &path) {
    const HANDLE h = CreateFileW(
        path.c_str(),
        GENERIC_READ | GENERIC_WRITE,
        FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE,
        nullptr,
        OPEN_EXISTING,
        FILE_ATTRIBUTE_NORMAL,
        nullptr
    );
    if (h == INVALID_HANDLE_VALUE)
        return {nullptr, last_error("failed to open " + path.string())};
    return {
        std::unique_ptr<File>(new File(reinterpret_cast<std::intptr_t>(h))),
        x::errors::NIL
    };
}

std::pair<std::unique_ptr<File>, x::errors::Error>
File::create_rw(const std::filesystem::path &path) {
    const HANDLE h = CreateFileW(
        path.c_str(),
        GENERIC_READ | GENERIC_WRITE,
        FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE,
        nullptr,
        CREATE_NEW,
        FILE_ATTRIBUTE_NORMAL,
        nullptr
    );
    if (h == INVALID_HANDLE_VALUE) {
        const auto code = GetLastError();
        if (code == ERROR_ALREADY_EXISTS || code == ERROR_FILE_EXISTS)
            return {nullptr, x::errors::Error(EXISTS, path.string())};
        return {nullptr, last_error("failed to create " + path.string())};
    }
    return {
        std::unique_ptr<File>(new File(reinterpret_cast<std::intptr_t>(h))),
        x::errors::NIL
    };
}

std::pair<std::size_t, x::errors::Error>
File::read(const std::uint64_t pos, char *dst, const std::size_t size) const {
    std::size_t done = 0;
    while (done < size) {
        OVERLAPPED overlapped{};
        const auto at = pos + done;
        overlapped.Offset = static_cast<DWORD>(at & 0xFFFFFFFF);
        overlapped.OffsetHigh = static_cast<DWORD>(at >> 32);
        const auto len = static_cast<DWORD>(
            std::min<std::size_t>(size - done, MAXDWORD)
        );
        DWORD n = 0;
        if (!ReadFile(to_handle(this->handle), dst + done, len, &n, &overlapped)) {
            if (GetLastError() == ERROR_HANDLE_EOF) break;
            return {done, last_error("failed to read")};
        }
        if (n == 0) break;
        done += n;
    }
    return {done, x::errors::NIL};
}

std::pair<std::uint64_t, x::errors::Error> File::size() const {
    LARGE_INTEGER size{};
    if (!GetFileSizeEx(to_handle(this->handle), &size))
        return {0, last_error("failed to stat")};
    return {static_cast<std::uint64_t>(size.QuadPart), x::errors::NIL};
}

std::pair<bool, x::errors::Error> File::removed() const {
    FILE_STANDARD_INFO info{};
    if (!GetFileInformationByHandleEx(
            to_handle(this->handle),
            FileStandardInfo,
            &info,
            sizeof(info)
        ))
        return {false, last_error("failed to stat")};
    return {info.NumberOfLinks == 0 || info.DeletePending != FALSE, x::errors::NIL};
}

x::errors::Error File::write(std::string_view data) const {
    while (!data.empty()) {
        DWORD n = 0;
        const auto len = static_cast<DWORD>(
            std::min<std::size_t>(data.size(), MAXDWORD)
        );
        if (!WriteFile(to_handle(this->handle), data.data(), len, &n, nullptr))
            return last_error("failed to write");
        data.remove_prefix(n);
    }
    return x::errors::NIL;
}

x::errors::Error File::write_at(std::uint64_t pos, std::string_view data) const {
    while (!data.empty()) {
        OVERLAPPED overlapped{};
        overlapped.Offset = static_cast<DWORD>(pos & 0xFFFFFFFF);
        overlapped.OffsetHigh = static_cast<DWORD>(pos >> 32);
        DWORD n = 0;
        const auto len = static_cast<DWORD>(
            std::min<std::size_t>(data.size(), MAXDWORD)
        );
        if (!WriteFile(to_handle(this->handle), data.data(), len, &n, &overlapped))
            return last_error("failed to write");
        data.remove_prefix(n);
        pos += n;
    }
    return x::errors::NIL;
}

x::errors::Error File::truncate(const std::uint64_t size) const {
    FILE_END_OF_FILE_INFO info{};
    info.EndOfFile.QuadPart = static_cast<LONGLONG>(size);
    const auto h = to_handle(this->handle);
    if (!SetFileInformationByHandle(h, FileEndOfFileInfo, &info, sizeof(info)) ||
        !seek_end(h))
        return last_error("failed to truncate");
    return x::errors::NIL;
}

x::errors::Error File::sync() const {
    if (!FlushFileBuffers(to_handle(this->handle))) return last_error("failed to sync");
    return x::errors::NIL;
}

x::errors::Error File::lock() const {
    auto overlapped = lock_range();
    if (LockFileEx(
            to_handle(this->handle),
            LOCKFILE_EXCLUSIVE_LOCK | LOCKFILE_FAIL_IMMEDIATELY,
            0,
            1,
            0,
            &overlapped
        ))
        return x::errors::NIL;
    if (GetLastError() == ERROR_LOCK_VIOLATION) return LOCKED;
    return last_error("failed to lock");
}

x::errors::Error sync_dir(const std::filesystem::path &) {
    return x::errors::NIL;
}

x::errors::Error
replace(const std::filesystem::path &from, const std::filesystem::path &to) {
    HANDLE h = INVALID_HANDLE_VALUE;
    const auto open = [&] {
        h = CreateFileW(
            from.c_str(),
            DELETE | GENERIC_WRITE,
            FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE,
            nullptr,
            OPEN_EXISTING,
            FILE_ATTRIBUTE_NORMAL,
            nullptr
        );
        return h != INVALID_HANDLE_VALUE;
    };
    if (!wait_for_release(open, from))
        return last_error("failed to open " + from.string());
    std::error_code ec;
    const auto target = std::filesystem::absolute(to, ec).wstring();
    if (ec) {
        CloseHandle(h);
        return x::errors::Error(FS_ERROR, "failed to resolve " + to.string());
    }
    const auto name_size = target.size() * sizeof(wchar_t);
    std::vector<std::byte> buf(sizeof(FILE_RENAME_INFO) + name_size);
    auto *info = reinterpret_cast<FILE_RENAME_INFO *>(buf.data());
    // POSIX semantics replace a file that other handles hold open.
    info->Flags = FILE_RENAME_FLAG_REPLACE_IF_EXISTS | FILE_RENAME_FLAG_POSIX_SEMANTICS;
    info->RootDirectory = nullptr;
    info->FileNameLength = static_cast<DWORD>(name_size);
    std::memcpy(info->FileName, target.data(), name_size);
    auto err = x::errors::NIL;
    const auto rename = [&] {
        return SetFileInformationByHandle(
                   h,
                   FileRenameInfoEx,
                   info,
                   static_cast<DWORD>(buf.size())
               ) != 0;
    };
    if (wait_for_release(rename, to)) {
        if (!FlushFileBuffers(h)) err = last_error("failed to sync " + to.string());
        CloseHandle(h);
        return err;
    }
    const auto code = GetLastError();
    CloseHandle(h);
    // FAT volumes and some network shares have no POSIX rename. There a replace fails
    // while another handle holds the target open.
    if (code != ERROR_INVALID_PARAMETER && code != ERROR_NOT_SUPPORTED &&
        code != ERROR_INVALID_FUNCTION) {
        SetLastError(code);
        return last_error("failed to rename " + from.string());
    }
    const auto move = [&] {
        return MoveFileExW(
                   from.c_str(),
                   to.c_str(),
                   MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH
               ) != 0;
    };
    if (!wait_for_release(move, to))
        return last_error("failed to rename " + from.string());
    return x::errors::NIL;
}

x::errors::Error
rename_new(const std::filesystem::path &from, const std::filesystem::path &to) {
    const auto move = [&] {
        return MoveFileExW(from.c_str(), to.c_str(), MOVEFILE_WRITE_THROUGH) != 0;
    };
    if (wait_for_release(move, from)) return x::errors::NIL;
    const auto code = GetLastError();
    if (code == ERROR_ALREADY_EXISTS || code == ERROR_FILE_EXISTS)
        return x::errors::Error(EXISTS, to.string());
    return last_error("failed to rename " + from.string());
}

x::errors::Error temp::write(
    const std::filesystem::path &tmp,
    const std::filesystem::path &,
    const std::string_view data,
    std::filesystem::perms,
    const OnCreate &on_create
) {
    auto [file, err] = File::open(tmp);
    if (err) return err;
    if (err = on_create(tmp); err) return err;
    if (err = file->truncate(0); err) return err;
    if (err = file->write(data); err) return err;
    return file->sync();
}
}
