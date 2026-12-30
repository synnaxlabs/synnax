// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// cspell:words libnidaqmx nicaiu

#include <memory>
#include <string>
#include <type_traits>
#include <utility>
#include <vector>

#include "absl/log/log.h"
#include "absl/strings/str_join.h"

#include "x/cpp/lib/lib.h"

#include "driver/errors/errors.h"
#include "driver/ni/daqmx/prod.h"

namespace driver::ni::daqmx {
#ifdef _WIN32
static const std::string LIB_NAME = "nicaiu.dll";
#else
static const std::string LIB_NAME = "libnidaqmx.so.1";
#endif

const auto LOAD_ERROR = errors::missing_lib(LIBRARY_INFO);

namespace {
/// @brief stands in for a function that the library lacks.
template<typename Function>
struct Missing;

template<typename... Args>
struct Missing<int32(__CFUNC *)(Args...)> {
    static int32 __CFUNC call(Args...) { return DAQmxErrorFunctionNotInLibrary; }
};

template<typename... Args>
struct Missing<int32(__CFUNC_C *)(Args..., ...)> {
    static int32 __CFUNC_C call(Args..., ...) { return DAQmxErrorFunctionNotInLibrary; }
};
}

std::pair<std::shared_ptr<API>, x::errors::Error> ProdAPI::load() {
    return load(LIB_NAME);
}

std::pair<std::shared_ptr<API>, x::errors::Error>
ProdAPI::load(const std::string &library) {
    auto lib = std::make_unique<x::lib::Shared>(library);
    if (!lib->load()) return {nullptr, LOAD_ERROR};
    FunctionPointers f{};
    std::string missing;
    const auto require = [&](auto &fn, const char *name) {
        if (!x::lib::resolve(*lib, fn, name) && missing.empty()) missing = name;
    };
    std::vector<std::string> lacking;
    const auto used = [&](auto &fn, const char *name) {
        if (x::lib::resolve(*lib, fn, name)) return;
        VLOG(1) << "[ni] the NI-DAQmx library has no function " << name;
        fn = Missing<std::remove_reference_t<decltype(fn)>>::call;
        // One function reads attributes of several types.
        if (lacking.empty() || lacking.back() != name) lacking.emplace_back(name);
    };
    // Every task calls these.
    require(f.CreateTask, "DAQmxCreateTask");
    require(f.ClearTask, "DAQmxClearTask");
    require(f.StartTask, "DAQmxStartTask");
    require(f.StopTask, "DAQmxStopTask");
    require(f.TaskControl, "DAQmxTaskControl");
    require(f.GetExtendedErrorInfo, "DAQmxGetExtendedErrorInfo");
    // Tasks of every channel type time, read, or write with these.
    require(f.CfgSampClkTiming, "DAQmxCfgSampClkTiming");
    require(f.GetTaskAttributeUInt32, "DAQmxGetTaskAttribute");
    require(f.GetTimingAttributeDouble, "DAQmxGetTimingAttribute");
    require(f.GetReadTotalSampPerChanAcquired, "DAQmxGetReadTotalSampPerChanAcquired");
    require(f.ReadAnalogF64, "DAQmxReadAnalogF64");
    require(f.ReadCounterF64, "DAQmxReadCounterF64");
    require(f.ReadDigitalLines, "DAQmxReadDigitalLines");
    require(f.SetReadAttributeBool, "DAQmxSetReadAttribute");
    require(f.SetReadOverWrite, "DAQmxSetReadOverWrite");
    require(f.WaitForNextSampleClock, "DAQmxWaitForNextSampleClock");
    require(f.WriteAnalogF64, "DAQmxWriteAnalogF64");
    require(f.WriteDigitalLines, "DAQmxWriteDigitalLines");
    // Only some channel types, scales, and hardware reads call these, so a library that
    // lacks one still loads.
    used(f.CreateAIAccel4WireDCVoltageChan, "DAQmxCreateAIAccel4WireDCVoltageChan");
    used(f.CreateAIAccelChan, "DAQmxCreateAIAccelChan");
    used(f.CreateAIAccelChargeChan, "DAQmxCreateAIAccelChargeChan");
    used(f.CreateAIBridgeChan, "DAQmxCreateAIBridgeChan");
    used(f.CreateAIChargeChan, "DAQmxCreateAIChargeChan");
    used(f.CreateAICurrentChan, "DAQmxCreateAICurrentChan");
    used(f.CreateAICurrentRMSChan, "DAQmxCreateAICurrentRMSChan");
    used(f.CreateAIForceIEPEChan, "DAQmxCreateAIForceIEPEChan");
    used(f.CreateAIFreqVoltageChan, "DAQmxCreateAIFreqVoltageChan");
    used(f.CreateAIMicrophoneChan, "DAQmxCreateAIMicrophoneChan");
    used(f.CreateAIRTDChan, "DAQmxCreateAIRTDChan");
    used(f.CreateAIResistanceChan, "DAQmxCreateAIResistanceChan");
    used(f.CreateAIStrainGageChan, "DAQmxCreateAIStrainGageChan");
    used(f.CreateAITempBuiltInSensorChan, "DAQmxCreateAITempBuiltInSensorChan");
    used(f.CreateAIThrmcplChan, "DAQmxCreateAIThrmcplChan");
    used(f.CreateAIThrmstrChanIex, "DAQmxCreateAIThrmstrChanIex");
    used(f.CreateAIThrmstrChanVex, "DAQmxCreateAIThrmstrChanVex");
    used(f.CreateAIVelocityIEPEChan, "DAQmxCreateAIVelocityIEPEChan");
    used(f.CreateAIVoltageChan, "DAQmxCreateAIVoltageChan");
    used(f.CreateAIVoltageChanWithExcit, "DAQmxCreateAIVoltageChanWithExcit");
    used(f.CreateAIVoltageRMSChan, "DAQmxCreateAIVoltageRMSChan");
    used(f.CreateAOCurrentChan, "DAQmxCreateAOCurrentChan");
    used(f.CreateAOFuncGenChan, "DAQmxCreateAOFuncGenChan");
    used(f.CreateAOVoltageChan, "DAQmxCreateAOVoltageChan");
    used(f.CreateCIAngEncoderChan, "DAQmxCreateCIAngEncoderChan");
    used(f.CreateCIAngVelocityChan, "DAQmxCreateCIAngVelocityChan");
    used(f.CreateCICountEdgesChan, "DAQmxCreateCICountEdgesChan");
    used(f.CreateCIDutyCycleChan, "DAQmxCreateCIDutyCycleChan");
    used(f.CreateCIFreqChan, "DAQmxCreateCIFreqChan");
    used(f.CreateCILinEncoderChan, "DAQmxCreateCILinEncoderChan");
    used(f.CreateCILinVelocityChan, "DAQmxCreateCILinVelocityChan");
    used(f.CreateCIPeriodChan, "DAQmxCreateCIPeriodChan");
    used(f.CreateCIPulseWidthChan, "DAQmxCreateCIPulseWidthChan");
    used(f.CreateCISemiPeriodChan, "DAQmxCreateCISemiPeriodChan");
    used(f.CreateCITwoEdgeSepChan, "DAQmxCreateCITwoEdgeSepChan");
    used(f.CreateDIChan, "DAQmxCreateDIChan");
    used(f.CreateDOChan, "DAQmxCreateDOChan");
    used(f.CreateLinScale, "DAQmxCreateLinScale");
    used(f.CreateMapScale, "DAQmxCreateMapScale");
    used(f.CreatePolynomialScale, "DAQmxCreatePolynomialScale");
    used(f.CreateTableScale, "DAQmxCreateTableScale");
    used(f.GetChanAttributeInt32, "DAQmxGetChanAttribute");
    used(f.GetDeviceAttributeDouble, "DAQmxGetDeviceAttribute");
    used(f.GetDeviceAttributeDoubleArray, "DAQmxGetDeviceAttribute");
    used(f.GetDeviceAttributeInt32, "DAQmxGetDeviceAttribute");
    used(f.GetDeviceAttributeString, "DAQmxGetDeviceAttribute");
    used(f.GetPhysicalChanAttributeInt32, "DAQmxGetPhysicalChanAttribute");
    used(f.GetPhysicalChanAttributeInt32Array, "DAQmxGetPhysicalChanAttribute");
    used(f.GetPhysicalChanAttributeUInt32, "DAQmxGetPhysicalChanAttribute");
    used(f.SetChanAttributeString, "DAQmxSetChanAttribute");
    if (!missing.empty()) return {nullptr, errors::old_lib(LIBRARY_INFO, missing)};
    if (!lacking.empty())
        LOG(WARNING) << "[ni] the installed NI-DAQmx library is too old for some "
                        "channels. A task that needs one of these functions does not "
                        "start: "
                     << absl::StrJoin(lacking, ", ")
                     << ". Install a newer version, then restart the Driver: "
                     << LIBRARY_INFO.url;
    return {std::shared_ptr<API>(new ProdAPI(std::move(lib), f)), x::errors::NIL};
}

ProdAPI::ProdAPI(
    std::unique_ptr<x::lib::Shared> lib,
    const FunctionPointers &function_pointers
):
    function_pointers(function_pointers), lib(std::move(lib)) {}

ProdAPI::~ProdAPI() = default;

int32 ProdAPI::CfgSampClkTiming(
    TaskHandle task,
    const char source[],
    float64 rate,
    int32 activeEdge,
    int32 sampleMode,
    uInt64 sampsPerChan
) {
    return function_pointers
        .CfgSampClkTiming(task, source, rate, activeEdge, sampleMode, sampsPerChan);
}

int32 ProdAPI::ClearTask(TaskHandle task) {
    return function_pointers.ClearTask(task);
}

int32 ProdAPI::CreateAIAccel4WireDCVoltageChan(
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
) {
    return function_pointers.CreateAIAccel4WireDCVoltageChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        terminalConfig,
        minVal,
        maxVal,
        units,
        sensitivity,
        sensitivityUnits,
        voltageExcitSource,
        voltageExcitVal,
        useExcitForScaling,
        customScaleName
    );
}

