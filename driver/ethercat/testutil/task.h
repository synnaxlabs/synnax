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
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/ethercat/engine/engine.h"
#include "driver/ethercat/slave/slave.h"
#include "driver/ethercat/testutil/master.h"
#include "driver/ethercat/testutil/slave.h"
#include "driver/outbox/testutil/testutil.h"
#include "driver/task/task.h"

namespace driver::ethercat::testutil {
/// @brief TaskFixture runs the tasks of a spec on an engine of a mock master. The
/// master has one slave at position 1, and the Core of the spec saves its model.
class TaskFixture : public ::testing::Test {
protected:
    static constexpr std::uint32_t SLAVE_SERIAL = 12345;
    inline static const std::string NETWORK_INTERFACE = "eth0";

    /// @brief the cancel token given to configure_task and exec.
    x::breaker::Breaker cancel;
    std::shared_ptr<synnax::Synnax> client;
    std::shared_ptr<task::MockContext> ctx;
    std::shared_ptr<Master> mock_master;
    std::shared_ptr<engine::Engine> engine;
    synnax::channel::Channel index_channel;
    synnax::rack::Rack rack;
    synnax::ethercat::slave::Slave saved_slave;

    /// @param props the properties of the slave at position 1.
    explicit TaskFixture(slave::Properties props): props(std::move(props)) {}

    /// @returns the errors of a Config that fails to parse cfg with a validation error.
    template<typename Config>
    x::json::json config_errors(const x::json::json &cfg) {
        auto parser = x::json::Parser(cfg);
        Config task_cfg(this->client, parser);
        EXPECT_TRUE(parser.error().matches(x::errors::VALIDATION)) << parser.error();
        return parser.error_json()["errors"];
    }

    void SetUp() override {
        this->cancel.start();
        this->client = std::make_shared<synnax::Synnax>(new_test_client());
        this->index_channel = synnax::channel::Channel{
            .name = make_unique_channel_name("time_channel"),
            .data_type = x::telem::TIMESTAMP_T,
            .is_index = true,
        };
        ASSERT_NIL(this->client->channels.create(this->index_channel));
        this->rack = ASSERT_NIL_P(this->client->racks.create("test_rack"));
        this->ctx = std::make_shared<task::MockContext>(
            this->client,
            ::driver::outbox::testutil::open(this->client->statuses)
        );
        this->saved_slave = create_slave(
            *this->client,
            this->rack.key,
            NETWORK_INTERFACE,
            this->props
        );
        this->mock_master = std::make_shared<Master>();
        this->mock_master->add_slave(this->props);
        this->engine = std::make_shared<engine::Engine>(
            NETWORK_INTERFACE,
            this->mock_master
        );
    }

    void TearDown() override { this->cancel.stop(); }

    /// @returns an engine on a bus whose slave at position 1 is not the device of the
    /// saved slave.
    [[nodiscard]] static std::shared_ptr<engine::Engine> create_mismatched_engine() {
        auto master = std::make_shared<Master>();
        master->add_slave(
            slave::Properties{
                .position = 1,
                .vendor_id = 0x99,
                .product_code = 0x2,
                .serial = SLAVE_SERIAL,
                .name = "Test Module",
            }
        );
        return std::make_shared<engine::Engine>(NETWORK_INTERFACE, master);
    }

    /// @brief expects a Pipeline of cfg to start past the start timeout of the engine
    /// while another Pipeline of cfg brings the slaves to OP.
    template<typename Pipeline, typename Config>
    void expect_start_behind_another_start(const x::json::json &cfg) {
        engine::Config engine_cfg;
        engine_cfg.start_timeout = x::telem::MILLISECOND * 100;
        this->engine = std::make_shared<engine::Engine>(
            NETWORK_INTERFACE,
            this->mock_master,
            engine_cfg
        );
        const auto create = [&] {
            auto parser = x::json::Parser(cfg);
            Config task_cfg(this->client, parser);
            EXPECT_NIL(parser.error());
            return std::make_unique<Pipeline>(this->engine, std::move(task_cfg));
        };
        const auto first = create();
        const auto second = create();
        this->mock_master->hold_activate();
        std::thread starter([&] { ASSERT_NIL(first->start("first", this->cancel)); });
        this->mock_master->wait_until_activating();
        std::thread releaser([this] {
            std::this_thread::sleep_for(std::chrono::milliseconds(300));
            this->mock_master->release_activate();
        });
        const auto err = second->start("second", this->cancel);
        releaser.join();
        starter.join();
        ASSERT_NIL(err);
        ASSERT_NIL(second->stop());
        ASSERT_NIL(first->stop());
    }

    /// @brief starts first, which waits for the master to activate, and starts second
    /// with a stopped breaker. Expects each status of the start of second to be a
    /// loading status.
    void expect_stopped_start_sends_no_status(
        const synnax::task::Task &first,
        task::Task &first_task,
        const synnax::task::Task &second,
        task::Task &second_task
    ) {
        this->mock_master->hold_activate();
        std::thread starter([&] {
            synnax::task::Command start{.task = first.key, .type = "start", .key = "a"};
            first_task.exec(start, this->cancel);
        });
        this->mock_master->wait_until_activating();
        x::breaker::Breaker canceled;
        synnax::task::Command start{.task = second.key, .type = "start", .key = "b"};
        second_task.exec(start, canceled);
        this->mock_master->release_activate();
        starter.join();
        for (const auto &status: this->ctx->snapshot()) {
            if (status.details.cmd == "b") {
                EXPECT_EQ(status.variant, synnax::status::VARIANT_LOADING)
                    << status.message;
            }
        }
        synnax::task::Command stop{.task = first.key, .type = "stop"};
        first_task.exec(stop, this->cancel);
    }

    /// @brief expects statuses to be the steps of a fast start of start_cmd. Only the
    /// latest step waits to be sent, so the sender can skip the scan.
    static void expect_start_steps(const std::vector<synnax::task::Status> &statuses) {
        std::vector<std::string> messages;
        for (const auto &status: statuses) {
            messages.push_back(status.message);
            EXPECT_EQ(status.details.cmd, "start_cmd");
        }
        const std::vector<std::string> every{
            "Scanning eth0",
            "Starting eth0",
            "Started task"
        };
        const std::vector<std::string> latest{"Starting eth0", "Started task"};
        ASSERT_TRUE(messages == every || messages == latest) << messages.size();
    }

private:
    slave::Properties props;
};
}
