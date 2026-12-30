// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cstdlib>

#include "driver/ni/daqmx/sugared.h"

namespace driver::ni::daqmx {
using Status = int32;

inline std::string get_error_msg(const std::shared_ptr<API> &dmx) {
    const size_t bytes_to_alloc = dmx->GetExtendedErrorInfo(nullptr, 0);
    std::vector<char> err_buf(bytes_to_alloc);
    dmx->GetExtendedErrorInfo(err_buf.data(), err_buf.size());
    return {err_buf.data()};
}

/// @brief returns the error for a status that a hardware-timed loop gets in normal
/// operation, or NIL for any other status. Callers match these by type alone. The
/// first message lookup makes NI-DAQmx load its message files, which holds a real-time
/// loop for about 80 ms on a cRIO.
static x::errors::Error lateness_error(const Status status) {
    switch (std::abs(status)) {
        case DAQmxWarningWriteNotCompleteBeforeSampClk:
            return WRITE_LATE;
        case DAQmxWarningWaitForNextSampClkDetectedMissedSampClk:
            return MISSED_SAMPLE_CLOCK;
        case -DAQmxErrorWaitForNextSampleClockOrReadDetected3OrMoreMissedSampClks:
            return MISSED_SAMPLE_CLOCKS;
        case -DAQmxErrorMultipleWritesBetweenSampClks:
            return MULTIPLE_WRITES_PER_CLOCK;
        default:
            return x::errors::NIL;
    }
}

static x::errors::Error
parse_error(const std::shared_ptr<API> &dmx, const Status status) {
    if (status == 0) return x::errors::NIL;
    if (status == DAQmxErrorFunctionNotInLibrary) return FUNCTION_NOT_IN_LIBRARY;
    if (auto err = lateness_error(status)) return err;
    const auto err_msg = get_error_msg(dmx);
    return x::errors::Error{
        CRITICAL_ERROR.sub(std::to_string(std::abs(status))),
        err_msg
    };
}

/// @brief reads an attribute with two calls. Given no buffer, NI-DAQmx returns the size
/// that the value needs as a positive status.
template<typename T, typename Read>
std::pair<std::vector<T>, x::errors::Error>
read_sized(const std::shared_ptr<API> &dmx, const Read &read) {
    const Status size = read(nullptr, 0);
    if (size < 0) return {{}, parse_error(dmx, size)};
    std::vector<T> buf(static_cast<std::size_t>(size));
    if (size == 0) return {std::move(buf), x::errors::NIL};
    if (const auto err = parse_error(dmx, read(buf.data(), static_cast<uInt32>(size))))
        return {{}, err};
    return {std::move(buf), x::errors::NIL};
}

x::errors::Error SugaredAPI::process_error(const int32 status) const {
    return parse_error(dmx, status);
}

x::errors::Error SugaredAPI::CfgSampClkTiming(
    TaskHandle task,
    const char source[],
    float64 rate,
    int32 activeEdge,
    int32 sampleMode,
    uInt64 sampsPerChan
) {
    return process_error(
        dmx->CfgSampClkTiming(task, source, rate, activeEdge, sampleMode, sampsPerChan)
    );
}

x::errors::Error SugaredAPI::ClearTask(TaskHandle task) {
    return process_error(dmx->ClearTask(task));
}

x::errors::Error SugaredAPI::CreateAIAccel4WireDCVoltageChan(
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
    return process_error(dmx->CreateAIAccel4WireDCVoltageChan(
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
    ));
}

x::errors::Error SugaredAPI::CreateAIAccelChan(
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
    return process_error(dmx->CreateAIAccelChan(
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
    ));
}

x::errors::Error SugaredAPI::CreateAIAccelChargeChan(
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
    return process_error(dmx->CreateAIAccelChargeChan(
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
    ));
}

x::errors::Error SugaredAPI::CreateAIBridgeChan(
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
    return process_error(dmx->CreateAIBridgeChan(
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
    ));
}

x::errors::Error SugaredAPI::CreateAIChargeChan(
    TaskHandle task,
    const char physicalChannel[],
    const char nameToAssignToChannel[],
    int32 terminalConfig,
    float64 minVal,
    float64 maxVal,
    int32 units,
    const char customScaleName[]
) {
    return process_error(dmx->CreateAIChargeChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        terminalConfig,
        minVal,
        maxVal,
        units,
        customScaleName
    ));
}

