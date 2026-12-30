// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <format>
#include <optional>
#include <string>
#include <variant>
#include <vector>

#include "client/cpp/channel/channel.h"
#include "client/cpp/framer/framer.h"
#include "client/cpp/modbus/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/data_type.h"

#include "driver/common/input.h"
#include "driver/modbus/device/device.h"
#include "driver/modbus/util/util.h"

namespace driver::modbus::channel {
/// @brief base class for input channels (reading from Modbus).
struct Input {
    /// @brief The Modbus register address
    uint16_t address;
    /// @brief The key of the synnax channel to write data to
    synnax::channel::Key synnax_key;
    /// @brief the channel and the curve of the readings, set by the owning task.
    common::Input input;

    explicit Input(const ::synnax::modbus::BaseReadChannel &cfg):
        address(cfg.address), synnax_key(cfg.channel) {}
};

/// @brief configuration to read from a coil or discrete input.
struct InputDiscrete final : Input {
    using Input::Input;

    /// @returns the number of bits the channel covers.
    [[nodiscard]] static std::size_t width() { return 1; }
};

/// @returns the number of 16-bit registers a value of the data type covers.
inline std::size_t register_count(const x::telem::DataType &dt) {
    return (dt.density() + 1) / 2;
}

/// @returns true if the Driver can encode and decode registers as the data type.
inline bool is_register_type(const x::telem::DataType &dt) {
    return dt.matches(
        {x::telem::INT8_T,
         x::telem::UINT8_T,
         x::telem::INT16_T,
         x::telem::UINT16_T,
         x::telem::INT32_T,
         x::telem::UINT32_T,
         x::telem::INT64_T,
         x::telem::UINT64_T,
         x::telem::FLOAT32_T,
         x::telem::FLOAT64_T}
    );
}

/// @brief configuration to read a value, a string, or one bit from a holding or input
/// register.
struct InputRegister final : Input {
    /// @brief The data type to interpret the register(s) as
    x::telem::DataType value_type;
    /// @brief whether the byte order within each 16-bit word is swapped, from the
    /// channel's override or else the device.
    bool bytes_swapped = false;
    /// @brief whether the word order of multi-register values is swapped, from the
    /// channel's override or else the device.
    bool words_swapped = false;
    /// @brief the number of characters in a string value.
    std::size_t length = 0;
    /// @brief the bit of the register the channel reads, if it reads one bit.
    std::optional<std::uint8_t> bit;

    InputRegister(
        const ::synnax::modbus::BaseReadChannel &base,
        const ::synnax::modbus::RegisterValue &value,
        const device::ConnectionConfig &conn
    ):
        Input(base),
        value_type(value.data_type),
        bytes_swapped(value.bytes_swapped.value_or(conn.bytes_swapped)),
        words_swapped(value.words_swapped.value_or(conn.words_swapped)) {}

    InputRegister(
        const ::synnax::modbus::BaseReadChannel &base,
        const ::synnax::modbus::RegisterString &str,
        const device::ConnectionConfig &conn
    ):
        Input(base),
        value_type(x::telem::STRING_T),
        bytes_swapped(str.bytes_swapped.value_or(conn.bytes_swapped)),
        length(str.length) {}

    InputRegister(
        const ::synnax::modbus::BaseReadChannel &base,
        const ::synnax::modbus::RegisterBit &bit
    ):
        Input(base), value_type(x::telem::UINT8_T), bit(bit.bit) {}

    InputRegister(
        const ::synnax::modbus::HoldingRegisterReadChannel &cfg,
        const device::ConnectionConfig &conn
    ):
        InputRegister(cfg, cfg, conn) {}

    InputRegister(
        const ::synnax::modbus::InputRegisterReadChannel &cfg,
        const device::ConnectionConfig &conn
    ):
        InputRegister(cfg, cfg, conn) {}

    InputRegister(
        const ::synnax::modbus::HoldingRegisterStringReadChannel &cfg,
        const device::ConnectionConfig &conn
    ):
        InputRegister(cfg, cfg, conn) {}

    InputRegister(
        const ::synnax::modbus::InputRegisterStringReadChannel &cfg,
        const device::ConnectionConfig &conn
    ):
        InputRegister(cfg, cfg, conn) {}

    explicit InputRegister(const ::synnax::modbus::HoldingRegisterBitReadChannel &cfg):
        InputRegister(cfg, cfg) {}

    explicit InputRegister(const ::synnax::modbus::InputRegisterBitReadChannel &cfg):
        InputRegister(cfg, cfg) {}

