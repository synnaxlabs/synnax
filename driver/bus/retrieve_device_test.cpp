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

#include "client/cpp/testutil/testutil.h"
#include "client/cpp/udp/json.gen.h"
#include "client/cpp/udp/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/bus/device.h"

namespace driver::bus {
namespace {
/// @brief RetrieveDevice retrieves devices with UDP properties from a live Core.
class RetrieveDevice : public ::testing::Test {
protected:
    synnax::Synnax client = new_test_client();

    /// @returns a device named boiler of make with properties that it creates.
    [[nodiscard]] synnax::device::Device
    create(const x::json::json &properties, const std::string &make = "udp") const {
        const auto rack = ASSERT_NIL_P(this->client.racks.create("udp_retrieve"));
        synnax::device::Device dev{
            .key = make_unique_channel_name("udp_device"),
            .rack = rack.key,
            .location = "socket",
            .make = make,
            .model = "udp",
            .name = "boiler",
        };
        dev.properties = properties;
        EXPECT_NIL(this->client.devices.create(dev));
        return dev;
    }
};
}

/// @brief it should return the key, the name, and the properties of a device.
TEST_F(RetrieveDevice, ReturnsKeyNameAndProperties) {
    synnax::udp::Properties props;
    props.local_address = "127.0.0.1";
    props.local_port = 5032;
    const auto dev = this->create(props.to_json());
    const auto got = ASSERT_NIL_P(
        retrieve_device<synnax::udp::Properties>(this->client.devices, dev.key)
    );
    EXPECT_EQ(got.key, dev.key);
    EXPECT_EQ(got.name, "boiler");
    EXPECT_EQ(got.props.local_address, "127.0.0.1");
    EXPECT_EQ(got.props.local_port, 5032);
}

/// @brief it should fail on a device of another make whose properties are not UDP
/// properties.
TEST_F(RetrieveDevice, FailsOnInvalidProperties) {
    const auto dev = this->create(x::json::json{{"local_port", "twelve"}}, "labjack");
    ASSERT_OCCURRED_AS_P(
        retrieve_device<synnax::udp::Properties>(this->client.devices, dev.key),
        x::errors::VALIDATION
    );
}
}
