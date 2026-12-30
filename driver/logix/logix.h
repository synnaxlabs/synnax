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
#include <utility>
#include <vector>

#include "client/cpp/rack/rack.h"
#include "client/cpp/task/task.h"
#include "x/cpp/breaker/breaker.h"

#include "driver/logix/connection/connection.h"
#include "driver/logix/names.h"
#include "driver/task/task.h"

namespace driver::logix {
/// @brief creates the tasks that read, write, and check Allen-Bradley Logix
/// controllers.
class Factory final : public task::Factory {
    std::shared_ptr<connection::Groups> groups;

public:
    Factory(): groups(std::make_shared<connection::Groups>()) {}

    std::string name() override { return INTEGRATION_NAME; }

    std::pair<std::unique_ptr<task::Task>, bool> configure_task(
        const std::shared_ptr<task::Context> &ctx,
        const synnax::task::Task &task,
        const std::string &cmd_key,
        x::breaker::Breaker &cancel
    ) override;

    std::vector<std::pair<synnax::task::Task, std::unique_ptr<task::Task>>>
    configure_initial_tasks(
        const std::shared_ptr<task::Context> &ctx,
        const synnax::rack::Rack &rack,
        x::breaker::Breaker &cancel
    ) override;
};
}
