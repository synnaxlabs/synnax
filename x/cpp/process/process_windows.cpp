// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <array>
#include <cstddef>
#include <string_view>
#include <system_error>

#include <windows.h>

#include "x/cpp/process/process.h"

namespace x::process {
namespace {
class Handle {
public:
    HANDLE value = INVALID_HANDLE_VALUE;

    Handle() = default;
    explicit Handle(const HANDLE value): value(value) {}
    Handle(const Handle &) = delete;
    Handle &operator=(const Handle &) = delete;
    ~Handle() { this->close(); }

    void close() {
        if (this->value != INVALID_HANDLE_VALUE) CloseHandle(this->value);
        this->value = INVALID_HANDLE_VALUE;
    }
};

errors::Error system_error(const std::string &action, const DWORD code) {
    return {
        PROCESS_ERROR,
        action + ": " + std::system_category().message(static_cast<int>(code))
    };
}

std::wstring widen(const std::string &utf8) {
    if (utf8.empty()) return {};
    const int size = static_cast<int>(utf8.size());
    std::wstring wide(
        MultiByteToWideChar(CP_UTF8, 0, utf8.data(), size, nullptr, 0),
        L'\0'
    );
    MultiByteToWideChar(
        CP_UTF8,
        0,
        utf8.data(),
        size,
        wide.data(),
        static_cast<int>(wide.size())
    );
    return wide;
}

/// @brief quotes an argument the way the C runtime of the program splits them: a
/// backslash is special only before a quote.
std::wstring quote(const std::wstring &arg) {
    std::wstring quoted = L"\"";
    std::size_t slashes = 0;
    for (const wchar_t c: arg) {
        if (c == L'\\') {
            slashes++;
            continue;
        }
        quoted.append(c == L'"' ? slashes * 2 + 1 : slashes, L'\\');
        quoted += c;
        slashes = 0;
    }
    quoted.append(slashes * 2, L'\\');
    return quoted + L"\"";
}

std::wstring
environment(const std::map<std::string, std::optional<std::string>> &changes) {
    const auto changed = [&changes](const std::wstring_view entry) {
        return std::ranges::any_of(changes, [entry](const auto &change) {
            const auto prefix = widen(change.first) + L"=";
            return entry.size() >= prefix.size() &&
                   _wcsnicmp(entry.data(), prefix.data(), prefix.size()) == 0;
        });
    };
    std::wstring block;
    wchar_t *vars = GetEnvironmentStringsW();
    for (const wchar_t *var = vars; var != nullptr && *var != L'\0';) {
        const std::wstring_view entry(var);
        if (!changed(entry)) block.append(entry).push_back(L'\0');
        var += entry.size() + 1;
    }
    if (vars != nullptr) FreeEnvironmentStringsW(vars);
    for (const auto &[name, value]: changes)
        if (value) block.append(widen(name) + L"=" + widen(*value)).push_back(L'\0');
    block.push_back(L'\0');
    return block;
}

/// @brief starts the program with input and output, and lets it inherit only them.
errors::Error
start(const Config &cfg, const HANDLE input, const HANDLE output, Handle &process) {
    std::wstring command = quote(cfg.program.wstring());
    for (const auto &arg: cfg.args)
        command += L" " + quote(widen(arg));
    auto block = environment(cfg.env);

    SIZE_T size = 0;
    InitializeProcThreadAttributeList(nullptr, 1, 0, &size);
    std::vector<std::byte> storage(size);
    auto *attributes = reinterpret_cast<LPPROC_THREAD_ATTRIBUTE_LIST>(storage.data());
    if (InitializeProcThreadAttributeList(attributes, 1, 0, &size) == 0)
        return system_error("failed to prepare the process", GetLastError());
    std::array<HANDLE, 2> inherited{input, output};
    STARTUPINFOEXW startup{};
    startup.StartupInfo.cb = sizeof(startup);
    startup.StartupInfo.dwFlags = STARTF_USESTDHANDLES;
    startup.StartupInfo.hStdInput = input;
    startup.StartupInfo.hStdOutput = output;
    startup.StartupInfo.hStdError = output;
    startup.lpAttributeList = attributes;
    PROCESS_INFORMATION info{};
    const bool started = UpdateProcThreadAttribute(
                             attributes,
                             0,
                             PROC_THREAD_ATTRIBUTE_HANDLE_LIST,
                             inherited.data(),
                             sizeof(inherited),
                             nullptr,
                             nullptr
                         ) != 0 &&
                         CreateProcessW(
                             cfg.program.c_str(),
                             command.data(),
                             nullptr,
                             nullptr,
                             TRUE,
                             CREATE_NO_WINDOW | CREATE_UNICODE_ENVIRONMENT |
                                 EXTENDED_STARTUPINFO_PRESENT,
                             block.data(),
                             cfg.dir.empty() ? nullptr : cfg.dir.c_str(),
                             &startup.StartupInfo,
                             &info
                         ) != 0;
    const DWORD code = GetLastError();
    DeleteProcThreadAttributeList(attributes);
    if (!started) return system_error("failed to start the process", code);
    CloseHandle(info.hThread);
    process.value = info.hProcess;
    return errors::NIL;
}
}

std::pair<Result, errors::Error> run(const Config &cfg) {
    SECURITY_ATTRIBUTES inherit{};
    inherit.nLength = sizeof(inherit);
    inherit.bInheritHandle = TRUE;
    const Handle input(CreateFileW(
        L"NUL",
        GENERIC_READ,
        FILE_SHARE_READ | FILE_SHARE_WRITE,
        &inherit,
        OPEN_EXISTING,
        0,
        nullptr
    ));
    if (input.value == INVALID_HANDLE_VALUE)
        return {{}, system_error("failed to open NUL", GetLastError())};
    Handle output;
    Handle output_writer;
    if (CreatePipe(&output.value, &output_writer.value, &inherit, 0) == 0)
        return {{}, system_error("failed to create a pipe", GetLastError())};

    Handle process;
    if (auto err = start(cfg, input.value, output_writer.value, process); err)
        return {{}, err};
    // The read ends only when no process holds the write end.
    output_writer.close();

    Result result;
    std::array<char, 4096> buf{};
    DWORD n = 0;
    while (ReadFile(
               output.value,
               buf.data(),
               static_cast<DWORD>(buf.size()),
               &n,
               nullptr
           ) != 0)
        result.output.append(buf.data(), n);
    const DWORD read_code = GetLastError();
    WaitForSingleObject(process.value, INFINITE);
    DWORD code = 0;
    if (GetExitCodeProcess(process.value, &code) == 0)
        return {{}, system_error("failed to wait for the process", GetLastError())};
    result.code = static_cast<int>(code);
    if (read_code != ERROR_BROKEN_PIPE)
        return {result, system_error("failed to read from the process", read_code)};
    return {result, errors::NIL};
}
}
