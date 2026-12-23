// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/can/adapter.h"
#include "driver/transport/errors.h"

namespace driver::can {
/// @brief it should name a SocketCAN adapter by its network interface.
TEST(DescribeTest, NamesNetworkInterface) {
    EXPECT_EQ(
        describe(synnax::can::bus::SocketcanAdapter{.interface = "can0"}),
        "can0"
    );
}

/// @brief it should name a Kvaser adapter by the numbers on its label, with its first
/// interface as 1.
TEST(DescribeTest, NamesKvaserAdapterByItsLabel) {
    EXPECT_EQ(
        describe(
            synnax::can::bus::KvaserAdapter{
                .ean = "73-30130-01424-4",
                .serial = 21728,
                .interface = 1,
            }
        ),
        "Kvaser 73-30130-01424-4 SN 21728 CH 2"
    );
}

/// @brief it should leave out the serial number of a Kvaser adapter that has none.
TEST(DescribeTest, LeavesOutMissingSerialNumber) {
    EXPECT_EQ(
        describe(synnax::can::bus::KvaserAdapter{.ean = "00-00000-00000-0"}),
        "Kvaser 00-00000-00000-0 CH 1"
    );
}

/// @brief it should name a gs_usb adapter by its serial number and the number of its
/// interface from 1.
TEST(DescribeTest, NamesGsUSBAdapterByItsSerialNumber) {
    EXPECT_EQ(
        describe(
            synnax::can::bus::GsUSBAdapter{
                .serial = "0042002F3033510D35323839",
                .interface = 1,
            }
        ),
        "gs_usb SN 0042002F3033510D35323839 CH 2"
    );
}

/// @brief it should give the key of the backend that opens each kind of adapter.
TEST(BackendOfTest, GivesKeyOfEachBackend) {
    EXPECT_EQ(backend_of(synnax::can::bus::SocketcanAdapter{}), "socketcan");
    EXPECT_EQ(backend_of(synnax::can::bus::KvaserAdapter{}), "kvaser");
    EXPECT_EQ(backend_of(synnax::can::bus::GsUSBAdapter{}), "gs_usb");
}

/// @brief it should name what the Driver opens and the adapter of the bus.
TEST(WrongBackendTest, NamesBothAdapters) {
    synnax::can::bus::Bus bus;
    bus.adapter = synnax::can::bus::SocketcanAdapter{.interface = "can0"};
    const auto err = wrong_backend(bus, "Kvaser adapters");
    ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
    EXPECT_EQ(
        err.data(),
        "This Driver opens Kvaser adapters, but the bus uses can0. Edit the bus, and "
        "pick an interface that this Driver finds."
    );
}
}
