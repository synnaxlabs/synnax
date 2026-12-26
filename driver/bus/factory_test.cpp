// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <optional>
#include <stdexcept>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/rack/rack.h"
#include "client/cpp/task/types.gen.h"
#include "client/cpp/testutil/testutil.h"
#include "client/cpp/udp/json.gen.h"
#include "client/cpp/udp/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bus/factory.h"
#include "driver/task/task.h"

namespace driver::bus {
namespace {
/// @brief Props stands in for the settings of a device that the factory opens.
struct Props {
    [[nodiscard]] x::json::json to_json() const { return x::json::json::object(); }
};
using UDPFactory = Factory<synnax::udp::ReadConfig, synnax::udp::WriteConfig, Props>;

const x::errors::Error MISSING(x::errors::VALIDATION, "the make has no such device");

/// @brief BusFactory configures tasks with a factory whose retrieve records each key.
class BusFactory : public ::testing::Test {
protected:
    x::breaker::Breaker cancel;
    std::shared_ptr<task::MockContext> ctx = std::make_shared<task::MockContext>(
        std::make_shared<synnax::Synnax>(new_test_client())
    );
    std::shared_ptr<std::vector<std::string>>
        retrieved = std::make_shared<std::vector<std::string>>();

    [[nodiscard]] std::unique_ptr<UDPFactory> create() const {
        return std::make_unique<UDPFactory>(FactoryConfig<Props>{
            .name = "udp",
            .read_type = "udp_read",
            .write_type = "udp_write",
            .kind = "UDP",
            .connect =
                [](const std::shared_ptr<task::Context> &,
                   const Device<Props> &,
                   const transport::Report &) {
                    return std::pair<
                        std::shared_ptr<transport::Connection>,
                        x::errors::Error>{nullptr, MISSING};
                },
            .retrieve =
                [keys = this->retrieved](
                    const synnax::Synnax &,
                    const std::string &key
                ) {
                    keys->push_back(key);
                    return std::pair{Device<Props>{}, MISSING};
                },
            .connectionless = true,
        });
    }

