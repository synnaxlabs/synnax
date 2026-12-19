// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// A library that the C++ bench job preloads into each benchmark process. Before the
// program starts, it allocates a random number of bytes under 64 KiB from the main
// malloc arena and keeps them, so each later allocation from that arena moves by that
// amount. The main thread allocates from the main arena, and so does a case that runs
// on it. A worker thread can allocate from an arena of its own, which the pad does not
// move. One new global string in a build moves the main-arena addresses of that build
// by a fixed amount, and a case can run 30% slower at one address than at another. A
// random pad per process gives both builds the same mix of addresses.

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
