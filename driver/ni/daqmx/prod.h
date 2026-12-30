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

#include "x/cpp/errors/errors.h"
#include "x/cpp/lib/lib.h"

#include "driver/ni/daqmx/api.h"
#include "driver/ni/daqmx/nidaqmx.h"

namespace driver::ni::daqmx {
class ProdAPI final : public API {
public:
    ~ProdAPI() override;

    /// @brief loads the library that NI installs.
    static std::pair<std::shared_ptr<API>, x::errors::Error> load();

    /// @brief loads the library at the given path. Logs a warning that names the
    /// functions it lacks when only some channel types need them.
    /// @returns x::lib::LOAD_ERROR when the library does not load, or when it lacks a
    /// function that tasks of every channel type need.
    static std::pair<std::shared_ptr<API>, x::errors::Error>
    load(const std::string &library);

    int32 CfgSampClkTiming(
        TaskHandle task,
        const char source[],
        float64 rate,
        int32 activeEdge,
        int32 sampleMode,
        uInt64 sampsPerChan
    ) override;

    int32 ClearTask(TaskHandle task) override;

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
    ) override;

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
    ) override;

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
    ) override;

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
    ) override;

    int32 CreateAIChargeChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        int32 terminalConfig,
        float64 minVal,
        float64 maxVal,
        int32 units,
        const char customScaleName[]
    ) override;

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
    ) override;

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
    ) override;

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
    ) override;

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
    ) override;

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
    ) override;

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
    ) override;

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
    ) override;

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
    ) override;

    int32 CreateAITempBuiltInSensorChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        int32 units
    ) override;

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
    ) override;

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
    ) override;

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
    ) override;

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
    ) override;

    int32 CreateAIVoltageChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        int32 terminalConfig,
        float64 minVal,
        float64 maxVal,
        int32 units,
        const char customScaleName[]
    ) override;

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
    ) override;

    int32 CreateAIVoltageRMSChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        int32 terminalConfig,
        float64 minVal,
        float64 maxVal,
        int32 units,
        const char customScaleName[]
    ) override;

    int32 CreateAOCurrentChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        float64 minVal,
        float64 maxVal,
        int32 units,
        const char customScaleName[]
    ) override;

    int32 CreateAOFuncGenChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        int32 type,
        float64 freq,
        float64 amplitude,
        float64 offset
    ) override;

    int32 CreateAOVoltageChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        float64 minVal,
        float64 maxVal,
        int32 units,
        const char customScaleName[]
    ) override;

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
    ) override;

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
    ) override;

    int32 CreateCICountEdgesChan(
        TaskHandle task,
        const char counter[],
        const char nameToAssignToChannel[],
        int32 edge,
        uInt32 initialCount,
        int32 countDirection
    ) override;

    int32 CreateCIDutyCycleChan(
        TaskHandle task,
        const char counter[],
        const char nameToAssignToChannel[],
        float64 minFreq,
        float64 maxFreq,
        int32 edge,
        const char customScaleName[]
    ) override;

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
    ) override;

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
    ) override;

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
    ) override;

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
    ) override;

    int32 CreateCIPulseWidthChan(
        TaskHandle task,
        const char counter[],
        const char nameToAssignToChannel[],
        float64 minVal,
        float64 maxVal,
        int32 units,
        int32 startingEdge,
        const char customScaleName[]
    ) override;

    int32 CreateCISemiPeriodChan(
        TaskHandle task,
        const char counter[],
        const char nameToAssignToChannel[],
        float64 minVal,
        float64 maxVal,
        int32 units,
        const char customScaleName[]
    ) override;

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
    ) override;

    int32 CreateDIChan(
        TaskHandle task,
        const char lines[],
        const char nameToAssignToLines[],
        int32 lineGrouping
    ) override;

    int32 CreateDOChan(
        TaskHandle task,
        const char lines[],
        const char nameToAssignToLines[],
        int32 lineGrouping
    ) override;

    int32 CreateLinScale(
        const char name[],
        float64 slope,
        float64 yIntercept,
        int32 preScaledUnits,
        const char scaledUnits[]
    ) override;

    int32 CreateMapScale(
        const char name[],
        float64 prescaledMin,
        float64 prescaledMax,
        float64 scaledMin,
        float64 scaledMax,
        int32 preScaledUnits,
        const char scaledUnits[]
    ) override;

    int32 CreatePolynomialScale(
        const char name[],
        const float64 forwardCoeffs[],
        uInt32 numForwardCoeffsIn,
        const float64 reverseCoeffs[],
        uInt32 numReverseCoeffsIn,
        int32 preScaledUnits,
        const char scaledUnits[]
    ) override;

    int32 CreateTableScale(
        const char name[],
        const float64 prescaledVals[],
        uInt32 numPrescaledValsIn,
        const float64 scaledVals[],
        uInt32 numScaledValsIn,
        int32 preScaledUnits,
        const char scaledUnits[]
    ) override;

    int32 CreateTask(const char sessionName[], TaskHandle *task) override;

    int32 GetChanAttributeInt32(
        TaskHandle task,
        const char channel[],
        int32 attribute,
        int32 *value
    ) override;

    int32 GetDeviceAttributeDouble(
        const char deviceName[],
        int32 attribute,
        float64 *value
    ) override;

    int32 GetDeviceAttributeDoubleArray(
        const char deviceName[],
        int32 attribute,
        float64 value[],
        uInt32 size
    ) override;

    int32 GetDeviceAttributeInt32(
        const char deviceName[],
        int32 attribute,
        int32 *value
    ) override;

    int32 GetDeviceAttributeString(
        const char deviceName[],
        int32 attribute,
        char value[],
        uInt32 size
    ) override;

    int32 GetExtendedErrorInfo(char errorString[], uInt32 bufferSize) override;

    int32 GetPhysicalChanAttributeInt32(
        const char physicalChannel[],
        int32 attribute,
        int32 *value
    ) override;

    int32 GetPhysicalChanAttributeInt32Array(
        const char physicalChannel[],
        int32 attribute,
        int32 value[],
        uInt32 size
    ) override;

    int32 GetPhysicalChanAttributeUInt32(
        const char physicalChannel[],
        int32 attribute,
        uInt32 *value
    ) override;

    int32
    GetTaskAttributeUInt32(TaskHandle task, int32 attribute, uInt32 *value) override;

    int32
    GetTimingAttributeDouble(TaskHandle task, int32 attribute, float64 *value) override;

    int32 ReadAnalogF64(
        TaskHandle task,
        int32 numSampsPerChan,
        float64 timeout,
        int32 fillMode,
        float64 readArray[],
        uInt32 arraySizeInSamps,
        int32 *sampsPerChanRead,
        bool32 *reserved
    ) override;

    int32 ReadCounterF64(
        TaskHandle task,
        int32 numSampsPerChan,
        float64 timeout,
        float64 readArray[],
        uInt32 arraySizeInSamps,
        int32 *sampsPerChanRead,
        bool32 *reserved
    ) override;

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
    ) override;

    int32 SetChanAttributeString(
        TaskHandle task,
        const char channel[],
        int32 attribute,
        const char value[]
    ) override;

    int32 SetReadAttributeBool(TaskHandle task, int32 attribute, bool32 value) override;

    int32 StartTask(TaskHandle task) override;

    int32 StopTask(TaskHandle task) override;

    int32 TaskControl(TaskHandle task, int32 action) override;

    int32
    WaitForNextSampleClock(TaskHandle task, float64 timeout, bool32 *isLate) override;

    int32 WriteAnalogF64(
        TaskHandle task,
        int32 numSampsPerChan,
        bool32 autoStart,
        float64 timeout,
        int32 dataLayout,
        const float64 writeArray[],
        int32 *sampsPerChanWritten,
        bool32 *reserved
    ) override;

    int32 WriteDigitalLines(
        TaskHandle task,
        int32 numSampsPerChan,
        bool32 autoStart,
        float64 timeout,
        int32 dataLayout,
        const uInt8 writeArray[],
        int32 *sampsPerChanWritten,
        bool32 *reserved
    ) override;

    int32 SetReadOverWrite(TaskHandle taskHandle, int32 data) override;
    int32 GetReadTotalSampPerChanAcquired(TaskHandle taskHandle, uInt64 *data) override;

