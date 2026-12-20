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

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/can/link.h"
#include "driver/can/port.h"
#include "driver/transport/errors.h"

namespace driver::can {
namespace {
/// @returns a classic CAN device on can0 at 500 kbit/s.
synnax::can::bus::Bus props() {
    synnax::can::bus::Bus p;
    p.adapter = synnax::can::bus::SocketcanAdapter{.interface = "can0"};
    return p;
}

/// @returns a CAN interface that is up with the settings of props.
Link link() {
    return Link{
        .index = 3,
        .can = true,
        .kind = "can",
        .up = true,
        .mtu = 16,
        .bitrate = 500000,
    };
}

/// @returns a virtual CAN interface that is up.
Link vcan() {
    auto l = link();
    l.kind = "vcan";
    l.bitrate = std::nullopt;
    return l;
}

/// @brief expects check of l and p to fail as type with text.
void assert_check(
    const std::optional<Link> &l,
    const synnax::can::bus::Bus &p,
    const x::errors::Error &type,
    const std::string &text
) {
    const auto err = check(l, p);
    ASSERT_OCCURRED_AS(err, type);
    ASSERT_EQ(err.data(), text);
}
}

/// @brief it should pass an interface that is up with the settings of the bus.
TEST(Link, PassesInterfaceThatMatchesDevice) {
    ASSERT_NIL(check(link(), props()));
}

/// @brief it should name the interface and what to check when it does not exist.
TEST(Link, RefusesMissingInterface) {
    assert_check(
        std::nullopt,
        props(),
        MISSING_ERROR,
        "There is no network interface named can0. Check that the CAN adapter is "
        "plugged in and its kernel driver is loaded."
    );
}

/// @brief it should refuse an interface that is not a CAN interface.
TEST(Link, RefusesInterfaceThatIsNotCAN) {
    auto l = link();
    l.can = false;
    assert_check(l, props(), transport::CONFIG_ERROR, "can0 is not a CAN interface.");
}

/// @brief it should give the command that brings a down interface up with the
/// settings of the bus.
TEST(Link, RefusesDownInterfaceAsUnreachable) {
    auto l = link();
    l.up = false;
    auto p = props();
    p.fd = synnax::can::bus::FD{.data_bitrate = 4000000};
    p.listen_only = true;
    l.mtu = 72;
    l.listen_only = true;
    assert_check(
        l,
        p,
        transport::UNREACHABLE_ERROR,
        "can0 is down. To bring it up, run `ip link set can0 up type can bitrate "
        "500000 dbitrate 4000000 fd on listen-only on` as root."
    );
}

/// @brief it should give a command with no bitrate for a down virtual interface.
TEST(Link, RefusesDownVirtualInterfaceAsUnreachable) {
    auto l = vcan();
    l.up = false;
    assert_check(
        l,
        props(),
        transport::UNREACHABLE_ERROR,
        "can0 is down. To bring it up, run `ip link set can0 up` as root."
    );
}

/// @brief it should pass an interface that is bus-off, which the Driver restarts.
TEST(Link, PassesBusOffInterface) {
    auto l = link();
    l.state = ErrorState::BUS_OFF;
    ASSERT_NIL(check(l, props()));
}

/// @brief it should give the command that restarts an interface when the Driver has no
/// privilege to do it.
TEST(Link, GivesCommandWhenRestartIsRefused) {
    const auto err = restart_refused(props());
    ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
    ASSERT_EQ(
        err.data(),
        "The Driver cannot restart it without the `CAP_NET_ADMIN` capability. To "
        "restart it, run `ip link set can0 down && ip link set can0 up` as root."
    );
}

/// @brief it should refuse a CAN FD device on an interface that does not run CAN FD.
TEST(Link, RefusesFDDeviceOnClassicInterface) {
    auto p = props();
    p.fd = synnax::can::bus::FD{};
    assert_check(
        link(),
        p,
        transport::CONFIG_ERROR,
        "can0 does not run CAN FD, but the bus uses CAN FD. Turn off CAN FD on the "
        "bus, or run `ip link set can0 down && ip link set can0 up type can bitrate "
        "500000 dbitrate 2000000 fd on` as root."
    );
}

/// @brief it should give the MTU command for a CAN FD device on a classic virtual
/// interface.
TEST(Link, RefusesFDDeviceOnClassicVirtualInterface) {
    auto p = props();
    p.fd = synnax::can::bus::FD{};
    assert_check(
        vcan(),
        p,
        transport::CONFIG_ERROR,
        "can0 does not run CAN FD, but the bus uses CAN FD. Turn off CAN FD on the "
        "bus, or run `ip link set can0 down && ip link set can0 mtu 72 up` as root."
    );
}

/// @brief it should pass a virtual interface whatever bitrate the device sets.
TEST(Link, PassesVirtualInterfaceWithAnyBitrate) {
    auto p = props();
    p.bitrate = 125000;
    p.listen_only = true;
    ASSERT_NIL(check(vcan(), p));
}

/// @brief it should refuse an interface that runs at another bitrate.
TEST(Link, RefusesOtherBitrate) {
    auto l = link();
    l.bitrate = 250000;
    assert_check(
        l,
        props(),
        transport::CONFIG_ERROR,
        "can0 runs at 250000 bit/s, but the bus sets 500000 bit/s. Change the bitrate "
        "of the bus, or run `ip link set can0 down && ip link set can0 up type can "
        "bitrate 500000` as root."
    );
}

/// @brief it should refuse an interface whose CAN FD data phase runs at another
/// bitrate.
TEST(Link, RefusesOtherDataBitrate) {
    auto l = link();
    l.mtu = 72;
    l.data_bitrate = 1000000;
    auto p = props();
    p.fd = synnax::can::bus::FD{};
    assert_check(
        l,
        p,
        transport::CONFIG_ERROR,
        "can0 runs its CAN FD data phase at 1000000 bit/s, but the bus sets 2000000 "
        "bit/s. Change the data bitrate of the bus, or run `ip link set can0 down && "
        "ip link set can0 up type can bitrate 500000 dbitrate 2000000 fd on` as root."
    );
}

/// @brief it should pass an interface whose bitrates are off the device's by as much
/// as the kernel takes, as the kernel stores the bitrates that the controller clock
/// reaches.
TEST(Link, PassesBitratesTheKernelReaches) {
    auto l = link();
    l.mtu = 72;
    l.bitrate = 495000;
    l.data_bitrate = 2020000;
    auto p = props();
    p.fd = synnax::can::bus::FD{};
    ASSERT_NIL(check(l, p));
    l.bitrate = 474501;
    l.data_bitrate = 2101999;
    ASSERT_NIL(check(l, p));
}

/// @brief it should refuse an interface whose bitrate is further from the device's than
/// the kernel takes.
TEST(Link, RefusesBitratePastTheKernelError) {
    auto l = link();
    l.bitrate = 474500;
    assert_check(
        l,
        props(),
        transport::CONFIG_ERROR,
        "can0 runs at 474500 bit/s, but the bus sets 500000 bit/s. Change the bitrate "
        "of the bus, or run `ip link set can0 down && ip link set can0 up type can "
        "bitrate 500000` as root."
    );
}

/// @brief it should refuse an interface whose CAN FD data phase is further from the
/// device's data bitrate than the kernel takes.
TEST(Link, RefusesDataBitratePastTheKernelError) {
    auto l = link();
    l.mtu = 72;
    l.data_bitrate = 2102000;
    auto p = props();
    p.fd = synnax::can::bus::FD{};
    assert_check(
        l,
        p,
        transport::CONFIG_ERROR,
        "can0 runs its CAN FD data phase at 2102000 bit/s, but the bus sets 2000000 "
        "bit/s. Change the data bitrate of the bus, or run `ip link set can0 down && "
        "ip link set can0 up type can bitrate 500000 dbitrate 2000000 fd on` as root."
    );
}

/// @brief it should refuse a listen-only device on an interface that acknowledges
/// frames.
TEST(Link, RefusesListenOnlyDeviceOnInterfaceThatAcknowledges) {
    auto p = props();
    p.listen_only = true;
    assert_check(
        link(),
        p,
        transport::CONFIG_ERROR,
        "can0 is not in listen-only mode, so it acknowledges frames, but the bus is "
        "listen-only. Turn off listen-only on the bus, or run `ip link set can0 down "
        "&& ip link set can0 up type can bitrate 500000 listen-only on` as root."
    );
}

/// @brief it should refuse a device that sends on a listen-only interface.
TEST(Link, RefusesDeviceOnListenOnlyInterface) {
    auto l = link();
    l.listen_only = true;
    assert_check(
        l,
        props(),
        transport::CONFIG_ERROR,
        "can0 is in listen-only mode, so it cannot send or acknowledge frames. Make "
        "the bus listen-only, or run `ip link set can0 down && ip link set can0 up "
        "type can bitrate 500000 listen-only off` as root."
    );
}

/// @brief it should treat vcan and vxcan interfaces as virtual.
TEST(Link, NamesVirtualKinds) {
    auto l = link();
    ASSERT_FALSE(l.is_virtual());
    l.kind = "vcan";
    ASSERT_TRUE(l.is_virtual());
    l.kind = "vxcan";
    ASSERT_TRUE(l.is_virtual());
}
}
