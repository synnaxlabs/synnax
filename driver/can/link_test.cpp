// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <optional>
#include <string>
#include <vector>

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
    assert_check(
        l,
        props(),
        transport::CONFIG_ERROR,
        "Interface can0 is not a CAN interface."
    );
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
        "Interface can0 is down. To bring it up, run `ip link set can0 up type can bitrate "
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
        "Interface can0 is down. To bring it up, run `ip link set can0 up` as root."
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
        "Interface can0 does not run CAN FD, but the bus uses CAN FD. Turn off CAN FD on the "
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
        "Interface can0 does not run CAN FD, but the bus uses CAN FD. Turn off CAN FD on the "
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
        "Interface can0 runs at 250000 bit/s, but the bus sets 500000 bit/s. Change the bitrate "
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
        "Interface can0 runs its CAN FD data phase at 1000000 bit/s, but the bus sets 2000000 "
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
        "Interface can0 runs at 474500 bit/s, but the bus sets 500000 bit/s. Change the bitrate "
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
        "Interface can0 runs its CAN FD data phase at 2102000 bit/s, but the bus sets 2000000 "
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
        "Interface can0 is not in listen-only mode, so it acknowledges frames, but the bus is "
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
        "Interface can0 is in listen-only mode, so it cannot send or acknowledge frames. Make "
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

namespace {
/// @returns an interface of kind can that nobody set up since it appeared.
Link untouched() {
    return Link{.index = 3, .can = true, .kind = "can", .mtu = 16};
}

/// @returns a CAN FD bus on can0 at 500 kbit/s and data_bitrate.
synnax::can::bus::Bus fd_props(const std::uint32_t data_bitrate = 2000000) {
    auto p = props();
    p.fd = synnax::can::bus::FD{.data_bitrate = data_bitrate};
    return p;
}

/// @returns a CAN interface that is down with the settings of fd_props.
Link fd_link() {
    auto l = link();
    l.up = false;
    l.mtu = 72;
    l.data_bitrate = 2000000;
    return l;
}

/// @brief expects refused to name the setting of p that l did not take with text.
void assert_refused(
    const Link &l,
    const synnax::can::bus::Bus &p,
    const bool unsupported,
    const std::string &text
) {
    const auto err = refused(l, p, unsupported);
    ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
    ASSERT_EQ(err.data(), text);
}
}

/// @brief it should find nothing when the interface took each setting of the bus.
TEST(Refused, PassesInterfaceThatTookEachSetting) {
    ASSERT_NIL(refused(link(), props(), false));
    auto p = fd_props();
    p.listen_only = true;
    auto l = fd_link();
    l.listen_only = true;
    ASSERT_NIL(refused(l, p, false));
}

/// @brief it should take a bitrate that the kernel rounded to what the clock of the
/// adapter reaches.
TEST(Refused, PassesRoundedBitrate) {
    auto p = props();
    p.bitrate = 83333;
    auto l = link();
    l.bitrate = 83332;
    ASSERT_NIL(refused(l, p, false));
}

/// @brief it should name the bitrate when the interface has none or another one.
TEST(Refused, NamesBitrate) {
    auto p = props();
    p.bitrate = 3000000;
    const std::string text =
        "Interface can0 cannot run at 3000000 bit/s. Change the bitrate of the bus.";
    assert_refused(untouched(), p, false, text);
    assert_refused(link(), p, false, text);
}

/// @brief it should name the bitrate, not the modes, when the kernel refused the
/// bitrate before it set the modes.
TEST(Refused, NamesBitrateBeforeModes) {
    auto p = fd_props();
    p.bitrate = 3000000;
    p.listen_only = true;
    assert_refused(
        untouched(),
        p,
        false,
        "Interface can0 cannot run at 3000000 bit/s. Change the bitrate of the bus."
    );
}

/// @brief it should name the mode that the adapter does not support, also when the
/// kernel refused it before it set the bitrate.
TEST(Refused, NamesMode) {
    auto p = props();
    p.listen_only = true;
    const std::string listen_only =
        "Interface can0 does not support listen-only mode. Turn off listen-only on "
        "the bus, or use another adapter.";
    assert_refused(link(), p, false, listen_only);
    assert_refused(untouched(), p, true, listen_only);
    const std::string
        fd = "Interface can0 does not support CAN FD. Turn off CAN FD on the bus.";
    assert_refused(link(), fd_props(), true, fd);
    assert_refused(untouched(), fd_props(), true, fd);
}

/// @brief it should name both modes when the kernel refused them together, because it
/// does not say which one the adapter does not support.
TEST(Refused, NamesBothModes) {
    auto p = fd_props();
    p.listen_only = true;
    assert_refused(
        link(),
        p,
        true,
        "Interface can0 does not support CAN FD with listen-only mode. Turn off one of them on "
        "the bus."
    );
}

