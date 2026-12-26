// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <format>
#include <memory>
#include <optional>
#include <string>
#include <tuple>
#include <unordered_set>
#include <utility>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/logix/controller/types.gen.h"
#include "client/cpp/synnax.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/net/types.gen.h"
#include "x/cpp/telem/telem.h"

#include "driver/common/common.h"
#include "driver/common/scan_task.h"
#include "driver/common/status.h"
#include "driver/logix/browse/browse.h"
#include "driver/logix/connection/batch.h"
#include "driver/logix/connection/connection.h"
#include "driver/logix/errors/errors.h"
#include "driver/logix/names.h"
#include "driver/logix/scan_task.h"
#include "driver/task/task.h"

namespace driver::logix {
namespace ctl = ::synnax::logix::controller;

namespace {
const std::string LOG_PREFIX = "[" + INTEGRATION_NAME + ".scan_task] ";

/// @brief reads the address and the path of the controller that a command names.
ctl::Controller parse_controller(x::json::Parser &parser) {
    ctl::Controller controller;
    controller.address = x::net::Address::parse(parser.child("address"));
    controller.path = parser.field<std::string>("path", controller.path);
    return controller;
}

/// @brief asks the controller what it is.
std::pair<connection::Identity, x::errors::Error> identify(connection::Client &client) {
    const auto handle = client.open_identity();
    if (const auto err = client.wait()) return {{}, err};
    if (const auto err = handle->error()) return {{}, err};
    return connection::read_identity(*handle);
}
}

Scanner::Scanner(
    std::shared_ptr<task::Context> ctx,
    synnax::task::Task task,
    std::shared_ptr<connection::Groups> groups,
    const std::chrono::milliseconds browse_timeout
):
    ctx(std::move(ctx)),
    task(std::move(task)),
    groups(std::move(groups)),
    check_groups(this->groups->take(1)),
    browse_timeout(browse_timeout) {}

common::ScannerConfig Scanner::config() const {
    return {.log_prefix = LOG_PREFIX};
}

x::errors::Error Scanner::scan(const common::ScannerContext &) {
    const ctl::Where on_rack{.rack = this->task.rack.value()};
    const auto &client = *this->ctx->client;
    const auto [controllers, err] = client.logix.controllers.retrieve(on_rack);
    if (err) return err;
    auto statuses = this->check(controllers);
    if (statuses.empty()) return x::errors::NIL;
    // A check can take a full timeout, so a controller may move or go away first.
    auto [current, set_err] = client.logix.controllers.retrieve(on_rack);
    if (!set_err)
        set_err = common::set_server_statuses(
            client.statuses,
            current,
            statuses,
            [](const auto &status) { return status.details.controller; }
        );
    if (set_err) LOG(ERROR) << LOG_PREFIX << "failed to set statuses: " << set_err;
    return x::errors::NIL;
}

std::vector<ctl::Status>
Scanner::check(const std::vector<ctl::Controller> &controllers) {
    std::unordered_set<std::string> keys;
    std::vector<x::errors::Error> errs(controllers.size());
    for (std::size_t i = 0; i < controllers.size(); i++) {
        const auto key = controllers[i].key.to_string();
        const auto [config, err] = connection::from_controller(controllers[i]);
        errs[i] = err;
        if (err) continue;
        keys.insert(key);
        auto &check = this->checks[key];
        if (check == nullptr || check->config != config) {
            // The old connection must close before the new one takes its place.
            check.reset();
            check = std::make_unique<Check>(config, this->batch, this->check_groups);
        }
        if (check->identity == nullptr)
            check->identity = check->client.open_identity();
        else
            check->identity->read();
    }
    std::erase_if(this->checks, [&](const auto &entry) {
        return !keys.contains(entry.first);
    });
    // A controller that is off keeps its request in flight, so a timeout is normal.
    static_cast<void>(this->batch.wait(connection::REQUEST_TIMEOUT));
    const auto time = x::telem::Timestamp::now();
    std::vector<ctl::Status> statuses;
    statuses.reserve(controllers.size());
    for (std::size_t i = 0; i < controllers.size(); i++) {
        const auto &controller = controllers[i];
        auto &err = errs[i];
        if (!err) {
            auto &check = *this->checks.at(controller.key.to_string());
            if (check.identity->pending())
                err = check.client.unreachable();
            else if (err = check.identity->error(); err)
                check.identity.reset();
            // A controller that refuses the request still answers.
            if (err.matches(errors::REFUSED)) err = x::errors::NIL;
        }
        auto &status = statuses.emplace_back(
            ctl::Status{
                .name = controller.name,
                .variant = synnax::status::VARIANT_SUCCESS,
                .message = "Controller connected",
                .time = time,
                .details =
                    {
                        .rack = controller.rack,
                        .controller = controller.key,
                        .connected = !err,
                    },
                .owner = ctl::resource_id(controller.key),
            }
        );
        if (!err) continue;
        status.variant = synnax::status::VARIANT_WARNING;
        status.message = "Failed to reach controller";
        status.description = err.data();
    }
    return statuses;
}

bool Scanner::exec(
    synnax::task::Command &cmd,
    const synnax::task::Task &,
    const std::shared_ptr<task::Context> &
) {
    if (cmd.type == TEST_CONNECTION_CMD_TYPE)
        this->test_connection(cmd);
    else if (cmd.type == BROWSE_CMD_TYPE)
        this->browse(cmd);
    else
        return false;
    return true;
}

void Scanner::test_connection(const synnax::task::Command &cmd) const {
    auto status = common::command_status(this->task, cmd);
    x::json::Parser parser(cmd.args);
    const auto controller = parse_controller(parser);
    if (!parser.ok()) {
        status.message = "Failed to parse test command";
        status.description = common::config_err_description(parser.error());
        status.details.data = parser.error_json();
        this->ctx->set_status(status);
        return;
    }
    connection::Identity identity;
    auto [config, err] = connection::from_controller(controller);
    if (!err) {
        // A connection of its own shows whether the controller accepts a new one.
        connection::Batch test_batch;
        connection::Client client(config, test_batch, this->groups->take(1));
        std::tie(identity, err) = identify(client);
    }
    if (err && !err.matches(errors::REFUSED)) {
        status.message = "Failed to connect to device";
        status.description = common::error_sentence(err);
        this->ctx->set_status(status);
        return;
    }
    status.variant = synnax::status::VARIANT_SUCCESS;
    status.message = "Connected to device";
    if (!err)
        status.description = std::format(
            "{}, revision {}.{:03}.",
            identity.product,
            identity.major_revision,
            identity.minor_revision
        );
    this->ctx->set_status(status);
}

std::pair<browse::Listing, x::errors::Error> Scanner::list(
    const ctl::Controller &controller,
    const std::optional<std::uint16_t> &structure
) const {
    const auto [config, config_err] = connection::from_controller(controller);
    if (config_err) return {{}, config_err};
    connection::Batch batch;
    connection::Client client(config, batch, this->groups->take(1));
    // A list can take long, so this finds a controller that is off first.
    if (const auto err = identify(client).second; err && !err.matches(errors::REFUSED))
        return {{}, err};
    const auto handle = structure.has_value() ? client.open_members(*structure)
                                              : client.open_tags();
    if (const auto err = client.wait(this->browse_timeout)) {
        if (!err.matches(errors::UNREACHABLE)) return {{}, err};
        return {
            {},
            x::errors::Error(
                errors::UNREACHABLE,
                "The controller answered, but it did not send the whole list in time. "
                "Browse again when the controller is less busy."
            )
        };
    }
    if (const auto err = handle->error()) {
        if (!err.matches(errors::REFUSED) || !structure.has_value()) return {{}, err};
        return {
            {},
            x::errors::Error(
                errors::REFUSED,
                "The controller no longer has this structure. Browse again."
            )
        };
    }
    return structure.has_value() ? browse::parse_members(handle->text())
                                 : browse::parse_tags(handle->text());
}

void Scanner::browse(const synnax::task::Command &cmd) const {
    auto status = common::command_status(this->task, cmd);
    x::json::Parser parser(cmd.args);
    const auto controller = parse_controller(parser);
    std::optional<std::uint16_t> structure;
    if (parser.has("structure")) structure = parser.field<std::uint16_t>("structure");
    if (!parser.ok()) {
        status.message = "Failed to parse browse command";
        status.description = common::config_err_description(parser.error());
        status.details.data = parser.error_json();
        this->ctx->set_status(status);
        return;
    }
    const auto [listing, err] = this->list(controller, structure);
    if (err) {
        status.message = "Failed to browse tags";
        status.description = common::error_sentence(err);
    } else {
        status.variant = synnax::status::VARIANT_SUCCESS;
        status.message = "Browsed tags";
        status.details.data = listing.to_json();
    }
    this->ctx->set_status(status);
}
}