    /// @returns the status of a commanded configure of a task of type with config.
    synnax::task::Status
    configure(const std::string &type, const x::json::json &config) {
        auto factory = this->create();
        const auto key = x::uuid::create();
        this->cancel.start();
        auto [tsk, handled] = factory->configure_task(
            this->ctx,
            synnax::task::Task{
                .key = key,
                .name = "bus task",
                .type = type,
                .config = config,
            },
            "configure-cmd",
            this->cancel
        );
        this->cancel.stop();
        EXPECT_TRUE(handled);
        EXPECT_EQ(tsk, nullptr);
        return this->ctx->latest_status(key).value();
    }
};
}

/// @brief it should read the device of a read task through the retrieve of the make.
TEST_F(BusFactory, ReadTaskRetrievesThroughConfig) {
    const auto socket = x::uuid::create();
    synnax::udp::ReadConfig cfg;
    cfg.device = socket;
    cfg.entries = {synnax::bus::ReadEntry{.key = "entry", .icd = x::uuid::create()}};
    const auto status = this->configure("udp_read", cfg.to_json());
    EXPECT_EQ(*this->retrieved, std::vector<std::string>{socket.to_string()});
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_NE(
        status.description.find("the make has no such device"),
        std::string::npos
    );
}

/// @brief it should read the device of a write task through the retrieve of the make.
TEST_F(BusFactory, WriteTaskRetrievesThroughConfig) {
    const auto socket = x::uuid::create();
    synnax::udp::WriteConfig cfg;
    cfg.device = socket;
    cfg.targets = {synnax::bus::WriteTarget{.key = "target", .icd = x::uuid::create()}};
    const auto status = this->configure("udp_write", cfg.to_json());
    EXPECT_EQ(*this->retrieved, std::vector<std::string>{socket.to_string()});
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
}

/// @brief it should refuse a config with no retrieve.
TEST(BusFactoryConfig, RequiresRetrieve) {
    EXPECT_THROW(
        UDPFactory(FactoryConfig<Props>{.name = "udp", .connectionless = true}),
        std::invalid_argument
    );
}

/// @brief it should refuse a config with no report_status when the transport has
/// connections.
TEST(BusFactoryConfig, RequiresReportStatusWithConnections) {
    const Retrieve<Props> retrieve = [](const synnax::Synnax &, const std::string &) {
        return std::pair{Device<Props>{}, MISSING};
    };
    EXPECT_THROW(
        UDPFactory(FactoryConfig<Props>{.name = "udp", .retrieve = retrieve}),
        std::invalid_argument
    );
    EXPECT_NO_THROW(UDPFactory(
        FactoryConfig<Props>{
            .name = "udp",
            .retrieve = retrieve,
            .connectionless = true
        }
    ));
}

/// @brief IdleTask stands in for the scan task of an integration.
struct IdleTask final : task::Task {
    std::string task_name;
    explicit IdleTask(std::string task_name): task_name(std::move(task_name)) {}
    [[nodiscard]] std::string name() const override { return this->task_name; }
    void stop(bool) override {}
};

/// @returns a factory whose integration has the scan task "udp_scan".
UDPFactory create_scanning_factory() {
    return UDPFactory(
        FactoryConfig<Props>{
            .name = "udp",
            .read_type = "udp_read",
            .write_type = "udp_write",
            .retrieve =
                [](const synnax::Synnax &, const std::string &) {
                    return std::pair{Device<Props>{}, MISSING};
                },
            .connectionless = true,
            .scan = Scan{
                .type = "udp_scan",
                .name = "UDP Scanner",
                .create = [](const std::shared_ptr<task::Context> &,
                             const synnax::task::Task &task) {
                    return std::make_unique<IdleTask>(task.name);
                },
            },
        }
    );
}

/// @brief it should configure the scan task of the integration through its create.
TEST(BusFactoryScan, ConfiguresScanTask) {
    auto factory = create_scanning_factory();
    x::breaker::Breaker cancel;
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    const auto [tsk, handled] = factory.configure_task(
        ctx,
        synnax::task::Task{.name = "Scanner on rack 1", .type = "udp_scan"},
        "",
        cancel
    );
    ASSERT_TRUE(handled);
    ASSERT_NE(tsk, nullptr);
    EXPECT_EQ(tsk->name(), "Scanner on rack 1");
}

/// @brief it should leave a task of another integration to the other factories.
TEST(BusFactoryScan, LeavesOtherTypes) {
    auto factory = create_scanning_factory();
    x::breaker::Breaker cancel;
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    const auto [tsk, handled] = factory.configure_task(
        ctx,
        synnax::task::Task{.type = "tcp_scan"},
        "",
        cancel
    );
    EXPECT_FALSE(handled);
    EXPECT_EQ(tsk, nullptr);
}

/// @brief it should add no task to the rack of an integration with no scan task.
TEST_F(BusFactory, AddsNoTaskWithoutScan) {
    const auto rack = ASSERT_NIL_P(this->ctx->client->racks.create("bus_factory"));
    EXPECT_TRUE(
        this->create()->configure_initial_tasks(this->ctx, rack, this->cancel).empty()
    );
    EXPECT_TRUE(ASSERT_NIL_P(rack.tasks.retrieve(synnax::task::Where{})).empty());
}

/// @brief it should refuse a scan task with no create.
TEST(BusFactoryConfig, RequiresScanCreate) {
    EXPECT_THROW(
        UDPFactory(
            FactoryConfig<Props>{
                .name = "udp",
                .retrieve =
                    [](const synnax::Synnax &, const std::string &) {
                        return std::pair{Device<Props>{}, MISSING};
                    },
                .connectionless = true,
                .scan = Scan{.type = "udp_scan", .name = "UDP Scanner"},
            }
        ),
        std::invalid_argument
    );
}

/// @brief it should return the string form of a typed device key.
TEST(DeviceKey, TypedKey) {
    const auto key = x::uuid::create();
    EXPECT_EQ(device_key(std::optional<x::uuid::UUID>(key)), key.to_string());
}

/// @brief it should return an empty key for a missing or nil typed device key.
TEST(DeviceKey, MissingTypedKey) {
    EXPECT_EQ(device_key(std::optional<x::uuid::UUID>()), "");
    EXPECT_EQ(device_key(std::optional<x::uuid::UUID>(x::uuid::UUID())), "");
}
}
