// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <functional>
#include <map>
#include <memory>
#include <optional>
#include <string>
#include <utility>

#include "client/cpp/secret/secret.h"
#include "client/cpp/status/types.gen.h"
#include "client/cpp/task/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"

#include "driver/common/common.h"
#include "driver/common/status.h"
#include "driver/secret/secret.h"
#include "driver/task/task.h"

namespace driver::bus {
/// @brief TEST_CONNECTION_CMD_TYPE is the command that tries the connection of a device
/// before it is saved.
inline const std::string TEST_CONNECTION_CMD_TYPE = "test_connection";

/// @brief Command runs cmd and fills in reply, which starts as an error of the task.
/// grant is the grant that cmd spent, or nothing when it carried none.
using Command = std::function<void(
    const synnax::task::Command &cmd,
    const std::optional<synnax::secret::Grant> &grant,
    synnax::task::Status &reply
)>;

/// @brief Scan describes the scan task of an integration, which the Driver adds to its
/// rack.
struct Scan {
    /// @brief type is the type of the task. Required.
    std::string type;
    /// @brief name is the name of the task that the Driver adds.
    std::string name;
    /// @brief commands holds each command that the task accepts, by its type.
    std::map<std::string, Command> commands;
    /// @brief reader spends the grants of the commands. Empty for an integration whose
    /// commands carry no secret.
    std::shared_ptr<secret::Reader> reader;
};

/// @brief ScanTask answers the commands of a Scan, one at a time.
class ScanTask final : public task::Task {
public:
    ScanTask(std::shared_ptr<task::Context> ctx, synnax::task::Task task, Scan scan);

    [[nodiscard]] std::string name() const override { return this->task.name; }

    /// @brief answers cmd with one status. A command that the scan does not have, or
    /// whose grant cannot be spent, fails.
    void exec(synnax::task::Command &cmd, x::breaker::Breaker &cancel) override;

    void stop(bool will_reconfigure) override {}

private:
    std::shared_ptr<task::Context> ctx;
    synnax::task::Task task;
    Scan scan;
};

/// @brief returns the command that tries the Record in its "device" argument with test.
/// The reply describes the error of test.
template<typename Record>
Command test_connection(
    std::function<x::errors::Error(
        const Record &record,
        const std::optional<synnax::secret::Grant> &grant
    )> test
) {
    return [test = std::move(test)](
               const synnax::task::Command &cmd,
               const std::optional<synnax::secret::Grant> &grant,
               synnax::task::Status &reply
           ) {
        x::json::Parser parser(cmd.args);
        const auto record = Record::parse(parser.child("device"));
        if (!parser.ok()) {
            reply.message = "Failed to parse test command";
            reply.description = common::config_err_description(parser.error());
            return;
        }
        if (const auto err = test(record, grant)) {
            reply.message = "Connection test failed";
            reply.description = common::error_sentence(err);
            return;
        }
        reply.variant = synnax::status::VARIANT_SUCCESS;
        reply.message = "Connection test passed";
    };
}
}
