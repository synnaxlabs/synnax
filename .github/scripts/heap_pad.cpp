// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// A library that the C++ bench job preloads into each benchmark process. It allocates
// a random number of bytes under 64 KiB from the main malloc arena before the static
// initializers of the program run, and again after they run, before main. It keeps
// both, so each later allocation from that arena moves by a random amount. The main
// thread allocates from the main arena, and so does a case that runs on it. A worker
// thread can allocate from an arena of its own, which the pads do not move. One new
// global string or set in a build moves the main-arena addresses of that build by a
// fixed amount, and a case can run 30% slower at one address than at another. The
// first pad moves all of the arena. The second pad moves what the program allocates
// at run time from what its globals allocated, as a new global moves only the second.
// Random pads per process give both builds the same mix of addresses.

#include <cstdint>
#include <cstdlib>

#include <dlfcn.h>
#include <sys/random.h>

namespace {
void *volatile init_pad = nullptr;
void *volatile main_pad = nullptr;

void *allocate_pad() {
    std::uint16_t r = 0;
    if (getrandom(&r, sizeof(r), 0) != sizeof(r)) return nullptr;
    // malloc aligns each chunk to 16 bytes, so a smaller step moves nothing.
    const std::size_t n = r & ~std::uint16_t{15};
    return n > 0 ? std::malloc(n) : nullptr;
}

__attribute__((constructor)) void pad_before_init() {
    init_pad = allocate_pad();
}

using Main = int (*)(int, char **, char **);
Main program_main = nullptr;

int pad_before_main(int argc, char **argv, char **envp) {
    main_pad = allocate_pad();
    return program_main(argc, argv, envp);
}
}

// glibc calls the static initializers of the program in __libc_start_main, then calls
// main. This one passes the real __libc_start_main a main that pads first.
extern "C" int __libc_start_main(
    Main main,
    int argc,
    char **argv,
    void (*init)(),
    void (*fini)(),
    void (*rtld_fini)(),
    void *stack_end
) {
    using Start = decltype(&__libc_start_main);
    const auto start = reinterpret_cast<Start>(dlsym(RTLD_NEXT, "__libc_start_main"));
    if (start == nullptr) std::abort();
    program_main = main;
    return start(pad_before_main, argc, argv, init, fini, rtld_fini, stack_end);
}
