// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <optional>
#include <utility>

#include "client/cpp/secret/secret.h"
#include "client/cpp/task/types.gen.h"
#include "x/cpp/breaker/breaker.h"

#include "driver/bus/scan_task.h"
#include "driver/common/status.h"
#include "driver/task/task.h"

namespace driver::bus {
ScanTask::ScanTask(
    std::shared_ptr<task::Context> ctx,
    synnax::task::Task task,
    Scan scan
):
    ctx(std::move(ctx)), task(std::move(task)), scan(std::move(scan)) {
    this->key = this->task.key;
}

void ScanTask::exec(synnax::task::Command &cmd, x::breaker::Breaker &) {
    auto reply = common::command_status(this->task, cmd);
    std::optional<synnax::secret::Grant> grant;
    if (this->scan.reader != nullptr) {
        auto [spent, err] = this->scan.reader->spend(cmd);
        if (err) {
            reply.message = "Failed to spend grant";
            reply.description = err.data();
            this->ctx->set_status(reply);
            return;
        }
        grant = std::move(spent);
    }
    const auto &run = grant.has_value() ? grant->command : cmd;
    const auto it = this->scan.commands.find(run.type);
    if (it == this->scan.commands.end()) {
        reply.message = "Failed to execute command";
        reply.description = "The task does not accept the '" + run.type + "' command.";
    } else
        it->second(run, grant, reply);
    this->ctx->set_status(reply);
}
}
