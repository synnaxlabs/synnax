// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Code generated from api.h by generate_mock.py. Regenerate when api.h changes.

#pragma once

#include <string>
#include <vector>

#include "nlohmann/json.hpp"

#include "driver/ni/daqmx/api.h"

namespace driver::ni::daqmx {
/// @brief a mock NI-DAQmx API that records every call and its scalar/string arguments
/// as JSON for assertion in tests. All calls succeed. A test that needs filled buffers
/// derives from it and overrides those calls.
class MockAPI : public API {
public:
    /// @brief one entry per API call, in call order: {"fn": name, "args": {...}}.
    std::vector<nlohmann::json> calls;

    /// @brief returns the recorded calls to the given function, in order.
    [[nodiscard]] std::vector<nlohmann::json> calls_to(const std::string &fn) const {
        std::vector<nlohmann::json> out;
        for (const auto &c: calls)
            if (c["fn"] == fn) out.push_back(c);
        return out;
    }

    int32 CfgSampClkTiming(
        TaskHandle task,
        const char source[],
        float64 rate,
        int32 activeEdge,
        int32 sampleMode,
        uInt64 sampsPerChan
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (source != nullptr) args["source"] = std::string(source);
        args["rate"] = rate;
        args["activeEdge"] = activeEdge;
        args["sampleMode"] = sampleMode;
        args["sampsPerChan"] = sampsPerChan;
        this->calls.push_back({{"fn", "CfgSampClkTiming"}, {"args", args}});
        return 0;
    }

    int32 ClearTask(TaskHandle task) override {
        nlohmann::json args = nlohmann::json::object();

        this->calls.push_back({{"fn", "ClearTask"}, {"args", args}});
        return 0;
    }

    int32 CreateAIAccel4WireDCVoltageChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        int32 terminalConfig,
        float64 minVal,
        float64 maxVal,
        int32 units,
        float64 sensitivity,
        int32 sensitivityUnits,
        int32 voltageExcitSource,
        float64 voltageExcitVal,
        bool32 useExcitForScaling,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["terminalConfig"] = terminalConfig;
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["units"] = units;
        args["sensitivity"] = sensitivity;
        args["sensitivityUnits"] = sensitivityUnits;
        args["voltageExcitSource"] = voltageExcitSource;
        args["voltageExcitVal"] = voltageExcitVal;
        args["useExcitForScaling"] = useExcitForScaling;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back(
            {{"fn", "CreateAIAccel4WireDCVoltageChan"}, {"args", args}}
        );
        return 0;
    }

