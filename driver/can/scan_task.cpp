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

#include "client/cpp/can/bus/json.gen.h"
#include "client/cpp/status/types.gen.h"
#include "x/cpp/json/json.h"

#include "driver/can/can.h"
#include "driver/can/scan_task.h"

namespace driver::can {
namespace {
x::json::json to_json(const Interface &iface) {
    x::json::json j{{"adapter", synnax::can::bus::to_json(iface.adapter)}};
    if (iface.product.has_value()) j["product"] = *iface.product;
    if (iface.serial.has_value()) j["serial"] = *iface.serial;
    return j;
}
}

ScanTask::ScanTask(
    std::shared_ptr<task::Context> ctx,
    synnax::task::Task task,
    std::shared_ptr<Backend> backend
):
    ctx(std::move(ctx)), task(std::move(task)), backend(std::move(backend)) {
    this->key = this->task.key;
}

void ScanTask::exec(synnax::task::Command &cmd, x::breaker::Breaker &) {
    synnax::task::Status status{
        .name = this->task.name,
        .variant = synnax::status::VARIANT_ERROR,
        .details =
            synnax::task::StatusDetails{
                .running = true,
                .cmd = cmd.key,
                .config_hash = this->task.config_hash,
            },
        .owner = synnax::task::resource_id(this->task.key),
    };
    if (cmd.type != LIST_INTERFACES_CMD_TYPE) {
        status.message = "Failed to execute command";
        status.description = "The task does not accept the '" + cmd.type + "' command.";
        this->ctx->set_status(status);
        return;
    }
    const auto [interfaces, err] = this->backend->list();
    if (err) {
        status.message = "Failed to list CAN interfaces";
        status.description = err.data();
        this->ctx->set_status(status);
        return;
    }
    auto list = x::json::json::array();
    for (const auto &iface: interfaces)
        list.push_back(to_json(iface));
    status.variant = synnax::status::VARIANT_SUCCESS;
    status.message = "Listed CAN interfaces";
    status.details.data = x::json::json::object_t{{"interfaces", std::move(list)}};
    this->ctx->set_status(status);
}
}