private:
    using CfgSampClkTimingPtr = decltype(&DAQmxCfgSampClkTiming);
    using ClearTaskPtr = decltype(&DAQmxClearTask);
    using CreateAIAccel4WireDCVoltageChanPtr =
        decltype(&DAQmxCreateAIAccel4WireDCVoltageChan);
    using CreateAIAccelChanPtr = decltype(&DAQmxCreateAIAccelChan);
    using CreateAIAccelChargeChanPtr = decltype(&DAQmxCreateAIAccelChargeChan);
    using CreateAIBridgeChanPtr = decltype(&DAQmxCreateAIBridgeChan);
    using CreateAIChargeChanPtr = decltype(&DAQmxCreateAIChargeChan);
    using CreateAICurrentChanPtr = decltype(&DAQmxCreateAICurrentChan);
    using CreateAICurrentRMSChanPtr = decltype(&DAQmxCreateAICurrentRMSChan);
    using CreateAIForceIEPEChanPtr = decltype(&DAQmxCreateAIForceIEPEChan);
    using CreateAIFreqVoltageChanPtr = decltype(&DAQmxCreateAIFreqVoltageChan);
    using CreateAIMicrophoneChanPtr = decltype(&DAQmxCreateAIMicrophoneChan);
    using CreateAIRTDChanPtr = decltype(&DAQmxCreateAIRTDChan);
    using CreateAIResistanceChanPtr = decltype(&DAQmxCreateAIResistanceChan);
    using CreateAIStrainGageChanPtr = decltype(&DAQmxCreateAIStrainGageChan);
    using CreateAITempBuiltInSensorChanPtr =
        decltype(&DAQmxCreateAITempBuiltInSensorChan);
    using CreateAIThrmcplChanPtr = decltype(&DAQmxCreateAIThrmcplChan);
    using CreateAIThrmstrChanIexPtr = decltype(&DAQmxCreateAIThrmstrChanIex);
    using CreateAIThrmstrChanVexPtr = decltype(&DAQmxCreateAIThrmstrChanVex);
    using CreateAIVelocityIEPEChanPtr = decltype(&DAQmxCreateAIVelocityIEPEChan);
    using CreateAIVoltageChanPtr = decltype(&DAQmxCreateAIVoltageChan);
    using CreateAIVoltageChanWithExcitPtr =
        decltype(&DAQmxCreateAIVoltageChanWithExcit);
    using CreateAIVoltageRMSChanPtr = decltype(&DAQmxCreateAIVoltageRMSChan);
    using CreateAOCurrentChanPtr = decltype(&DAQmxCreateAOCurrentChan);
    using CreateAOFuncGenChanPtr = decltype(&DAQmxCreateAOFuncGenChan);
    using CreateAOVoltageChanPtr = decltype(&DAQmxCreateAOVoltageChan);
    using CreateCIAngEncoderChanPtr = decltype(&DAQmxCreateCIAngEncoderChan);
    using CreateCIAngVelocityChanPtr = decltype(&DAQmxCreateCIAngVelocityChan);
    using CreateCICountEdgesChanPtr = decltype(&DAQmxCreateCICountEdgesChan);
    using CreateCIDutyCycleChanPtr = decltype(&DAQmxCreateCIDutyCycleChan);
    using CreateCIFreqChanPtr = decltype(&DAQmxCreateCIFreqChan);
    using CreateCILinEncoderChanPtr = decltype(&DAQmxCreateCILinEncoderChan);
    using CreateCILinVelocityChanPtr = decltype(&DAQmxCreateCILinVelocityChan);
    using CreateCIPeriodChanPtr = decltype(&DAQmxCreateCIPeriodChan);
    using CreateCIPulseWidthChanPtr = decltype(&DAQmxCreateCIPulseWidthChan);
    using CreateCISemiPeriodChanPtr = decltype(&DAQmxCreateCISemiPeriodChan);
    using CreateCITwoEdgeSepChanPtr = decltype(&DAQmxCreateCITwoEdgeSepChan);
    using CreateDIChanPtr = decltype(&DAQmxCreateDIChan);
    using CreateDOChanPtr = decltype(&DAQmxCreateDOChan);
    using CreateLinScalePtr = decltype(&DAQmxCreateLinScale);
    using CreateMapScalePtr = decltype(&DAQmxCreateMapScale);
    using CreatePolynomialScalePtr = decltype(&DAQmxCreatePolynomialScale);
    using CreateTableScalePtr = decltype(&DAQmxCreateTableScale);
    using CreateTaskPtr = decltype(&DAQmxCreateTask);
    using GetChanAttributeInt32Ptr = decltype(&DAQmxGetChanAttribute);
    using GetDeviceAttributeDoublePtr = decltype(&DAQmxGetDeviceAttribute);
    using GetDeviceAttributeDoubleArrayPtr = decltype(&DAQmxGetDeviceAttribute);
    using GetDeviceAttributeInt32Ptr = decltype(&DAQmxGetDeviceAttribute);
    using GetDeviceAttributeStringPtr = decltype(&DAQmxGetDeviceAttribute);
    using GetExtendedErrorInfoPtr = int32 (*)(char errorString[], uInt32 bufferSize);
    using GetPhysicalChanAttributeInt32Ptr = decltype(&DAQmxGetPhysicalChanAttribute);
    using GetPhysicalChanAttributeInt32ArrayPtr =
        decltype(&DAQmxGetPhysicalChanAttribute);
    using GetPhysicalChanAttributeUInt32Ptr = decltype(&DAQmxGetPhysicalChanAttribute);
    using GetTaskAttributeUInt32Ptr = decltype(&DAQmxGetTaskAttribute);
    using GetTimingAttributeDoublePtr = decltype(&DAQmxGetTimingAttribute);
    using ReadAnalogF64Ptr = decltype(&DAQmxReadAnalogF64);
    using ReadCounterF64Ptr = decltype(&DAQmxReadCounterF64);
    using ReadDigitalLinesPtr = decltype(&DAQmxReadDigitalLines);
    using SetChanAttributeStringPtr = decltype(&DAQmxSetChanAttribute);
    using SetReadAttributeBoolPtr = decltype(&DAQmxSetReadAttribute);
    using StartTaskPtr = decltype(&DAQmxStartTask);
    using StopTaskPtr = decltype(&DAQmxStopTask);
    using TaskControlPtr = decltype(&DAQmxTaskControl);
    using WaitForNextSampleClockPtr = decltype(&DAQmxWaitForNextSampleClock);
    using WriteAnalogF64Ptr = decltype(&DAQmxWriteAnalogF64);
    using WriteDigitalLinesPtr = decltype(&DAQmxWriteDigitalLines);
    using SetReadOverWritePtr = decltype(&DAQmxSetReadOverWrite);
    using GetReadTotalSampPerChanAcquiredPtr =
        decltype(&DAQmxGetReadTotalSampPerChanAcquired);

    using FunctionLoadStatus = struct FunctionPointers {
        CfgSampClkTimingPtr CfgSampClkTiming;
        ClearTaskPtr ClearTask;
        CreateAIAccel4WireDCVoltageChanPtr CreateAIAccel4WireDCVoltageChan;
        CreateAIAccelChanPtr CreateAIAccelChan;
        CreateAIAccelChargeChanPtr CreateAIAccelChargeChan;
        CreateAIBridgeChanPtr CreateAIBridgeChan;
        CreateAIChargeChanPtr CreateAIChargeChan;
        CreateAICurrentChanPtr CreateAICurrentChan;
        CreateAICurrentRMSChanPtr CreateAICurrentRMSChan;
        CreateAIForceIEPEChanPtr CreateAIForceIEPEChan;
        CreateAIFreqVoltageChanPtr CreateAIFreqVoltageChan;
        CreateAIMicrophoneChanPtr CreateAIMicrophoneChan;
        CreateAIRTDChanPtr CreateAIRTDChan;
        CreateAIResistanceChanPtr CreateAIResistanceChan;
        CreateAIStrainGageChanPtr CreateAIStrainGageChan;
        CreateAITempBuiltInSensorChanPtr CreateAITempBuiltInSensorChan;
        CreateAIThrmcplChanPtr CreateAIThrmcplChan;
        CreateAIThrmstrChanIexPtr CreateAIThrmstrChanIex;
        CreateAIThrmstrChanVexPtr CreateAIThrmstrChanVex;
        CreateAIVelocityIEPEChanPtr CreateAIVelocityIEPEChan;
        CreateAIVoltageChanPtr CreateAIVoltageChan;
        CreateAIVoltageChanWithExcitPtr CreateAIVoltageChanWithExcit;
        CreateAIVoltageRMSChanPtr CreateAIVoltageRMSChan;
        CreateAOCurrentChanPtr CreateAOCurrentChan;
        CreateAOFuncGenChanPtr CreateAOFuncGenChan;
        CreateAOVoltageChanPtr CreateAOVoltageChan;
        CreateCIAngEncoderChanPtr CreateCIAngEncoderChan;
        CreateCIAngVelocityChanPtr CreateCIAngVelocityChan;
        CreateCICountEdgesChanPtr CreateCICountEdgesChan;
        CreateCIDutyCycleChanPtr CreateCIDutyCycleChan;
        CreateCIFreqChanPtr CreateCIFreqChan;
        CreateCILinEncoderChanPtr CreateCILinEncoderChan;
        CreateCILinVelocityChanPtr CreateCILinVelocityChan;
        CreateCIPeriodChanPtr CreateCIPeriodChan;
        CreateCIPulseWidthChanPtr CreateCIPulseWidthChan;
        CreateCISemiPeriodChanPtr CreateCISemiPeriodChan;
        CreateCITwoEdgeSepChanPtr CreateCITwoEdgeSepChan;
        CreateDIChanPtr CreateDIChan;
        CreateDOChanPtr CreateDOChan;
        CreateLinScalePtr CreateLinScale;
        CreateMapScalePtr CreateMapScale;
        CreatePolynomialScalePtr CreatePolynomialScale;
        CreateTableScalePtr CreateTableScale;
        CreateTaskPtr CreateTask;
        GetChanAttributeInt32Ptr GetChanAttributeInt32;
        GetDeviceAttributeDoublePtr GetDeviceAttributeDouble;
        GetDeviceAttributeDoubleArrayPtr GetDeviceAttributeDoubleArray;
        GetDeviceAttributeInt32Ptr GetDeviceAttributeInt32;
        GetDeviceAttributeStringPtr GetDeviceAttributeString;
        GetExtendedErrorInfoPtr GetExtendedErrorInfo;
        GetPhysicalChanAttributeInt32Ptr GetPhysicalChanAttributeInt32;
        GetPhysicalChanAttributeInt32ArrayPtr GetPhysicalChanAttributeInt32Array;
        GetPhysicalChanAttributeUInt32Ptr GetPhysicalChanAttributeUInt32;
        GetTaskAttributeUInt32Ptr GetTaskAttributeUInt32;
        GetTimingAttributeDoublePtr GetTimingAttributeDouble;
        ReadAnalogF64Ptr ReadAnalogF64;
        ReadCounterF64Ptr ReadCounterF64;
        ReadDigitalLinesPtr ReadDigitalLines;
        SetChanAttributeStringPtr SetChanAttributeString;
        SetReadAttributeBoolPtr SetReadAttributeBool;
        StartTaskPtr StartTask;
        StopTaskPtr StopTask;
        TaskControlPtr TaskControl;
        WaitForNextSampleClockPtr WaitForNextSampleClock;
        WriteAnalogF64Ptr WriteAnalogF64;
        WriteDigitalLinesPtr WriteDigitalLines;
        SetReadOverWritePtr SetReadOverWrite;
        GetReadTotalSampPerChanAcquiredPtr GetReadTotalSampPerChanAcquired;
    };

    FunctionPointers function_pointers{};
    std::unique_ptr<x::lib::Shared> lib;

    ProdAPI(
        std::unique_ptr<x::lib::Shared> lib,
        const FunctionPointers &function_pointers
    );
};
}