x::errors::Error SugaredAPI::CreateAICurrentChan(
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
    return process_error(dmx->CreateAICurrentChan(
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
    ));
}

x::errors::Error SugaredAPI::CreateAICurrentRMSChan(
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
    return process_error(dmx->CreateAICurrentRMSChan(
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
    ));
}

x::errors::Error SugaredAPI::CreateAIForceIEPEChan(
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
    return process_error(dmx->CreateAIForceIEPEChan(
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
    ));
}

x::errors::Error SugaredAPI::CreateAIFreqVoltageChan(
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
    return process_error(dmx->CreateAIFreqVoltageChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        minVal,
        maxVal,
        units,
        thresholdLevel,
        hysteresis,
        customScaleName
    ));
}

x::errors::Error SugaredAPI::CreateAIMicrophoneChan(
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
    return process_error(dmx->CreateAIMicrophoneChan(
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
    ));
}

x::errors::Error SugaredAPI::CreateAIRTDChan(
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
    return process_error(dmx->CreateAIRTDChan(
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
    ));
}

x::errors::Error SugaredAPI::CreateAIResistanceChan(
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
    return process_error(dmx->CreateAIResistanceChan(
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
    ));
}

x::errors::Error SugaredAPI::CreateAIStrainGageChan(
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
    return process_error(dmx->CreateAIStrainGageChan(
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
    ));
}

x::errors::Error SugaredAPI::CreateAITempBuiltInSensorChan(
    TaskHandle task,
    const char physicalChannel[],
    const char nameToAssignToChannel[],
    int32 units
) {
    return process_error(dmx->CreateAITempBuiltInSensorChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        units
    ));
}

x::errors::Error SugaredAPI::CreateAIThrmcplChan(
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
    return process_error(dmx->CreateAIThrmcplChan(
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
    ));
}

x::errors::Error SugaredAPI::CreateAIThrmstrChanIex(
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
    return process_error(dmx->CreateAIThrmstrChanIex(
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
    ));
}

x::errors::Error SugaredAPI::CreateAIThrmstrChanVex(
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
    return process_error(dmx->CreateAIThrmstrChanVex(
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
    ));
}

x::errors::Error SugaredAPI::StartTask(TaskHandle task) {
    return process_error(dmx->StartTask(task));
}

x::errors::Error SugaredAPI::StopTask(TaskHandle task) {
    return process_error(dmx->StopTask(task));
}

x::errors::Error SugaredAPI::TaskControl(TaskHandle task, int32 action) {
    return process_error(dmx->TaskControl(task, action));
}

x::errors::Error
SugaredAPI::WaitForNextSampleClock(TaskHandle task, float64 timeout, bool32 *isLate) {
    return process_error(dmx->WaitForNextSampleClock(task, timeout, isLate));
}

x::errors::Error SugaredAPI::WriteAnalogF64(
    TaskHandle task,
    int32 numSampsPerChan,
    bool32 autoStart,
    float64 timeout,
    int32 dataLayout,
    const float64 writeArray[],
    int32 *sampsPerChanWritten,
    bool32 *reserved
) {
    return process_error(dmx->WriteAnalogF64(
        task,
        numSampsPerChan,
        autoStart,
        timeout,
        dataLayout,
        writeArray,
        sampsPerChanWritten,
        reserved
    ));
}

