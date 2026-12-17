// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstdint>
#include <memory>
#include <string>
#include <utility>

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

private:
    slave::Properties props;
};
}
