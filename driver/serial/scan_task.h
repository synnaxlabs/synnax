// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <functional>
#include <memory>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/task/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"

#include "driver/serial/list.h"
#include "driver/task/task.h"

namespace driver::serial {
/// @brief Lister returns the serial ports of the host.
using Lister = std::function<std::pair<std::vector<Entry>, x::errors::Error>()>;

/// @brief ScanTask is the serial scan task. It runs nothing, and answers each list
/// ports command with a status whose data holds the ports that its lister finds, or
/// with the error of the lister.
class ScanTask final : public task::Task {
public:
    ScanTask(
        std::shared_ptr<task::Context> ctx,
        synnax::task::Task task,
        Lister lister
    );

    [[nodiscard]] std::string name() const override { return this->task.name; }

    void exec(synnax::task::Command &cmd, x::breaker::Breaker &cancel) override;

    void stop(bool will_reconfigure) override {}

private:
    std::shared_ptr<task::Context> ctx;
    synnax::task::Task task;
    Lister lister;
};
}