x::errors::Error SugaredAPI::WriteDigitalLines(
    TaskHandle task,
    int32 numSampsPerChan,
    bool32 autoStart,
    float64 timeout,
    int32 dataLayout,
    const uInt8 writeArray[],
    int32 *sampsPerChanWritten,
    bool32 *reserved
) {
    return process_error(dmx->WriteDigitalLines(
        task,
        numSampsPerChan,
        autoStart,
        timeout,
        dataLayout,
        writeArray,
        sampsPerChanWritten,
        reserved
    ));
}

x::errors::Error SugaredAPI::SetReadOverWrite(TaskHandle taskHandle, int32 data) {
    return process_error(dmx->SetReadOverWrite(taskHandle, data));
}

x::errors::Error
SugaredAPI::GetReadTotalSampPerChanAcquired(TaskHandle taskHandle, uInt64 *data) {
    return process_error(dmx->GetReadTotalSampPerChanAcquired(taskHandle, data));
}

x::errors::Error SugaredAPI::CreateLinScale(
    const char scaleName[],
    float64 slope,
    float64 yIntercept,
    int32 preScaledUnits,
    const char customScaleName[]
) {
    return process_error(dmx->CreateLinScale(
        scaleName,
        slope,
        yIntercept,
        preScaledUnits,
        customScaleName
    ));
}

x::errors::Error SugaredAPI::CreateMapScale(
    const char scaleName[],
    float64 prescaledMin,
    float64 prescaledMax,
    float64 scaledMin,
    float64 scaledMax,
    int32 preScaledUnits,
    const char customScaleName[]
) {
    return process_error(dmx->CreateMapScale(
        scaleName,
        prescaledMin,
        prescaledMax,
        scaledMin,
        scaledMax,
        preScaledUnits,
        customScaleName
    ));
}

x::errors::Error SugaredAPI::CreateTableScale(
    const char scaleName[],
    const float64 prescaledVals[],
    uInt32 numPrescaledVals,
    const float64 scaledVals[],
    uInt32 numScaledVals,
    int32 preScaledUnits,
    const char customScaleName[]
) {
    return process_error(dmx->CreateTableScale(
        scaleName,
        prescaledVals,
        numPrescaledVals,
        scaledVals,
        numScaledVals,
        preScaledUnits,
        customScaleName
    ));
}

x::errors::Error SugaredAPI::CreateAIVoltageChan(
    TaskHandle task,
    const char physicalChannel[],
    const char nameToAssignToChannel[],
    int32 terminalConfig,
    float64 minVal,
    float64 maxVal,
    int32 units,
    const char customScaleName[]
) {
    return process_error(dmx->CreateAIVoltageChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        terminalConfig,
        minVal,
        maxVal,
        units,
        customScaleName
    ));
}

x::errors::Error SugaredAPI::CreateAOCurrentChan(
    TaskHandle task,
    const char physicalChannel[],
    const char nameToAssignToChannel[],
    float64 minVal,
    float64 maxVal,
    int32 units,
    const char customScaleName[]
) {
    return process_error(dmx->CreateAOCurrentChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        minVal,
        maxVal,
        units,
        customScaleName
    ));
}

x::errors::Error SugaredAPI::CreateAOFuncGenChan(
    TaskHandle task,
    const char physicalChannel[],
    const char nameToAssignToChannel[],
    int32 type,
    float64 freq,
    float64 amplitude,
    float64 offset
) {
    return process_error(dmx->CreateAOFuncGenChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        type,
        freq,
        amplitude,
        offset
    ));
}

x::errors::Error SugaredAPI::CreateAOVoltageChan(
    TaskHandle task,
    const char physicalChannel[],
    const char nameToAssignToChannel[],
    float64 minVal,
    float64 maxVal,
    int32 units,
    const char customScaleName[]
) {
    return process_error(dmx->CreateAOVoltageChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        minVal,
        maxVal,
        units,
        customScaleName
    ));
}

