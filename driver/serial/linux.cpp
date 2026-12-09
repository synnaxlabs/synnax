// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <array>
#include <cerrno>
#include <cstdint>
#include <optional>
#include <string>
#include <system_error>
#include <utility>

#include <linux/serial.h>
#include <sys/ioctl.h>

#include "driver/serial/errors.h"
#include "driver/serial/line.h"
#include "driver/serial/native.h"
#include "driver/serial/posix.h"
#include "driver/transport/errors.h"

namespace driver::serial {
namespace {
const std::array<tcflag_t, 4> SIZES{CS5, CS6, CS7, CS8};
}

namespace line {
x::errors::Error apply(const synnax::serial::port::Line &props, Settings &settings) {
    if (auto err = check(props)) return err;
    if (props.stop_bits == synnax::serial::port::STOP_BITS_ONE_AND_HALF)
        return {transport::CONFIG_ERROR, "Linux does not support 1.5 stop bits"};
    // The port moves raw bytes, with no line editing, echo, signals, or output
    // processing.
    settings.c_iflag &= ~(IGNBRK | BRKINT | ISTRIP | INLCR | IGNCR | ICRNL);
    settings.c_oflag &= ~OPOST;
    settings.c_lflag &= ~(ECHO | ECHONL | ICANON | ISIG | IEXTEN);
    settings.c_cflag |= CREAD | CLOCAL;
    settings.c_cc[VMIN] = 1;
    settings.c_cc[VTIME] = 0;
    // The port marks parity, framing, and break errors in the input and removes them,
    // so it counts errors that IGNPAR would drop without a trace.
    settings.c_iflag &= ~IGNPAR;
    settings.c_iflag |= INPCK | PARMRK;
    settings.c_cflag &= ~(CBAUD | (CBAUD << IBSHIFT));
    settings.c_cflag |= BOTHER | (BOTHER << IBSHIFT);
    settings.c_ispeed = props.baud_rate;
    settings.c_ospeed = props.baud_rate;
    settings.c_cflag &= ~CSIZE;
    settings.c_cflag |= SIZES.at(props.data_bits - 5);
    settings.c_cflag &= ~(PARENB | PARODD | CMSPAR);
    const auto &parity = props.parity;
    if (parity != synnax::serial::port::PARITY_NONE_) settings.c_cflag |= PARENB;
    if (parity == synnax::serial::port::PARITY_ODD_ ||
        parity == synnax::serial::port::PARITY_MARK_)
        settings.c_cflag |= PARODD;
    if (parity == synnax::serial::port::PARITY_MARK_ ||
        parity == synnax::serial::port::PARITY_SPACE_)
        settings.c_cflag |= CMSPAR;
    if (props.stop_bits == synnax::serial::port::STOP_BITS_TWO)
        settings.c_cflag |= CSTOPB;
    else
        settings.c_cflag &= ~CSTOPB;
    settings.c_iflag &= ~(IXON | IXOFF);
    settings.c_cflag &= ~CRTSCTS;
    if (props.flow_control == synnax::serial::port::FLOW_CONTROL_SOFTWARE)
        settings.c_iflag |= IXON | IXOFF;
    if (props.flow_control == synnax::serial::port::FLOW_CONTROL_HARDWARE)
        settings.c_cflag |= CRTSCTS;
    return x::errors::NIL;
}
}

namespace native {
std::string node(const std::string &path) {
    return path;
}

void unlock(const Handle handle) {
    // A pseudo-terminal keeps TIOCEXCL after its last close while its controller is
    // open, so the port clears it.
    ::ioctl(static_cast<int>(handle), TIOCNXCL);
}

std::pair<bool, std::error_code> exclusive(const int fd) {
    int flag = 0;
    if (::ioctl(fd, TIOCGEXCL, &flag) != 0)
        return {false, {errno, std::generic_category()}};
    return {flag != 0, {}};
}

x::errors::Error configure(
    const Handle handle,
    const std::string &path,
    const synnax::serial::port::Line &props
) {
    const int fd = static_cast<int>(handle);
    line::Settings settings{};
    if (::ioctl(fd, TCGETS2, &settings) != 0) return failed("the line settings", path);
    if (auto err = line::apply(props, settings)) return err;
    if (::ioctl(fd, TCSETS2, &settings) != 0) return failed("the line settings", path);
    // Bytes that arrived before PARMRK carry no marks, so strip would misread them.
    if (::ioctl(fd, TCFLSH, TCIFLUSH) != 0)
        return translate(
            "failed to flush the input of " + path,
            {errno, std::generic_category()}
        );
    return x::errors::NIL;
}

std::pair<std::optional<std::uint32_t>, std::error_code> overrun_count(const int fd) {
    serial_icounter_struct counts{};
    if (::ioctl(fd, TIOCGICOUNT, &counts) == 0)
        return {static_cast<std::uint32_t>(counts.overrun + counts.buf_overrun), {}};
    // A driver without counters rejects the request.
    if (errno == ENOTTY || errno == EINVAL) return {std::nullopt, {}};
    return {std::nullopt, {errno, std::generic_category()}};
}
}
}
