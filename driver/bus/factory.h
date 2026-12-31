// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <functional>
#include <memory>
#include <optional>
#include <stdexcept>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "client/cpp/rack/rack.h"
#include "client/cpp/status/types.gen.h"
#include "client/cpp/task/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bus/device.h"
#include "driver/bus/sender.h"
#include "driver/bus/tasks.h"
#include "driver/common/common.h"
#include "driver/common/factory.h"
#include "driver/common/holders.h"
#include "driver/common/status.h"
#include "driver/task/task.h"
#include "driver/transport/connection.h"

namespace driver::bus {
/// @brief acquires the connection of a task of ctx to dev, and opens it when no task on
/// dev holds it open. report gets each change in whether the tasks on dev reach it.
template<typename Properties>
using Connect = std::function<
    std::pair<std::shared_ptr<transport::Connection>, x::errors::Error>(
        const std::shared_ptr<task::Context> &ctx,
        const Device<Properties> &dev,
        const transport::Report &report
    )>;

/// @brief returns the key of the typed device that a task config names, or an empty
/// string when it names none or a nil key.
inline std::string device_key(const std::optional<x::uuid::UUID> &key) {
    if (!key.has_value() || key->is_nil()) return "";
    return key->to_string();
}

/// @brief reads the device with key through client.
template<typename Properties>
using Retrieve = std::function<std::pair<Device<Properties>, x::errors::Error>(
    const synnax::Synnax &client,
    const std::string &key
)>;

/// @brief sets the variant, message, time, and description of the device status from
/// reach and err, then sets the status on ctx.
template<typename Status>
void set_reach_status(
    task::Context &ctx,
    Status status,
    const transport::Reach reach,
    const x::errors::Error &err
) {
    status.variant = synnax::status::VARIANT_SUCCESS;
    status.message = "Device connected";
    status.time = x::telem::Timestamp::now();
    if (reach == transport::Reach::UNREACHED) {
        status.variant = synnax::status::VARIANT_WARNING;
        status.message = "Failed to reach device";
        status.description = err.data();
    } else if (reach == transport::Reach::RELEASED) {
        status.variant = synnax::status::VARIANT_DISABLED;
        status.message = "Device not connected";
        status
            .description = "The Driver connects to the device while a task on it runs.";
    }
    ctx.set_device_status(
        synnax::status::Status<x::json::json>::parse(x::json::Parser(status.to_json()))
    );
}

/// @brief returns a report that sets the status of dev to whether its tasks reach it.
template<typename Properties>
using ReportStatus = std::function<transport::Report(
    std::shared_ptr<task::Context> ctx,
    const Device<Properties> &dev
)>;

/// @brief Scan describes the scan task of an integration, which the Driver adds to its
/// rack.
struct Scan {
    /// @brief type is the type of the task.
    std::string type;
    /// @brief name is the name of the task that the Driver adds.
    std::string name;
    /// @brief create returns the live instance of task. Required.
    std::function<std::unique_ptr<task::Task>(
        const std::shared_ptr<task::Context> &ctx,
        const synnax::task::Task &task
    )>
        create;
};

template<typename Properties>
struct FactoryConfig {
    /// @brief name is the name of the integration.
    std::string name;
    /// @brief read_type is the type of the read tasks.
    std::string read_type;
    /// @brief write_type is the type of the write tasks.
    std::string write_type;
    /// @brief kind names the devices in errors, such as "TCP".
    std::string kind;
    /// @brief connect acquires the connection to a device.
    Connect<Properties> connect;
    /// @brief retrieve reads the device of a task. Required.
    Retrieve<Properties> retrieve;
    /// @brief report_status returns the report that sets the status of a device.
    /// Required unless connectionless.
    ReportStatus<Properties> report_status;
    /// @brief datagram is true when each read and write on a connection is one
    /// datagram.
    bool datagram = false;
    /// @brief connectionless is true when the connection does not set the status of the
    /// device: an open transport says nothing about whether the device answers, as for
    /// UDP, or another part sets the status, as the session of a CAN bus does.
    bool connectionless = false;
    /// @brief check_send returns the error that keeps a task from sending to a device.
    /// A write task sends, and a read task sends when an entry has requests or a start
    /// request.
    std::function<x::errors::Error(const Device<Properties> &dev)> check_send =
        [](const Device<Properties> &) { return x::errors::NIL; };
    /// @brief header gives the header of each message that a write task sends to dev,
    /// for a transport with a message header of its own. Empty for a transport with
    /// none.
    std::function<std::pair<Encode, x::errors::Error>(
        const Device<Properties> &dev,
        const synnax::icd::ICD &ic,
        const synnax::icd::Message &msg
    )>
        header;
    /// @brief read configures a read task on dev from its enabled entries, in place of
    /// configure_entries, for a transport whose reads do not split a stream. Empty
    /// uses configure_entries.
    std::function<std::pair<common::ConfigureResult, x::errors::Error>(
        const std::shared_ptr<task::Context> &ctx,
        const synnax::task::Task &task,
        const synnax::task::PersistConfig &cfg,
        const std::vector<synnax::bus::ReadEntry> &entries,
        const Device<Properties> &dev
    )>
        read;
    /// @brief scan is the scan task of the integration. Empty for an integration with
    /// none.
    std::optional<Scan> scan;
};

/// @brief Factory configures the read tasks whose config is a ReadConfig and the write
/// tasks whose config is a WriteConfig, on devices whose properties are Properties, and
/// the scan task of the integration.
template<typename ReadConfig, typename WriteConfig, typename Properties>
class Factory final : public task::Factory {
    FactoryConfig<Properties> cfg;
    common::ReadClaims claims;

