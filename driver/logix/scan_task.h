// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <chrono>
#include <cstdint>
#include <memory>
#include <optional>
#include <string>
#include <unordered_map>
#include <utility>
#include <vector>

#include "client/cpp/logix/controller/types.gen.h"
#include "client/cpp/task/task.h"
#include "x/cpp/errors/errors.h"

#include "driver/common/scan_task.h"
#include "driver/logix/browse/browse.h"
#include "driver/logix/connection/batch.h"
#include "driver/logix/connection/connection.h"
#include "driver/task/task.h"

namespace driver::logix {
/// @brief a command that connects to a controller that need not exist in the Core. Its
/// arguments are the address and the path of the controller.
inline const std::string TEST_CONNECTION_CMD_TYPE = "test_connection";

/// @brief a command that replies with a browse::Listing. Its arguments are those of a
/// connection test, and the number of a structure when it asks for the members of one.
/// Without a structure, it asks for the tags of the controller and its programs.
inline const std::string BROWSE_CMD_TYPE = "browse";

/// @brief the longest time that a controller may take to list its tags. The Console
/// gives up after 20 seconds, so that one browse can wait for another.
constexpr std::chrono::milliseconds BROWSE_TIMEOUT{8000};

/// @brief checks the health of each controller on the rack, and tests connections and
/// lists tags for the Console.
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
    std::chrono::milliseconds browse_timeout;
    /// @brief outlives checks, whose requests count in it.
    connection::Batch batch;
    std::unordered_map<std::string, std::unique_ptr<Check>> checks;

    void test_connection(const synnax::task::Command &cmd) const;

    void browse(const synnax::task::Command &cmd) const;

    /// @brief lists the members of a structure, or the tags when there is none.
    [[nodiscard]] std::pair<browse::Listing, x::errors::Error> list(
        const synnax::logix::controller::Controller &controller,
        const std::optional<std::uint16_t> &structure
    ) const;

public:
    /// @param groups gives the scanner its connections.
    /// @param browse_timeout the longest time that a controller may take to send a
    /// list.
    Scanner(
        std::shared_ptr<task::Context> ctx,
        synnax::task::Task task,
        std::shared_ptr<connection::Groups> groups,
        std::chrono::milliseconds browse_timeout = BROWSE_TIMEOUT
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
