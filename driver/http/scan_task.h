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
#include <vector>

#include "client/cpp/synnax.h"

#include "driver/common/scan_task.h"
#include "driver/http/http.h"
#include "driver/http/processor/processor.h"
#include "driver/secret/secret.h"
#include "driver/task/task.h"

namespace driver::http {
const std::string SCAN_TASK_TYPE = INTEGRATION_NAME + "_scan";
const std::string SCAN_LOG_PREFIX = "[" + INTEGRATION_NAME + ".scan_task]";

/// @brief configuration for the HTTP scanner.
struct ScanTaskConfig : common::ScanTaskConfig {
    [[nodiscard]] explicit ScanTaskConfig(x::json::Parser &cfg):
        common::ScanTaskConfig(cfg) {}
};

/// @brief sends the health check of each server at once and waits for every reply.
/// @returns the status of each server, in order.
[[nodiscard]] std::vector<::synnax::http::server::Status> check_health(
    Processor &processor,
    const secret::Reader &reader,
    const std::vector<::synnax::http::server::Server> &servers
);

/// @brief checks the health of the HTTP servers on the rack of its task.
class Scanner final : public common::Scanner {
public:
    [[nodiscard]] Scanner(
        std::shared_ptr<task::Context> ctx,
        synnax::task::Task task,
        std::shared_ptr<Processor> processor,
        std::shared_ptr<secret::Reader> reader
    );

    /// @brief returns scanner configuration for common::ScanTask.
    [[nodiscard]] common::ScannerConfig config() const override;

    /// @brief checks the health of each HTTP server on the rack and sets its status.
    /// Returns no devices.
    [[nodiscard]] std::pair<std::vector<synnax::device::Device>, x::errors::Error>
    scan(const common::ScannerContext &scan_ctx) override;

private:
    std::shared_ptr<task::Context> ctx;
    synnax::task::Task task;
    std::shared_ptr<Processor> processor;
    std::shared_ptr<secret::Reader> reader;

    /// @brief sets statuses, without the statuses of the servers that left the rack
    /// of the task since the scan read them.
    [[nodiscard]] x::errors::Error
    set_statuses(std::vector<::synnax::http::server::Status> &statuses) const;
};
}