    [[nodiscard]] Acquire acquire(
        const std::shared_ptr<task::Context> &ctx,
        const Device<Properties> &dev
    ) const {
        transport::Report report;
        if (!this->cfg.connectionless) report = this->cfg.report_status(ctx, dev);
        return [connect = this->cfg.connect, ctx, dev, report = std::move(report)] {
            return connect(ctx, dev, report);
        };
    }

    std::pair<common::ConfigureResult, x::errors::Error> configure_read(
        const std::shared_ptr<task::Context> &ctx,
        const synnax::task::Task &task
    ) {
        x::json::Parser parser(task.config);
        const auto cfg = ReadConfig::parse(parser);
        const auto key = device_key(cfg.device);
        if (key.empty()) parser.field_err("device", "this field is required");
        std::vector<synnax::bus::ReadEntry> entries;
        for (const auto &e: cfg.entries)
            if (!e.disabled) entries.push_back(e);
        if (entries.empty())
            parser.field_err("entries", "at least one entry must be enabled");
        if (!parser.ok()) return {common::ConfigureResult{}, parser.error()};
        auto [dev, err] = this->cfg.retrieve(*ctx->client, key);
        if (err) return {common::ConfigureResult{}, err};
        if (std::ranges::any_of(entries, [](const auto &e) {
                return !e.requests.empty() || e.start_request.has_value();
            }))
            if (const auto check_err = this->cfg.check_send(dev))
                return {common::ConfigureResult{}, check_err};
        if (this->cfg.read) return this->cfg.read(ctx, task, cfg, entries, dev);
        return configure_entries(
            ctx,
            task,
            cfg,
            entries,
            dev.key,
            this->acquire(ctx, dev),
            this->cfg.datagram,
            this->claims
        );
    }

    [[nodiscard]] std::pair<common::ConfigureResult, x::errors::Error> configure_write(
        const std::shared_ptr<task::Context> &ctx,
        const synnax::task::Task &task
    ) const {
        x::json::Parser parser(task.config);
        const auto cfg = WriteConfig::parse(parser);
        const auto key = device_key(cfg.device);
        if (key.empty()) parser.field_err("device", "this field is required");
        std::vector<synnax::bus::WriteTarget> targets;
        for (const auto &t: cfg.targets)
            if (!t.disabled) targets.push_back(t);
        if (targets.empty())
            parser.field_err("targets", "at least one target must be enabled");
        if (!parser.ok()) return {common::ConfigureResult{}, parser.error()};
        auto [dev, err] = this->cfg.retrieve(*ctx->client, key);
        if (err) return {common::ConfigureResult{}, err};
        if (const auto check_err = this->cfg.check_send(dev))
            return {common::ConfigureResult{}, check_err};
        Header header;
        if (this->cfg.header)
            header = [h = this->cfg.header, dev](
                         const synnax::icd::ICD &ic,
                         const synnax::icd::Message &msg
                     ) { return h(dev, ic, msg); };
        return configure_targets(
            ctx,
            task,
            cfg,
            targets,
            this->acquire(ctx, dev),
            this->cfg.datagram,
            header
        );
    }

public:
    /// @throws std::invalid_argument when cfg has no retrieve, no report_status and is
    /// not connectionless, or a scan with no create.
    explicit Factory(FactoryConfig<Properties> cfg):
        cfg(std::move(cfg)), claims(this->cfg.kind) {
        if (!this->cfg.retrieve)
            throw std::invalid_argument(
                "the " + this->cfg.name + " bus factory has no retrieve"
            );
        if (!this->cfg.connectionless && !this->cfg.report_status)
            throw std::invalid_argument(
                "the " + this->cfg.name + " bus factory has no report_status"
            );
        if (this->cfg.scan.has_value() && !this->cfg.scan->create)
            throw std::invalid_argument(
                "the scan task of the " + this->cfg.name + " bus factory has no create"
            );
    }

    std::string name() override { return this->cfg.name; }

    /// @brief configures a read, a write, or a scan task of the integration. A read or
    /// write config that names no device, or no enabled entry or target, fails with
    /// VALIDATION. A task that sends also fails with the error of check_send.
    std::pair<std::unique_ptr<task::Task>, bool> configure_task(
        const std::shared_ptr<task::Context> &ctx,
        const synnax::task::Task &task,
        const std::string &cmd_key,
        x::breaker::Breaker &cancel
    ) override {
        if (task.type == this->cfg.read_type)
            return common::handle_config_err(
                ctx,
                task,
                this->configure_read(ctx, task),
                cmd_key,
                cancel
            );
        if (task.type == this->cfg.write_type)
            return common::handle_config_err(
                ctx,
                task,
                this->configure_write(ctx, task),
                cmd_key,
                cancel
            );
        if (this->cfg.scan.has_value() && task.type == this->cfg.scan->type)
            return {this->cfg.scan->create(ctx, task), true};
        return {nullptr, false};
    }

    /// @brief adds the scan task of the integration to rack, unless rack has one.
    std::vector<std::pair<synnax::task::Task, std::unique_ptr<task::Task>>>
    configure_initial_tasks(
        const std::shared_ptr<task::Context> &ctx,
        const synnax::rack::Rack &rack,
        x::breaker::Breaker &cancel
    ) override {
        if (!this->cfg.scan.has_value()) return {};
        return common::configure_initial_factory_tasks(
            this,
            ctx,
            rack,
            this->cfg.scan->name,
            this->cfg.scan->type,
            this->cfg.name,
            cancel
        );
    }
};
}
