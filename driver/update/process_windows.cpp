// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <string>
#include <type_traits>

#include <windows.h>

#include "driver/update/process.h"

namespace driver::update {
namespace {
constexpr auto POLL_INTERVAL = std::chrono::milliseconds(20);

struct CloseHandles {
    void operator()(HANDLE handle) const { CloseHandle(handle); }
};
using Handle = std::unique_ptr<std::remove_pointer_t<HANDLE>, CloseHandles>;

x::errors::Error failed(const std::filesystem::path &program, const std::string &why) {
    return x::errors::Error(
        x::errors::UNEXPECTED,
        "failed to start " + program.string() + ": " + why
    );
}

std::string last_error() {
    return "Windows error " + std::to_string(GetLastError());
}
}

std::pair<int, x::errors::Error> run_program(
    const std::filesystem::path &program,
    const std::vector<std::string> &args,
    const std::filesystem::path &output,
    const std::chrono::milliseconds timeout,
    x::breaker::Breaker &breaker
) {
    SECURITY_ATTRIBUTES inherit{.nLength = sizeof(inherit), .bInheritHandle = TRUE};
    HANDLE raw = CreateFileW(
        output.c_str(),
        GENERIC_WRITE,
        FILE_SHARE_READ,
        &inherit,
        CREATE_ALWAYS,
        FILE_ATTRIBUTE_NORMAL,
        nullptr
    );
    if (raw == INVALID_HANDLE_VALUE) return {0, failed(program, last_error())};
    const Handle file(raw);

    std::wstring command = L"\"" + program.wstring() + L"\"";
    for (const auto &arg: args)
        command += L" " + std::wstring(arg.begin(), arg.end());
    STARTUPINFOW startup{.cb = sizeof(startup), .dwFlags = STARTF_USESTDHANDLES};
    startup.hStdOutput = file.get();
    startup.hStdError = file.get();
    PROCESS_INFORMATION info{};
    if (!CreateProcessW(
            program.c_str(),
            command.data(),
            nullptr,
            nullptr,
            TRUE,
            CREATE_NO_WINDOW,
            nullptr,
            nullptr,
            &startup,
            &info
        ))
        return {0, failed(program, last_error())};
    const Handle process(info.hProcess);
    const Handle thread(info.hThread);

    const auto deadline = std::chrono::steady_clock::now() + timeout;
    while (WaitForSingleObject(process.get(), 0) == WAIT_TIMEOUT) {
        const bool stopped = !breaker.running();
        if (stopped || std::chrono::steady_clock::now() > deadline) {
            TerminateProcess(process.get(), 1);
            // The file of a process that still exits cannot be deleted.
            WaitForSingleObject(process.get(), INFINITE);
            return {0, failed(program, stopped ? "the Driver stops" : "it hangs")};
        }
        breaker.wait_for(POLL_INTERVAL);
    }
    DWORD code = 0;
    if (!GetExitCodeProcess(process.get(), &code))
        return {0, failed(program, last_error())};
    return {static_cast<int>(code), x::errors::NIL};
}
}
