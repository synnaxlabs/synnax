// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <array>
#include <charconv>
#include <cstddef>
#include <cstdint>
#include <optional>
#include <string>
#include <string_view>
#include <utility>

#include "driver/can/gs_usb/instance.h"

namespace driver::can::gs_usb {
namespace {
/// @brief IDENTIFIERS are the vendor and product of each adapter that speaks the gs_usb
/// protocol, as the Linux driver knows them.
constexpr std::array<std::pair<std::uint16_t, std::uint16_t>, 6> IDENTIFIERS{{
    {0x1D50, 0x606F}, // candleLight, CANable, and CANtact
    {0x1209, 0x2323}, // candleLight
    {0x1CD2, 0x606F}, // CES CANext FD
    {0x16D0, 0x10B8}, // ABE CANdebugger FD
    {0x16D0, 0x0F30}, // Xylanta SAINT3
    {0x1209, 0xCA01}, // CANnectivity
}};

/// @returns the hexadecimal number that follows key in text.
template<typename T>
std::optional<T> number(const std::string_view text, const std::string_view key) {
    const auto at = text.find(key);
    if (at == std::string_view::npos) return std::nullopt;
    const auto digits = text.substr(at + key.size(), sizeof(T) * 2);
    T value = 0;
    const auto *end = digits.data() + digits.size();
    if (const auto [last, ec] = std::from_chars(digits.data(), end, value, 16);
        ec != std::errc() || last != end || digits.size() != sizeof(T) * 2)
        return std::nullopt;
    return value;
}
}

bool Instance::speaks_gs_usb() const {
    return this->interface_number.value_or(0) == 0 &&
           std::ranges::contains(IDENTIFIERS, std::pair{this->vendor, this->product});
}

std::optional<Instance> parse_instance(const std::string &id) {
    constexpr std::string_view PREFIX = "USB\\";
    const std::string_view text = id;
    const auto last = text.rfind('\\');
    if (!text.starts_with(PREFIX) || last < PREFIX.size()) return std::nullopt;
    const auto ids = text.substr(PREFIX.size(), last - PREFIX.size());
    const auto vendor = number<std::uint16_t>(ids, "VID_");
    const auto product = number<std::uint16_t>(ids, "PID_");
    if (!vendor.has_value() || !product.has_value()) return std::nullopt;
    Instance instance{
        .vendor = *vendor,
        .product = *product,
        .interface_number = number<std::uint8_t>(ids, "MI_"),
    };
    const auto serial = text.substr(last + 1);
    if (!serial.empty() && !serial.contains('&')) instance.serial = serial;
    return instance;
}
}