int32 ProdAPI::CreateAIAccelChan(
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
) {
    return function_pointers.CreateAIAccelChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        terminalConfig,
        minVal,
        maxVal,
        units,
        sensitivity,
        sensitivityUnits,
        currentExcitSource,
        currentExcitVal,
        customScaleName
    );
}

int32 ProdAPI::CreateAIAccelChargeChan(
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
) {
    return function_pointers.CreateAIAccelChargeChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        terminalConfig,
        minVal,
        maxVal,
        units,
        sensitivity,
        sensitivityUnits,
        customScaleName
    );
}

int32 ProdAPI::CreateAIBridgeChan(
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
) {
    return function_pointers.CreateAIBridgeChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        minVal,
        maxVal,
        units,
        bridgeConfig,
        voltageExcitSource,
        voltageExcitVal,
        nominalBridgeResistance,
        customScaleName
    );
}

int32 ProdAPI::CreateAIChargeChan(
    TaskHandle task,
    const char physicalChannel[],
    const char nameToAssignToChannel[],
    int32 terminalConfig,
    float64 minVal,
    float64 maxVal,
    int32 units,
    const char customScaleName[]
) {
    return function_pointers.CreateAIChargeChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        terminalConfig,
        minVal,
        maxVal,
        units,
        customScaleName
    );
}

