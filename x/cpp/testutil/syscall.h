// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstddef>
#include <cstdint>
#include <functional>
#include <optional>
#include <thread>
#include <vector>

#include "gtest/gtest.h"
#include <linux/filter.h>
#include <linux/seccomp.h>
#include <sys/prctl.h>

namespace x::testutil {
/// @brief a system call that the kernel refuses with an errno.
struct Refusal {
    /// @brief the number of the call, such as SYS_mlockall.
    long call;
    /// @brief the errno the call fails with.
    int err;
    /// @brief the index of the argument that value matches.
    uint32_t arg = 0;
    /// @brief refuses only a call whose argument has this value. Refuses every call
    /// when empty.
    std::optional<uint32_t> value = std::nullopt;
};

/// @brief makes the kernel refuse a system call of this thread, and of each thread it
/// starts from now on. No thread can undo it, so call it on a thread that ends.
/// @returns false when the kernel does not take the filter.
[[nodiscard]] inline bool refuse(const Refusal &refusal) {
    const uint32_t arg = offsetof(seccomp_data, args) + refusal.arg * sizeof(uint64_t);
    // Every value is at least 0, so BPF_JGE with 0 matches all of them.
    const uint16_t match = refusal.value ? BPF_JEQ : BPF_JGE;
    std::vector<sock_filter> code{
        BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(seccomp_data, nr)),
        BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, static_cast<uint32_t>(refusal.call), 0, 3),
        BPF_STMT(BPF_LD | BPF_W | BPF_ABS, arg),
        BPF_JUMP(
            static_cast<uint16_t>(BPF_JMP | match | BPF_K),
            refusal.value.value_or(0),
            0,
            1
        ),
        BPF_STMT(
            BPF_RET | BPF_K,
            SECCOMP_RET_ERRNO | static_cast<uint32_t>(refusal.err)
        ),
        BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ALLOW),
    };
    const sock_fprog program{
        .len = static_cast<unsigned short>(code.size()),
        .filter = code.data(),
    };
    return prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) == 0 &&
           prctl(PR_SET_SECCOMP, SECCOMP_MODE_FILTER, &program) == 0;
}

/// @brief runs body on a thread of its own whose system calls in refusals fail. Other
/// threads keep the calls.
inline void
with_refused(const std::vector<Refusal> &refusals, const std::function<void()> &body) {
    std::thread([&] {
        for (const auto &refusal: refusals)
            ASSERT_TRUE(refuse(refusal));
        body();
    }).join();
}
}