    int32 CreateAIAccelChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        int32 terminalConfig,
        float64 minVal,
        float64 maxVal,
        int32 units,
        float64 sensitivity,
        int32 sensitivityUnits,
        int32 currentExcitSource,
        float64 currentExcitVal,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["terminalConfig"] = terminalConfig;
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["units"] = units;
        args["sensitivity"] = sensitivity;
        args["sensitivityUnits"] = sensitivityUnits;
        args["currentExcitSource"] = currentExcitSource;
        args["currentExcitVal"] = currentExcitVal;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateAIAccelChan"}, {"args", args}});
        return 0;
    }

    int32 CreateAIAccelChargeChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        int32 terminalConfig,
        float64 minVal,
        float64 maxVal,
        int32 units,
        float64 sensitivity,
        int32 sensitivityUnits,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["terminalConfig"] = terminalConfig;
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["units"] = units;
        args["sensitivity"] = sensitivity;
        args["sensitivityUnits"] = sensitivityUnits;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateAIAccelChargeChan"}, {"args", args}});
        return 0;
    }

    int32 CreateAIBridgeChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        float64 minVal,
        float64 maxVal,
        int32 units,
        int32 bridgeConfig,
        int32 voltageExcitSource,
        float64 voltageExcitVal,
        float64 nominalBridgeResistance,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["units"] = units;
        args["bridgeConfig"] = bridgeConfig;
        args["voltageExcitSource"] = voltageExcitSource;
        args["voltageExcitVal"] = voltageExcitVal;
        args["nominalBridgeResistance"] = nominalBridgeResistance;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateAIBridgeChan"}, {"args", args}});
        return 0;
    }

    int32 CreateAIChargeChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        int32 terminalConfig,
        float64 minVal,
        float64 maxVal,
        int32 units,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["terminalConfig"] = terminalConfig;
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["units"] = units;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateAIChargeChan"}, {"args", args}});
        return 0;
    }

    int32 CreateAICurrentChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        int32 terminalConfig,
        float64 minVal,
        float64 maxVal,
        int32 units,
        int32 shuntResistorLoc,
        float64 extShuntResistorVal,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["terminalConfig"] = terminalConfig;
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["units"] = units;
        args["shuntResistorLoc"] = shuntResistorLoc;
        args["extShuntResistorVal"] = extShuntResistorVal;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateAICurrentChan"}, {"args", args}});
        return 0;
    }

    int32 CreateAICurrentRMSChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        int32 terminalConfig,
        float64 minVal,
        float64 maxVal,
        int32 units,
        int32 shuntResistorLoc,
        float64 extShuntResistorVal,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["terminalConfig"] = terminalConfig;
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["units"] = units;
        args["shuntResistorLoc"] = shuntResistorLoc;
        args["extShuntResistorVal"] = extShuntResistorVal;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateAICurrentRMSChan"}, {"args", args}});
        return 0;
    }

    int32 CreateAIForceIEPEChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        int32 terminalConfig,
        float64 minVal,
        float64 maxVal,
        int32 units,
        float64 sensitivity,
        int32 sensitivityUnits,
        int32 currentExcitSource,
        float64 currentExcitVal,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["terminalConfig"] = terminalConfig;
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["units"] = units;
        args["sensitivity"] = sensitivity;
        args["sensitivityUnits"] = sensitivityUnits;
        args["currentExcitSource"] = currentExcitSource;
        args["currentExcitVal"] = currentExcitVal;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateAIForceIEPEChan"}, {"args", args}});
        return 0;
    }

    int32 CreateAIFreqVoltageChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        float64 minVal,
        float64 maxVal,
        int32 units,
        float64 thresholdLevel,
        float64 hysteresis,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["units"] = units;
        args["thresholdLevel"] = thresholdLevel;
        args["hysteresis"] = hysteresis;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateAIFreqVoltageChan"}, {"args", args}});
        return 0;
    }

    int32 CreateAIMicrophoneChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        int32 terminalConfig,
        int32 units,
        float64 micSensitivity,
        float64 maxSndPressLevel,
        int32 currentExcitSource,
        float64 currentExcitVal,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["terminalConfig"] = terminalConfig;
        args["units"] = units;
        args["micSensitivity"] = micSensitivity;
        args["maxSndPressLevel"] = maxSndPressLevel;
        args["currentExcitSource"] = currentExcitSource;
        args["currentExcitVal"] = currentExcitVal;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateAIMicrophoneChan"}, {"args", args}});
        return 0;
    }

    int32 CreateAIRTDChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        float64 minVal,
        float64 maxVal,
        int32 units,
        int32 rtdType,
        int32 resistanceConfig,
        int32 currentExcitSource,
        float64 currentExcitVal,
        float64 r0
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["units"] = units;
        args["rtdType"] = rtdType;
        args["resistanceConfig"] = resistanceConfig;
        args["currentExcitSource"] = currentExcitSource;
        args["currentExcitVal"] = currentExcitVal;
        args["r0"] = r0;
        this->calls.push_back({{"fn", "CreateAIRTDChan"}, {"args", args}});
        return 0;
    }

    int32 CreateAIResistanceChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        float64 minVal,
        float64 maxVal,
        int32 units,
        int32 resistanceConfig,
        int32 currentExcitSource,
        float64 currentExcitVal,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["units"] = units;
        args["resistanceConfig"] = resistanceConfig;
        args["currentExcitSource"] = currentExcitSource;
        args["currentExcitVal"] = currentExcitVal;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateAIResistanceChan"}, {"args", args}});
        return 0;
    }

    int32 CreateAIStrainGageChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        float64 minVal,
        float64 maxVal,
        int32 units,
        int32 strainConfig,
        int32 voltageExcitSource,
        float64 voltageExcitVal,
        float64 gageFactor,
        float64 initialBridgeVoltage,
        float64 nominalGageResistance,
        float64 poissonRatio,
        float64 leadWireResistance,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["units"] = units;
        args["strainConfig"] = strainConfig;
        args["voltageExcitSource"] = voltageExcitSource;
        args["voltageExcitVal"] = voltageExcitVal;
        args["gageFactor"] = gageFactor;
        args["initialBridgeVoltage"] = initialBridgeVoltage;
        args["nominalGageResistance"] = nominalGageResistance;
        args["poissonRatio"] = poissonRatio;
        args["leadWireResistance"] = leadWireResistance;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateAIStrainGageChan"}, {"args", args}});
        return 0;
    }

    int32 CreateAITempBuiltInSensorChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        int32 units
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["units"] = units;
        this->calls.push_back(
            {{"fn", "CreateAITempBuiltInSensorChan"}, {"args", args}}
        );
        return 0;
    }

    int32 CreateAIThrmcplChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        float64 minVal,
        float64 maxVal,
        int32 units,
        int32 thermocoupleType,
        int32 cjcSource,
        float64 cjcVal,
        const char cjcChannel[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["units"] = units;
        args["thermocoupleType"] = thermocoupleType;
        args["cjcSource"] = cjcSource;
        args["cjcVal"] = cjcVal;
        if (cjcChannel != nullptr) args["cjcChannel"] = std::string(cjcChannel);
        this->calls.push_back({{"fn", "CreateAIThrmcplChan"}, {"args", args}});
        return 0;
    }

    int32 CreateAIThrmstrChanIex(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        float64 minVal,
        float64 maxVal,
        int32 units,
        int32 resistanceConfig,
        int32 currentExcitSource,
        float64 currentExcitVal,
        float64 a,
        float64 b,
        float64 c
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["units"] = units;
        args["resistanceConfig"] = resistanceConfig;
        args["currentExcitSource"] = currentExcitSource;
        args["currentExcitVal"] = currentExcitVal;
        args["a"] = a;
        args["b"] = b;
        args["c"] = c;
        this->calls.push_back({{"fn", "CreateAIThrmstrChanIex"}, {"args", args}});
        return 0;
    }

    int32 CreateAIThrmstrChanVex(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        float64 minVal,
        float64 maxVal,
        int32 units,
        int32 resistanceConfig,
        int32 voltageExcitSource,
        float64 voltageExcitVal,
        float64 a,
        float64 b,
        float64 c,
        float64 r1
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["units"] = units;
        args["resistanceConfig"] = resistanceConfig;
        args["voltageExcitSource"] = voltageExcitSource;
        args["voltageExcitVal"] = voltageExcitVal;
        args["a"] = a;
        args["b"] = b;
        args["c"] = c;
        args["r1"] = r1;
        this->calls.push_back({{"fn", "CreateAIThrmstrChanVex"}, {"args", args}});
        return 0;
    }

    int32 CreateAIVelocityIEPEChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        int32 terminalConfig,
        float64 minVal,
        float64 maxVal,
        int32 units,
        float64 sensitivity,
        int32 sensitivityUnits,
        int32 currentExcitSource,
        float64 currentExcitVal,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["terminalConfig"] = terminalConfig;
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["units"] = units;
        args["sensitivity"] = sensitivity;
        args["sensitivityUnits"] = sensitivityUnits;
        args["currentExcitSource"] = currentExcitSource;
        args["currentExcitVal"] = currentExcitVal;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateAIVelocityIEPEChan"}, {"args", args}});
        return 0;
    }

    int32 CreateAIVoltageChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        int32 terminalConfig,
        float64 minVal,
        float64 maxVal,
        int32 units,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["terminalConfig"] = terminalConfig;
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["units"] = units;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateAIVoltageChan"}, {"args", args}});
        return 0;
    }

    int32 CreateAIVoltageChanWithExcit(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        int32 terminalConfig,
        float64 minVal,
        float64 maxVal,
        int32 units,
        int32 bridgeConfig,
        int32 voltageExcitSource,
        float64 voltageExcitVal,
        bool32 useExcitForScaling,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["terminalConfig"] = terminalConfig;
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["units"] = units;
        args["bridgeConfig"] = bridgeConfig;
        args["voltageExcitSource"] = voltageExcitSource;
        args["voltageExcitVal"] = voltageExcitVal;
        args["useExcitForScaling"] = useExcitForScaling;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateAIVoltageChanWithExcit"}, {"args", args}});
        return 0;
    }

    int32 CreateAIVoltageRMSChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        int32 terminalConfig,
        float64 minVal,
        float64 maxVal,
        int32 units,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["terminalConfig"] = terminalConfig;
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["units"] = units;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateAIVoltageRMSChan"}, {"args", args}});
        return 0;
    }

    int32 CreateAOCurrentChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        float64 minVal,
        float64 maxVal,
        int32 units,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["units"] = units;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateAOCurrentChan"}, {"args", args}});
        return 0;
    }

    int32 CreateAOFuncGenChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        int32 type,
        float64 freq,
        float64 amplitude,
        float64 offset
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["type"] = type;
        args["freq"] = freq;
        args["amplitude"] = amplitude;
        args["offset"] = offset;
        this->calls.push_back({{"fn", "CreateAOFuncGenChan"}, {"args", args}});
        return 0;
    }

    int32 CreateAOVoltageChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        float64 minVal,
        float64 maxVal,
        int32 units,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["units"] = units;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateAOVoltageChan"}, {"args", args}});
        return 0;
    }

    int32 CreateCIAngEncoderChan(
        TaskHandle task,
        const char counter[],
        const char nameToAssignToChannel[],
        int32 decodingType,
        bool32 zidxEnable,
        float64 zidxVal,
        int32 zidxPhase,
        int32 units,
        uInt32 pulsesPerRev,
        float64 initialAngle,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (counter != nullptr) args["counter"] = std::string(counter);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["decodingType"] = decodingType;
        args["zidxEnable"] = zidxEnable;
        args["zidxVal"] = zidxVal;
        args["zidxPhase"] = zidxPhase;
        args["units"] = units;
        args["pulsesPerRev"] = pulsesPerRev;
        args["initialAngle"] = initialAngle;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateCIAngEncoderChan"}, {"args", args}});
        return 0;
    }

    int32 CreateCIAngVelocityChan(
        TaskHandle task,
        const char counter[],
        const char nameToAssignToChannel[],
        float64 minVal,
        float64 maxVal,
        int32 decodingType,
        int32 units,
        uInt32 pulsesPerRev,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (counter != nullptr) args["counter"] = std::string(counter);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["decodingType"] = decodingType;
        args["units"] = units;
        args["pulsesPerRev"] = pulsesPerRev;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateCIAngVelocityChan"}, {"args", args}});
        return 0;
    }

    int32 CreateCICountEdgesChan(
        TaskHandle task,
        const char counter[],
        const char nameToAssignToChannel[],
        int32 edge,
        uInt32 initialCount,
        int32 countDirection
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (counter != nullptr) args["counter"] = std::string(counter);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["edge"] = edge;
        args["initialCount"] = initialCount;
        args["countDirection"] = countDirection;
        this->calls.push_back({{"fn", "CreateCICountEdgesChan"}, {"args", args}});
        return 0;
    }

    int32 CreateCIDutyCycleChan(
        TaskHandle task,
        const char counter[],
        const char nameToAssignToChannel[],
        float64 minFreq,
        float64 maxFreq,
        int32 edge,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (counter != nullptr) args["counter"] = std::string(counter);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["minFreq"] = minFreq;
        args["maxFreq"] = maxFreq;
        args["edge"] = edge;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateCIDutyCycleChan"}, {"args", args}});
        return 0;
    }

    int32 CreateCIFreqChan(
        TaskHandle task,
        const char counter[],
        const char nameToAssignToChannel[],
        float64 minVal,
        float64 maxVal,
        int32 units,
        int32 edge,
        int32 measMethod,
        float64 measTime,
        uInt32 divisor,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (counter != nullptr) args["counter"] = std::string(counter);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["units"] = units;
        args["edge"] = edge;
        args["measMethod"] = measMethod;
        args["measTime"] = measTime;
        args["divisor"] = divisor;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateCIFreqChan"}, {"args", args}});
        return 0;
    }

    int32 CreateCILinEncoderChan(
        TaskHandle task,
        const char counter[],
        const char nameToAssignToChannel[],
        int32 decodingType,
        bool32 zidxEnable,
        float64 zidxVal,
        int32 zidxPhase,
        int32 units,
        float64 distPerPulse,
        float64 initialPos,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (counter != nullptr) args["counter"] = std::string(counter);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["decodingType"] = decodingType;
        args["zidxEnable"] = zidxEnable;
        args["zidxVal"] = zidxVal;
        args["zidxPhase"] = zidxPhase;
        args["units"] = units;
        args["distPerPulse"] = distPerPulse;
        args["initialPos"] = initialPos;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateCILinEncoderChan"}, {"args", args}});
        return 0;
    }

    int32 CreateCILinVelocityChan(
        TaskHandle task,
        const char counter[],
        const char nameToAssignToChannel[],
        float64 minVal,
        float64 maxVal,
        int32 decodingType,
        int32 units,
        float64 distPerPulse,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (counter != nullptr) args["counter"] = std::string(counter);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["decodingType"] = decodingType;
        args["units"] = units;
        args["distPerPulse"] = distPerPulse;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateCILinVelocityChan"}, {"args", args}});
        return 0;
    }

    int32 CreateCIPeriodChan(
        TaskHandle task,
        const char counter[],
        const char nameToAssignToChannel[],
        float64 minVal,
        float64 maxVal,
        int32 units,
        int32 edge,
        int32 measMethod,
        float64 measTime,
        uInt32 divisor,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (counter != nullptr) args["counter"] = std::string(counter);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["units"] = units;
        args["edge"] = edge;
        args["measMethod"] = measMethod;
        args["measTime"] = measTime;
        args["divisor"] = divisor;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateCIPeriodChan"}, {"args", args}});
        return 0;
    }

    int32 CreateCIPulseWidthChan(
        TaskHandle task,
        const char counter[],
        const char nameToAssignToChannel[],
        float64 minVal,
        float64 maxVal,
        int32 units,
        int32 startingEdge,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (counter != nullptr) args["counter"] = std::string(counter);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["units"] = units;
        args["startingEdge"] = startingEdge;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateCIPulseWidthChan"}, {"args", args}});
        return 0;
    }

    int32 CreateCISemiPeriodChan(
        TaskHandle task,
        const char counter[],
        const char nameToAssignToChannel[],
        float64 minVal,
        float64 maxVal,
        int32 units,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (counter != nullptr) args["counter"] = std::string(counter);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["units"] = units;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateCISemiPeriodChan"}, {"args", args}});
        return 0;
    }

    int32 CreateCITwoEdgeSepChan(
        TaskHandle task,
        const char counter[],
        const char nameToAssignToChannel[],
        float64 minVal,
        float64 maxVal,
        int32 units,
        int32 firstEdge,
        int32 secondEdge,
        const char customScaleName[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (counter != nullptr) args["counter"] = std::string(counter);
        if (nameToAssignToChannel != nullptr)
            args["nameToAssignToChannel"] = std::string(nameToAssignToChannel);
        args["minVal"] = minVal;
        args["maxVal"] = maxVal;
        args["units"] = units;
        args["firstEdge"] = firstEdge;
        args["secondEdge"] = secondEdge;
        if (customScaleName != nullptr)
            args["customScaleName"] = std::string(customScaleName);
        this->calls.push_back({{"fn", "CreateCITwoEdgeSepChan"}, {"args", args}});
        return 0;
    }

    int32 CreateDIChan(
        TaskHandle task,
        const char lines[],
        const char nameToAssignToLines[],
        int32 lineGrouping
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (lines != nullptr) args["lines"] = std::string(lines);
        if (nameToAssignToLines != nullptr)
            args["nameToAssignToLines"] = std::string(nameToAssignToLines);
        args["lineGrouping"] = lineGrouping;
        this->calls.push_back({{"fn", "CreateDIChan"}, {"args", args}});
        return 0;
    }

    int32 CreateDOChan(
        TaskHandle task,
        const char lines[],
        const char nameToAssignToLines[],
        int32 lineGrouping
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (lines != nullptr) args["lines"] = std::string(lines);
        if (nameToAssignToLines != nullptr)
            args["nameToAssignToLines"] = std::string(nameToAssignToLines);
        args["lineGrouping"] = lineGrouping;
        this->calls.push_back({{"fn", "CreateDOChan"}, {"args", args}});
        return 0;
    }

    int32 CreateLinScale(
        const char name[],
        float64 slope,
        float64 yIntercept,
        int32 preScaledUnits,
        const char scaledUnits[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (name != nullptr) args["name"] = std::string(name);
        args["slope"] = slope;
        args["yIntercept"] = yIntercept;
        args["preScaledUnits"] = preScaledUnits;
        if (scaledUnits != nullptr) args["scaledUnits"] = std::string(scaledUnits);
        this->calls.push_back({{"fn", "CreateLinScale"}, {"args", args}});
        return 0;
    }

    int32 CreateMapScale(
        const char name[],
        float64 prescaledMin,
        float64 prescaledMax,
        float64 scaledMin,
        float64 scaledMax,
        int32 preScaledUnits,
        const char scaledUnits[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (name != nullptr) args["name"] = std::string(name);
        args["prescaledMin"] = prescaledMin;
        args["prescaledMax"] = prescaledMax;
        args["scaledMin"] = scaledMin;
        args["scaledMax"] = scaledMax;
        args["preScaledUnits"] = preScaledUnits;
        if (scaledUnits != nullptr) args["scaledUnits"] = std::string(scaledUnits);
        this->calls.push_back({{"fn", "CreateMapScale"}, {"args", args}});
        return 0;
    }

    int32 CreatePolynomialScale(
        const char name[],
        const float64 forwardCoeffs[],
        uInt32 numForwardCoeffsIn,
        const float64 reverseCoeffs[],
        uInt32 numReverseCoeffsIn,
        int32 preScaledUnits,
        const char scaledUnits[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (name != nullptr) args["name"] = std::string(name);
        if (forwardCoeffs != nullptr) args["forwardCoeffs"] = "<array>";
        args["numForwardCoeffsIn"] = numForwardCoeffsIn;
        if (reverseCoeffs != nullptr) args["reverseCoeffs"] = "<array>";
        args["numReverseCoeffsIn"] = numReverseCoeffsIn;
        args["preScaledUnits"] = preScaledUnits;
        if (scaledUnits != nullptr) args["scaledUnits"] = std::string(scaledUnits);
        this->calls.push_back({{"fn", "CreatePolynomialScale"}, {"args", args}});
        return 0;
    }

    int32 CreateTableScale(
        const char name[],
        const float64 prescaledVals[],
        uInt32 numPrescaledValsIn,
        const float64 scaledVals[],
        uInt32 numScaledValsIn,
        int32 preScaledUnits,
        const char scaledUnits[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (name != nullptr) args["name"] = std::string(name);
        if (prescaledVals != nullptr) args["prescaledVals"] = "<array>";
        args["numPrescaledValsIn"] = numPrescaledValsIn;
        if (scaledVals != nullptr) args["scaledVals"] = "<array>";
        args["numScaledValsIn"] = numScaledValsIn;
        args["preScaledUnits"] = preScaledUnits;
        if (scaledUnits != nullptr) args["scaledUnits"] = std::string(scaledUnits);
        this->calls.push_back({{"fn", "CreateTableScale"}, {"args", args}});
        return 0;
    }

    int32 CreateTask(const char sessionName[], TaskHandle *task) override {
        nlohmann::json args = nlohmann::json::object();
        if (sessionName != nullptr) args["sessionName"] = std::string(sessionName);
        this->calls.push_back({{"fn", "CreateTask"}, {"args", args}});
        return 0;
    }

    int32 GetChanAttributeInt32(
        TaskHandle task,
        const char channel[],
        int32 attribute,
        int32 *value
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (channel != nullptr) args["channel"] = std::string(channel);
        args["attribute"] = attribute;
        args["value"] = "<ptr>";
        this->calls.push_back({{"fn", "GetChanAttributeInt32"}, {"args", args}});
        return 0;
    }

    int32 GetDeviceAttributeDouble(
        const char deviceName[],
        int32 attribute,
        float64 *value
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (deviceName != nullptr) args["deviceName"] = std::string(deviceName);
        args["attribute"] = attribute;
        args["value"] = "<ptr>";
        this->calls.push_back({{"fn", "GetDeviceAttributeDouble"}, {"args", args}});
        return 0;
    }

    int32 GetDeviceAttributeDoubleArray(
        const char deviceName[],
        int32 attribute,
        float64 value[],
        uInt32 size
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (deviceName != nullptr) args["deviceName"] = std::string(deviceName);
        args["attribute"] = attribute;
        if (value != nullptr) args["value"] = "<array>";
        args["size"] = size;
        this->calls.push_back(
            {{"fn", "GetDeviceAttributeDoubleArray"}, {"args", args}}
        );
        return 0;
    }

    int32 GetDeviceAttributeInt32(
        const char deviceName[],
        int32 attribute,
        int32 *value
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (deviceName != nullptr) args["deviceName"] = std::string(deviceName);
        args["attribute"] = attribute;
        args["value"] = "<ptr>";
        this->calls.push_back({{"fn", "GetDeviceAttributeInt32"}, {"args", args}});
        return 0;
    }

    int32 GetDeviceAttributeString(
        const char deviceName[],
        int32 attribute,
        char value[],
        uInt32 size
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (deviceName != nullptr) args["deviceName"] = std::string(deviceName);
        args["attribute"] = attribute;
        if (value != nullptr) args["value"] = std::string(value);
        args["size"] = size;
        this->calls.push_back({{"fn", "GetDeviceAttributeString"}, {"args", args}});
        return 0;
    }

    int32 GetExtendedErrorInfo(char errorString[], uInt32 bufferSize) override {
        nlohmann::json args = nlohmann::json::object();
        if (errorString != nullptr) args["errorString"] = std::string(errorString);
        args["bufferSize"] = bufferSize;
        this->calls.push_back({{"fn", "GetExtendedErrorInfo"}, {"args", args}});
        return 0;
    }

    int32 GetPhysicalChanAttributeInt32(
        const char physicalChannel[],
        int32 attribute,
        int32 *value
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        args["attribute"] = attribute;
        args["value"] = "<ptr>";
        this->calls.push_back(
            {{"fn", "GetPhysicalChanAttributeInt32"}, {"args", args}}
        );
        return 0;
    }

    int32 GetPhysicalChanAttributeInt32Array(
        const char physicalChannel[],
        int32 attribute,
        int32 value[],
        uInt32 size
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        args["attribute"] = attribute;
        if (value != nullptr) args["value"] = "<array>";
        args["size"] = size;
        this->calls.push_back(
            {{"fn", "GetPhysicalChanAttributeInt32Array"}, {"args", args}}
        );
        return 0;
    }

    int32 GetPhysicalChanAttributeUInt32(
        const char physicalChannel[],
        int32 attribute,
        uInt32 *value
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (physicalChannel != nullptr)
            args["physicalChannel"] = std::string(physicalChannel);
        args["attribute"] = attribute;
        args["value"] = "<ptr>";
        this->calls.push_back(
            {{"fn", "GetPhysicalChanAttributeUInt32"}, {"args", args}}
        );
        return 0;
    }

    int32
    GetTaskAttributeUInt32(TaskHandle task, int32 attribute, uInt32 *value) override {
        nlohmann::json args = nlohmann::json::object();
        args["attribute"] = attribute;
        args["value"] = "<ptr>";
        this->calls.push_back({{"fn", "GetTaskAttributeUInt32"}, {"args", args}});
        return 0;
    }

    int32 GetTimingAttributeDouble(
        TaskHandle task,
        int32 attribute,
        float64 *value
    ) override {
        nlohmann::json args = nlohmann::json::object();
        args["attribute"] = attribute;
        args["value"] = "<ptr>";
        this->calls.push_back({{"fn", "GetTimingAttributeDouble"}, {"args", args}});
        return 0;
    }

    int32 ReadAnalogF64(
        TaskHandle task,
        int32 numSampsPerChan,
        float64 timeout,
        int32 fillMode,
        float64 readArray[],
        uInt32 arraySizeInSamps,
        int32 *sampsPerChanRead,
        bool32 *reserved
    ) override {
        nlohmann::json args = nlohmann::json::object();
        args["numSampsPerChan"] = numSampsPerChan;
        args["timeout"] = timeout;
        args["fillMode"] = fillMode;
        if (readArray != nullptr) args["readArray"] = "<array>";
        args["arraySizeInSamps"] = arraySizeInSamps;
        args["sampsPerChanRead"] = "<ptr>";
        args["reserved"] = "<ptr>";
        this->calls.push_back({{"fn", "ReadAnalogF64"}, {"args", args}});
        return 0;
    }

    int32 ReadCounterF64(
        TaskHandle task,
        int32 numSampsPerChan,
        float64 timeout,
        float64 readArray[],
        uInt32 arraySizeInSamps,
        int32 *sampsPerChanRead,
        bool32 *reserved
    ) override {
        nlohmann::json args = nlohmann::json::object();
        args["numSampsPerChan"] = numSampsPerChan;
        args["timeout"] = timeout;
        if (readArray != nullptr) args["readArray"] = "<array>";
        args["arraySizeInSamps"] = arraySizeInSamps;
        args["sampsPerChanRead"] = "<ptr>";
        args["reserved"] = "<ptr>";
        this->calls.push_back({{"fn", "ReadCounterF64"}, {"args", args}});
        return 0;
    }

    int32 ReadDigitalLines(
        TaskHandle task,
        int32 numSampsPerChan,
        float64 timeout,
        int32 fillMode,
        uInt8 readArray[],
        uInt32 arraySizeInBytes,
        int32 *sampsPerChanRead,
        int32 *numBytesPerSamp,
        bool32 *reserved
    ) override {
        nlohmann::json args = nlohmann::json::object();
        args["numSampsPerChan"] = numSampsPerChan;
        args["timeout"] = timeout;
        args["fillMode"] = fillMode;
        if (readArray != nullptr) args["readArray"] = "<array>";
        args["arraySizeInBytes"] = arraySizeInBytes;
        args["sampsPerChanRead"] = "<ptr>";
        args["numBytesPerSamp"] = "<ptr>";
        args["reserved"] = "<ptr>";
        this->calls.push_back({{"fn", "ReadDigitalLines"}, {"args", args}});
        return 0;
    }

    int32 SetChanAttributeString(
        TaskHandle task,
        const char channel[],
        int32 attribute,
        const char value[]
    ) override {
        nlohmann::json args = nlohmann::json::object();
        if (channel != nullptr) args["channel"] = std::string(channel);
        args["attribute"] = attribute;
        if (value != nullptr) args["value"] = std::string(value);
        this->calls.push_back({{"fn", "SetChanAttributeString"}, {"args", args}});
        return 0;
    }

    int32
    SetReadAttributeBool(TaskHandle task, int32 attribute, bool32 value) override {
        nlohmann::json args = nlohmann::json::object();
        args["attribute"] = attribute;
        args["value"] = value;
        this->calls.push_back({{"fn", "SetReadAttributeBool"}, {"args", args}});
        return 0;
    }

    int32 StartTask(TaskHandle task) override {
        nlohmann::json args = nlohmann::json::object();

        this->calls.push_back({{"fn", "StartTask"}, {"args", args}});
        return 0;
    }

    int32 StopTask(TaskHandle task) override {
        nlohmann::json args = nlohmann::json::object();

        this->calls.push_back({{"fn", "StopTask"}, {"args", args}});
        return 0;
    }

    int32 TaskControl(TaskHandle task, int32 action) override {
        nlohmann::json args = nlohmann::json::object();
        args["action"] = action;
        this->calls.push_back({{"fn", "TaskControl"}, {"args", args}});
        return 0;
    }

    int32
    WaitForNextSampleClock(TaskHandle task, float64 timeout, bool32 *isLate) override {
        nlohmann::json args = nlohmann::json::object();
        args["timeout"] = timeout;
        args["isLate"] = "<ptr>";
        this->calls.push_back({{"fn", "WaitForNextSampleClock"}, {"args", args}});
        return 0;
    }

    int32 WriteAnalogF64(
        TaskHandle task,
        int32 numSampsPerChan,
        bool32 autoStart,
        float64 timeout,
        int32 dataLayout,
        const float64 writeArray[],
        int32 *sampsPerChanWritten,
        bool32 *reserved
    ) override {
        nlohmann::json args = nlohmann::json::object();
        args["numSampsPerChan"] = numSampsPerChan;
        args["autoStart"] = autoStart;
        args["timeout"] = timeout;
        args["dataLayout"] = dataLayout;
        if (writeArray != nullptr) args["writeArray"] = "<array>";
        args["sampsPerChanWritten"] = "<ptr>";
        args["reserved"] = "<ptr>";
        this->calls.push_back({{"fn", "WriteAnalogF64"}, {"args", args}});
        return 0;
    }

    int32 WriteDigitalLines(
        TaskHandle task,
        int32 numSampsPerChan,
        bool32 autoStart,
        float64 timeout,
        int32 dataLayout,
        const uInt8 writeArray[],
        int32 *sampsPerChanWritten,
        bool32 *reserved
    ) override {
        nlohmann::json args = nlohmann::json::object();
        args["numSampsPerChan"] = numSampsPerChan;
        args["autoStart"] = autoStart;
        args["timeout"] = timeout;
        args["dataLayout"] = dataLayout;
        if (writeArray != nullptr) args["writeArray"] = "<array>";
        args["sampsPerChanWritten"] = "<ptr>";
        args["reserved"] = "<ptr>";
        this->calls.push_back({{"fn", "WriteDigitalLines"}, {"args", args}});
        return 0;
    }

    int32 SetReadOverWrite(TaskHandle taskHandle, int32 data) override {
        nlohmann::json args = nlohmann::json::object();
        args["data"] = data;
        this->calls.push_back({{"fn", "SetReadOverWrite"}, {"args", args}});
        return 0;
    }

    int32
    GetReadTotalSampPerChanAcquired(TaskHandle taskHandle, uInt64 *data) override {
        nlohmann::json args = nlohmann::json::object();
        args["data"] = "<ptr>";
        this->calls.push_back(
            {{"fn", "GetReadTotalSampPerChanAcquired"}, {"args", args}}
        );
        return 0;
    }
};
}
