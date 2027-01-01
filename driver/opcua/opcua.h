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

#include "open62541/types.h"

#include "client/cpp/rack/types.gen.h"
#include "x/cpp/json/json.h"

#include "driver/opcua/certificate/store.h"
#include "driver/opcua/connection/connection.h"
#include "driver/secret/secret.h"
#include "driver/task/task.h"

namespace driver::opcua {
inline const std::string INTEGRATION_NAME = ::synnax::rack::INTEGRATION_OPC;
inline const std::string SCAN_TASK_TYPE = "opc_scan";
inline const std::string WRITE_TASK_TYPE = "opc_write";
inline const std::string READ_TASK_TYPE = "opc_read";

struct Factory final : task::Factory {
    /// @param store keeps the certificate that the Driver presents to servers.
    /// @param reader reads the passwords of connections.
    Factory(
        std::shared_ptr<certificate::Store> store,
        std::shared_ptr<secret::Reader> reader
    ):
        store(store),
        pool(std::make_shared<connection::Pool>(std::move(store))),
        reader(std::move(reader)) {}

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

    std::string name() override { return INTEGRATION_NAME; }

    [[nodiscard]] std::shared_ptr<connection::Pool> conn_pool() const {
        return this->pool;
    }

private:
    std::shared_ptr<certificate::Store> store;
    std::shared_ptr<connection::Pool> pool;
    std::shared_ptr<secret::Reader> reader;
};
}
