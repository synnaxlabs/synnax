// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// A library that the C++ bench job preloads into each benchmark process. Before the
// program starts, it allocates a random number of bytes under 64 KiB and keeps them,
// so each later heap allocation of the process moves by that amount. One new global
// string in a build moves the heap addresses of that build by a fixed amount, and a
// case can run 30% slower at one address than at another. A random pad per process
// gives both builds the same mix of addresses.

#include <cstdint>
#include <cstdlib>

#include <sys/random.h>

namespace {
void *volatile pad = nullptr;

__attribute__((constructor)) void allocate_pad() {
    std::uint16_t r = 0;
    if (getrandom(&r, sizeof(r), 0) != sizeof(r)) return;
    // malloc aligns each chunk to 16 bytes, so a smaller step moves nothing.
    const std::size_t n = r & ~std::uint16_t{15};
    if (n > 0) pad = std::malloc(n);
}
}
