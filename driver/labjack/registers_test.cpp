// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "driver/labjack/registers.h"

namespace driver::labjack {
/// @brief it should name each register that changes the device, also by its alternate
/// name.
TEST(ChangesDevice, NamesDeviceRegisters) {
    for (const auto *port: {
             "CALIBRATION_SOURCE",
             "CLEANSE",
             "DEVICE_NAME_DEFAULT",
             "ETHERNET_APPLY_SETTINGS",
             "FILE_IO_DELETE",
             "FILE_IO_NAME_WRITE",
             "INTERNAL_FLASH_ERASE",
             "IO_CONFIG_SET_DEFAULT_TO_CURRENT",
             "LUA_LOAD_SAVED",
             "LUA_RUN_DEFAULT",
             "POWER_LED",
             "RTC_SET_TIME_S",
             "SNTP_UPDATE_INTERVAL",
             "STREAM_ENABLE",
             "STREAM_OPTIONS",
             "STREAM_OUT0_BUFFER_SIZE",
             "SYSTEM_REBOOT",
             "WAIT_US_BLOCKING",
             "WATCHDOG_ENABLE_DEFAULT",
             "WIFI_APPLY_SETTINGS",
         })
        EXPECT_TRUE(changes_device(port)) << port;
}

/// @brief it should read a name as LJM does, in any case and with spaces and quotes
/// around it.
TEST(ChangesDevice, ReadsNamesAsLJM) {
    for (const auto *port: {
             "power_led",
             "Power_LED",
             " POWER_LED ",
             "\t\n\v\f\rPOWER_LED",
             "\"POWER_LED\"",
             "'POWER_LED'",
         })
        EXPECT_TRUE(changes_device(port)) << port;
}

/// @brief it should not name an output, a register that sets one, or a register that a
/// task may write on purpose.
TEST(ChangesDevice, LeavesOutputs) {
    for (const auto *port: {
             "",
             " ",
             "DAC0",
             "DAC1_BINARY",
             "DAC1_FREQUENCY_OUT_ENABLE",
             "DIO4",
             "DIO4_EF_CONFIG_A",
             "DIO_STATE",
             "FIO4",
             "LUA_IO0_READ",
             "LUA_RUN",
             "MIO2",
             "TDAC0",
             "USER_RAM0_F32",
             "WATCHDOG_STRICT_CLEAR",
             "lua_run",
         })
        EXPECT_FALSE(changes_device(port)) << port;
}
}
