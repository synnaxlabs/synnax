// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstddef>
#include <cstdint>
#include <functional>
#include <memory>
#include <string>
#include <utility>

#include "x/cpp/errors/errors.h"

#include "driver/errors/errors.h"

namespace driver::can::canlib {
/// @brief Handle is an open handle of a CANlib channel, or a Status below zero.
using Handle = int;
/// @brief Status is the result of a call to CANlib: 0, or an error below zero.
using Status = int;

/// @brief STATUS_NO_MESSAGE is a read that finds no message (canERR_NOMSG).
constexpr Status STATUS_NO_MESSAGE = -2;
/// @brief STATUS_NO_CHANNELS is an open of a channel that another program keeps for
/// itself (canERR_NOCHANNELS).
constexpr Status STATUS_NO_CHANNELS = -5;
/// @brief STATUS_QUEUE_FULL is a send to a full queue (canERR_TXBUFOFL).
constexpr Status STATUS_QUEUE_FULL = -13;
/// @brief STATUS_NOT_SUPPORTED is a call that the adapter does not support
/// (canERR_NOT_SUPPORTED).
constexpr Status STATUS_NOT_SUPPORTED = -19;
/// @brief STATUS_NOT_IMPLEMENTED is a call that the driver of the adapter does not
/// implement (canERR_NOT_IMPLEMENTED).
constexpr Status STATUS_NOT_IMPLEMENTED = -32;

/// @brief OPEN_ACCEPT_VIRTUAL opens virtual channels too (canOPEN_ACCEPT_VIRTUAL).
constexpr int OPEN_ACCEPT_VIRTUAL = 0x20;
/// @brief OPEN_REQUIRE_INIT_ACCESS fails the open when another handle can set the
/// bitrate of the channel (canOPEN_REQUIRE_INIT_ACCESS).
constexpr int OPEN_REQUIRE_INIT_ACCESS = 0x80;
/// @brief OPEN_NO_INIT_ACCESS opens a handle that cannot set the bitrate of the channel
/// (canOPEN_NO_INIT_ACCESS).
constexpr int OPEN_NO_INIT_ACCESS = 0x100;
/// @brief OPEN_CAN_FD opens a channel for CAN FD frames (canOPEN_CAN_FD).
constexpr int OPEN_CAN_FD = 0x400;

/// @brief ITEM_CAPABILITIES is the CAP_ flags of a channel, 4 bytes
/// (canCHANNELDATA_CHANNEL_CAP).
constexpr int ITEM_CAPABILITIES = 1;
/// @brief ITEM_FLAGS is the state of a channel, 4 bytes
/// (canCHANNELDATA_CHANNEL_FLAGS).
constexpr int ITEM_FLAGS = 3;
/// @brief ITEM_NUMBER is the number of a channel on its adapter from 0, 4 bytes
/// (canCHANNELDATA_CHAN_NO_ON_CARD).
constexpr int ITEM_NUMBER = 6;
/// @brief ITEM_SERIAL is the serial number of the adapter, 8 bytes, or 0 when it has
/// none (canCHANNELDATA_CARD_SERIAL_NO).
constexpr int ITEM_SERIAL = 7;
/// @brief ITEM_EAN is the EAN of the adapter, 16 decimal digits of 4 bits each with the
/// last digit first (canCHANNELDATA_CARD_UPC_NO).
constexpr int ITEM_EAN = 11;
/// @brief ITEM_PRODUCT is the product name of the adapter, a C string
/// (canCHANNELDATA_DEVDESCR_ASCII).
constexpr int ITEM_PRODUCT = 26;

/// @brief CAP_BUS_STATISTICS is a channel that measures its bus load
/// (canCHANNEL_CAP_BUS_STATISTICS).
constexpr std::uint32_t CAP_BUS_STATISTICS = 0x2;
/// @brief CAP_ERROR_COUNTERS is a channel that gives its error counters
/// (canCHANNEL_CAP_ERROR_COUNTERS).
constexpr std::uint32_t CAP_ERROR_COUNTERS = 0x4;
/// @brief CAP_CAN_FD is a channel that carries CAN FD frames (canCHANNEL_CAP_CAN_FD).
constexpr std::uint32_t CAP_CAN_FD = 0x80000;
/// @brief CAP_SILENT is a channel with a listen-only mode
/// (canCHANNEL_CAP_SILENT_MODE).
constexpr std::uint32_t CAP_SILENT = 0x200000;

/// @brief FLAG_ON_BUS is a channel that some handle of some program has on the bus
/// (canCHANNEL_IS_OPEN).
constexpr std::uint32_t FLAG_ON_BUS = 0x2;
/// @brief FLAG_CAN_FD is a channel that some program opened for CAN FD. A channel
/// without it takes CAN FD frames and loses them (canCHANNEL_IS_CANFD).
constexpr std::uint32_t FLAG_CAN_FD = 0x4;

/// @brief CONTROL_TIMER_SCALE sets the unit of the times of a handle, in microseconds
/// as 4 bytes (canIOCTL_SET_TIMER_SCALE).
constexpr std::uint32_t CONTROL_TIMER_SCALE = 6;
/// @brief CONTROL_FLUSH_SENDS drops the frames that wait to be sent on the channel of a
/// handle (canIOCTL_FLUSH_TX_BUFFER).
constexpr std::uint32_t CONTROL_FLUSH_SENDS = 11;
/// @brief CONTROL_QUEUE_SIZE sets the number of messages that the receive queue of a
/// handle holds, as 4 bytes (canIOCTL_SET_RX_QUEUE_SIZE).
constexpr std::uint32_t CONTROL_QUEUE_SIZE = 27;
/// @brief CONTROL_RESET_CLOCK sets whether a channel starts its clock again when a
/// handle goes on the bus, as 4 bytes (canIOCTL_SET_BUSON_TIME_AUTO_RESET).
constexpr std::uint32_t CONTROL_RESET_CLOCK = 30;

/// @brief MODE_SILENT is a controller that never sends or acknowledges a frame
/// (canDRIVER_SILENT).
constexpr std::uint32_t MODE_SILENT = 1;
/// @brief MODE_NORMAL is a controller that sends and acknowledges frames
/// (canDRIVER_NORMAL).
constexpr std::uint32_t MODE_NORMAL = 4;

/// @brief MESSAGE_REMOTE is a remote frame (canMSG_RTR).
constexpr std::uint32_t MESSAGE_REMOTE = 0x1;
/// @brief MESSAGE_STANDARD is a frame with an 11-bit identifier (canMSG_STD).
constexpr std::uint32_t MESSAGE_STANDARD = 0x2;
/// @brief MESSAGE_EXTENDED is a frame with a 29-bit identifier (canMSG_EXT).
constexpr std::uint32_t MESSAGE_EXTENDED = 0x4;
/// @brief MESSAGE_ERROR_FRAME is an error frame, whose identifier, length, and data are
/// undefined (canMSG_ERROR_FRAME).
constexpr std::uint32_t MESSAGE_ERROR_FRAME = 0x20;
/// @brief MESSAGE_HARDWARE_OVERRUN is a message after the adapter lost one or more, or
/// after the receive queue of the handle did (canMSGERR_HW_OVERRUN).
constexpr std::uint32_t MESSAGE_HARDWARE_OVERRUN = 0x200;
/// @brief MESSAGE_SOFTWARE_OVERRUN is a message after the receive queue of the handle
/// lost one or more (canMSGERR_SW_OVERRUN).
constexpr std::uint32_t MESSAGE_SOFTWARE_OVERRUN = 0x400;
/// @brief MESSAGE_FD is a CAN FD frame (canFDMSG_FDF).
constexpr std::uint32_t MESSAGE_FD = 0x10000;
/// @brief MESSAGE_BITRATE_SWITCH is a CAN FD frame with its payload at the data bitrate
/// (canFDMSG_BRS).
constexpr std::uint32_t MESSAGE_BITRATE_SWITCH = 0x20000;

/// @brief CHIP_ERROR_PASSIVE is a controller that is error passive
/// (canSTAT_ERROR_PASSIVE).
constexpr std::uint32_t CHIP_ERROR_PASSIVE = 0x1;
/// @brief CHIP_BUS_OFF is a controller that is bus-off (canSTAT_BUS_OFF).
constexpr std::uint32_t CHIP_BUS_OFF = 0x2;
/// @brief CHIP_ERROR_WARNING is a controller with many errors (canSTAT_ERROR_WARNING).
constexpr std::uint32_t CHIP_ERROR_WARNING = 0x4;

/// @brief NOTIFY_STATUS asks CANlib to call back at each change of the state of the
/// controller (canNOTIFY_STATUS).
constexpr std::uint32_t NOTIFY_STATUS = 0x8;

/// @brief Notify is a function that CANlib calls on a thread of its own when an event
/// of the NOTIFY_ flags happens on handle, with the context of its caller
/// (kvCallback_t).
using Notify = void (*)(Handle handle, void *context, std::uint32_t event);

/// @brief Statistics are the counts of a channel since it went on the bus, in the
/// layout of canBusStatistics on Windows.
struct Statistics {
    std::uint32_t standard_data = 0;
    std::uint32_t standard_remote = 0;
    std::uint32_t extended_data = 0;
    std::uint32_t extended_remote = 0;
    std::uint32_t error_frames = 0;
    /// @brief bus_load is the part of the bus time that frames use, in hundredths of a
    /// percent.
    std::uint32_t bus_load = 0;
    std::uint32_t overruns = 0;
};

/// @brief API holds the functions of Kvaser's CANlib that the Driver calls. Specs
/// replace them with a fake. Each one takes the parameters of the CANlib function that
/// its comment names, with the integer sizes that they have on Windows.
struct API {
    /// @brief canEnumHardwareEx
    std::function<Status(int *)> enumerate;
    /// @brief canGetChannelData
    std::function<Status(int, int, void *, std::size_t)> channel_data;
    /// @brief canGetHandleData
    std::function<Status(Handle, int, void *, std::size_t)> handle_data;
    /// @brief canOpenChannel
    std::function<Handle(int, int)> open;
    /// @brief canClose
    std::function<Status(Handle)> close;
    /// @brief canIoCtl
    std::function<Status(Handle, std::uint32_t, void *, std::uint32_t)> control;
    /// @brief canBusOn
    std::function<Status(Handle)> bus_on;
    /// @brief canBusOff
    std::function<Status(Handle)> bus_off;
    /// @brief canSetBusParams
    std::function<Status(
        Handle,
        std::int32_t,
        std::uint32_t,
        std::uint32_t,
        std::uint32_t,
        std::uint32_t,
        std::uint32_t
    )>
        set_bus_params;
    /// @brief canSetBusParamsFd
    std::function<
        Status(Handle, std::int32_t, std::uint32_t, std::uint32_t, std::uint32_t)>
        set_bus_params_fd;
    /// @brief canSetBitrate
    std::function<Status(Handle, std::int32_t)> set_bitrate;
    /// @brief canGetBusParams
    std::function<Status(
        Handle,
        std::int32_t *,
        std::uint32_t *,
        std::uint32_t *,
        std::uint32_t *,
        std::uint32_t *,
        std::uint32_t *
    )>
        get_bus_params;
    /// @brief canGetBusParamsFd
    std::function<Status(
        Handle,
        std::int32_t *,
        std::uint32_t *,
        std::uint32_t *,
        std::uint32_t *
    )>
        get_bus_params_fd;
    /// @brief canSetBusOutputControl
    std::function<Status(Handle, std::uint32_t)> set_mode;
    /// @brief canGetBusOutputControl
    std::function<Status(Handle, std::uint32_t *)> get_mode;
    /// @brief canSetAcceptanceFilter
    std::function<Status(Handle, std::uint32_t, std::uint32_t, int)> set_filter;
    /// @brief canReadWait
    std::function<Status(
        Handle,
        std::int32_t *,
        void *,
        std::uint32_t *,
        std::uint32_t *,
        std::uint32_t *,
        std::uint32_t
    )>
        read_wait;
    /// @brief canRead
    std::function<Status(
        Handle,
        std::int32_t *,
        void *,
        std::uint32_t *,
        std::uint32_t *,
        std::uint32_t *
    )>
        read;
    /// @brief canWrite
    std::function<Status(Handle, std::int32_t, void *, std::uint32_t, std::uint32_t)>
        write;
    /// @brief canRequestChipStatus
    std::function<Status(Handle)> request_chip_status;
    /// @brief canReadStatus
    std::function<Status(Handle, std::uint32_t *)> read_status;
    /// @brief canReadErrorCounters
    std::function<Status(Handle, std::uint32_t *, std::uint32_t *, std::uint32_t *)>
        read_error_counters;
    /// @brief canRequestBusStatistics
    std::function<Status(Handle)> request_statistics;
    /// @brief canGetBusStatistics
    std::function<Status(Handle, Statistics *, std::size_t)> get_statistics;
    /// @brief canGetErrorText
    std::function<Status(Status, char *, std::uint32_t)> error_text;
    /// @brief kvSetNotifyCallback. A null Notify stops the calls, but CANlib on Windows
    /// does not say that it waits for a call that runs.
    std::function<Status(Handle, Notify, void *, std::uint32_t)> set_notify;
};

/// @brief LIBRARY_NAME is the library that the Kvaser driver installs on 32-bit and
/// 64-bit Windows.
inline const std::string LIBRARY_NAME = "canlib32.dll";

/// @brief LIBRARY_INFO tells a user where to get LIBRARY_NAME.
inline const LibraryInfo LIBRARY_INFO = {
    .name = "Kvaser CANlib",
    .url = "https://kvaser.com/downloads",
    .lazy = true,
};

/// @brief loads and initializes CANlib.
/// @returns driver::errors::missing_lib when the host has no library, and
/// x::lib::LOAD_ERROR when the library is too old for the Driver.
std::pair<std::shared_ptr<API>, x::errors::Error>
load(const std::string &library = LIBRARY_NAME);
}
