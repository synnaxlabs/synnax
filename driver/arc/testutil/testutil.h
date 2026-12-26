// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <chrono>
#include <memory>
#include <mutex>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/arc/reporter.h"
#include "driver/outbox/outbox.h"

namespace driver::arc::testutil {

/// @brief a report captured by recordingReporter.
struct Report {
    std::string message;
    std::string description;
};

/// @brief the reports of a recording reporter, which the outbox thread writes.
struct Reports {
    std::mutex mu;
    std::vector<Report> reports;

    std::vector<Report> snapshot() {
        std::lock_guard lock(this->mu);
        return this->reports;
    }
};

/// @brief returns a reporter that appends each report to out.
inline Reporter recordingReporter(const std::shared_ptr<Reports> &out) {
    return [out](const std::string &message, const std::string &description) {
        std::lock_guard lock(out->mu);
        out->reports.push_back({message, description});
    };
}

inline Reporter noopReporter() {
    return [](const std::string &, const std::string &) {};
}

/// @brief returns prefix with a suffix unique to the test, so runs on a shared cluster
/// do not collide.
inline std::string unique_name(const std::string &prefix) {
    return prefix + std::to_string(
                        static_cast<unsigned>(x::telem::Timestamp::now().nanoseconds())
                    );
}

/// @brief waits until outbox holds no calls, for at most the default send_timeout. The
/// outbox gives a busy Core that long to answer, so a shorter wait fails a good send.
inline void wait_sent(const ::driver::outbox::Outbox &outbox) {
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        outbox.size(),
        0,
        std::chrono::duration_cast<std::chrono::milliseconds>(
            ::driver::outbox::Config{}.send_timeout.chrono()
        ),
        x::testutil::DEFAULT_INTERVAL
    );
}
}