int32 ProdAPI::CreateAICurrentChan(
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
) {
    return function_pointers.CreateAICurrentChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        terminalConfig,
        minVal,
        maxVal,
        units,
        shuntResistorLoc,
        extShuntResistorVal,
        customScaleName
    );
}

int32 ProdAPI::CreateAICurrentRMSChan(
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
) {
    return function_pointers.CreateAICurrentRMSChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        terminalConfig,
        minVal,
        maxVal,
        units,
        shuntResistorLoc,
        extShuntResistorVal,
        customScaleName
    );
}

int32 ProdAPI::CreateAIForceIEPEChan(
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
) {
    return function_pointers.CreateAIForceIEPEChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        terminalConfig,
        minVal,
        maxVal,
        units,
        sensitivity,
        sensitivityUnits,
        currentExcitSource,
        currentExcitVal,
        customScaleName
    );
}

int32 ProdAPI::CreateAIFreqVoltageChan(
    TaskHandle task,
    const char physicalChannel[],
    const char nameToAssignToChannel[],
    float64 minVal,
    float64 maxVal,
    int32 units,
    float64 thresholdLevel,
    float64 hysteresis,
    const char customScaleName[]
) {
    return function_pointers.CreateAIFreqVoltageChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        minVal,
        maxVal,
        units,
        thresholdLevel,
        hysteresis,
        customScaleName
    );
}

