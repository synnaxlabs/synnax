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

#include <sys/stat.h>
#include <sys/types.h>

#include "x/cpp/fs/open.h"

namespace x::fs {
std::FILE *open_file(const std::string &path) {
    // Binary mode returns the bytes of a DER certificate unchanged.
    return std::fopen(path.c_str(), "rb");
}

bool is_regular(std::FILE *f) {
    struct _stat64 st{};
    return _fstat64(_fileno(f), &st) == 0 && (st.st_mode & _S_IFMT) == _S_IFREG;
}
}
