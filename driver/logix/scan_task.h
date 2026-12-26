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
#include <unordered_map>
#include <vector>

#include "client/cpp/logix/controller/types.gen.h"
#include "client/cpp/task/task.h"
#include "x/cpp/errors/errors.h"

#include "driver/common/scan_task.h"
#include "driver/logix/connection/batch.h"
#include "driver/logix/connection/connection.h"
#include "driver/task/task.h"

namespace driver::logix {
/// @brief a command that connects to a controller that need not exist in the Core. Its
/// arguments are the address and the path of the controller.
const std::string TEST_CONNECTION_CMD_TYPE = "test_connection";

/// @brief checks the health of each controller on the rack, and tests connections for
/// the Console.
class Scanner final : public common::Scanner {
    /// @brief the open connection to a controller, kept between scans.
    struct Check {
        connection::Config config;
        connection::Client client;
        /// @brief the handle that asks the controller for its identity, or null after
        /// the controller refused it.
        std::unique_ptr<connection::Handle> identity;

        Check(
            const connection::Config &config,
            connection::Batch &batch,
            const std::vector<connection::Group> &groups
        ):
            config(config), client(config, batch, groups) {}
    };

    std::shared_ptr<task::Context> ctx;
    synnax::task::Task task;
    std::shared_ptr<connection::Groups> groups;
    /// @brief the connection of each check. Controllers can share one group, because
    /// each address has its own connections.
    std::vector<connection::Group> check_groups;
    /// @brief outlives checks, whose requests count in it.
    connection::Batch batch;
    std::unordered_map<std::string, std::unique_ptr<Check>> checks;

    void test_connection(const synnax::task::Command &cmd) const;

public:
    /// @param groups gives the scanner its connections.
    Scanner(
        std::shared_ptr<task::Context> ctx,
        synnax::task::Task task,
        std::shared_ptr<connection::Groups> groups
    );

    [[nodiscard]] common::ScannerConfig config() const override;

    /// @brief checks the health of each controller on the rack and sets its status.
    x::errors::Error scan(const common::ScannerContext &scan_ctx) override;

    /// @brief asks every controller at the same time whether it answers, and closes the
    /// connections to the controllers that are not in controllers.
    /// @returns the status of each controller, in the order of controllers.
    std::vector<synnax::logix::controller::Status>
    check(const std::vector<synnax::logix::controller::Controller> &controllers);

    bool exec(
        synnax::task::Command &cmd,
        const synnax::task::Task &task,
        const std::shared_ptr<task::Context> &ctx
    ) override;
};
}