int32 ProdAPI::CreateAIMicrophoneChan(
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
) {
    return function_pointers.CreateAIMicrophoneChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        terminalConfig,
        units,
        micSensitivity,
        maxSndPressLevel,
        currentExcitSource,
        currentExcitVal,
        customScaleName
    );
}

int32 ProdAPI::CreateAIRTDChan(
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
) {
    return function_pointers.CreateAIRTDChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        minVal,
        maxVal,
        units,
        rtdType,
        resistanceConfig,
        currentExcitSource,
        currentExcitVal,
        r0
    );
}

int32 ProdAPI::CreateAIResistanceChan(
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
) {
    return function_pointers.CreateAIResistanceChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        minVal,
        maxVal,
        units,
        resistanceConfig,
        currentExcitSource,
        currentExcitVal,
        customScaleName
    );
}

int32 ProdAPI::CreateAIStrainGageChan(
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
) {
    return function_pointers.CreateAIStrainGageChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        minVal,
        maxVal,
        units,
        strainConfig,
        voltageExcitSource,
        voltageExcitVal,
        gageFactor,
        initialBridgeVoltage,
        nominalGageResistance,
        poissonRatio,
        leadWireResistance,
        customScaleName
    );
}

int32 ProdAPI::CreateAITempBuiltInSensorChan(
    TaskHandle task,
    const char physicalChannel[],
    const char nameToAssignToChannel[],
    int32 units
) {
    return function_pointers.CreateAITempBuiltInSensorChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        units
    );
}

int32 ProdAPI::CreateAIThrmcplChan(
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
) {
    return function_pointers.CreateAIThrmcplChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        minVal,
        maxVal,
        units,
        thermocoupleType,
        cjcSource,
        cjcVal,
        cjcChannel
    );
}

int32 ProdAPI::CreateAIThrmstrChanIex(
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
) {
    return function_pointers.CreateAIThrmstrChanIex(
        task,
        physicalChannel,
        nameToAssignToChannel,
        minVal,
        maxVal,
        units,
        resistanceConfig,
        currentExcitSource,
        currentExcitVal,
        a,
        b,
        c
    );
}

int32 ProdAPI::CreateAIThrmstrChanVex(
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
) {
    return function_pointers.CreateAIThrmstrChanVex(
        task,
        physicalChannel,
        nameToAssignToChannel,
        minVal,
        maxVal,
        units,
        resistanceConfig,
        voltageExcitSource,
        voltageExcitVal,
        a,
        b,
        c,
        r1
    );
}

int32 ProdAPI::CreateAIVelocityIEPEChan(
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
) {
    return function_pointers.CreateAIVelocityIEPEChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        terminalConfig,
        minVal,
        maxVal,
        units,
        sensitivity,
        sensitivityUnits,
        currentExcitSource,
        currentExcitVal,
        customScaleName
    );
}

int32 ProdAPI::CreateAIVoltageChan(
    TaskHandle task,
    const char physicalChannel[],
    const char nameToAssignToChannel[],
    int32 terminalConfig,
    float64 minVal,
    float64 maxVal,
    int32 units,
    const char customScaleName[]
) {
    return function_pointers.CreateAIVoltageChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        terminalConfig,
        minVal,
        maxVal,
        units,
        customScaleName
    );
}