x::errors::Error SugaredAPI::CreatePolynomialScale(
    const char scaleName[],
    const float64 forwardCoeffs[],
    uInt32 numForwardCoeffs,
    const float64 reverseCoeffs[],
    uInt32 numReverseCoeffs,
    int32 preScaledUnits,
    const char customScaleName[]
) {
    return process_error(dmx->CreatePolynomialScale(
        scaleName,
        forwardCoeffs,
        numForwardCoeffs,
        reverseCoeffs,
        numReverseCoeffs,
        preScaledUnits,
        customScaleName
    ));
}

x::errors::Error SugaredAPI::CreateAIVelocityIEPEChan(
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
    return process_error(dmx->CreateAIVelocityIEPEChan(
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
    ));
}

x::errors::Error SugaredAPI::CreateTask(const char sessionName[], TaskHandle *task) {
    return process_error(dmx->CreateTask(sessionName, task));
}

x::errors::Error SugaredAPI::GetChanAttributeInt32(
    TaskHandle task,
    const char channel[],
    int32 attribute,
    int32 *value
) {
    return process_error(dmx->GetChanAttributeInt32(task, channel, attribute, value));
}

x::errors::Error SugaredAPI::GetDeviceAttributeDouble(
    const char deviceName[],
    int32 attribute,
    float64 *value
) {
    return process_error(dmx->GetDeviceAttributeDouble(deviceName, attribute, value));
}

x::errors::Error SugaredAPI::GetDeviceAttributeDoubleArray(
    const char deviceName[],
    int32 attribute,
    float64 value[],
    uInt32 size
) {
    return process_error(
        dmx->GetDeviceAttributeDoubleArray(deviceName, attribute, value, size)
    );
}

x::errors::Error SugaredAPI::GetDeviceAttributeInt32(
    const char deviceName[],
    int32 attribute,
    int32 *value
) {
    return process_error(dmx->GetDeviceAttributeInt32(deviceName, attribute, value));
}

x::errors::Error SugaredAPI::GetDeviceAttributeString(
    const char deviceName[],
    int32 attribute,
    char value[],
    uInt32 size
) {
    return process_error(
        dmx->GetDeviceAttributeString(deviceName, attribute, value, size)
    );
}

x::errors::Error
SugaredAPI::GetExtendedErrorInfo(char errorString[], uInt32 bufferSize) {
    return process_error(dmx->GetExtendedErrorInfo(errorString, bufferSize));
}

x::errors::Error SugaredAPI::GetPhysicalChanAttributeInt32(
    const char physicalChannel[],
    int32 attribute,
    int32 *value
) {
    return process_error(
        dmx->GetPhysicalChanAttributeInt32(physicalChannel, attribute, value)
    );
}

x::errors::Error SugaredAPI::GetPhysicalChanAttributeInt32Array(
    const char physicalChannel[],
    int32 attribute,
    int32 value[],
    uInt32 size
) {
    return process_error(
        dmx->GetPhysicalChanAttributeInt32Array(physicalChannel, attribute, value, size)
    );
}

x::errors::Error SugaredAPI::GetPhysicalChanAttributeUInt32(
    const char physicalChannel[],
    int32 attribute,
    uInt32 *value
) {
    return process_error(
        dmx->GetPhysicalChanAttributeUInt32(physicalChannel, attribute, value)
    );
}

x::errors::Error
SugaredAPI::GetTaskAttributeUInt32(TaskHandle task, int32 attribute, uInt32 *value) {
    return process_error(dmx->GetTaskAttributeUInt32(task, attribute, value));
}

x::errors::Error
SugaredAPI::GetTimingAttributeDouble(TaskHandle task, int32 attribute, float64 *value) {
    return process_error(dmx->GetTimingAttributeDouble(task, attribute, value));
}

