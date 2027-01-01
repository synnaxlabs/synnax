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
#include <utility>

#include "client/cpp/rack/types.gen.h"

#include "driver/http/processor/processor.h"
#include "driver/secret/secret.h"
#include "driver/task/task.h"

namespace driver::http {
/// @brief integration name for http.
inline const std::string INTEGRATION_NAME = ::synnax::rack::INTEGRATION_HTTP;

/// @brief implements the task::Factory to configure and operate HTTP tasks. Owns a
/// shared Processor that all tasks use for HTTP I/O.
class Factory final : public task::Factory {
    /// @brief shared processor that drives all HTTP I/O through a single event loop.
    std::shared_ptr<Processor> processor;
    /// @brief reads the secrets and certificates of HTTP servers.
    std::shared_ptr<secret::Reader> reader;

public:
    explicit Factory(std::shared_ptr<secret::Reader> reader):
        processor(std::make_shared<Processor>()), reader(std::move(reader)) {}

    /// @brief returns the integration name.
    std::string name() override { return INTEGRATION_NAME; }

    /// @brief configures a task from a Synnax task definition.
    /// @param ctx the task context providing access to the Synnax client.
    /// @param task the Synnax task definition to configure.
    /// @param cmd_key the start command driving the deploy, NO_COMMAND at boot, or
    /// REDEPLOY.
    /// @returns the configured task and whether this factory handled the type.
    std::pair<std::unique_ptr<task::Task>, bool> configure_task(
        const std::shared_ptr<task::Context> &ctx,
        const synnax::task::Task &task,
        const std::string &cmd_key,
        x::breaker::Breaker &cancel
    ) override;

    /// @brief configures tasks that should start automatically on rack boot.
    /// @param ctx the task context providing access to the Synnax client.
    /// @param rack the rack to configure initial tasks for.
    /// @returns pairs of Synnax task definitions and their configured implementations.
    std::vector<std::pair<synnax::task::Task, std::unique_ptr<task::Task>>>
    configure_initial_tasks(
        const std::shared_ptr<task::Context> &ctx,
        const synnax::rack::Rack &rack,
        x::breaker::Breaker &cancel
    ) override;
};
}
