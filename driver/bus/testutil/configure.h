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

#include "gmock/gmock.h"
#include "gtest/gtest.h"

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/status/types.gen.h"
#include "client/cpp/synnax.h"
#include "client/cpp/task/types.gen.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bus/testutil/testutil.h"
#include "driver/task/task.h"

namespace driver::bus::testutil {
/// @brief ConfigureFixture configures the read and write tasks of a bus driver on one
/// device of a live Core, and keeps the statuses that the tasks set.
template<typename ReadConfig, typename WriteConfig>
class ConfigureFixture : public ::testing::Test {
protected:
    /// @brief Entry is the type of the read entries of ReadConfig.
    using Entry = decltype(ReadConfig::entries)::value_type;

    x::breaker::Breaker cancel;
    std::shared_ptr<synnax::Synnax> client = std::make_shared<synnax::Synnax>(
        new_test_client()
    );
    std::shared_ptr<task::MockContext> ctx = std::make_shared<task::MockContext>(
        this->client
    );
    std::unique_ptr<task::Factory> factory;

    /// @param name prefixes the names of the tasks and channels that the fixture
    /// creates.
    ConfigureFixture(
        std::string name,
        std::string read_type,
        std::string write_type,
        std::unique_ptr<task::Factory> factory = nullptr
    ):
        factory(std::move(factory)),
        name(std::move(name)),
        read_type(std::move(read_type)),
        write_type(std::move(write_type)) {}

    /// @returns the key of the device that the tasks run on.
    [[nodiscard]] virtual x::uuid::UUID device() const = 0;

    /// @returns the task of a commanded configure of a read task named name with
    /// entries, or nullptr when the configure fails.
    std::unique_ptr<task::Task>
    configure_task(const std::vector<Entry> &entries, const std::string &name = "") {
        ReadConfig cfg;
        cfg.device = this->device();
        cfg.entries = entries;
        return this->configure_config(
            name.empty() ? this->name + " read" : name,
            this->read_type,
            cfg.to_json()
        );
    }

    /// @returns the task of a commanded configure of a read task named name with entry,
    /// or nullptr when the configure fails.
    std::unique_ptr<task::Task>
    configure_task(const Entry &entry, const std::string &name = "") {
        return this->configure_task(std::vector{entry}, name);
    }

    /// @returns the task of a commanded configure of a write task with targets, or
    /// nullptr when the configure fails.
    std::unique_ptr<task::Task>
    configure_write_task(const std::vector<synnax::bus::WriteTarget> &targets) {
        WriteConfig cfg;
        cfg.device = this->device();
        cfg.targets = targets;
        return this
            ->configure_config(this->name + " write", this->write_type, cfg.to_json());
    }

    /// @returns the task of a commanded configure of a write task with target, or
    /// nullptr when the configure fails.
    std::unique_ptr<task::Task>
    configure_write_task(const synnax::bus::WriteTarget &target) {
        return this->configure_write_task(std::vector{target});
    }

    /// @returns the status of a commanded configure of a read task with entries that
    /// fails.
    synnax::task::Status configure(const std::vector<Entry> &entries) {
        EXPECT_EQ(this->configure_task(entries), nullptr);
        EXPECT_FALSE(this->ctx->snapshot().empty());
        return this->ctx->last_status();
    }

    /// @returns the status of a commanded configure of a read task with entry that
    /// fails.
    synnax::task::Status configure(const Entry &entry) {
        return this->configure(std::vector{entry});
    }

    /// @returns a virtual float64 channel that it creates.
    synnax::channel::Channel channel() {
        synnax::channel::Channel ch{
            .name = make_unique_channel_name(this->name + "_value"),
            .data_type = x::telem::FLOAT64_T,
            .is_virtual = true,
        };
        EXPECT_NIL(this->client->channels.create(ch));
        return ch;
    }

private:
    std::string name;
    std::string read_type;
    std::string write_type;

    std::unique_ptr<task::Task> configure_config(
        const std::string &name,
        const std::string &type,
        const x::json::json &config
    ) {
        return bus::testutil::configure(
            *this->factory,
            this->ctx,
            this->cancel,
            synnax::task::Task{
                .key = x::uuid::create(),
                .name = name,
                .type = type,
                .config = config,
            }
        );
    }
};

/// @brief ServerConfigureFixture configures the read and write tasks of a bus driver on
/// a server, whose status tells whether the Driver is connected to it.
/// @tparam Status the status of the server.
/// @tparam resource_id returns the resource ID of the server with a key.
template<
    typename ReadConfig,
    typename WriteConfig,
    typename Status,
    synnax::resource::ID (*resource_id)(const x::uuid::UUID &)>
class ServerConfigureFixture : public ConfigureFixture<ReadConfig, WriteConfig> {
protected:
    using ConfigureFixture<ReadConfig, WriteConfig>::ConfigureFixture;

    /// @returns the last status that the tasks set on the server.
    Status status() {
        const auto statuses = this->ctx->device_snapshot();
        EXPECT_FALSE(statuses.empty());
        if (statuses.empty()) return Status{};
        EXPECT_EQ(statuses.back().owner, resource_id(this->device()));
        auto status = Status::parse(x::json::Parser(statuses.back().to_json()));
        EXPECT_EQ(status.details.server, this->device());
        return status;
    }

    /// @brief starts tsk, and expects the server connected while tsk runs and not
    /// connected once it stops.
    void expect_connected_while_running(const std::unique_ptr<task::Task> &tsk) {
        ASSERT_NE(tsk, nullptr);
        this->start(*tsk);
        auto status = this->status();
        EXPECT_TRUE(status.details.connected);
        EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
        EXPECT_EQ(status.message, "Device connected");
        tsk->stop(false);
        status = this->status();
        EXPECT_FALSE(status.details.connected);
        EXPECT_EQ(status.variant, synnax::status::VARIANT_DISABLED);
        EXPECT_EQ(status.message, "Device not connected");
    }

    /// @brief starts tsk, and expects a warning that the server cannot be reached,
    /// whose description starts with description.
    void expect_unreachable_while_running(
        const std::unique_ptr<task::Task> &tsk,
        const std::string &description
    ) {
        ASSERT_NE(tsk, nullptr);
        this->start(*tsk);
        const auto status = this->status();
        tsk->stop(false);
        EXPECT_FALSE(status.details.connected);
        EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
        EXPECT_EQ(status.message, "Failed to reach device");
        EXPECT_THAT(status.description, ::testing::StartsWith(description));
    }

private:
    void start(task::Task &tsk) {
        synnax::task::Command start{.type = "start", .key = "start"};
        tsk.exec(start, this->cancel);
    }
};
}