x::errors::Error SugaredAPI::ReadAnalogF64(
    TaskHandle task,
    int32 numSampsPerChan,
    float64 timeout,
    int32 fillMode,
    float64 readArray[],
    uInt32 arraySizeInSamps,
    int32 *sampsPerChanRead,
    bool32 *reserved
) {
    return process_error(dmx->ReadAnalogF64(
        task,
        numSampsPerChan,
        timeout,
        fillMode,
        readArray,
        arraySizeInSamps,
        sampsPerChanRead,
        reserved
    ));
}

x::errors::Error SugaredAPI::ReadCounterF64(
    TaskHandle task,
    int32 numSampsPerChan,
    float64 timeout,
    float64 readArray[],
    uInt32 arraySizeInSamps,
    int32 *sampsPerChanRead,
    bool32 *reserved
) {
    return process_error(dmx->ReadCounterF64(
        task,
        numSampsPerChan,
        timeout,
        readArray,
        arraySizeInSamps,
        sampsPerChanRead,
        reserved
    ));
}

x::errors::Error SugaredAPI::ReadDigitalLines(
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
    return process_error(dmx->ReadDigitalLines(
        task,
        numSampsPerChan,
        timeout,
        fillMode,
        readArray,
        arraySizeInBytes,
        sampsPerChanRead,
        numBytesPerSamp,
        reserved
    ));
}

x::errors::Error SugaredAPI::SetChanAttributeString(
    TaskHandle task,
    const char channel[],
    int32 attribute,
    const char value[]
) {
    return process_error(dmx->SetChanAttributeString(task, channel, attribute, value));
}

x::errors::Error
SugaredAPI::SetReadAttributeBool(TaskHandle task, int32 attribute, bool32 value) {
    return process_error(dmx->SetReadAttributeBool(task, attribute, value));
}

x::errors::Error SugaredAPI::CreateCIAngEncoderChan(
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
    return process_error(dmx->CreateCIAngEncoderChan(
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
    ));
}

x::errors::Error SugaredAPI::CreateCIAngVelocityChan(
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
    return process_error(dmx->CreateCIAngVelocityChan(
        task,
        counter,
        nameToAssignToChannel,
        minVal,
        maxVal,
        decodingType,
        units,
        pulsesPerRev,
        customScaleName
    ));
}

x::errors::Error SugaredAPI::CreateCICountEdgesChan(
    TaskHandle task,
    const char counter[],
    const char nameToAssignToChannel[],
    int32 edge,
    uInt32 initialCount,
    int32 countDirection
) {
    return process_error(dmx->CreateCICountEdgesChan(
        task,
        counter,
        nameToAssignToChannel,
        edge,
        initialCount,
        countDirection
    ));
}

x::errors::Error SugaredAPI::CreateCIDutyCycleChan(
    TaskHandle task,
    const char counter[],
    const char nameToAssignToChannel[],
    float64 minFreq,
    float64 maxFreq,
    int32 edge,
    const char customScaleName[]
) {
    return process_error(dmx->CreateCIDutyCycleChan(
        task,
        counter,
        nameToAssignToChannel,
        minFreq,
        maxFreq,
        edge,
        customScaleName
    ));
}

x::errors::Error SugaredAPI::CreateCIFreqChan(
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
    return process_error(dmx->CreateCIFreqChan(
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
    ));
}

x::errors::Error SugaredAPI::CreateCILinEncoderChan(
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
    return process_error(dmx->CreateCILinEncoderChan(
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
    ));
}

x::errors::Error SugaredAPI::CreateCILinVelocityChan(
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
    return process_error(dmx->CreateCILinVelocityChan(
        task,
        counter,
        nameToAssignToChannel,
        minVal,
        maxVal,
        decodingType,
        units,
        distPerPulse,
        customScaleName
    ));
}

x::errors::Error SugaredAPI::CreateCIPeriodChan(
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
    return process_error(dmx->CreateCIPeriodChan(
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
    ));
}