int32 ProdAPI::CreateAIVoltageChanWithExcit(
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
) {
    return function_pointers.CreateAIVoltageChanWithExcit(
        task,
        physicalChannel,
        nameToAssignToChannel,
        terminalConfig,
        minVal,
        maxVal,
        units,
        bridgeConfig,
        voltageExcitSource,
        voltageExcitVal,
        useExcitForScaling,
        customScaleName
    );
}

int32 ProdAPI::CreateAIVoltageRMSChan(
    TaskHandle task,
    const char physicalChannel[],
    const char nameToAssignToChannel[],
    int32 terminalConfig,
    float64 minVal,
    float64 maxVal,
    int32 units,
    const char customScaleName[]
) {
    return function_pointers.CreateAIVoltageRMSChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        terminalConfig,
        minVal,
        maxVal,
        units,
        customScaleName
    );
}

int32 ProdAPI::CreateAOCurrentChan(
    TaskHandle task,
    const char physicalChannel[],
    const char nameToAssignToChannel[],
    float64 minVal,
    float64 maxVal,
    int32 units,
    const char customScaleName[]
) {
    return function_pointers.CreateAOCurrentChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        minVal,
        maxVal,
        units,
        customScaleName
    );
}

int32 ProdAPI::CreateAOFuncGenChan(
    TaskHandle task,
    const char physicalChannel[],
    const char nameToAssignToChannel[],
    int32 type,
    float64 freq,
    float64 amplitude,
    float64 offset
) {
    return function_pointers.CreateAOFuncGenChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        type,
        freq,
        amplitude,
        offset
    );
}

int32 ProdAPI::CreateAOVoltageChan(
    TaskHandle task,
    const char physicalChannel[],
    const char nameToAssignToChannel[],
    float64 minVal,
    float64 maxVal,
    int32 units,
    const char customScaleName[]
) {
    return function_pointers.CreateAOVoltageChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        minVal,
        maxVal,
        units,
        customScaleName
    );
}

int32 ProdAPI::CreateCIAngEncoderChan(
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
) {
    return function_pointers.CreateCIAngEncoderChan(
        task,
        counter,
        nameToAssignToChannel,
        decodingType,
        zidxEnable,
        zidxVal,
        zidxPhase,
        units,
        pulsesPerRev,
        initialAngle,
        customScaleName
    );
}

int32 ProdAPI::CreateCIAngVelocityChan(
    TaskHandle task,
    const char counter[],
    const char nameToAssignToChannel[],
    float64 minVal,
    float64 maxVal,
    int32 decodingType,
    int32 units,
    uInt32 pulsesPerRev,
    const char customScaleName[]
) {
    return function_pointers.CreateCIAngVelocityChan(
        task,
        counter,
        nameToAssignToChannel,
        minVal,
        maxVal,
        decodingType,
        units,
        pulsesPerRev,
        customScaleName
    );
}

int32 ProdAPI::CreateCICountEdgesChan(
    TaskHandle task,
    const char counter[],
    const char nameToAssignToChannel[],
    int32 edge,
    uInt32 initialCount,
    int32 countDirection
) {
    return function_pointers.CreateCICountEdgesChan(
        task,
        counter,
        nameToAssignToChannel,
        edge,
        initialCount,
        countDirection
    );
}

int32 ProdAPI::CreateCIDutyCycleChan(
    TaskHandle task,
    const char counter[],
    const char nameToAssignToChannel[],
    float64 minFreq,
    float64 maxFreq,
    int32 edge,
    const char customScaleName[]
) {
    return function_pointers.CreateCIDutyCycleChan(
        task,
        counter,
        nameToAssignToChannel,
        minFreq,
        maxFreq,
        edge,
        customScaleName
    );
}

