// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cerrno>
#include <cstddef>
#include <filesystem>
#include <fstream>
#include <sstream>
#include <string>
#include <thread>
#include <vector>

#include "absl/log/scoped_mock_log.h"
#include "gmock/gmock.h"
#include "gtest/gtest.h"
#include <pthread.h>
#include <sys/mman.h>
#include <sys/syscall.h>
#include <unistd.h>

#include "x/cpp/defer/defer.h"
#include "x/cpp/testutil/syscall.h"
#include "x/cpp/thread/rt/rt.h"

namespace x::thread::rt {
namespace {
/// @returns the number of pages of a page-aligned range that are in RAM.
size_t resident_pages(void *start, const size_t size) {
    const auto page = static_cast<size_t>(sysconf(_SC_PAGESIZE));
    std::vector<unsigned char> pages((size + page - 1) / page);
    EXPECT_EQ(mincore(start, size, pages.data()), 0);
    size_t count = 0;
    for (const auto p: pages)
        count += p & 1U;
    return count;
}

/// @brief the memory of the mappings of this program's file, in kB.
struct ProgramMemory {
    size_t mapped = 0;
    size_t loaded = 0;
};

/// @returns the memory that this process maps from its program file, and the part of it
/// that a thread can read with no page fault.
ProgramMemory program_memory() {
    const auto program = std::filesystem::read_symlink("/proc/self/exe").string();
    std::ifstream smaps("/proc/self/smaps");
    ProgramMemory memory;
    bool in_program = false;
    std::string line;
    while (std::getline(smaps, line)) {
        std::istringstream fields(line);
        std::string name;
        size_t kb = 0;
        fields >> name;
        // The first line of a mapping starts with its address range.
        if (!name.ends_with(':'))
            in_program = line.ends_with(program);
        else if (in_program && name == "Size:" && fields >> kb)
            memory.mapped += kb;
        else if (in_program && name == "Rss:" && fields >> kb)
            memory.loaded += kb;
    }
    return memory;
}

/// @brief whether ASan replaces mlock and mlockall with calls that do nothing.
#if defined(__SANITIZE_ADDRESS__)
constexpr bool LOCK_REPLACED = true;
#else
constexpr bool LOCK_REPLACED = false;
#endif

/// @returns whether the process may lock 256 MB. Without CAP_IPC_LOCK, the limit on
/// locked memory can let the lock of a small process through, and then refuse the stack
/// and heap of a new thread.
bool may_lock() {
    constexpr size_t PROBE = size_t{256} * 1024 * 1024;
    void *mem = mmap(
        nullptr,
        PROBE,
        PROT_READ | PROT_WRITE,
        MAP_PRIVATE | MAP_ANONYMOUS,
        -1,
        0
    );
    if (mem == MAP_FAILED) return false;
    const defer::defer unmap([mem] { munmap(mem, PROBE); });
    return mlock2(mem, PROBE, MLOCK_ONFAULT) == 0;
}

/// @brief runs fn on a thread that applied a config with lock_memory, then unlocks the
/// memory of the process.
template<typename Fn>
void with_locked_memory(const Fn &fn) {
    std::thread([&fn] {
        const defer::defer unlock([] { munlockall(); });
        apply_config({.lock_memory = true});
        fn();
    }).join();
}
}

class LockMemoryTest : public testing::Test {
protected:
    void SetUp() override {
        if (LOCK_REPLACED) GTEST_SKIP() << "ASan locks no memory";
        if (!may_lock()) GTEST_SKIP() << "the process may not lock its memory";
    }
};

/// @brief it should not fill the memory that a thread maps after the lock, such as the
/// stack of a new thread, so that the start of a thread stays fast.
TEST_F(LockMemoryTest, LeavesNewMemoryUnfilledUntilTouched) {
    with_locked_memory([] {
        constexpr size_t SIZE = size_t{8} * 1024 * 1024;
        void *mem = mmap(
            nullptr,
            SIZE,
            PROT_READ | PROT_WRITE,
            MAP_PRIVATE | MAP_ANONYMOUS,
            -1,
            0
        );
        ASSERT_NE(mem, MAP_FAILED);
        const defer::defer unmap([mem] { munmap(mem, SIZE); });
        EXPECT_EQ(resident_pages(mem, SIZE), 0);
        *static_cast<volatile char *>(mem) = 1;
        EXPECT_GT(resident_pages(mem, SIZE), 0);
    });
}

/// @brief it should fill the stack of the thread that takes the lock, so that the
/// thread never faults on its own stack.
TEST_F(LockMemoryTest, FillsTheStackOfTheCallingThread) {
    with_locked_memory([] {
        pthread_attr_t attr;
        ASSERT_EQ(pthread_getattr_np(pthread_self(), &attr), 0);
        void *start = nullptr;
        size_t size = 0;
        ASSERT_EQ(pthread_attr_getstack(&attr, &start, &size), 0);
        pthread_attr_destroy(&attr);
        const auto page = static_cast<size_t>(sysconf(_SC_PAGESIZE));
        EXPECT_EQ(resident_pages(start, size), size / page);
    });
}

/// @brief it should load the code and data of the program, so that a thread never waits
/// for the disk the first time it runs a function or reads a constant.
TEST_F(LockMemoryTest, LoadsTheProgram) {
    with_locked_memory([] {
        const auto memory = program_memory();
        EXPECT_GT(memory.mapped, 0);
        EXPECT_EQ(memory.loaded, memory.mapped);
    });
}

/// @brief it should not warn when the system takes each lock. ASan takes them all, so
/// there this spec needs no permission.
TEST(LockMemoryWarningTest, StaysSilentWhenTheSystemTakesTheLock) {
    if (!LOCK_REPLACED && !may_lock())
        GTEST_SKIP() << "the process may not lock its memory";
    absl::ScopedMockLog log(absl::MockLogDefault::kIgnoreUnexpected);
    EXPECT_CALL(log, Log(absl::LogSeverity::kWarning, testing::_, testing::_)).Times(0);
    log.StartCapturingLogs();
    with_locked_memory([] {});
}

/// @brief it should warn when the system refuses the lock. ASan sends no mlockall to
/// the kernel. There, the refused sched_getaffinity fails the search for the stack.
TEST(LockMemoryWarningTest, WarnsWhenTheSystemRefusesTheLock) {
    absl::ScopedMockLog log(absl::MockLogDefault::kIgnoreUnexpected);
    EXPECT_CALL(
        log,
        Log(absl::LogSeverity::kWarning,
            testing::_,
            testing::HasSubstr("Failed to lock memory: Operation not permitted"))
    );
    log.StartCapturingLogs();
    testutil::with_refused(
        {
            {.call = SYS_mlockall, .err = EPERM},
            {.call = SYS_sched_getaffinity, .err = EPERM},
        },
        [] { apply_config({.lock_memory = true}); }
    );
}
}