x::errors::Error SugaredAPI::CreateCIPulseWidthChan(
    TaskHandle task,
    const char counter[],
    const char nameToAssignToChannel[],
    float64 minVal,
    float64 maxVal,
    int32 units,
    int32 startingEdge,
    const char customScaleName[]
) {
    return process_error(dmx->CreateCIPulseWidthChan(
        task,
        counter,
        nameToAssignToChannel,
        minVal,
        maxVal,
        units,
        startingEdge,
        customScaleName
    ));
}

x::errors::Error SugaredAPI::CreateCISemiPeriodChan(
    TaskHandle task,
    const char counter[],
    const char nameToAssignToChannel[],
    float64 minVal,
    float64 maxVal,
    int32 units,
    const char customScaleName[]
) {
    return process_error(dmx->CreateCISemiPeriodChan(
        task,
        counter,
        nameToAssignToChannel,
        minVal,
        maxVal,
        units,
        customScaleName
    ));
}

x::errors::Error SugaredAPI::CreateCITwoEdgeSepChan(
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
    return process_error(dmx->CreateCITwoEdgeSepChan(
        task,
        counter,
        nameToAssignToChannel,
        minVal,
        maxVal,
        units,
        firstEdge,
        secondEdge,
        customScaleName
    ));
}

x::errors::Error SugaredAPI::CreateDIChan(
    TaskHandle task,
    const char lines[],
    const char nameToAssignToLines[],
    int32 lineGrouping
) {
    return process_error(
        dmx->CreateDIChan(task, lines, nameToAssignToLines, lineGrouping)
    );
}

x::errors::Error SugaredAPI::CreateDOChan(
    TaskHandle task,
    const char lines[],
    const char nameToAssignToLines[],
    int32 lineGrouping
) {
    return process_error(
        dmx->CreateDOChan(task, lines, nameToAssignToLines, lineGrouping)
    );
}

x::errors::Error SugaredAPI::CreateAIVoltageChanWithExcit(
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
    return process_error(dmx->CreateAIVoltageChanWithExcit(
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
    ));
}

x::errors::Error SugaredAPI::CreateAIVoltageRMSChan(
    TaskHandle task,
    const char physicalChannel[],
    const char nameToAssignToChannel[],
    int32 terminalConfig,
    float64 minVal,
    float64 maxVal,
    int32 units,
    const char customScaleName[]
) {
    return process_error(dmx->CreateAIVoltageRMSChan(
        task,
        physicalChannel,
        nameToAssignToChannel,
        terminalConfig,
        minVal,
        maxVal,
        units,
        customScaleName
    ));
}

std::pair<std::string, x::errors::Error>
SugaredAPI::GetDeviceAttributeString(const char deviceName[], const int32 attribute) {
    auto [buf, err] = read_sized<char>(this->dmx, [&](char value[], const uInt32 size) {
        return this->dmx->GetDeviceAttributeString(deviceName, attribute, value, size);
    });
    if (err) return {"", err};
    return {std::string(buf.begin(), std::ranges::find(buf, '\0')), x::errors::NIL};
}

std::pair<std::vector<float64>, x::errors::Error>
SugaredAPI::GetDeviceAttributeDoubleArray(
    const char deviceName[],
    const int32 attribute
) {
    return read_sized<float64>(this->dmx, [&](float64 value[], const uInt32 size) {
        return this->dmx
            ->GetDeviceAttributeDoubleArray(deviceName, attribute, value, size);
    });
}

std::pair<std::vector<int32>, x::errors::Error>
SugaredAPI::GetPhysicalChanAttributeInt32Array(
    const char physicalChannel[],
    const int32 attribute
) {
    return read_sized<int32>(this->dmx, [&](int32 value[], const uInt32 size) {
        return this->dmx->GetPhysicalChanAttributeInt32Array(
            physicalChannel,
            attribute,
            value,
            size
        );
    });
}
}