int32 ProdAPI::CreateCIFreqChan(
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
) {
    return function_pointers.CreateCIFreqChan(
        task,
        counter,
        nameToAssignToChannel,
        minVal,
        maxVal,
        units,
        edge,
        measMethod,
        measTime,
        divisor,
        customScaleName
    );
}

int32 ProdAPI::CreateCILinEncoderChan(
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
) {
    return function_pointers.CreateCILinEncoderChan(
        task,
        counter,
        nameToAssignToChannel,
        decodingType,
        zidxEnable,
        zidxVal,
        zidxPhase,
        units,
        distPerPulse,
        initialPos,
        customScaleName
    );
}

int32 ProdAPI::CreateCILinVelocityChan(
    TaskHandle task,
    const char counter[],
    const char nameToAssignToChannel[],
    float64 minVal,
    float64 maxVal,
    int32 decodingType,
    int32 units,
    float64 distPerPulse,
    const char customScaleName[]
) {
    return function_pointers.CreateCILinVelocityChan(
        task,
        counter,
        nameToAssignToChannel,
        minVal,
        maxVal,
        decodingType,
        units,
        distPerPulse,
        customScaleName
    );
}

int32 ProdAPI::CreateCIPeriodChan(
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
) {
    return function_pointers.CreateCIPeriodChan(
        task,
        counter,
        nameToAssignToChannel,
        minVal,
        maxVal,
        units,
        edge,
        measMethod,
        measTime,
        divisor,
        customScaleName
    );
}

int32 ProdAPI::CreateCIPulseWidthChan(
    TaskHandle task,
    const char counter[],
    const char nameToAssignToChannel[],
    float64 minVal,
    float64 maxVal,
    int32 units,
    int32 startingEdge,
    const char customScaleName[]
) {
    return function_pointers.CreateCIPulseWidthChan(
        task,
        counter,
        nameToAssignToChannel,
        minVal,
        maxVal,
        units,
        startingEdge,
        customScaleName
    );
}

int32 ProdAPI::CreateCISemiPeriodChan(
    TaskHandle task,
    const char counter[],
    const char nameToAssignToChannel[],
    float64 minVal,
    float64 maxVal,
    int32 units,
    const char customScaleName[]
) {
    return function_pointers.CreateCISemiPeriodChan(
        task,
        counter,
        nameToAssignToChannel,
        minVal,
        maxVal,
        units,
        customScaleName
    );
}

int32 ProdAPI::CreateCITwoEdgeSepChan(
    TaskHandle task,
    const char counter[],
    const char nameToAssignToChannel[],
    float64 minVal,
    float64 maxVal,
    int32 units,
    int32 firstEdge,
    int32 secondEdge,
    const char customScaleName[]
) {
    return function_pointers.CreateCITwoEdgeSepChan(
        task,
        counter,
        nameToAssignToChannel,
        minVal,
        maxVal,
        units,
        firstEdge,
        secondEdge,
        customScaleName
    );
}

int32 ProdAPI::CreateDIChan(
    TaskHandle task,
    const char lines[],
    const char nameToAssignToLines[],
    int32 lineGrouping
) {
    return function_pointers
        .CreateDIChan(task, lines, nameToAssignToLines, lineGrouping);
}

int32 ProdAPI::CreateDOChan(
    TaskHandle task,
    const char lines[],
    const char nameToAssignToLines[],
    int32 lineGrouping
) {
    return function_pointers
        .CreateDOChan(task, lines, nameToAssignToLines, lineGrouping);
}

int32 ProdAPI::CreateLinScale(
    const char name[],
    float64 slope,
    float64 yIntercept,
    int32 preScaledUnits,
    const char scaledUnits[]
) {
    return function_pointers
        .CreateLinScale(name, slope, yIntercept, preScaledUnits, scaledUnits);
}

int32 ProdAPI::CreateMapScale(
    const char name[],
    float64 prescaledMin,
    float64 prescaledMax,
    float64 scaledMin,
    float64 scaledMax,
    int32 preScaledUnits,
    const char scaledUnits[]
) {
    return function_pointers.CreateMapScale(
        name,
        prescaledMin,
        prescaledMax,
        scaledMin,
        scaledMax,
        preScaledUnits,
        scaledUnits
    );
}