/// @brief it should name the data bitrate when the interface has none or another one.
TEST(Refused, NamesDataBitrate) {
    const auto p = fd_props(15000000);
    const std::string text =
        "Interface can0 cannot run its CAN FD data phase at 15000000 bit/s. Change the "
        "data bitrate of the bus.";
    assert_refused(fd_link(), p, false, text);
    auto l = fd_link();
    l.data_bitrate = std::nullopt;
    assert_refused(l, p, false, text);
}

/// @brief it should refuse a data bitrate below the bitrate, which the kernel takes but
/// does not bring the interface up with.
TEST(Refused, RefusesDataBitrateBelowBitrate) {
    const auto p = fd_props(250000);
    auto l = fd_link();
    l.data_bitrate = 250000;
    assert_refused(
        l,
        p,
        false,
        "The data bitrate of the bus is below its bitrate. Set it to 500000 bit/s or "
        "more."
    );
}

/// @brief it should allow an interface that nobody set up, at each look.
TEST(Setups, AllowsUntouchedInterface) {
    Setups setups;
    ASSERT_TRUE(setups.allows(untouched()));
    ASSERT_TRUE(setups.allows(untouched()));
}

/// @brief it should allow an interface that is as the Driver left it, up or down, and
/// ignore its health and traffic.
TEST(Setups, AllowsInterfaceAsDriverLeftIt) {
    Setups setups;
    setups.leave(link(), props());
    auto l = link();
    l.state = ErrorState::BUS_OFF;
    l.errors = ErrorCounters{.tx = 248, .rx = 3};
    l.bus_errors = 40;
    l.frames = 9;
    ASSERT_TRUE(setups.allows(l));
    l.up = false;
    setups.leave(l, props());
    ASSERT_TRUE(setups.allows(l));
}

/// @brief it should not allow an interface that someone else set up, up or down.
TEST(Setups, RefusesInterfaceOfSomeoneElse) {
    for (const bool up: {true, false}) {
        Setups setups;
        auto l = link();
        l.up = up;
        ASSERT_FALSE(setups.allows(l));
    }
}

/// @brief it should not allow an interface that someone changed after the Driver left
/// it, and not again when its settings come back, because someone else has it now.
TEST(Setups, RefusesInterfaceThatSomeoneChanged) {
    const std::vector<void (*)(Link &)> changes{
        [](Link &l) { l.up = false; },
        [](Link &l) { l.mtu = 72; },
        [](Link &l) { l.bitrate = 250000; },
        [](Link &l) { l.data_bitrate = 2000000; },
        [](Link &l) { l.listen_only = true; },
        [](Link &l) { l.restarts = true; },
    };
    for (const auto &change: changes) {
        Setups setups;
        setups.leave(link(), props());
        auto l = link();
        change(l);
        ASSERT_FALSE(setups.allows(l));
        ASSERT_FALSE(setups.allows(link()));
    }
}

/// @brief it should not allow an interface with no bitrate that was up before, because
/// a serial adapter that slcand set up gives none, and someone took it down.
TEST(Setups, RefusesInterfaceWithNoBitrateThatWasUp) {
    auto up = untouched();
    up.up = true;
    Setups first;
    ASSERT_FALSE(first.allows(up));
    ASSERT_FALSE(first.allows(untouched()));
    Setups second;
    ASSERT_TRUE(second.allows(untouched()));
    ASSERT_FALSE(second.allows(up));
    ASSERT_FALSE(second.allows(untouched()));
}

/// @brief it should allow an interface that appeared again, which has another index.
TEST(Setups, AllowsInterfaceThatAppearedAgain) {
    Setups setups;
    ASSERT_FALSE(setups.allows(link()));
    auto l = untouched();
    l.index = 4;
    ASSERT_TRUE(setups.allows(l));
}

/// @brief it should find each setting of a bus that is not the one the Driver gave,
/// also when check accepts the interface.
TEST(Setups, ComparesSettingsItGave) {
    Setups setups;
    ASSERT_FALSE(setups.gave(link(), props()));
    ASSERT_TRUE(setups.allows(untouched()));
    ASSERT_FALSE(setups.gave(untouched(), props()));
    setups.leave(fd_link(), fd_props(2000000));
    auto p = fd_props(2000000);
    p.name = "Another name";
    ASSERT_TRUE(setups.gave(fd_link(), p));
    ASSERT_FALSE(setups.gave(fd_link(), props()));
    ASSERT_FALSE(setups.gave(fd_link(), fd_props(2010000)));
    p.bitrate = 510000;
    ASSERT_FALSE(setups.gave(fd_link(), p));
    p = fd_props(2000000);
    p.listen_only = true;
    ASSERT_FALSE(setups.gave(fd_link(), p));
}

/// @brief it should not allow a virtual interface, or one that is not CAN.
TEST(Setups, RefusesOtherKinds) {
    Setups setups;
    for (const auto *kind: {"vcan", "vxcan", ""}) {
        auto l = untouched();
        l.kind = kind;
        ASSERT_FALSE(setups.allows(l));
    }
}
}