    /// @returns the number of registers the channel covers.
    [[nodiscard]] std::size_t width() const {
        if (this->bit.has_value()) return 1;
        if (this->value_type == x::telem::STRING_T) return (this->length + 1) / 2;
        return register_count(this->value_type);
    }

    /// @brief decodes the channel's sample from its registers.
    /// @param data the registers, starting at the channel's address and at least
    /// width() long.
    [[nodiscard]] std::pair<x::telem::SampleValue, x::errors::Error>
    decode(const std::uint16_t *data) const {
        if (this->bit.has_value())
            return {
                static_cast<std::uint8_t>(data[0] >> *this->bit & 1),
                x::errors::NIL
            };
        if (this->value_type == x::telem::STRING_T)
            return {
                util::parse_string(data, this->length, this->bytes_swapped),
                x::errors::NIL
            };
        return util::parse_register_value(
            data,
            this->value_type,
            this->bytes_swapped,
            this->words_swapped
        );
    }
};

/// @brief base class for output channels (writing to Modbus).
struct Output {
    /// @brief The Modbus register address
    uint16_t address;
    /// @brief The key of the channel to receive commands from
    synnax::channel::Key channel;
    /// @brief the name of the command channel, for errors. Bound at configure.
    std::string name;
    /// @brief the unit of the command channel. Bound at configure.
    synnax::framer::Unit unit;

    explicit Output(const ::synnax::modbus::BaseWriteChannel &cfg):
        address(cfg.address), channel(cfg.channel) {}
};

/// @brief Output channel for writing to coils
struct OutputCoil final : Output {
    using Output::Output;

    /// @returns the number of bits the channel covers.
    [[nodiscard]] static std::size_t width() { return 1; }

    /// @returns the data type that a command converts to before the write.
    [[nodiscard]] static const x::telem::DataType &command_type() {
        return x::telem::BOOLEAN_T;
    }
};

/// @brief Output channel for writing to holding registers
struct OutputHoldingRegister final : Output {
    /// @brief The data type to interpret the register(s) as
    x::telem::DataType value_type;
    /// @brief whether the byte order within each 16-bit word is swapped, from the
    /// channel's override or else the device.
    bool bytes_swapped;
    /// @brief whether the word order of multi-register values is swapped, from the
    /// channel's override or else the device.
    bool words_swapped;

    OutputHoldingRegister(
        const ::synnax::modbus::HoldingRegisterWriteChannel &cfg,
        const device::ConnectionConfig &conn
    ):
        Output(cfg),
        value_type(cfg.data_type),
        bytes_swapped(cfg.bytes_swapped.value_or(conn.bytes_swapped)),
        words_swapped(cfg.words_swapped.value_or(conn.words_swapped)) {}

    /// @returns the number of registers the channel covers.
    [[nodiscard]] std::size_t width() const { return register_count(value_type); }

    /// @returns the data type that a command converts to before the write.
    [[nodiscard]] const x::telem::DataType &command_type() const {
        return this->value_type;
    }
};

/// @brief Output channel for writing one bit of a holding register.
struct OutputRegisterBit final : Output {
    /// @brief the bit of the register the channel writes.
    std::uint8_t bit;

    explicit OutputRegisterBit(
        const ::synnax::modbus::HoldingRegisterBitWriteChannel &cfg
    ):
        Output(cfg), bit(cfg.bit) {}

    /// @returns the number of registers the channel covers.
    [[nodiscard]] static std::size_t width() { return 1; }

    /// @returns the data type that a command converts to before the write.
    [[nodiscard]] static const x::telem::DataType &command_type() {
        return x::telem::BOOLEAN_T;
    }
};

/// @returns the type and the address of a channel, such as "input register 5" or
/// "holding register bit 5.3".
inline std::string display_name(const ::synnax::modbus::ReadChannel &channel) {
    return std::visit(
        [](const auto &cfg) {
            auto type = cfg.type;
            std::ranges::replace(type, '_', ' ');
            auto name = std::format("{} {}", type, cfg.address);
            if constexpr (requires { cfg.bit; }) name += std::format(".{}", cfg.bit);
            return name;
        },
        channel
    );
}

/// @brief sorts a vector of channels in place by their address.
template<typename Channel>
void sort_by_address(std::vector<Channel> &channels) {
    std::sort(channels.begin(), channels.end(), [](const auto &a, const auto &b) {
        return a.address < b.address;
    });
}
}