int32 ProdAPI::CreatePolynomialScale(
    const char name[],
    const float64 forwardCoeffs[],
    uInt32 numForwardCoeffsIn,
    const float64 reverseCoeffs[],
    uInt32 numReverseCoeffsIn,
    int32 preScaledUnits,
    const char scaledUnits[]
) {
    return function_pointers.CreatePolynomialScale(
        name,
        forwardCoeffs,
        numForwardCoeffsIn,
        reverseCoeffs,
        numReverseCoeffsIn,
        preScaledUnits,
        scaledUnits
    );
}

int32 ProdAPI::CreateTableScale(
    const char name[],
    const float64 prescaledVals[],
    uInt32 numPrescaledValsIn,
    const float64 scaledVals[],
    uInt32 numScaledValsIn,
    int32 preScaledUnits,
    const char scaledUnits[]
) {
    return function_pointers.CreateTableScale(
        name,
        prescaledVals,
        numPrescaledValsIn,
        scaledVals,
        numScaledValsIn,
        preScaledUnits,
        scaledUnits
    );
}

int32 ProdAPI::CreateTask(const char sessionName[], TaskHandle *task) {
    return function_pointers.CreateTask(sessionName, task);
}

int32 ProdAPI::GetChanAttributeInt32(
    TaskHandle task,
    const char channel[],
    int32 attribute,
    int32 *value
) {
    return function_pointers.GetChanAttributeInt32(task, channel, attribute, value);
}

int32 ProdAPI::GetDeviceAttributeDouble(
    const char deviceName[],
    int32 attribute,
    float64 *value
) {
    return function_pointers.GetDeviceAttributeDouble(deviceName, attribute, value);
}

int32 ProdAPI::GetDeviceAttributeDoubleArray(
    const char deviceName[],
    int32 attribute,
    float64 value[],
    uInt32 size
) {
    return function_pointers
        .GetDeviceAttributeDoubleArray(deviceName, attribute, value, size);
}

int32 ProdAPI::GetDeviceAttributeInt32(
    const char deviceName[],
    int32 attribute,
    int32 *value
) {
    return function_pointers.GetDeviceAttributeInt32(deviceName, attribute, value);
}

int32 ProdAPI::GetDeviceAttributeString(
    const char deviceName[],
    int32 attribute,
    char value[],
    uInt32 size
) {
    return function_pointers
        .GetDeviceAttributeString(deviceName, attribute, value, size);
}

int32 ProdAPI::GetExtendedErrorInfo(char errorString[], uInt32 bufferSize) {
    return function_pointers.GetExtendedErrorInfo(errorString, bufferSize);
}

int32 ProdAPI::GetPhysicalChanAttributeInt32(
    const char physicalChannel[],
    int32 attribute,
    int32 *value
) {
    return function_pointers
        .GetPhysicalChanAttributeInt32(physicalChannel, attribute, value);
}

int32 ProdAPI::GetPhysicalChanAttributeInt32Array(
    const char physicalChannel[],
    int32 attribute,
    int32 value[],
    uInt32 size
) {
    return function_pointers
        .GetPhysicalChanAttributeInt32Array(physicalChannel, attribute, value, size);
}

int32 ProdAPI::GetPhysicalChanAttributeUInt32(
    const char physicalChannel[],
    int32 attribute,
    uInt32 *value
) {
    return function_pointers
        .GetPhysicalChanAttributeUInt32(physicalChannel, attribute, value);
}

int32 ProdAPI::GetTaskAttributeUInt32(TaskHandle task, int32 attribute, uInt32 *value) {
    return function_pointers.GetTaskAttributeUInt32(task, attribute, value);
}

int32 ProdAPI::GetTimingAttributeDouble(
    TaskHandle task,
    int32 attribute,
    float64 *value
) {
    return function_pointers.GetTimingAttributeDouble(task, attribute, value);
}

