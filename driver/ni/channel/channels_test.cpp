// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>

#include "gtest/gtest.h"
#include "nlohmann/json.hpp"

#include "x/cpp/json/json.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/ni/channel/channels.h"
#include "driver/ni/daqmx/mock.h"

namespace driver::ni::channel {
namespace {
std::shared_ptr<daqmx::SugaredAPI> mock_dmx(std::shared_ptr<daqmx::MockAPI> &mock) {
    mock = std::make_shared<daqmx::MockAPI>();
    return std::make_shared<daqmx::SugaredAPI>(mock);
}
}

TEST(ChannelsTest, ParseAIAccelChan) {
    x::json::json j = {
        {"type", "ai_accel"},
        {"key", "channel_a"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"terminal_config", "Cfg_Default"},
        {"range", {{"lower", 0}, {"upper", 1}}},
        {"sensitivity", 0},
        {"current_excit_source", "Internal"},
        {"current_excit_val", 0},
        {"custom_scale", {{"type", "none"}}},
        {"units", "g"},
        {"sensitivity_units", "mVoltsPerG"},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_analog_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    EXPECT_EQ(chan->enabled, true);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod2");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateAIAccelChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["physicalChannel"], "cDAQ1Mod2/ai0");
    EXPECT_EQ(call["args"]["terminalConfig"], DAQmx_Val_Cfg_Default);
    EXPECT_EQ(call["args"]["minVal"], 0);
    EXPECT_EQ(call["args"]["maxVal"], 1);
    EXPECT_EQ(call["args"]["sensitivity"], 0);
    EXPECT_EQ(call["args"]["units"], DAQmx_Val_g);
}

TEST(ChannelsTest, ParseAIAccelChargeChan) {
    x::json::json j = {
        {"type", "ai_accel_charge"},
        {"key", "channel_a"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"terminal_config", "Cfg_Default"},
        {"range", {{"lower", 0}, {"upper", 1}}},
        {"sensitivity", 100},
        {"custom_scale", {{"type", "none"}}},
        {"units", "g"},
        {"sensitivity_units", "PicoCoulombsPerG"},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_analog_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod2");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateAIAccelChargeChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["sensitivity"], 100);
    EXPECT_EQ(call["args"]["sensitivityUnits"], DAQmx_Val_PicoCoulombsPerG);
    EXPECT_EQ(call["args"]["units"], DAQmx_Val_g);
}

TEST(ChannelsTest, ParseAIBridgeChan) {
    x::json::json j = {
        {"type", "ai_bridge"},
        {"key", "channel_a"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"bridge_config", "FullBridge"},
        {"nominal_bridge_resistance", 1},
        {"voltage_excit_source", "Internal"},
        {"voltage_excit_val", 0},
        {"custom_scale", {{"type", "none"}}},
        {"range", {{"lower", 0}, {"upper", 1}}},
        {"units", "mVoltsPerVolt"},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_analog_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod2");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateAIBridgeChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["physicalChannel"], "cDAQ1Mod2/ai0");
    EXPECT_EQ(call["args"]["minVal"], 0);
    EXPECT_EQ(call["args"]["maxVal"], 1);
}

TEST(ChannelsTest, ParseAICurrentChan) {
    x::json::json j = {
        {"type", "ai_current"},
        {"key", "channel_a"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"terminal_config", "Cfg_Default"},
        {"range", {{"lower", 0}, {"upper", 1}}},
        {"custom_scale", {{"type", "none"}}},
        {"shunt_resistor_loc", "Default"},
        {"ext_shunt_resistor_val", 1},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_analog_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod2");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateAICurrentChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["physicalChannel"], "cDAQ1Mod2/ai0");
    EXPECT_EQ(call["args"]["terminalConfig"], DAQmx_Val_Cfg_Default);
    EXPECT_EQ(call["args"]["minVal"], 0);
    EXPECT_EQ(call["args"]["maxVal"], 1);
    EXPECT_EQ(call["args"]["shuntResistorLoc"], DAQmx_Val_Default);
    EXPECT_EQ(call["args"]["extShuntResistorVal"], 1);
}

TEST(ChannelsTest, ParseAIForceBridgeTableChan) {
    x::json::json j = {
        {"type", "ai_force_bridge_table"},
        {"key", "channel_a"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", 0}, {"upper", 1}}},
        {"bridge_config", "FullBridge"},
        {"nominal_bridge_resistance", 0},
        {"voltage_excit_source", "Internal"},
        {"voltage_excit_val", 0},
        {"electrical_vals", {1, 2, 3}},
        {"electrical_units", "mVoltsPerVolt"},
        {"physical_vals", {1, 2, 3}},
        {"physical_units", "Newtons"},
        {"custom_scale", {{"type", "none"}}},
        {"units", "Newtons"},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_analog_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod2");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateAIForceBridgeTableChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["physicalChannel"], "cDAQ1Mod2/ai0");
    EXPECT_EQ(call["args"]["minVal"], 0);
    EXPECT_EQ(call["args"]["maxVal"], 1);
}

TEST(ChannelsTest, ParseAIForceBridgeTwoPointLinChan) {
    x::json::json j = {
        {"type", "ai_force_bridge_two_point_lin"},
        {"key", "channel_a"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", 0}, {"upper", 1}}},
        {"bridge_config", "FullBridge"},
        {"nominal_bridge_resistance", 0},
        {"voltage_excit_source", "Internal"},
        {"voltage_excit_val", 0},
        {"first_electrical_val", 0},
        {"second_electrical_val", 1},
        {"electrical_units", "mVoltsPerVolt"},
        {"first_physical_val", 0},
        {"second_physical_val", 1},
        {"physical_units", "Newtons"},
        {"custom_scale", {{"type", "none"}}},
        {"units", "Newtons"},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_analog_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod2");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateAIForceBridgeTwoPointLinChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["physicalChannel"], "cDAQ1Mod2/ai0");
    EXPECT_EQ(call["args"]["minVal"], 0);
    EXPECT_EQ(call["args"]["maxVal"], 1);
}

TEST(ChannelsTest, ParseAIForceIEPEChan) {
    x::json::json j = {
        {"type", "ai_force_iepe"},
        {"key", "channel_a"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"terminal_config", "Cfg_Default"},
        {"range", {{"lower", 0}, {"upper", 1}}},
        {"sensitivity", 0},
        {"current_excit_source", "Internal"},
        {"current_excit_val", 0},
        {"custom_scale", {{"type", "none"}}},
        {"units", "Newtons"},
        {"sensitivity_units", "mVoltsPerNewton"},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_analog_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod2");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateAIForceIEPEChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["physicalChannel"], "cDAQ1Mod2/ai0");
    EXPECT_EQ(call["args"]["terminalConfig"], DAQmx_Val_Cfg_Default);
    EXPECT_EQ(call["args"]["minVal"], 0);
    EXPECT_EQ(call["args"]["maxVal"], 1);
    EXPECT_EQ(call["args"]["sensitivity"], 0);
}

TEST(ChannelsTest, ParseAIMicrophoneChan) {
    x::json::json j = {
        {"type", "ai_microphone"},
        {"key", "channel_a"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"terminal_config", "Cfg_Default"},
        {"current_excit_source", "Internal"},
        {"current_excit_val", 0},
        {"custom_scale", {{"type", "none"}}},
        {"mic_sensitivity", 0},
        {"max_snd_press_level", 0},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_analog_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod2");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateAIMicrophoneChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["physicalChannel"], "cDAQ1Mod2/ai0");
    EXPECT_EQ(call["args"]["terminalConfig"], DAQmx_Val_Cfg_Default);
    EXPECT_EQ(call["args"]["micSensitivity"], 0);
    EXPECT_EQ(call["args"]["maxSndPressLevel"], 0);
}

TEST(ChannelsTest, ParseAIPressureBridgeTableChan) {
    x::json::json j = {
        {"type", "ai_pressure_bridge_table"},
        {"key", "channel_a"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", 0}, {"upper", 1}}},
        {"bridge_config", "FullBridge"},
        {"nominal_bridge_resistance", 0},
        {"voltage_excit_source", "Internal"},
        {"voltage_excit_val", 0},
        {"electrical_vals", {1, 2}},
        {"electrical_units", "mVoltsPerVolt"},
        {"physical_vals", {1, 2}},
        {"physical_units", "PoundsPerSquareInch"},
        {"custom_scale", {{"type", "none"}}},
        {"units", "Pascals"},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_analog_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod2");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateAIPressureBridgeTableChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["physicalChannel"], "cDAQ1Mod2/ai0");
    EXPECT_EQ(call["args"]["minVal"], 0);
    EXPECT_EQ(call["args"]["maxVal"], 1);
}

TEST(ChannelsTest, ParseAIPressureBridgeTwoPointLinChan) {
    x::json::json j = {
        {"type", "ai_pressure_bridge_two_point_lin"},
        {"key", "channel_a"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", 0}, {"upper", 1}}},
        {"bridge_config", "FullBridge"},
        {"nominal_bridge_resistance", 0},
        {"voltage_excit_source", "Internal"},
        {"voltage_excit_val", 0},
        {"first_electrical_val", 0},
        {"second_electrical_val", 1},
        {"electrical_units", "mVoltsPerVolt"},
        {"first_physical_val", 0},
        {"second_physical_val", 1},
        {"physical_units", "PoundsPerSquareInch"},
        {"custom_scale", {{"type", "none"}}},
        {"units", "Pascals"},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_analog_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod2");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateAIPressureBridgeTwoPointLinChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["physicalChannel"], "cDAQ1Mod2/ai0");
    EXPECT_EQ(call["args"]["minVal"], 0);
    EXPECT_EQ(call["args"]["maxVal"], 1);
}

TEST(ChannelsTest, ParseAIRTDChan) {
    x::json::json j = {
        {"type", "ai_rtd"},
        {"key", "channel_a"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", 0}, {"upper", 1}}},
        {"resistance_config", "2Wire"},
        {"current_excit_source", "Internal"},
        {"current_excit_val", 0},
        {"rtd_type", "Pt3851"},
        {"r0", 0},
        {"units", "DegC"},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_analog_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod2");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateAIRTDChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["physicalChannel"], "cDAQ1Mod2/ai0");
    EXPECT_EQ(call["args"]["resistanceConfig"], DAQmx_Val_2Wire);
    EXPECT_EQ(call["args"]["minVal"], 0);
    EXPECT_EQ(call["args"]["maxVal"], 1);
    EXPECT_EQ(call["args"]["rtdType"], DAQmx_Val_Pt3851);
    EXPECT_EQ(call["args"]["r0"], 0);
}

TEST(ChannelsTest, ParseAIStrainGaugeChan) {
    x::json::json j = {
        {"type", "ai_strain_gauge"},
        {"key", "channel_a"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", 0}, {"upper", 1}}},
        {"voltage_excit_source", "Internal"},
        {"voltage_excit_val", 0},
        {"custom_scale", {{"type", "none"}}},
        {"strain_config", "HalfBridgeII"},
        {"gage_factor", 0},
        {"initial_bridge_voltage", 0},
        {"nominal_gage_resistance", 0},
        {"poisson_ratio", 0},
        {"lead_wire_resistance", 0},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_analog_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod2");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateAIStrainGageChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["physicalChannel"], "cDAQ1Mod2/ai0");
    EXPECT_EQ(call["args"]["strainConfig"], DAQmx_Val_HalfBridgeII);
    EXPECT_EQ(call["args"]["minVal"], 0);
    EXPECT_EQ(call["args"]["maxVal"], 1);
    EXPECT_EQ(call["args"]["gageFactor"], 0);
    EXPECT_EQ(call["args"]["nominalGageResistance"], 0);
    EXPECT_EQ(call["args"]["poissonRatio"], 0);
    EXPECT_EQ(call["args"]["leadWireResistance"], 0);
}

TEST(ChannelsTest, ParseAITempBuiltInChan) {
    x::json::json j = {
        {"type", "ai_temp_builtin"},
        {"key", "channel_a"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"units", "DegC"},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_analog_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod2");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateAITempBuiltInSensorChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["physicalChannel"], "cDAQ1Mod2/_boardTempSensor_vs_aignd");
    EXPECT_EQ(call["args"]["units"], DAQmx_Val_DegC);
}

TEST(ChannelsTest, ParseAIThermoChan) {
    x::json::json j = {
        {"channels.0",
         {{"type", "ai_thermocouple"},
          {"key", "channel_a"},
          {"port", 0},
          {"disabled", false},
          {"name", ""},
          {"channel", 0},
          {"range", {{"lower", 0}, {"upper", 1}}},
          {"units", "DegC"},
          {"thermocouple_type", "J"},
          {"cjc", {{"source", "chan"}, {"port", 1}}},
          {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}}}
    };
    x::json::Parser p(j);
    auto child = p.child("channels.0");
    const auto chan = channel::parse_input(child, "ni_analog_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod2");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateAIThrmcplChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["thermocoupleType"], DAQmx_Val_J_Type_TC);
    EXPECT_EQ(call["args"]["cjcSource"], DAQmx_Val_Chan);
    EXPECT_EQ(call["args"]["cjcVal"], 0);
}

/// @brief a constant CJC source carries the reference temperature and no port.
TEST(ChannelsTest, ParseAIThermocoupleConstCJC) {
    x::json::json j = {
        {"channels.0",
         {{"type", "ai_thermocouple"},
          {"key", "channel_a"},
          {"port", 0},
          {"disabled", false},
          {"name", ""},
          {"channel", 0},
          {"range", {{"lower", 0}, {"upper", 1}}},
          {"units", "DegC"},
          {"thermocouple_type", "J"},
          {"cjc", {{"source", "const_val"}, {"val", 25.5}}},
          {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}}}
    };
    x::json::Parser p(j);
    auto child = p.child("channels.0");
    const auto chan = channel::parse_input(child, "ni_analog_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod2");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateAIThrmcplChan");
    ASSERT_EQ(calls.size(), 1);
    EXPECT_EQ(calls[0]["args"]["cjcSource"], DAQmx_Val_ConstVal);
    EXPECT_EQ(calls[0]["args"]["cjcVal"], 25.5);
}

/// @brief a built-in CJC source carries neither the reference nor the port.
TEST(ChannelsTest, ParseAIThermocoupleBuiltInCJC) {
    x::json::json j = {
        {"channels.0",
         {{"type", "ai_thermocouple"},
          {"key", "channel_a"},
          {"port", 0},
          {"disabled", false},
          {"name", ""},
          {"channel", 0},
          {"range", {{"lower", 0}, {"upper", 1}}},
          {"units", "DegC"},
          {"thermocouple_type", "J"},
          {"cjc", {{"source", "built_in"}}},
          {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}}}
    };
    x::json::Parser p(j);
    auto child = p.child("channels.0");
    const auto chan = channel::parse_input(child, "ni_analog_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod2");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateAIThrmcplChan");
    ASSERT_EQ(calls.size(), 1);
    EXPECT_EQ(calls[0]["args"]["cjcSource"], DAQmx_Val_BuiltIn);
    EXPECT_EQ(calls[0]["args"]["cjcVal"], 0);
}

TEST(ChannelsTest, ParseAITorqueBridgeTableChan) {
    x::json::json j = {
        {"type", "ai_torque_bridge_table"},
        {"key", "channel_a"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", 0}, {"upper", 1}}},
        {"bridge_config", "FullBridge"},
        {"nominal_bridge_resistance", 0},
        {"voltage_excit_source", "Internal"},
        {"voltage_excit_val", 0},
        {"electrical_vals", {1, 2, 3}},
        {"electrical_units", "mVoltsPerVolt"},
        {"physical_vals", {1, 2, 3}},
        {"physical_units", "NewtonMeters"},
        {"custom_scale", {{"type", "none"}}},
        {"units", "NewtonMeters"},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_analog_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod2");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateAITorqueBridgeTableChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["physicalChannel"], "cDAQ1Mod2/ai0");
    EXPECT_EQ(call["args"]["minVal"], 0);
    EXPECT_EQ(call["args"]["maxVal"], 1);
}

TEST(ChannelsTest, ParseAITorqueBridgeTwoPointLinChan) {
    x::json::json j = {
        {"type", "ai_torque_bridge_two_point_lin"},
        {"key", "channel_a"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", 0}, {"upper", 1}}},
        {"bridge_config", "FullBridge"},
        {"nominal_bridge_resistance", 0},
        {"voltage_excit_source", "Internal"},
        {"voltage_excit_val", 0},
        {"first_electrical_val", 0},
        {"second_electrical_val", 1},
        {"electrical_units", "mVoltsPerVolt"},
        {"first_physical_val", 0},
        {"second_physical_val", 1},
        {"physical_units", "NewtonMeters"},
        {"custom_scale", {{"type", "none"}}},
        {"units", "NewtonMeters"},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_analog_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod2");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateAITorqueBridgeTwoPointLinChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["physicalChannel"], "cDAQ1Mod2/ai0");
    EXPECT_EQ(call["args"]["minVal"], 0);
    EXPECT_EQ(call["args"]["maxVal"], 1);
}

TEST(ChannelsTest, ParseAIVelocityIEPEChan) {
    x::json::json j = {
        {"type", "ai_velocity_iepe"},
        {"key", "channel_a"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"terminal_config", "Cfg_Default"},
        {"range", {{"lower", 0}, {"upper", 1}}},
        {"sensitivity", 0},
        {"current_excit_source", "Internal"},
        {"current_excit_val", 0},
        {"custom_scale", {{"type", "none"}}},
        {"units", "MetersPerSecond"},
        {"sensitivity_units", "MillivoltsPerMillimeterPerSecond"},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_analog_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod2");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateAIVelocityIEPEChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["physicalChannel"], "cDAQ1Mod2/ai0");
    EXPECT_EQ(call["args"]["terminalConfig"], DAQmx_Val_Cfg_Default);
    EXPECT_EQ(call["args"]["minVal"], 0);
    EXPECT_EQ(call["args"]["maxVal"], 1);
    EXPECT_EQ(call["args"]["sensitivity"], 0);
}

TEST(ChannelsTest, ParseAIVoltageChan) {
    x::json::json j = {
        {"type", "ai_voltage"},
        {"key", "channel_a"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"terminal_config", "Cfg_Default"},
        {"range", {{"lower", 0}, {"upper", 1}}},
        {"custom_scale", {{"type", "none"}}},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_analog_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod2");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateAIVoltageChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["physicalChannel"], "cDAQ1Mod2/ai0");
    EXPECT_EQ(call["args"]["terminalConfig"], DAQmx_Val_Cfg_Default);
    EXPECT_EQ(call["args"]["minVal"], 0);
    EXPECT_EQ(call["args"]["maxVal"], 1);
}

TEST(ChannelsTest, ParseAOVoltageChan) {
    x::json::json j = {
        {"type", "ao_voltage"},
        {"key", "XBQejNmAyaO"},
        {"port", 0},
        {"disabled", false},
        {"channel", 0},
        {"command", 1},
        {"state", 2},
        {"range", {{"lower", 0}, {"upper", 1}}},
        {"custom_scale", {{"type", "none"}}}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_output(p, "ni_analog_write");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod2");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateAOVoltageChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["physicalChannel"], "cDAQ1Mod2/ao0");
    EXPECT_EQ(call["args"]["minVal"], 0);
    EXPECT_EQ(call["args"]["maxVal"], 1);
}

TEST(ChannelsTest, ParseAOFuncGenChan) {
    x::json::json j = {
        {"type", "ao_func_gen"},
        {"key", "AepqBDjsgwx"},
        {"port", 1},
        {"disabled", false},
        {"wave_type", "Sine"},
        {"frequency", 10},
        {"amplitude", 0},
        {"offset", 0}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_output(p, "ni_analog_write");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    EXPECT_TRUE(chan->free_running);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod2");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateAOFuncGenChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["physicalChannel"], "cDAQ1Mod2/ao1");
    EXPECT_EQ(call["args"]["type"], DAQmx_Val_Sine);
    EXPECT_EQ(call["args"]["freq"], 10);
    EXPECT_EQ(call["args"]["amplitude"], 0);
    EXPECT_EQ(call["args"]["offset"], 0);
}

/// @brief it should reject a function generator channel with no frequency.
TEST(ChannelsTest, ParseAOFuncGenChanRequiresFrequency) {
    x::json::json j = {
        {"type", "ao_func_gen"},
        {"key", "AepqBDjsgwx"},
        {"port", 1},
        {"disabled", false},
        {"wave_type", "Sine"},
        {"amplitude", 1},
        {"offset", 0}
    };
    x::json::Parser p(j);
    channel::parse_output(p, "ni_analog_write");
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
}

TEST(ChannelsTest, ParseDIChan) {
    x::json::json j = {
        {"key", "channel_a"},
        {"port", 0},
        {"line", 1},
        {"disabled", false},
        {"channel", 0},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_digital_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    EXPECT_EQ(chan->enabled, true);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod2");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateDIChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["lines"], "cDAQ1Mod2/port0/line1");
}

TEST(ChannelsTest, ParseDOChan) {
    x::json::json j = {
        {"key", "XBQejNmAyaO"},
        {"port", 0},
        {"line", 1},
        {"disabled", false},
        {"command", 1},
        {"state", 2},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_output(p, "ni_digital_write");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    EXPECT_EQ(chan->enabled, true);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod2");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateDOChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["lines"], "cDAQ1Mod2/port0/line1");
}

/// @brief it should reject an enabled output that has no command channel.
TEST(ChannelsTest, ParseDOChanWithoutCommand) {
    x::json::json j = {{"key", "a"}, {"port", 0}, {"line", 1}, {"state", 2}};
    x::json::Parser p(j);
    channel::parse_output(p, "ni_digital_write");
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    EXPECT_EQ(p.error_json()["errors"][0]["path"], "command");
}

/// @brief it should accept a disabled output that has no command channel.
TEST(ChannelsTest, ParseDisabledDOChanWithoutCommand) {
    x::json::json j = {{"key", "a"}, {"port", 0}, {"line", 1}, {"disabled", true}};
    x::json::Parser p(j);
    const auto chan = channel::parse_output(p, "ni_digital_write");
    ASSERT_NIL(p.error());
    EXPECT_FALSE(chan->enabled);
}

TEST(ChannelsTest, ParseCIFrequencyChanHz) {
    x::json::json j = {
        {"type", "ci_frequency"},
        {"key", "channel_a"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", 2}, {"upper", 1000}}},
        {"units", "Hz"},
        {"edge", "Rising"},
        {"meas_method", "DynamicAvg"},
        {"meas_time", 1000000},
        {"divisor", 4},
        {"terminal", ""},
        {"custom_scale", {{"type", "none"}}},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_counter_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    EXPECT_EQ(chan->enabled, true);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod3");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateCIFreqChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["counter"], "cDAQ1Mod3/ctr0");
    EXPECT_EQ(call["args"]["minVal"], 2);
    EXPECT_EQ(call["args"]["maxVal"], 1000);
    EXPECT_EQ(call["args"]["units"], DAQmx_Val_Hz);
    EXPECT_EQ(call["args"]["edge"], DAQmx_Val_Rising);
    EXPECT_EQ(call["args"]["measMethod"], DAQmx_Val_DynAvg);
    EXPECT_EQ(call["args"]["measTime"], 0.001);
    EXPECT_EQ(call["args"]["divisor"], 4);
}

TEST(ChannelsTest, ParseCIFrequencyChanTicks) {
    x::json::json j = {
        {"type", "ci_frequency"},
        {"key", "channel_b"},
        {"port", 1},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", 100}, {"upper", 10000}}},
        {"units", "Ticks"},
        {"edge", "Falling"},
        {"meas_method", "LowFreq1Ctr"},
        {"meas_time", "10000000"},
        {"divisor", 1},
        {"terminal", "PFI0"},
        {"custom_scale", {{"type", "none"}}},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_counter_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    EXPECT_EQ(chan->enabled, true);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod3");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateCIFreqChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["counter"], "cDAQ1Mod3/ctr1");
    EXPECT_EQ(call["args"]["minVal"], 100);
    EXPECT_EQ(call["args"]["maxVal"], 10000);
    EXPECT_EQ(call["args"]["units"], DAQmx_Val_Ticks);
    EXPECT_EQ(call["args"]["edge"], DAQmx_Val_Falling);
    EXPECT_EQ(call["args"]["measMethod"], DAQmx_Val_LowFreq1Ctr);
    EXPECT_EQ(call["args"]["measTime"], 0.01);
    EXPECT_EQ(call["args"]["divisor"], 1);
    EXPECT_EQ(!mock->calls_to("SetChanAttributeString").empty(), true);
}

TEST(ChannelsTest, ParseCIEdgeCountChanRising) {
    x::json::json j = {
        {"type", "ci_edge_count"},
        {"key", "channel_c"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"active_edge", "Rising"},
        {"count_direction", "CountUp"},
        {"initial_count", 0},
        {"terminal", ""},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_counter_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    EXPECT_EQ(chan->enabled, true);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod3");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateCICountEdgesChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["counter"], "cDAQ1Mod3/ctr0");
    EXPECT_EQ(call["args"]["edge"], DAQmx_Val_Rising);
    EXPECT_EQ(call["args"]["countDirection"], DAQmx_Val_CountUp);
    EXPECT_EQ(call["args"]["initialCount"], 0);
}

TEST(ChannelsTest, ParseCIEdgeCountChanFalling) {
    x::json::json j = {
        {"type", "ci_edge_count"},
        {"key", "channel_d"},
        {"port", 2},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"active_edge", "Falling"},
        {"count_direction", "CountDown"},
        {"initial_count", 100},
        {"terminal", "PFI11"},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_counter_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    EXPECT_EQ(chan->enabled, true);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod3");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateCICountEdgesChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["counter"], "cDAQ1Mod3/ctr2");
    EXPECT_EQ(call["args"]["edge"], DAQmx_Val_Falling);
    EXPECT_EQ(call["args"]["countDirection"], DAQmx_Val_CountDown);
    EXPECT_EQ(call["args"]["initialCount"], 100);
    EXPECT_EQ(!mock->calls_to("SetChanAttributeString").empty(), true);
}

TEST(ChannelsTest, ParseCIPeriodChanSeconds) {
    x::json::json j = {
        {"type", "ci_period"},
        {"key", "channel_e"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", 0.000001}, {"upper", 0.1}}},
        {"units", "Seconds"},
        {"starting_edge", "Rising"},
        {"meas_method", "DynamicAvg"},
        {"meas_time", 1000000},
        {"divisor", 4},
        {"terminal", ""},
        {"custom_scale", {{"type", "none"}}},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_counter_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    EXPECT_EQ(chan->enabled, true);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod3");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateCIPeriodChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["counter"], "cDAQ1Mod3/ctr0");
    EXPECT_EQ(call["args"]["edge"], DAQmx_Val_Rising);
    EXPECT_EQ(call["args"]["measMethod"], DAQmx_Val_DynAvg);
}

TEST(ChannelsTest, ParseCIPeriodChanTicks) {
    x::json::json j = {
        {"type", "ci_period"},
        {"key", "channel_f"},
        {"port", 1},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", 0.000001}, {"upper", 0.1}}},
        {"units", "Ticks"},
        {"starting_edge", "Falling"},
        {"meas_method", "LowFreq1Ctr"},
        {"meas_time", 1000000},
        {"divisor", 4},
        {"terminal", "PFI5"},
        {"custom_scale", {{"type", "none"}}},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_counter_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    EXPECT_EQ(chan->enabled, true);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod3");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateCIPeriodChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["counter"], "cDAQ1Mod3/ctr1");
    EXPECT_EQ(call["args"]["edge"], DAQmx_Val_Falling);
    EXPECT_EQ(call["args"]["measMethod"], DAQmx_Val_LowFreq1Ctr);
    EXPECT_EQ(!mock->calls_to("SetChanAttributeString").empty(), true);
}

TEST(ChannelsTest, ParseCIPulseWidthChanSeconds) {
    x::json::json j = {
        {"type", "ci_pulse_width"},
        {"key", "channel_g"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", 0.000001}, {"upper", 0.1}}},
        {"units", "Seconds"},
        {"starting_edge", "Rising"},
        {"terminal", ""},
        {"custom_scale", {{"type", "none"}}},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_counter_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    EXPECT_EQ(chan->enabled, true);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod3");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateCIPulseWidthChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["counter"], "cDAQ1Mod3/ctr0");
}

TEST(ChannelsTest, ParseCIPulseWidthChanTicks) {
    x::json::json j = {
        {"type", "ci_pulse_width"},
        {"key", "channel_h"},
        {"port", 1},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", 0.000001}, {"upper", 0.1}}},
        {"units", "Ticks"},
        {"starting_edge", "Falling"},
        {"terminal", "PFI9"},
        {"custom_scale", {{"type", "none"}}},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_counter_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    EXPECT_EQ(chan->enabled, true);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod3");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateCIPulseWidthChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["counter"], "cDAQ1Mod3/ctr1");
    EXPECT_EQ(!mock->calls_to("SetChanAttributeString").empty(), true);
}

TEST(ChannelsTest, ParseCISemiPeriodChanSeconds) {
    x::json::json j = {
        {"type", "ci_semi_period"},
        {"key", "channel_i"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", 0.000001}, {"upper", 0.1}}},
        {"units", "Seconds"},
        {"custom_scale", {{"type", "none"}}},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_counter_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    EXPECT_EQ(chan->enabled, true);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod3");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateCISemiPeriodChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["counter"], "cDAQ1Mod3/ctr0");
}

TEST(ChannelsTest, ParseCISemiPeriodChanTicks) {
    x::json::json j = {
        {"type", "ci_semi_period"},
        {"key", "channel_j"},
        {"port", 1},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", 0.000001}, {"upper", 0.1}}},
        {"units", "Ticks"},
        {"custom_scale", {{"type", "none"}}},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_counter_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    EXPECT_EQ(chan->enabled, true);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod3");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateCISemiPeriodChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["counter"], "cDAQ1Mod3/ctr1");
}

TEST(ChannelsTest, ParseCITwoEdgeSepChanSeconds) {
    x::json::json j = {
        {"type", "ci_two_edge_sep"},
        {"key", "channel_k"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", 0.000001}, {"upper", 1}}},
        {"units", "Seconds"},
        {"first_edge", "Rising"},
        {"second_edge", "Falling"},
        {"custom_scale", {{"type", "none"}}},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_counter_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    EXPECT_EQ(chan->enabled, true);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod3");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateCITwoEdgeSepChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["counter"], "cDAQ1Mod3/ctr0");
    EXPECT_EQ(call["args"]["firstEdge"], DAQmx_Val_Rising);
    EXPECT_EQ(call["args"]["secondEdge"], DAQmx_Val_Falling);
}

TEST(ChannelsTest, ParseCITwoEdgeSepChanTicks) {
    x::json::json j = {
        {"type", "ci_two_edge_sep"},
        {"key", "channel_l"},
        {"port", 1},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", 0.000001}, {"upper", 1}}},
        {"units", "Ticks"},
        {"first_edge", "Falling"},
        {"second_edge", "Rising"},
        {"custom_scale", {{"type", "none"}}},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_counter_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    EXPECT_EQ(chan->enabled, true);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod3");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateCITwoEdgeSepChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["counter"], "cDAQ1Mod3/ctr1");
    EXPECT_EQ(call["args"]["firstEdge"], DAQmx_Val_Falling);
    EXPECT_EQ(call["args"]["secondEdge"], DAQmx_Val_Rising);
}

TEST(ChannelsTest, ParseCILinearVelocityChanMetersPerSecond) {
    x::json::json j = {
        {"type", "ci_velocity_linear"},
        {"key", "channel_w"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", 0}, {"upper", 10}}},
        {"units", "m/s"},
        {"decoding_type", "X4"},
        {"dist_per_pulse", 0.001},
        {"terminal_a", "PFI0"},
        {"terminal_b", "PFI1"},
        {"custom_scale", {{"type", "none"}}},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_counter_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    EXPECT_EQ(chan->enabled, true);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod3");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateCILinVelocityChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["counter"], "cDAQ1Mod3/ctr0");
    EXPECT_EQ(call["args"]["minVal"], 0);
    EXPECT_EQ(call["args"]["maxVal"], 10);
    EXPECT_EQ(call["args"]["units"], DAQmx_Val_MetersPerSecond);
    EXPECT_EQ(call["args"]["decodingType"], DAQmx_Val_X4);
    EXPECT_EQ(call["args"]["distPerPulse"], 0.001);
    EXPECT_EQ(!mock->calls_to("SetChanAttributeString").empty(), true);
}

TEST(ChannelsTest, ParseCILinearVelocityChanInchesPerSecond) {
    x::json::json j = {
        {"type", "ci_velocity_linear"},
        {"key", "channel_x"},
        {"port", 1},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", 0}, {"upper", 100}}},
        {"units", "in/s"},
        {"decoding_type", "X2"},
        {"dist_per_pulse", 0.01},
        {"terminal_a", ""},
        {"terminal_b", ""},
        {"custom_scale", {{"type", "none"}}},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_counter_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    EXPECT_EQ(chan->enabled, true);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod3");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateCILinVelocityChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["counter"], "cDAQ1Mod3/ctr1");
    EXPECT_EQ(call["args"]["minVal"], 0);
    EXPECT_EQ(call["args"]["maxVal"], 100);
    EXPECT_EQ(call["args"]["units"], DAQmx_Val_InchesPerSecond);
    EXPECT_EQ(call["args"]["decodingType"], DAQmx_Val_X2);
    EXPECT_EQ(call["args"]["distPerPulse"], 0.01);
}

TEST(ChannelsTest, ParseCIAngularVelocityChanRPM) {
    x::json::json j = {
        {"type", "ci_velocity_angular"},
        {"key", "channel_y"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", 0}, {"upper", 1000}}},
        {"units", "RPM"},
        {"decoding_type", "X4"},
        {"pulses_per_rev", 24},
        {"terminal_a", "PFI2"},
        {"terminal_b", "PFI3"},
        {"custom_scale", {{"type", "none"}}},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_counter_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    EXPECT_EQ(chan->enabled, true);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod3");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateCIAngVelocityChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["counter"], "cDAQ1Mod3/ctr0");
    EXPECT_EQ(call["args"]["minVal"], 0);
    EXPECT_EQ(call["args"]["maxVal"], 1000);
    EXPECT_EQ(call["args"]["units"], DAQmx_Val_RPM);
    EXPECT_EQ(call["args"]["decodingType"], DAQmx_Val_X4);
    EXPECT_EQ(call["args"]["pulsesPerRev"], 24);
    EXPECT_EQ(!mock->calls_to("SetChanAttributeString").empty(), true);
}

TEST(ChannelsTest, ParseCIAngularVelocityChanRadiansPerSecond) {
    x::json::json j = {
        {"type", "ci_velocity_angular"},
        {"key", "channel_z"},
        {"port", 2},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", 0}, {"upper", 100}}},
        {"units", "Radians/s"},
        {"decoding_type", "X1"},
        {"pulses_per_rev", 100},
        {"terminal_a", ""},
        {"terminal_b", ""},
        {"custom_scale", {{"type", "none"}}},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_counter_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    EXPECT_EQ(chan->enabled, true);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod3");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateCIAngVelocityChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["counter"], "cDAQ1Mod3/ctr2");
    EXPECT_EQ(call["args"]["minVal"], 0);
    EXPECT_EQ(call["args"]["maxVal"], 100);
    EXPECT_EQ(call["args"]["units"], DAQmx_Val_RadiansPerSecond);
    EXPECT_EQ(call["args"]["decodingType"], DAQmx_Val_X1);
    EXPECT_EQ(call["args"]["pulsesPerRev"], 100);
}

TEST(ChannelsTest, ParseCILinearPositionChanMeters) {
    x::json::json j = {
        {"type", "ci_position_linear"},
        {"key", "channel_a"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", -10}, {"upper", 10}}},
        {"units", "Meters"},
        {"decoding_type", "X4"},
        {"dist_per_pulse", 0.001},
        {"initial_pos", 0.0},
        {"z_index_enabled", true},
        {"z_index_val", 0.0},
        {"z_index_phase", "AHighBHigh"},
        {"terminal_a", "PFI0"},
        {"terminal_b", "PFI1"},
        {"terminal_z", "PFI2"},
        {"custom_scale", {{"type", "none"}}},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_counter_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    EXPECT_EQ(chan->enabled, true);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod3");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateCILinEncoderChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["counter"], "cDAQ1Mod3/ctr0");
    EXPECT_EQ(call["args"]["units"], DAQmx_Val_Meters);
    EXPECT_EQ(call["args"]["decodingType"], DAQmx_Val_X4);
    EXPECT_EQ(call["args"]["distPerPulse"], 0.001);
    EXPECT_EQ(call["args"]["initialPos"], 0.0);
    EXPECT_EQ(call["args"]["zidxEnable"], 1);
    EXPECT_EQ(call["args"]["zidxVal"], 0.0);
    EXPECT_EQ(call["args"]["zidxPhase"], DAQmx_Val_AHighBHigh);
    EXPECT_EQ(!mock->calls_to("SetChanAttributeString").empty(), true);
}

TEST(ChannelsTest, ParseCILinearPositionChanInches) {
    x::json::json j = {
        {"type", "ci_position_linear"},
        {"key", "channel_b"},
        {"port", 1},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", -100}, {"upper", 100}}},
        {"units", "Inches"},
        {"decoding_type", "X2"},
        {"dist_per_pulse", 0.01},
        {"initial_pos", 5.0},
        {"z_index_enabled", false},
        {"z_index_val", 0.0},
        {"z_index_phase", "AHighBLow"},
        {"terminal_a", ""},
        {"terminal_b", ""},
        {"terminal_z", ""},
        {"custom_scale", {{"type", "none"}}},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_counter_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    EXPECT_EQ(chan->enabled, true);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod3");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateCILinEncoderChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["counter"], "cDAQ1Mod3/ctr1");
    EXPECT_EQ(call["args"]["units"], DAQmx_Val_Inches);
    EXPECT_EQ(call["args"]["decodingType"], DAQmx_Val_X2);
    EXPECT_EQ(call["args"]["distPerPulse"], 0.01);
    EXPECT_EQ(call["args"]["initialPos"], 5.0);
    EXPECT_EQ(call["args"]["zidxEnable"], 0);
    EXPECT_EQ(call["args"]["zidxVal"], 0.0);
    EXPECT_EQ(call["args"]["zidxPhase"], DAQmx_Val_AHighBLow);
}

TEST(ChannelsTest, ParseCIAngularPositionChanDegrees) {
    x::json::json j = {
        {"type", "ci_position_angular"},
        {"key", "channel_c"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", -180}, {"upper", 180}}},
        {"units", "Degrees"},
        {"decoding_type", "X4"},
        {"pulses_per_rev", 24},
        {"initial_angle", 0.0},
        {"z_index_enabled", true},
        {"z_index_val", 0.0},
        {"z_index_phase", "AHighBHigh"},
        {"terminal_a", "PFI10"},
        {"terminal_b", "PFI12"},
        {"terminal_z", "PFI11"},
        {"custom_scale", {{"type", "none"}}},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_counter_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    EXPECT_EQ(chan->enabled, true);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod3");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateCIAngEncoderChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["counter"], "cDAQ1Mod3/ctr0");
    EXPECT_EQ(call["args"]["units"], DAQmx_Val_Degrees);
    EXPECT_EQ(call["args"]["decodingType"], DAQmx_Val_X4);
    EXPECT_EQ(call["args"]["pulsesPerRev"], 24);
    EXPECT_EQ(call["args"]["initialAngle"], 0.0);
    EXPECT_EQ(call["args"]["zidxEnable"], 1);
    EXPECT_EQ(call["args"]["zidxVal"], 0.0);
    EXPECT_EQ(call["args"]["zidxPhase"], DAQmx_Val_AHighBHigh);
    EXPECT_EQ(!mock->calls_to("SetChanAttributeString").empty(), true);
}

TEST(ChannelsTest, ParseCIAngularPositionChanRadians) {
    x::json::json j = {
        {"type", "ci_position_angular"},
        {"key", "channel_d"},
        {"port", 2},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", -3.14}, {"upper", 3.14}}},
        {"units", "Radians"},
        {"decoding_type", "X1"},
        {"pulses_per_rev", 100},
        {"initial_angle", 1.57},
        {"z_index_enabled", false},
        {"z_index_val", 0.0},
        {"z_index_phase", "ALowBLow"},
        {"terminal_a", ""},
        {"terminal_b", ""},
        {"terminal_z", ""},
        {"custom_scale", {{"type", "none"}}},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_counter_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    EXPECT_EQ(chan->enabled, true);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod3");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateCIAngEncoderChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["counter"], "cDAQ1Mod3/ctr2");
    EXPECT_EQ(call["args"]["units"], DAQmx_Val_Radians);
    EXPECT_EQ(call["args"]["decodingType"], DAQmx_Val_X1);
    EXPECT_EQ(call["args"]["pulsesPerRev"], 100);
    EXPECT_EQ(call["args"]["initialAngle"], 1.57);
    EXPECT_EQ(call["args"]["zidxEnable"], 0);
    EXPECT_EQ(call["args"]["zidxVal"], 0.0);
    EXPECT_EQ(call["args"]["zidxPhase"], DAQmx_Val_ALowBLow);
}

TEST(ChannelsTest, ParseCIDutyCycleChanRising) {
    x::json::json j = {
        {"type", "ci_duty_cycle"},
        {"key", "channel_a"},
        {"port", 0},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", 2}, {"upper", 10000}}},
        {"active_edge", "Rising"},
        {"terminal", "PFI0"},
        {"custom_scale", {{"type", "none"}}},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_counter_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    EXPECT_EQ(chan->enabled, true);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod3");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateCIDutyCycleChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["counter"], "cDAQ1Mod3/ctr0");
    EXPECT_EQ(call["args"]["edge"], DAQmx_Val_Rising);
    EXPECT_EQ(!mock->calls_to("SetChanAttributeString").empty(), true);
}

TEST(ChannelsTest, ParseCIDutyCycleChanFalling) {
    x::json::json j = {
        {"type", "ci_duty_cycle"},
        {"key", "channel_b"},
        {"port", 1},
        {"disabled", false},
        {"name", ""},
        {"channel", 0},
        {"range", {{"lower", 10}, {"upper", 5000}}},
        {"active_edge", "Falling"},
        {"terminal", ""},
        {"custom_scale", {{"type", "none"}}},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    x::json::Parser p(j);
    const auto chan = channel::parse_input(p, "ni_counter_read");
    ASSERT_NIL(p.error());
    ASSERT_NE(chan, nullptr);
    EXPECT_EQ(chan->enabled, true);
    chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod3");
    std::shared_ptr<daqmx::MockAPI> mock;
    const auto dmx = mock_dmx(mock);
    ASSERT_NIL(chan->apply(dmx, nullptr));
    const auto calls = mock->calls_to("CreateCIDutyCycleChan");
    ASSERT_EQ(calls.size(), 1);
    const auto &call = calls[0];
    EXPECT_EQ(call["args"]["counter"], "cDAQ1Mod3/ctr1");
    EXPECT_EQ(call["args"]["edge"], DAQmx_Val_Falling);
}

/// @brief a channel type and the DAQmx function that creates it.
struct RangeCase {
    std::string type;
    std::string fn;
};

class ChannelRangeTest : public ::testing::TestWithParam<RangeCase> {};

/// @brief it should pass the ends of the channel range to DAQmx as its min and max.
TEST_P(ChannelRangeTest, PassesRangeToDAQmx) {
    const auto &[type, fn] = GetParam();
    const bool output = type.starts_with("ao_");
    x::json::json j = {
        {"type", type},
        {"key", "channel_a"},
        {"port", 0},
        {"range", {{"lower", -2}, {"upper", 3}}},
        {"custom_scale", {{"type", "none"}}},
        {"device", "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90"}
    };
    if (output) {
        j["command"] = 1;
        j["state"] = 2;
    }
    x::json::Parser p(j);
    const auto check = [&](const auto &chan) {
        ASSERT_NIL(p.error());
        ASSERT_NE(chan, nullptr);
        chan->bind_remote_info(synnax::channel::Channel(), "cDAQ1Mod2");
        std::shared_ptr<daqmx::MockAPI> mock;
        const auto dmx = mock_dmx(mock);
        ASSERT_NIL(chan->apply(dmx, nullptr));
        const auto calls = mock->calls_to(fn);
        ASSERT_EQ(calls.size(), 1);
        EXPECT_EQ(calls[0]["args"]["minVal"], -2);
        EXPECT_EQ(calls[0]["args"]["maxVal"], 3);
    };
    if (output)
        check(parse_output(p, "ni_analog_write"));
    else
        check(parse_input(p, "ni_analog_read"));
}

INSTANTIATE_TEST_SUITE_P(
    Types,
    ChannelRangeTest,
    ::testing::Values(
        RangeCase{"ai_accel_4_wire_dc_voltage", "CreateAIAccel4WireDCVoltageChan"},
        RangeCase{"ai_charge", "CreateAIChargeChan"},
        RangeCase{"ai_current_rms", "CreateAICurrentRMSChan"},
        RangeCase{"ai_force_bridge_polynomial", "CreateAIForceBridgePolynomialChan"},
        RangeCase{"ai_freq_voltage", "CreateAIFreqVoltageChan"},
        RangeCase{
            "ai_pressure_bridge_polynomial",
            "CreateAIPressureBridgePolynomialChan"
        },
        RangeCase{"ai_resistance", "CreateAIResistanceChan"},
        RangeCase{"ai_thermistor_iex", "CreateAIThrmstrChanIex"},
        RangeCase{"ai_thermistor_vex", "CreateAIThrmstrChanVex"},
        RangeCase{"ai_torque_bridge_polynomial", "CreateAITorqueBridgePolynomialChan"},
        RangeCase{"ai_voltage_rms", "CreateAIVoltageRMSChan"},
        RangeCase{"ai_voltage_with_excit", "CreateAIVoltageChanWithExcit"},
        RangeCase{"ao_current", "CreateAOCurrentChan"}
    ),
    [](const ::testing::TestParamInfo<RangeCase> &info) { return info.param.type; }
);
}
