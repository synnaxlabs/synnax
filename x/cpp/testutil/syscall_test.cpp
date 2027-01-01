// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cerrno>
#include <thread>

#include "gtest/gtest.h"
#include <sys/eventfd.h>
#include <sys/prctl.h>
#include <sys/syscall.h>
#include <unistd.h>

#include "x/cpp/testutil/syscall.h"

namespace x::testutil {
namespace {
/// @returns the errno of eventfd, or 0 when it succeeds.
int try_eventfd() {
    const int fd = eventfd(0, 0);
    if (fd == -1) return errno;
    close(fd);
    return 0;
}
}

/// @brief it should fail the call with the errno on the thread and on its children.
TEST(RefuseTest, FailsTheCallOnTheThreadAndItsChildren) {
    with_refused({{.call = SYS_eventfd2, .err = EMFILE}}, [] {
        EXPECT_EQ(try_eventfd(), EMFILE);
        std::thread([] { EXPECT_EQ(try_eventfd(), EMFILE); }).join();
    });
}

/// @brief it should leave the call alone on the other threads.
TEST(RefuseTest, LeavesOtherThreadsAlone) {
    with_refused({{.call = SYS_eventfd2, .err = EMFILE}}, [] {});
    EXPECT_EQ(try_eventfd(), 0);
}

/// @brief it should refuse only the calls whose argument has the value.
TEST(RefuseTest, RefusesOnlyTheValue) {
    const Refusal refusal{.call = SYS_prctl, .err = EPERM, .value = PR_SET_TIMERSLACK};
    with_refused({refusal}, [] {
        EXPECT_EQ(prctl(PR_SET_TIMERSLACK, 1), -1);
        EXPECT_EQ(errno, EPERM);
        EXPECT_NE(prctl(PR_GET_TIMERSLACK), -1);
    });
}
}
