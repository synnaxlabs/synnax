// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <utility>

#include "client/cpp/status/types.gen.h"
#include "x/cpp/json/json.h"

#include "driver/common/status.h"
#include "driver/serial/scan_task.h"
#include "driver/serial/serial.h"

namespace driver::serial {
namespace {
x::json::json to_json(const Entry &port) {
    x::json::json j{{"path", port.path}};
    if (port.description.has_value()) j["description"] = *port.description;
    return j;
}
}

ScanTask::ScanTask(
    std::shared_ptr<task::Context> ctx,
    synnax::task::Task task,
    Lister lister
):
    ctx(std::move(ctx)), task(std::move(task)), lister(std::move(lister)) {
    this->key = this->task.key;
}

void ScanTask::exec(synnax::task::Command &cmd, x::breaker::Breaker &) {
    auto status = common::command_status(this->task, cmd);
    if (cmd.type != LIST_PORTS_CMD_TYPE) {
        status.message = "Failed to execute command";
        status.description = "The task does not accept the '" + cmd.type + "' command.";
        this->ctx->set_status(status);
        return;
    }
    const auto [found, err] = this->lister();
    if (err) {
        status.message = "Failed to list serial ports";
        status.description = err.data();
        this->ctx->set_status(status);
        return;
    }
    auto ports = x::json::json::array();
    for (const auto &port: found)
        ports.push_back(to_json(port));
    status.variant = synnax::status::VARIANT_SUCCESS;
    status.message = "Listed serial ports";
    status.details.data = x::json::json::object_t{{"ports", std::move(ports)}};
    this->ctx->set_status(status);
}
}
