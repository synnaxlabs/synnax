// Copyright 2026 Synnax Labs, Inc.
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
TEST(XThreadTest, SetAndGetName) {
    std::thread t([]() {
        set_name("test-thread");
        char buf[MAX_NAME_LEN];
        ASSERT_TRUE(get_name(buf, sizeof(buf)));
        EXPECT_STREQ(buf, "test-thread");
    });
    t.join();
}

TEST(XThreadTest, SetAndGetNameCurrentThread) {
    set_name("main-test");
    char buf[MAX_NAME_LEN];
    ASSERT_TRUE(get_name(buf, sizeof(buf)));
    EXPECT_STREQ(buf, "main-test");
}

TEST(XThreadTest, NameTruncation) {
    std::thread t([]() {
        set_name("this-is-a-very-long-thread-name");
        char buf[MAX_NAME_LEN];
        ASSERT_TRUE(get_name(buf, sizeof(buf)));
        EXPECT_STREQ(buf, "this-is-a-very-");
    });
    t.join();
}

TEST(XThreadTest, NameLongerThanEveryLimit) {
    std::thread t([]() {
        set_name(std::string(100, 'a').c_str());
        char buf[MAX_NAME_LEN];
        ASSERT_TRUE(get_name(buf, sizeof(buf)));
        EXPECT_EQ(std::string(buf), std::string(MAX_NAME_LEN - 1, 'a'));
    });
    t.join();
}

TEST(XThreadTest, EmptyName) {
    std::thread t([]() {
        set_name("");
        char buf[MAX_NAME_LEN];
        ASSERT_TRUE(get_name(buf, sizeof(buf)));
        EXPECT_STREQ(buf, "");
    });
    t.join();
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
