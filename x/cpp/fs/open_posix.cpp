// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdio>
#include <string>

#include <fcntl.h>
#include <sys/stat.h>
#include <unistd.h>

#include "x/cpp/fs/open.h"

namespace x::fs {
std::FILE *open_file(const std::string &path) {
    const int fd = ::open(path.c_str(), O_RDONLY | O_NONBLOCK | O_NOCTTY | O_CLOEXEC);
    if (fd < 0) return nullptr;
    std::FILE *f = fdopen(fd, "rb");
    if (f == nullptr) close(fd);
    return f;
}

bool is_regular(std::FILE *f) {
    struct stat st{};
    return fstat(fileno(f), &st) == 0 && S_ISREG(st.st_mode);
}
}
