// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <optional>
#include <string>

#include "gtest/gtest.h"

#include "driver/can/gs_usb/instance.h"

namespace driver::can::gs_usb {
/// @brief it should read the identifiers and the serial number of a USB device.
TEST(InstanceTest, ReadsSerialNumberOfDevice) {
    const auto got = parse_instance(
        R"(USB\VID_1D50&PID_606F\0042002F3033510D35323839)"
    );
    ASSERT_TRUE(got.has_value());
    const auto &i = got.value();
    EXPECT_EQ(i.vendor, 0x1D50);
    EXPECT_EQ(i.product, 0x606F);
    EXPECT_EQ(i.interface_number, std::nullopt);
    EXPECT_EQ(i.serial, "0042002F3033510D35323839");
    EXPECT_TRUE(i.speaks_gs_usb());
}

/// @brief it should give no serial number for an identifier that Windows made, as for a
/// part of a composite device.
TEST(InstanceTest, LeavesOutIdentifierThatWindowsMade) {
    const auto got = parse_instance(R"(USB\VID_1D50&PID_606F&MI_00\7&2F1B7C5E&0&0000)");
    ASSERT_TRUE(got.has_value());
    const auto &i = got.value();
    EXPECT_EQ(i.interface_number, 0);
    EXPECT_EQ(i.serial, std::nullopt);
    EXPECT_TRUE(i.speaks_gs_usb());
}

/// @brief it should leave out the firmware update interface of an adapter, and other
/// USB devices.
TEST(InstanceTest, LeavesOutOtherDevices) {
    for (const std::string id: {
             R"(USB\VID_1D50&PID_606F&MI_01\7&2F1B7C5E&0&0001)",
             R"(USB\VID_0BFD&PID_0117\014244-21728)",
             R"(USB\VID_606F&PID_1D50\1)",
         }) {
        const auto got = parse_instance(id);
        ASSERT_TRUE(got.has_value()) << id;
        EXPECT_FALSE(got.value().speaks_gs_usb()) << id;
    }
}

/// @brief it should refuse an identifier of another form.
TEST(InstanceTest, RefusesOtherForms) {
    for (const std::string id: {
             R"()",
             R"(USB\)",
             R"(USB\VID_1D50&PID_606F)",
             R"(USB\ROOT_HUB30\4&1C6F2E0A&0&0)",
             R"(USB\VID_1D50&PID_60\1)",
             R"(USB\VID_1D5G&PID_606F\1)",
             R"(PCI\VID_1D50&PID_606F\1)",
         })
        EXPECT_EQ(parse_instance(id).has_value(), false) << id;
}
}