int32 ProdAPI::ReadAnalogF64(
    TaskHandle task,
    int32 numSampsPerChan,
    float64 timeout,
    int32 fillMode,
    float64 readArray[],
    uInt32 arraySizeInSamps,
    int32 *sampsPerChanRead,
    bool32 *reserved
) {
    return function_pointers.ReadAnalogF64(
        task,
        numSampsPerChan,
        timeout,
        fillMode,
        readArray,
        arraySizeInSamps,
        sampsPerChanRead,
        reserved
    );
}

int32 ProdAPI::ReadCounterF64(
    TaskHandle task,
    int32 numSampsPerChan,
    float64 timeout,
    float64 readArray[],
    uInt32 arraySizeInSamps,
    int32 *sampsPerChanRead,
    bool32 *reserved
) {
    return function_pointers.ReadCounterF64(
        task,
        numSampsPerChan,
        timeout,
        readArray,
        arraySizeInSamps,
        sampsPerChanRead,
        reserved
    );
}

int32 ProdAPI::ReadDigitalLines(
    TaskHandle task,
    int32 numSampsPerChan,
    float64 timeout,
    int32 fillMode,
    uInt8 readArray[],
    uInt32 arraySizeInBytes,
    int32 *sampsPerChanRead,
    int32 *numBytesPerSamp,
    bool32 *reserved
) {
    return function_pointers.ReadDigitalLines(
        task,
        numSampsPerChan,
        timeout,
        fillMode,
        readArray,
        arraySizeInBytes,
        sampsPerChanRead,
        numBytesPerSamp,
        reserved
    );
}

int32 ProdAPI::SetChanAttributeString(
    TaskHandle task,
    const char channel[],
    int32 attribute,
    const char value[]
) {
    return function_pointers.SetChanAttributeString(task, channel, attribute, value);
}

int32 ProdAPI::SetReadAttributeBool(TaskHandle task, int32 attribute, bool32 value) {
    return function_pointers.SetReadAttributeBool(task, attribute, value);
}

int32 ProdAPI::StartTask(TaskHandle task) {
    return function_pointers.StartTask(task);
}

int32 ProdAPI::StopTask(TaskHandle task) {
    return function_pointers.StopTask(task);
}

int32 ProdAPI::TaskControl(TaskHandle task, int32 action) {
    return function_pointers.TaskControl(task, action);
}

int32 ProdAPI::WaitForNextSampleClock(
    TaskHandle task,
    float64 timeout,
    bool32 *isLate
) {
    return function_pointers.WaitForNextSampleClock(task, timeout, isLate);
}

int32 ProdAPI::WriteAnalogF64(
    TaskHandle task,
    int32 numSampsPerChan,
    bool32 autoStart,
    float64 timeout,
    int32 dataLayout,
    const float64 writeArray[],
    int32 *sampsPerChanWritten,
    bool32 *reserved
) {
    return function_pointers.WriteAnalogF64(
        task,
        numSampsPerChan,
        autoStart,
        timeout,
        dataLayout,
        writeArray,
        sampsPerChanWritten,
        reserved
    );
}

int32 ProdAPI::WriteDigitalLines(
    TaskHandle task,
    int32 numSampsPerChan,
    bool32 autoStart,
    float64 timeout,
    int32 dataLayout,
    const uInt8 writeArray[],
    int32 *sampsPerChanWritten,
    bool32 *reserved
) {
    return function_pointers.WriteDigitalLines(
        task,
        numSampsPerChan,
        autoStart,
        timeout,
        dataLayout,
        writeArray,
        sampsPerChanWritten,
        reserved
    );
}

int32 ProdAPI::SetReadOverWrite(TaskHandle taskHandle, int32 data) {
    return function_pointers.SetReadOverWrite(taskHandle, data);
};

int32 ProdAPI::GetReadTotalSampPerChanAcquired(TaskHandle taskHandle, uInt64 *data) {
    return function_pointers.GetReadTotalSampPerChanAcquired(taskHandle, data);
}
}
