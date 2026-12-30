// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <mutex>
#include <optional>
#include <string>
#include <tuple>
#include <variant>

#include "driver/can/frame.h"
#include "driver/can/link.h"
#include "driver/can/port.h"
#include "driver/transport/errors.h"

namespace driver::can {
namespace {
/// @returns the end of a sentence that tells the user to run cmd.
std::string run(const std::string &cmd) {
    return "run `" + cmd + "` as root.";
}

/// @returns the command that brings the interface of props up with its settings.
std::string up(const synnax::can::bus::Bus &props) {
    std::string cmd = "ip link set " + interface_name(props) + " up type can bitrate " +
                      std::to_string(props.bitrate);
    if (props.fd.has_value())
        cmd += " dbitrate " + std::to_string(props.fd->data_bitrate) + " fd on";
    if (props.listen_only) cmd += " listen-only on";
    return cmd;
}

/// @returns the commands that apply the settings of props to its interface, which must
/// be down to change.
std::string reset(const synnax::can::bus::Bus &props) {
    return "ip link set " + interface_name(props) + " down && " + up(props);
}

x::errors::Error refuse(const std::string &msg) {
    return x::errors::Error(transport::CONFIG_ERROR, msg);
}

/// @brief CALC_MAX_ERROR is CAN_CALC_MAX_ERROR of Linux 6.18 and earlier, in tenths of
/// a percent. Later kernels refuse sooner, so no kernel takes a bitrate past it.
constexpr std::uint64_t CALC_MAX_ERROR = 50;

/// @returns true when the kernel can run an interface asked to run at wanted at actual,
/// with the integer math of can_calc_bittiming. The kernel stores the bitrate that the
/// clock of the controller reaches, not the one asked for.
bool reaches(const std::uint32_t actual, const std::uint32_t wanted) {
    const std::uint64_t diff = actual > wanted ? actual - wanted : wanted - actual;
    return diff * 1000 / wanted <= CALC_MAX_ERROR;
}

/// @returns the settings of l that the Driver or an administrator gives an interface.
auto settings(const Link &l) {
    return std::tuple(
        l.up,
        l.mtu,
        l.bitrate,
        l.data_bitrate,
        l.listen_only,
        l.restarts
    );
}

/// @returns the settings of props that the Driver gives an interface.
auto settings(const synnax::can::bus::Bus &props) {
    std::optional<std::uint32_t> data_bitrate;
    if (props.fd.has_value()) data_bitrate = props.fd->data_bitrate;
    return std::tuple(props.bitrate, data_bitrate, props.listen_only);
}
}

const std::string &interface_name(const synnax::can::bus::Bus &props) {
    return std::get<synnax::can::bus::SocketcanAdapter>(props.adapter).interface;
}

bool Link::is_virtual() const {
    return this->kind == "vcan" || this->kind == "vxcan";
}

x::errors::Error restart_refused(const synnax::can::bus::Bus &props) {
    const auto &port = interface_name(props);
    return refuse(
        "The Driver cannot restart it without the `CAP_NET_ADMIN` capability. To "
        "restart it, " +
        run("ip link set " + port + " down && ip link set " + port + " up")
    );
}

x::errors::Error
check(const std::optional<Link> &link, const synnax::can::bus::Bus &props) {
    const auto &port = interface_name(props);
    if (!link.has_value())
        return x::errors::Error(
            MISSING_ERROR,
            "There is no network interface named " + port +
                ". Check that the CAN adapter is plugged in and its kernel driver is "
                "loaded."
        );
    if (!link->can) return refuse("Interface " + port + " is not a CAN interface.");
    if (!link->up)
        return x::errors::Error(
            transport::UNREACHABLE_ERROR,
            "Interface " + port + " is down. To bring it up, " +
                run(link->is_virtual() ? "ip link set " + port + " up" : up(props))
        );
    if (props.fd.has_value() && link->mtu != FD_SIZE)
        return refuse(
            "Interface " + port +
            " does not run CAN FD, but the bus uses CAN FD. Turn off CAN FD on the "
            "bus, or " +
            run(link->is_virtual()
                    ? "ip link set " + port + " down && ip link set " + port + " mtu " +
                          std::to_string(FD_SIZE) + " up"
                    : reset(props))
        );
    if (link->is_virtual()) return x::errors::NIL;
    if (link->bitrate.has_value() && !reaches(*link->bitrate, props.bitrate))
        return refuse(
            "Interface " + port + " runs at " + std::to_string(*link->bitrate) +
            " bit/s, but the bus sets " + std::to_string(props.bitrate) +
            " bit/s. Change the bitrate of the bus, or " + run(reset(props))
        );
    if (props.fd.has_value() && link->data_bitrate.has_value() &&
        !reaches(*link->data_bitrate, props.fd->data_bitrate))
        return refuse(
            "Interface " + port + " runs its CAN FD data phase at " +
            std::to_string(*link->data_bitrate) + " bit/s, but the bus sets " +
            std::to_string(props.fd->data_bitrate) +
            " bit/s. Change the data bitrate of the bus, or " + run(reset(props))
        );
    if (props.listen_only && !link->listen_only)
        return refuse(
            "Interface " + port +
            " is not in listen-only mode, so it acknowledges frames, but the "
            "bus is listen-only. Turn off listen-only on the bus, or " +
            run(reset(props))
        );
    if (!props.listen_only && link->listen_only)
        return refuse(
            "Interface " + port +
            " is in listen-only mode, so it cannot send or acknowledge frames. "
            "Make the bus listen-only, or " +
            run(reset(props) + " listen-only off")
        );
    return x::errors::NIL;
}

x::errors::Error
refused(const Link &link, const synnax::can::bus::Bus &props, const bool unsupported) {
    const auto &port = interface_name(props);
    const bool no_fd = props.fd.has_value() && link.mtu != FD_SIZE;
    const bool no_listen_only = props.listen_only && !link.listen_only;
    const bool no_bitrate = !link.bitrate.has_value() ||
                            !reaches(*link.bitrate, props.bitrate);
    if (no_bitrate && !(unsupported && (no_fd || no_listen_only)))
        return refuse(
            "Interface " + port + " cannot run at " + std::to_string(props.bitrate) +
            " bit/s. Change the bitrate of the bus."
        );
    if (no_fd && no_listen_only)
        return refuse(
            "Interface " + port +
            " does not support CAN FD with listen-only mode. Turn off one of them on "
            "the bus."
        );
    if (no_fd)
        return refuse(
            "Interface " + port +
            " does not support CAN FD. Turn off CAN FD on the bus."
        );
    if (no_listen_only)
        return refuse(
            "Interface " + port +
            " does not support listen-only mode. Turn off listen-only on the bus, or "
            "use another adapter."
        );
    if (!props.fd.has_value()) return x::errors::NIL;
    // The kernel takes this setting, and then does not bring the interface up.
    if (props.fd->data_bitrate < props.bitrate)
        return refuse(
            "The data bitrate of the bus is below its bitrate. Set it to " +
            std::to_string(props.bitrate) + " bit/s or more."
        );
    if (!link.data_bitrate.has_value() ||
        !reaches(*link.data_bitrate, props.fd->data_bitrate))
        return refuse(
            "Interface " + port + " cannot run its CAN FD data phase at " +
            std::to_string(props.fd->data_bitrate) +
            " bit/s. Change the data bitrate of the bus."
        );
    return x::errors::NIL;
}

std::unique_lock<std::mutex> Setups::lock() {
    return std::unique_lock(this->mu);
}

bool Setups::allows(const Link &link) {
    // A virtual interface has no bitrate, so it always looks as if nobody set it up.
    if (link.kind != "can") return false;
    const bool untouched = !link.up && !link.bitrate.has_value();
    auto &last = this->left
                     .try_emplace(
                         link.index,
                         untouched ? std::optional(Left{.link = link}) : std::nullopt
                     )
                     .first->second;
    if (last.has_value() && settings(last->link) != settings(link)) last.reset();
    return last.has_value();
}

bool Setups::gave(const Link &link, const synnax::can::bus::Bus &props) const {
    const auto it = this->left.find(link.index);
    if (it == this->left.end()) return false;
    const auto &last = it->second;
    if (!last.has_value() || !last->bus.has_value()) return false;
    return settings(*last->bus) == settings(props);
}

void Setups::leave(const Link &link, const synnax::can::bus::Bus &props) {
    this->left.insert_or_assign(link.index, Left{.link = link, .bus = props});
}
}
