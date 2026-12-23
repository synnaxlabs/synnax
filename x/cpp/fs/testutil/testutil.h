// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#ifndef _WIN32
#include <csignal>

#include <sys/resource.h>

namespace x::fs {
/// @brief makes each write of the process past limit bytes of a file fail with EFBIG
/// until it is destroyed.
class FileSizeLimit {
    rlimit prev{};
    void (*prev_handler)(int);

public:
    explicit FileSizeLimit(const rlim_t limit):
        prev_handler(std::signal(SIGXFSZ, SIG_IGN)) {
        getrlimit(RLIMIT_FSIZE, &this->prev);
        const rlimit next{.rlim_cur = limit, .rlim_max = this->prev.rlim_max};
        setrlimit(RLIMIT_FSIZE, &next);
    }

    FileSizeLimit(const FileSizeLimit &) = delete;
    FileSizeLimit &operator=(const FileSizeLimit &) = delete;

    ~FileSizeLimit() {
        setrlimit(RLIMIT_FSIZE, &this->prev);
        std::signal(SIGXFSZ, this->prev_handler);
    }
};
}
#endif
