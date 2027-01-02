// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>
#include <thread>

#include "gtest/gtest.h"

#include "x/cpp/thread/thread.h"

namespace x::thread {
namespace {
/// @brief expects a new thread that sets its name to name to read back expected.
void expect_named(const std::string &name, const std::string &expected) {
    std::thread t([&] {
        set_name(name);
        char buf[MAX_NAME_LEN];
        ASSERT_TRUE(get_name(buf, sizeof(buf)));
        EXPECT_EQ(std::string(buf), expected);
    });
    t.join();
}
}

TEST(XThreadTest, SetAndGetName) {
    expect_named("test-thread", "test-thread");
}

TEST(XThreadTest, SetAndGetNameCurrentThread) {
    set_name("main-test");
    char buf[MAX_NAME_LEN];
    ASSERT_TRUE(get_name(buf, sizeof(buf)));
    EXPECT_STREQ(buf, "main-test");
}

/// @brief it should keep only the first MAX_NAME_LEN - 1 bytes of a long name.
TEST(XThreadTest, NameTruncation) {
    const std::string name(MAX_NAME_LEN + 10, 'a');
    expect_named(name, std::string(MAX_NAME_LEN - 1, 'a'));
}

/// @brief it should keep only the first MAX_NAME_LEN - 1 bytes of a very long name.
TEST(XThreadTest, NameLongerThanEveryLimit) {
    expect_named(std::string(100, 'a'), std::string(MAX_NAME_LEN - 1, 'a'));
}

/// @brief it should keep a name that is exactly MAX_NAME_LEN - 1 bytes long.
TEST(XThreadTest, NameAtLimit) {
    const std::string name(MAX_NAME_LEN - 1, 'b');
    expect_named(name, name);
}

/// @brief it should not split a UTF-8 character when it cuts a name.
TEST(XThreadTest, TruncateNameUTF8Boundary) {
    EXPECT_EQ(truncate_name("ab\xC3\xA9", 3), "ab");
    EXPECT_EQ(truncate_name("ab\xC3\xA9", 4), "ab\xC3\xA9");
    EXPECT_EQ(truncate_name("abc", 10), "abc");
    EXPECT_EQ(truncate_name("abc", 0), "");
}

/// @brief it should cut the base of a name so that its suffix stays whole.
TEST(XThreadTest, NameWithSuffixKeepsSuffix) {
    const std::string base(MAX_NAME_LEN, 'c');
    expect_named(
        suffixed_name(base, ":sig"),
        std::string(MAX_NAME_LEN - 1 - 4, 'c') + ":sig"
    );
}

/// @brief it should not cut a base and suffix that fit in the limit.
TEST(XThreadTest, NameWithSuffixShort) {
    expect_named(suffixed_name("scan", ":sig"), "scan:sig");
}

TEST(XThreadTest, EmptyName) {
    expect_named("", "");
}

TEST(XThreadTest, MultipleThreadsWithDifferentNames) {
    std::thread t1([]() {
        set_name("thread-one");
        char buf[MAX_NAME_LEN];
        ASSERT_TRUE(get_name(buf, sizeof(buf)));
        EXPECT_STREQ(buf, "thread-one");
    });

    std::thread t2([]() {
        set_name("thread-two");
        char buf[MAX_NAME_LEN];
        ASSERT_TRUE(get_name(buf, sizeof(buf)));
        EXPECT_STREQ(buf, "thread-two");
    });

    t1.join();
    t2.join();
}
}
