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
#include <cstddef>
#include <functional>
#include <memory>
#include <string>
#include <utility>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/device/types.gen.h"
#include "client/cpp/status/types.gen.h"
#include "client/cpp/synnax.h"
#include "client/cpp/task/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/telem.h"

#include "driver/bus/device.h"
#include "driver/bus/holders.h"
#include "driver/bus/tasks.h"
#include "driver/common/common.h"
#include "driver/common/status.h"
#include "driver/task/task.h"
#include "driver/transport/connection.h"

namespace driver::bus {
/// @brief acquires the connection to dev, and opens it when no task on dev holds it
/// open. report gets each change in whether the tasks on dev reach it.
template<typename Properties>
using Connect = std::function<std::pair<
    std::shared_ptr<transport::Connection>,
    x::errors::Error>(const Device<Properties> &dev, const transport::Report &report)>;

/// @brief returns a report that sets the status of dev to whether its tasks reach it.
template<typename Properties>
transport::Report
report_status(std::shared_ptr<synnax::Synnax> client, const Device<Properties> &dev) {
    return [client = std::move(client),
            key = dev.key,
            name = dev.name,
            rack = dev.rack](
               const transport::Reach reach,
               const x::errors::Error &err
           ) {
        synnax::device::Status status{
            .name = name,
            .variant = synnax::status::VARIANT_SUCCESS,
            .message = "Device connected",
            .time = x::telem::TimeStamp::now(),
            .details = {.rack = rack, .connected = reach == transport::Reach::REACHED},
            .owner = synnax::device::resource_id(key),
        };
        if (reach == transport::Reach::UNREACHED) {
            status.variant = synnax::status::VARIANT_WARNING;
            status.message = "Failed to reach device";
            status.description = err.data();
        } else if (reach == transport::Reach::RELEASED) {
            status.variant = synnax::status::VARIANT_DISABLED;
            status.message = "Device not connected";
            status.description = "The Driver connects to the device while a task on "
                                 "it runs.";
        }
        if (const auto set_err = client->statuses.set(status))
            LOG(WARNING) << "failed to set the status of device " << key << ": "
                         << set_err;
    };
}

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
    /// @brief datagram is true when each read and write on a connection is one
    /// datagram.
    bool datagram = false;
    /// @brief connectionless is true when an open transport says nothing about whether
    /// the device answers, as for UDP. The tasks then set no device status.
    bool connectionless = false;
    /// @brief check_send returns the error that keeps a task from sending to a device.
    /// A write task sends, and a read task sends when an entry polls.
    std::function<x::errors::Error(const Device<Properties> &dev)> check_send =
        [](const Device<Properties> &) { return x::errors::NIL; };
};

/// @brief Factory configures the read tasks whose config is a ReadConfig and the write
/// tasks whose config is a WriteConfig, on devices whose properties are Properties.
template<typename ReadConfig, typename WriteConfig, typename Properties>
class Factory final : public task::Factory {
    FactoryConfig<Properties> cfg;
    ReadClaims claims;

    [[nodiscard]] Acquire acquire(
        const std::shared_ptr<task::Context> &ctx,
        const Device<Properties> &dev
    ) const {
        transport::Report report;
        if (!this->cfg.connectionless) report = report_status(ctx->client, dev);
        return [connect = this->cfg.connect, dev, report = std::move(report)] {
            return connect(dev, report);
        };
    }

    std::pair<common::ConfigureResult, x::errors::Error> configure_read(
        const std::shared_ptr<task::Context> &ctx,
        const synnax::task::Task &task
    ) {
        x::json::Parser parser(task.config);
        const auto cfg = ReadConfig::parse(parser);
        if (cfg.device.empty()) parser.field_err("device", "this field is required");
        std::vector<synnax::bus::ReadEntry> entries;
        std::vector<std::size_t> positions;
        for (std::size_t i = 0; i < cfg.entries.size(); i++) {
            if (cfg.entries[i].disabled) continue;
            entries.push_back(cfg.entries[i]);
            positions.push_back(i);
        }
        if (entries.empty())
            parser.field_err("entries", "at least one entry must be enabled");
        if (!parser.ok()) return {common::ConfigureResult{}, parser.error()};
        auto [dev, err] = retrieve_device<Properties>(ctx->client->devices, cfg.device);
        if (err) return {common::ConfigureResult{}, err};
        if (std::ranges::any_of(entries, [](const auto &e) {
                return e.poll.has_value();
            }))
            if (const auto check_err = this->cfg.check_send(dev))
                return {common::ConfigureResult{}, check_err};
        return configure_entries(
            ctx,
            task,
            cfg,
            entries,
            positions,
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
        if (cfg.device.empty()) parser.field_err("device", "this field is required");
        std::vector<synnax::bus::WriteTarget> targets;
        std::vector<std::size_t> positions;
        for (std::size_t i = 0; i < cfg.targets.size(); i++) {
            if (cfg.targets[i].disabled) continue;
            targets.push_back(cfg.targets[i]);
            positions.push_back(i);
        }
        if (targets.empty())
            parser.field_err("targets", "at least one target must be enabled");
        if (!parser.ok()) return {common::ConfigureResult{}, parser.error()};
        auto [dev, err] = retrieve_device<Properties>(ctx->client->devices, cfg.device);
        if (err) return {common::ConfigureResult{}, err};
        if (const auto check_err = this->cfg.check_send(dev))
            return {common::ConfigureResult{}, check_err};
        return configure_targets(
            ctx,
            task,
            cfg,
            targets,
            positions,
            this->acquire(ctx, dev),
            this->cfg.datagram
        );
    }

public:
    explicit Factory(FactoryConfig<Properties> cfg):
        cfg(std::move(cfg)), claims(this->cfg.kind) {}

    std::string name() override { return this->cfg.name; }

    /// @brief configures a read or a write task of the integration. A config that names
    /// no device, or no enabled entry or target, fails with VALIDATION. A task that
    /// sends also fails with the error of check_send.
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
        return {nullptr, false};
    }
};
}
