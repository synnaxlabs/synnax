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
#include "client/cpp/can/json.gen.h"
#include "client/cpp/can/types.gen.h"
#include "client/cpp/testutil/testutil.h"
#include "client/cpp/udp/json.gen.h"
#include "client/cpp/udp/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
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
    cfg.entries = {synnax::bus::ReadEntry{{.key = "entry", .icd = x::uuid::create()}}};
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

/// @brief it should refuse a config with no read when the entries are not those of
/// configure_entries.
TEST(BusFactoryConfig, RequiresReadForEntriesOfAnotherType) {
    using CANFactory = Factory<
        synnax::can::ReadConfig,
        synnax::can::WriteConfig,
        Props>;
    EXPECT_THROW(
        CANFactory(
            FactoryConfig<Props, synnax::can::ReadEntry>{
                .name = "can",
                .retrieve =
                    [](const synnax::Synnax &, const std::string &) {
                        return std::pair{Device<Props>{}, MISSING};
                    },
                .connectionless = true,
                .sends = [](const synnax::can::ReadEntry &) { return false; },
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
