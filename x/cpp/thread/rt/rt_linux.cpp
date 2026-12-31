// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cerrno>
#include <fstream>
#include <mutex>
#include <set>
#include <span>
#include <string>
#include <system_error>
#include <thread>

#include "absl/log/log.h"
#include <dirent.h>
#include <link.h>
#include <linux/sched.h>
#include <pthread.h>
#include <sched.h>
#include <sys/mman.h>
#include <sys/prctl.h>
#include <sys/syscall.h>
#include <unistd.h>

#include "x/cpp/thread/rt/irq.h"
#include "x/cpp/thread/rt/rt.h"

namespace x::thread::rt {
namespace {
#ifndef SCHED_DEADLINE
#define SCHED_DEADLINE 6
#endif

#ifndef MCL_ONFAULT
#define MCL_ONFAULT 4
#endif

struct sched_attr {
    uint32_t size;
    uint32_t sched_policy;
    uint64_t sched_flags;
    int32_t sched_nice;
    uint32_t sched_priority;
    uint64_t sched_runtime;
    uint64_t sched_deadline;
    uint64_t sched_period;
};

int sched_setattr(pid_t pid, const sched_attr *attr, unsigned int flags) {
    return static_cast<int>(syscall(SYS_sched_setattr, pid, attr, flags));
}

bool test_sched_fifo() {
    struct sched_param param{};
    param.sched_priority = 1;
    const int orig_policy = sched_getscheduler(0);
    struct sched_param orig_param{};
    sched_getparam(0, &orig_param);
    if (sched_setscheduler(0, SCHED_FIFO, &param) == 0) {
        sched_setscheduler(0, orig_policy, &orig_param);
        return true;
    }
    return false;
}

bool test_sched_deadline() {
    sched_attr attr = {};
    attr.size = sizeof(attr);
    attr.sched_policy = SCHED_DEADLINE;
    attr.sched_runtime = 100000;
    attr.sched_deadline = 500000;
    attr.sched_period = 1000000;
    if (sched_setattr(0, &attr, 0) == 0) {
        struct sched_param param{};
        sched_setscheduler(0, SCHED_OTHER, &param);
        return true;
    }
    return false;
}

bool test_mlockall() {
    if (mlockall(MCL_CURRENT) == 0) {
        munlockall();
        return true;
    }
    return false;
}

bool apply_deadline_scheduler(const Config &cfg) {
    sched_attr attr = {};
    attr.size = sizeof(attr);
    attr.sched_policy = SCHED_DEADLINE;
    attr.sched_runtime = static_cast<uint64_t>(cfg.computation.nanoseconds());
    attr.sched_deadline = static_cast<uint64_t>(cfg.deadline.nanoseconds());
    attr.sched_period = static_cast<uint64_t>(cfg.period.nanoseconds());
    if (sched_setattr(0, &attr, 0) == 0) {
        VLOG(1) << "[xthread] Set SCHED_DEADLINE: period=" << cfg.period
                << " computation=" << cfg.computation << " deadline=" << cfg.deadline;
        return true;
    }
    LOG(WARNING) << "[xthread] Failed to set SCHED_DEADLINE: "
                 << std::generic_category().message(errno)
                 << " (falling back to SCHED_FIFO)";
    return false;
}

/// @brief migrates IRQs off the specified cores by writing to /proc/irq/*/smp_affinity.
/// Requires root or CAP_SYS_NICE.
void migrate_irqs(const std::set<int> &cores) {
    const auto num_cpus = static_cast<int>(std::thread::hardware_concurrency());
    if (num_cpus <= 1) return;
    const auto mask = irq_affinity_mask(cores, num_cpus);
    DIR *dir = opendir("/proc/irq");
    if (dir == nullptr) return;
    int migrated = 0;
    int failed = 0;
    while (auto *entry = readdir(dir)) {
        if (entry->d_type != DT_DIR) continue;
        char *end = nullptr;
        strtol(entry->d_name, &end, 10);
        if (*end != '\0') continue;
        const std::string path = std::string("/proc/irq/") + entry->d_name +
                                 "/smp_affinity";
        std::ofstream file(path);
        if (!file.is_open()) {
            failed++;
            continue;
        }
        file << mask;
        if (file.good())
            migrated++;
        else
            failed++;
    }
    closedir(dir);
    if (migrated > 0)
        VLOG(1) << "[xthread] migrated " << migrated << " IRQs off cores {" <<
            [&]() {
                std::string s;
                for (auto it = cores.begin(); it != cores.end(); ++it) {
                    if (it != cores.begin()) s += ',';
                    s += std::to_string(*it);
                }
                return s;
            }()
                << "} (mask=" << mask << ")";
    if (failed > 0)
        VLOG(1) << "[xthread] failed to migrate " << failed
                << " IRQs (some are CPU-bound)";
}

/// @brief tracks which cores have had IRQs migrated off them so we only do it once per
/// core across multiple apply_config calls.
std::set<int> &migrated_cores() {
    static std::set<int> cores;
    return cores;
}

std::mutex &migrated_cores_mu() {
    static std::mutex mu;
    return mu;
}

/// @brief loads and locks the code and data of the program and its libraries, so that a
/// thread never waits for the disk the first time it runs a function or reads a
/// constant.
/// @returns 0, or the errno of the first segment that failed.
int lock_program() {
    // The walk stops at the first value that is not 0, and returns it.
    return dl_iterate_phdr(
        [](dl_phdr_info *info, size_t, void *) {
            for (const auto &segment: std::span(info->dlpi_phdr, info->dlpi_phnum)) {
                if (segment.p_type != PT_LOAD) continue;
                // NOLINTNEXTLINE(performance-no-int-to-ptr): the loader gives integers
                const auto *start = reinterpret_cast<const void *>(
                    info->dlpi_addr + segment.p_vaddr
                );
                if (mlock(start, segment.p_memsz) != 0) return errno;
            }
            return 0;
        },
        nullptr
    );
}

/// @brief loads and locks the whole stack of the calling thread.
/// @returns 0, or the errno of the failure.
int lock_stack() {
    pthread_attr_t attr;
    if (const int err = pthread_getattr_np(pthread_self(), &attr); err != 0) return err;
    void *start = nullptr;
    size_t size = 0;
    const int err = pthread_attr_getstack(&attr, &start, &size);
    pthread_attr_destroy(&attr);
    if (err != 0) return err;
    return mlock(start, size) == 0 ? 0 : errno;
}

/// @brief locks each page of the process in RAM once a thread touches it.
/// @returns 0, or the errno of the failure.
int lock_on_touch() {
    // Without MCL_ONFAULT, the kernel fills every mapped page first, 8 MB for each
    // thread stack. The calling thread waits for that, and so does each thread that
    // maps memory or starts a thread.
    constexpr int ALL = MCL_CURRENT | MCL_FUTURE;
    if (mlockall(ALL | MCL_ONFAULT) == 0) return 0;
    // Linux before 4.4 refuses MCL_ONFAULT with EINVAL.
    return errno == EINVAL && mlockall(ALL) == 0 ? 0 : errno;
}

/// @brief locks each page of the process in RAM once a thread touches it, and loads
/// the program and the stack of the calling thread at once.
/// @returns 0, or the errno of the failure.
int lock_memory() {
    if (const int err = lock_on_touch(); err != 0) return err;
    if (const int err = lock_program(); err != 0) return err;
    return lock_stack();
}

void apply_sched_fifo(int priority) {
    struct sched_param param{};
    param.sched_priority = priority;
    if (sched_setscheduler(0, SCHED_FIFO, &param) == -1)
        LOG(WARNING) << "[xthread] Failed to set SCHED_FIFO priority " << priority
                     << ": " << std::generic_category().message(errno)
                     << " (requires CAP_SYS_NICE or root)";
    else
        VLOG(1) << "[xthread] Set RT priority to " << priority;
}
}

Capabilities capabilities() {
    static Capabilities caps = [] {
        Capabilities c;
        c.priority_scheduling = {true, test_sched_fifo()};
        c.deadline_scheduling = {true, test_sched_deadline()};
        c.cpu_affinity = {true, true};
        c.memory_locking = {true, test_mlockall()};
        return c;
    }();
    return caps;
}

std::string Capabilities::permissions_guidance() const {
    std::string guidance;
    if (this->priority_scheduling.missing_permissions()) {
        guidance += "  To enable RT scheduling, either:\n";
        guidance += "    - Run as root (not recommended)\n";
        guidance += "    - Grant capability: sudo setcap cap_sys_nice+ep <binary>\n";
        guidance += "    - Add to /etc/security/limits.conf:\n";
        guidance += "        @realtime  -  rtprio  99\n";
    }
    if (this->memory_locking.missing_permissions()) {
        guidance += "  To enable memory locking:\n";
        guidance += "    - Grant capability: sudo setcap cap_ipc_lock+ep <binary>\n";
        guidance += "    - Or add to /etc/security/limits.conf:\n";
        guidance += "        @realtime  -  memlock  unlimited\n";
    }
    if (!guidance.empty()) {
        guidance = "To enable real-time features:\n" + guidance;
        guidance +=
            "  setcap replaces the capabilities of the binary, so name in one\n";
        guidance += "  command every capability that `getcap <binary>` lists.\n";
        guidance += "  After editing limits.conf, log out and back in.";
    }
    return guidance;
}

bool has_support() {
    return capabilities().any();
}

void apply_config(const Config &cfg) {
    // Set CPU affinity before scheduler policy — SCHED_DEADLINE rejects affinity
    // changes after the policy is applied on RT kernels.
    int target_cpu = cfg.cpu_affinity;
    if (target_cpu == CPU_AFFINITY_AUTO) {
        const auto n = std::thread::hardware_concurrency();
        target_cpu = n > 1 ? static_cast<int>(n - 1) : CPU_AFFINITY_NONE;
    }

    if (target_cpu >= 0) {
        cpu_set_t cpuset;
        CPU_ZERO(&cpuset);
        CPU_SET(target_cpu, &cpuset);
        if (sched_setaffinity(0, sizeof(cpuset), &cpuset) == -1)
            LOG(WARNING) << "[xthread] Failed to set CPU affinity to core "
                         << target_cpu << ": "
                         << std::generic_category().message(errno);
        else {
            VLOG(1) << "[xthread] Pinned to CPU " << target_cpu;
            std::unique_lock lock(migrated_cores_mu());
            auto &already = migrated_cores();
            if (already.insert(target_cpu).second) {
                auto all_rt = already;
                lock.unlock();
                migrate_irqs(all_rt);
            }
        }
    }

    if (cfg.enabled) {
        bool used_deadline = false;
        if (cfg.prefer_deadline_scheduler && cfg.has_timing())
            used_deadline = apply_deadline_scheduler(cfg);
        if (!used_deadline) apply_sched_fifo(cfg.priority);
        if (prctl(PR_SET_TIMERSLACK, 1) == -1)
            LOG(WARNING) << "[xthread] failed to set timer slack: "
                         << std::generic_category().message(errno);
        else
            VLOG(1) << "[xthread] set timer slack to 1ns";
    }

    if (cfg.lock_memory) {
        if (const int err = lock_memory(); err != 0)
            LOG(WARNING) << "[xthread] Failed to lock memory: "
                         << std::generic_category().message(err)
                         << " (requires CAP_IPC_LOCK)";
        else
            VLOG(1) << "[xthread] Locked memory pages";
    }
}
}
