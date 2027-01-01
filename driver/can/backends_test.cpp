// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>

#include "gtest/gtest.h"

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/can/adapter.h"
#include "driver/can/backends.h"
#include "driver/can/port.h"
#include "driver/can/testutil.h"
#include "driver/transport/errors.h"

namespace driver::can {
namespace {
const synnax::can::bus::KvaserAdapter LEAF{.ean = "73-30130-01424-4", .serial = 21728};
const synnax::can::bus::GsUSBAdapter CANABLE{.serial = "0042002F3033510D35323839"};

/// @brief BackendsTest has the Kvaser and the gs_usb backend of a Windows host.
class BackendsTest : public ::testing::Test {
protected:
    std::shared_ptr<testutil::Backend> kvaser = std::make_shared<testutil::Backend>();
    std::shared_ptr<testutil::Backend> gs_usb = std::make_shared<testutil::Backend>();
    Backends backends{
        {
            {synnax::can::bus::BACKEND_KVASER, this->kvaser},
            {synnax::can::bus::BACKEND_GS_USB, this->gs_usb},
        },
        "Kvaser and gs_usb adapters",
    };
};
}

/// @brief it should list the interfaces of every backend.
TEST_F(BackendsTest, ListsInterfacesOfEveryBackend) {
    this->kvaser->set_listing({.interfaces = {{.adapter = LEAF}}});
    this->gs_usb->set_listing({.interfaces = {{.adapter = CANABLE}}});
    const auto [found, failures] = this->backends.list();
    ASSERT_EQ(found.size(), 2U);
    EXPECT_EQ(describe(found[0].adapter), describe(CANABLE));
    EXPECT_EQ(describe(found[1].adapter), describe(LEAF));
    EXPECT_TRUE(failures.empty());
}

/// @brief it should list the interfaces of a backend beside the failure of another one.
TEST_F(BackendsTest, ListsInterfacesWhenOneBackendFails) {
    this->kvaser->set_listing({
        .failures = {{
            .backend = synnax::can::bus::BACKEND_KVASER,
            .error = x::errors::Error(transport::CRITICAL_ERROR, "CANlib is missing."),
        }},
    });
    this->gs_usb->set_listing({.interfaces = {{.adapter = CANABLE}}});
    const auto [found, failures] = this->backends.list();
    ASSERT_EQ(found.size(), 1U);
    EXPECT_EQ(describe(found[0].adapter), describe(CANABLE));
    ASSERT_EQ(failures.size(), 1U);
    EXPECT_EQ(failures[0].backend, synnax::can::bus::BACKEND_KVASER);
    EXPECT_EQ(failures[0].error.data(), "CANlib is missing.");
}

/// @brief it should open a bus with the backend of its adapter only.
TEST_F(BackendsTest, OpensBusWithBackendOfItsAdapter) {
    synnax::can::bus::Bus bus;
    bus.adapter = CANABLE;
    ASSERT_NIL_P(this->backends.open(bus, {}));
    EXPECT_EQ(this->gs_usb->opens(), 1U);
    EXPECT_EQ(this->kvaser->opens(), 0U);
}

/// @brief it should verify a bus with the backend of its adapter only.
TEST_F(BackendsTest, VerifiesBusWithBackendOfItsAdapter) {
    synnax::can::bus::Bus bus;
    bus.adapter = CANABLE;
    this->kvaser->fail_verify(transport::CRITICAL_ERROR);
    ASSERT_NIL(this->backends.verify(bus));
    this->gs_usb->fail_verify(MISSING_ERROR);
    ASSERT_OCCURRED_AS(this->backends.verify(bus), MISSING_ERROR);
}

/// @brief it should refuse a bus whose adapter none of its backends opens.
TEST_F(BackendsTest, RefusesAdapterOfNoBackend) {
    synnax::can::bus::Bus bus;
    bus.adapter = synnax::can::bus::SocketcanAdapter{.interface = "can0"};
    const auto [port, err] = this->backends.open(bus, {});
    EXPECT_EQ(port, nullptr);
    ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
    EXPECT_EQ(
        err.data(),
        "This Driver opens Kvaser and gs_usb adapters, but the bus uses can0. Edit the "
        "bus, and pick an interface that this Driver finds."
    );
    const auto verify_err = this->backends.verify(bus);
    ASSERT_OCCURRED_AS(verify_err, transport::CONFIG_ERROR);
    EXPECT_EQ(verify_err.data(), err.data());
}
}
