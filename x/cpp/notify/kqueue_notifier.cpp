// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/// A pipe-based notifier for macOS. An EVFILT_USER event cannot be watched from
/// another kqueue through EVFILT_READ, and the runtime's event loop watches notifier
/// fds from its own kqueue. A pipe gives an fd that becomes readable when signaled, as
/// eventfd does on Linux, with no userspace mutex, no allocation, and bounded latency.

#include <system_error>

#include <fcntl.h>
#include <poll.h>
#include <unistd.h>

#include "x/cpp/notify/notify.h"

namespace x::notify {

class PipeNotifier final : public Notifier {
    int read_fd = -1;
    int write_fd = -1;

public:
    PipeNotifier() {
        int fds[2];
        if (pipe(fds) == -1)
            throw std::system_error(errno, std::system_category(), "pipe");

        this->read_fd = fds[0];
        this->write_fd = fds[1];

        fcntl(this->read_fd, F_SETFL, O_NONBLOCK);
        fcntl(this->write_fd, F_SETFL, O_NONBLOCK);
        fcntl(this->read_fd, F_SETFD, FD_CLOEXEC);
        fcntl(this->write_fd, F_SETFD, FD_CLOEXEC);
    }

    ~PipeNotifier() override {
        if (this->read_fd != -1) close(this->read_fd);
        if (this->write_fd != -1) close(this->write_fd);
    }

    PipeNotifier(const PipeNotifier &) = delete;
    PipeNotifier &operator=(const PipeNotifier &) = delete;
    PipeNotifier(PipeNotifier &&) = delete;
    PipeNotifier &operator=(PipeNotifier &&) = delete;

    void signal() override {
        const char byte = 1;
        [[maybe_unused]] auto _ = write(this->write_fd, &byte, 1);
    }

    bool wait(const telem::TimeSpan timeout) override {
        if (this->drain()) return true;

        pollfd pfd = {this->read_fd, POLLIN, 0};
        const int timeout_ms = poll_timeout_ms(timeout);

        if (::poll(&pfd, 1, timeout_ms) > 0) {
            static_cast<void>(this->drain());
            return true;
        }
        return false;
    }

    bool poll() override { return this->drain(); }

    [[nodiscard]] int fd() const override { return this->read_fd; }

    [[nodiscard]] void *native_handle() const override { return nullptr; }

private:
    [[nodiscard]] bool drain() const {
        char buf[64];
        bool drained = false;
        while (read(this->read_fd, buf, sizeof(buf)) > 0)
            drained = true;
        return drained;
    }
};

std::unique_ptr<Notifier> create() {
    return std::make_unique<PipeNotifier>();
}

}
