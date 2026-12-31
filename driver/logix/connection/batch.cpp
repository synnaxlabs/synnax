// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <chrono>
#include <mutex>

#include "driver/logix/connection/batch.h"

namespace driver::logix::connection {
void Batch::add() {
    const std::scoped_lock lock(this->mu);
    this->in_flight++;
    this->progress = Clock::now();
}

void Batch::done() {
    const std::scoped_lock lock(this->mu);
    this->in_flight--;
    this->progress = Clock::now();
    if (this->in_flight == 0) this->changed.notify_all();
}

Wait Batch::wait(const std::chrono::milliseconds timeout) {
    std::unique_lock lock(this->mu);
    const auto start = Clock::now();
    while (true) {
        if (this->interrupted) return Wait::INTERRUPTED;
        if (this->in_flight == 0) return Wait::DONE;
        const auto deadline = std::max(start, this->progress) + timeout;
        if (Clock::now() >= deadline) return Wait::TIMED_OUT;
        this->changed.wait_until(lock, deadline);
    }
}

void Batch::interrupt() {
    const std::scoped_lock lock(this->mu);
    this->interrupted = true;
    this->changed.notify_all();
}

void Batch::resume() {
    const std::scoped_lock lock(this->mu);
    this->interrupted = false;
}
}
