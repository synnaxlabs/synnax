// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <map>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/ethercat/errors/errors.h"
#include "driver/ethercat/slaves.h"

namespace driver::ethercat {
namespace {
/// @brief returns a slave at position with a serial number.
slave::DiscoveryResult on_bus(const uint16_t position, const uint32_t serial) {
    slave::DiscoveryResult result;
    result.properties.position = position;
    result.properties.vendor_id = 2;
    result.properties.product_code = 0x12345678;
    result.properties.serial = serial;
    result.properties.name = "Module " + std::to_string(position);
    return result;
}
}

/// @brief it should give a slave the network of its master and its position on the bus.
TEST(PropertiesTest, TakesTheNetworkAndPositionFromTheMaster) {
    ::synnax::ethercat::slave::Slave s{
        .key = x::uuid::create(),
        .name = "EL3102",
        .serial = 777,
        .vendor_id = 2,
        .product_code = 0x12345678,
        .revision = 3,
    };
    ::synnax::ethercat::slave::InputEntry in;
    in.name = "Value";
    in.pdo_name = "AI Standard Channel 1";
    in.index = 0x6000;
    in.sub_index = 0x11;
    in.bit_length = 16;
    in.data_type = x::telem::INT16_T;
    in.pdo_index = 0x1A00;
    s.pdos.inputs.push_back(in);
    ::synnax::ethercat::slave::OutputEntry out;
    out.name = "Output";
    out.index = 0x7000;
    out.sub_index = 1;
    out.bit_length = 1;
    out.data_type = x::telem::UINT8_T;
    out.pdo_index = 0x1600;
    s.pdos.outputs.push_back(out);
    const ::synnax::ethercat::master::Master m{
        .name = "Bench bus",
        .interface = "eth0",
        .slaves = {x::uuid::create(), s.key},
    };
    const auto props = properties(s, m);
    ASSERT_TRUE(props.has_value());
    EXPECT_EQ(props.value().network, "eth0");
    EXPECT_EQ(props.value().position, 2);
    EXPECT_EQ(props.value().serial, 777);
    EXPECT_EQ(props.value().revision, 3);
    EXPECT_EQ(props.value().name, "EL3102");
    const auto found_in = props.value().find_pdo(0x6000, 0x11, true);
    ASSERT_TRUE(found_in.has_value());
    EXPECT_EQ(found_in.value().pdo_index, 0x1A00);
    EXPECT_EQ(found_in.value().pdo_name, "AI Standard Channel 1");
    EXPECT_EQ(found_in.value().data_type, x::telem::INT16_T);
    const auto found_out = props.value().find_pdo(0x7000, 1, false);
    ASSERT_TRUE(found_out.has_value());
    EXPECT_FALSE(found_out.value().is_input);
    EXPECT_EQ(found_out.value().bit_length, 1);
}

/// @brief it should give no properties to a slave that its master does not list.
TEST(PropertiesTest, GivesNoneForASlaveOffTheBus) {
    const ::synnax::ethercat::slave::Slave s{.key = x::uuid::create()};
    const ::synnax::ethercat::master::Master m{.slaves = {x::uuid::create()}};
    EXPECT_FALSE(properties(s, m).has_value());
}

/// @brief it should give the catalog settings of a slave to its properties.
TEST(PropertiesTest, TakesTheSettingsOfTheSlave) {
    ::synnax::ethercat::slave::Slave s{.key = x::uuid::create()};
    ::synnax::ethercat::slave::CatalogMode mode;
    mode.value = 1;
    mode.only_read_by = "DewesoftX";
    s.settings = ::synnax::ethercat::slave::Settings{.mode = mode};
    const ::synnax::ethercat::master::Master m{.slaves = {s.key}};
    const auto props = properties(s, m);
    ASSERT_TRUE(props.has_value());
    EXPECT_EQ(props.value().shared_with(), "DewesoftX");
}

/// @brief it should give the master the disabled flag, mode, and startup parameters
/// that a slave saves.
TEST(ConfigTest, TakesTheSavedSettingsOfTheSlave) {
    ::synnax::ethercat::slave::Slave s{.disabled = true};
    s.op_mode = ::synnax::ethercat::slave::OpModeChoice{
        .index = 1,
        .assign_activate = 0x0700,
        .sync0_cycle = x::telem::MICROSECOND * 500,
    };
    ::synnax::ethercat::slave::Uint16StartupParameter param;
    param.index = 0x8000;
    param.sub_index = 0x15;
    param.value = 3;
    s.startup_parameters.emplace_back(param);
    const auto cfg = config(s);
    EXPECT_FALSE(cfg.enabled);
    ASSERT_TRUE(cfg.op_mode.has_value());
    EXPECT_EQ(cfg.op_mode.value().index, 1);
    EXPECT_EQ(cfg.op_mode.value().assign_activate, 0x0700);
    EXPECT_EQ(cfg.op_mode.value().cycles.sync0, x::telem::MICROSECOND * 500);
    EXPECT_EQ(cfg.op_mode.value().cycles.sync1, x::telem::TimeSpan(0));
    EXPECT_EQ(
        cfg.startup_parameters,
        (std::vector<slave::StartupParameter>{{
            .index = 0x8000,
            .sub_index = 0x15,
            .data_type = x::telem::UINT16_T,
            .value = 3,
        }})
    );
}

/// @brief it should save the position where it finds each slave on the bus.
TEST(SlavesBindTest, SavesThePositionOfASlaveThatMoved) {
    Slaves slaves;
    slaves.by_key.emplace("moved", on_bus(2, 777).properties);
    slaves.by_key.emplace("kept", on_bus(1, 888).properties);
    const auto positions = ASSERT_NIL_P(slaves.bind({on_bus(1, 888), on_bus(4, 777)}));
    EXPECT_EQ(positions, (std::map<uint16_t, uint16_t>{{1, 1}, {2, 4}}));
    EXPECT_EQ(slaves.by_key.at("moved").position, 4);
    EXPECT_EQ(slaves.by_key.at("kept").position, 1);
}

/// @brief it should keep the saved positions when it does not find a slave.
TEST(SlavesBindTest, KeepsThePositionsWhenASlaveIsMissing) {
    Slaves slaves;
    slaves.by_key.emplace("missing", on_bus(2, 777).properties);
    const auto err = slaves.bind({on_bus(1, 888)}).second;
    ASSERT_OCCURRED_AS(err, errors::TOPOLOGY_MISMATCH);
    EXPECT_EQ(err.data(), "Module 2 (serial 777) is not on the bus.");
    EXPECT_EQ(slaves.by_key.at("missing").position, 2);
}
}
