// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/synnax.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"

#include "driver/common/common.h"
#include "driver/common/factory.h"
#include "driver/common/read_task.h"
#include "driver/common/scan_task.h"
#include "driver/common/write_task.h"
#include "driver/logix/connection/connection.h"
#include "driver/logix/logix.h"
#include "driver/logix/names.h"
#include "driver/logix/read_task.h"
#include "driver/logix/scan_task.h"
#include "driver/logix/write_task.h"
#include "driver/task/task.h"

namespace driver::logix {
namespace {
/// @brief the most connections that a read task opens. A controller answers one
/// connection in turn, so a task with thousands of tags needs several.
constexpr std::size_t READ_CONNECTIONS = 4;

std::pair<common::ConfigureResult, x::errors::Error> configure_read(
    const std::shared_ptr<task::Context> &ctx,
    const synnax::task::Task &task,
    connection::Groups &groups
) {
    common::ConfigureResult result;
    auto [cfg, err] = ReadTaskConfig::parse(ctx->client, task);
    if (err) return {std::move(result), err};
    result.auto_start = cfg.auto_start;
    result.task = std::make_unique<common::ReadTask>(
        task,
        ctx,
        common::unlimited_retry_config(task.name),
        std::make_unique<ReadTaskSource>(
            ctx->client,
            std::move(cfg),
            groups.take(READ_CONNECTIONS)
        )
    );
    return {std::move(result), x::errors::NIL};
}

std::pair<common::ConfigureResult, x::errors::Error> configure_write(
    const std::shared_ptr<task::Context> &ctx,
    const synnax::task::Task &task,
    connection::Groups &groups
) {
    common::ConfigureResult result;
    auto [cfg, err] = WriteTaskConfig::parse(ctx->client, task);
    if (err) return {std::move(result), err};
    result.auto_start = cfg.auto_start;
    result.task = std::make_unique<common::WriteTask>(
        task,
        ctx,
        common::write_retry_config(task.name),
        std::make_unique<WriteTaskSink>(ctx->client, std::move(cfg), groups.take(1))
    );
    return {std::move(result), x::errors::NIL};
}
}

std::pair<std::unique_ptr<task::Task>, bool> Factory::configure_task(
    const std::shared_ptr<task::Context> &ctx,
    const synnax::task::Task &task,
    const std::string &cmd_key,
    x::breaker::Breaker &cancel
) {
    if (!task.type.starts_with(INTEGRATION_NAME)) return {nullptr, false};
    std::pair<common::ConfigureResult, x::errors::Error> res;
    if (task.type == READ_TASK_TYPE)
        res = configure_read(ctx, task, *this->groups);
    else if (task.type == WRITE_TASK_TYPE)
        res = configure_write(ctx, task, *this->groups);
    else if (task.type == SCAN_TASK_TYPE)
        res = common::configure_scan<common::ScanTaskConfig>(
            ctx,
            task,
            [&](const auto &) {
                return std::make_unique<Scanner>(ctx, task, this->groups);
            }
        );
    return common::handle_config_err(ctx, task, std::move(res), cmd_key, cancel);
}

std::vector<std::pair<synnax::task::Task, std::unique_ptr<task::Task>>>
Factory::configure_initial_tasks(
    const std::shared_ptr<task::Context> &ctx,
    const synnax::rack::Rack &rack,
    x::breaker::Breaker &cancel
) {
    return common::configure_initial_factory_tasks(
        this,
        ctx,
        rack,
        "Allen-Bradley Scanner",
        SCAN_TASK_TYPE,
        INTEGRATION_NAME,
        cancel
    );
}
}
