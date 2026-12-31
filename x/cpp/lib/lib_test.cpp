// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "x/cpp/lib/lib.h"

namespace x::lib {
namespace {
#ifdef _WIN32
const std::string SYSTEM_LIBRARY = "kernel32.dll";
const std::string SYSTEM_FUNCTION = "GetCurrentProcessId";
#elif defined(__APPLE__)
const std::string SYSTEM_LIBRARY = "libSystem.B.dylib";
const std::string SYSTEM_FUNCTION = "getpid";
#else
const std::string SYSTEM_LIBRARY = "libc.so.6";
const std::string SYSTEM_FUNCTION = "getpid";
#endif
}

/// @brief it should load a library once and find its functions.
TEST(SharedTest, LoadsLibrary) {
    Shared lib(SYSTEM_LIBRARY);
    ASSERT_EQ(lib.get_func_ptr(SYSTEM_FUNCTION), nullptr);
    ASSERT_TRUE(lib.load());
    ASSERT_FALSE(lib.load());
    ASSERT_NE(lib.get_func_ptr(SYSTEM_FUNCTION), nullptr);
    ASSERT_EQ(lib.get_func_ptr("x_lib_test_missing_function"), nullptr);
}

/// @brief it should not load a library that is missing or has no name.
TEST(SharedTest, RejectsMissingLibrary) {
    Shared missing("x_lib_test_missing_library");
    ASSERT_FALSE(missing.load());
    ASSERT_EQ(missing.get_func_ptr(SYSTEM_FUNCTION), nullptr);
    Shared unnamed("");
    ASSERT_FALSE(unnamed.load());
}

/// @brief it should point a function at its address in the library, or at nullptr.
TEST(SharedTest, ResolvesFunction) {
    Shared lib(SYSTEM_LIBRARY);
    ASSERT_TRUE(lib.load());
    void (*fn)() = nullptr;
    ASSERT_TRUE(resolve(lib, fn, SYSTEM_FUNCTION));
    ASSERT_NE(fn, nullptr);
    ASSERT_FALSE(resolve(lib, fn, "x_lib_test_missing_function"));
    ASSERT_EQ(fn, nullptr);
}
}
