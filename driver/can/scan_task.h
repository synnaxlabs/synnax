// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <memory>
#include <string>

#include "client/cpp/task/types.gen.h"
#include "x/cpp/breaker/breaker.h"

#include "driver/can/port.h"
#include "driver/task/task.h"

namespace driver::can {
/// @brief ScanTask is the CAN scan task. It runs nothing, and answers each list
/// interfaces command with a status whose data holds the interfaces that its backend
/// finds. When the backend cannot list them all, the status is a warning, and its data
/// also holds each failure.
class ScanTask final : public task::Task {
public:
    ScanTask(
        std::shared_ptr<task::Context> ctx,
        synnax::task::Task task,
        std::shared_ptr<Backend> backend
    );

    [[nodiscard]] std::string name() const override { return this->task.name; }

    void exec(synnax::task::Command &cmd, x::breaker::Breaker &cancel) override;

    void stop(bool will_reconfigure) override {}

private:
    std::shared_ptr<task::Context> ctx;
    synnax::task::Task task;
    std::shared_ptr<Backend> backend;
};
}
