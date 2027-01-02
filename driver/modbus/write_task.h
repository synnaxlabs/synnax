// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <optional>
#include <string>
#include <unordered_map>
#include <utility>
#include <vector>

#include "client/cpp/modbus/json.gen.h"
#include "client/cpp/synnax.h"
#include "client/cpp/task/json.gen.h"

#include "driver/common/block.h"
#include "driver/common/write_task.h"
#include "driver/modbus/block.h"
#include "driver/modbus/channels.h"
#include "driver/modbus/device/device.h"
#include "driver/modbus/device/server.h"
#include "driver/modbus/util/util.h"

namespace driver::modbus {
/// @brief the requests of a write that the unit refused.
struct Refusals {
    /// @brief a sentence for each request, with its channels and addresses.
    std::string text;
    /// @brief the command channels of the requests.
    std::vector<synnax::channel::Key> channels;
};

/// @brief interface for writing to different types of Modbus registers/bits.
class Writer {
public:
    virtual ~Writer() = default;

    /// @brief writes the commands of a write to the device. Addresses with no command
    /// are left untouched. A request that the unit refuses does not stop the others.
    /// @param dev the device to write to.
    /// @param commands the commands of the write. They may hold only some of the
    /// writer's channels, and channels of other writers, which are ignored.
    /// @param refused receives each request that the unit refused.
    /// @returns the error that stopped the write.
    virtual x::errors::Error write(
        const std::shared_ptr<device::Device> &dev,
        const common::Sink::Commands &commands,
        Refusals &refused
    ) = 0;

    /// @returns the output of each channel the writer is responsible for.
    [[nodiscard]] virtual std::vector<common::Sink::Output> outputs() const = 0;
};

/// @brief base class for all writer types.
template<typename Channel>
struct BaseWriter : Writer {
    /// @brief the channels of the writer, sorted by address.
    std::vector<Channel> channels;

    explicit BaseWriter(std::vector<Channel> channels): channels(std::move(channels)) {
        channel::sort_by_address(this->channels);
    }

    [[nodiscard]] std::vector<common::Sink::Output> outputs() const override {
        std::vector<common::Sink::Output> outs;
        outs.reserve(this->channels.size());
        for (const auto &ch: this->channels)
            outs.push_back(
                {ch.channel, std::nullopt, ch.command_type(), ch.name, ch.unit}
            );
        return outs;
    }

protected:
    /// @returns the channels with a command in commands, sorted by address.
    [[nodiscard]] std::vector<Channel>
    commanded(const common::Sink::Commands &commands) const {
        std::vector<Channel> result;
        for (const auto &ch: this->channels)
            if (commands.find(ch.channel, ch.command_type()) != nullptr)
                result.push_back(ch);
        return result;
    }

    /// @returns the command of ch in commands. ch must be one of commanded().
    static const x::telem::SampleValue &
    command(const common::Sink::Commands &commands, const Channel &ch) {
        return *commands.find(ch.channel, ch.command_type());
    }

    /// @brief adds the block to refused when err says that the unit refused it.
    /// @returns the error that stops the write, with the channels and addresses of the
    /// block. A lost connection is about the device, not the block, so it passes
    /// through.
    static x::errors::Error check(
        const x::errors::Error &err,
        const std::string &table,
        const common::Block &b,
        const std::vector<Channel> &chs,
        Refusals &refused
    ) {
        if (!err || err.matches(device::UNREACHABLE)) return err;
        std::vector<std::string> names;
        for (std::size_t i = b.first; i < b.last; i++)
            names.push_back(chs[i].name);
        auto named = block::wrap(err, table, b, names);
        if (!err.matches(device::REFUSED)) return named;
        if (!refused.text.empty()) refused.text += ' ';
        refused.text += common::error_sentence(named);
        for (std::size_t i = b.first; i < b.last; i++)
            refused.channels.push_back(chs[i].channel);
        return x::errors::NIL;
    }
};

/// @brief writes to coils.
class CoilWriter final : public BaseWriter<channel::OutputCoil> {
    /// @brief the most coils one request writes.
    std::size_t limit;

public:
    explicit CoilWriter(
        std::vector<channel::OutputCoil> chs,
        const device::RequestConfig &requests = {}
    ):
        BaseWriter(std::move(chs)), limit(requests.max_write_bits) {}

    x::errors::Error write(
        const std::shared_ptr<device::Device> &dev,
        const common::Sink::Commands &commands,
        Refusals &refused
    ) override {
        const auto cmds = this->commanded(commands);
        for (const auto &b: common::plan_blocks(cmds, this->limit, 0)) {
            std::vector<uint8_t> bits(b.count);
            for (std::size_t i = b.first; i < b.last; i++) {
                const auto &value = command(commands, cmds[i]);
                bits[cmds[i].address - b.start] = x::telem::cast<double>(value) != 0;
            }
            const auto err = dev->write_bits(
                static_cast<int>(b.start),
                b.count,
                bits.data()
            );
            if (auto stop = check(err, "coils", b, cmds, refused)) return stop;
        }
        return x::errors::NIL;
    }
};

/// @brief writes to holding registers.
class RegisterWriter final : public BaseWriter<channel::OutputHoldingRegister> {
    /// @brief the most registers one request writes.
    std::size_t limit;

public:
    explicit RegisterWriter(
        std::vector<channel::OutputHoldingRegister> chs,
        const device::RequestConfig &requests = {}
    ):
        BaseWriter(std::move(chs)), limit(requests.max_write_registers) {}

    x::errors::Error write(
        const std::shared_ptr<device::Device> &dev,
        const common::Sink::Commands &commands,
        Refusals &refused
    ) override {
        const auto cmds = this->commanded(commands);
        for (const auto &b: common::plan_blocks(cmds, this->limit, 0)) {
            std::vector<uint16_t> registers(b.count);
            for (std::size_t i = b.first; i < b.last; i++) {
                const auto &ch = cmds[i];
                if (auto err = util::format_register(
                        command(commands, ch),
                        registers.data() + (ch.address - b.start),
                        ch.value_type,
                        ch.bytes_swapped,
                        ch.words_swapped
                    ))
                    return err;
            }
            const auto err = dev->write_registers(
                static_cast<int>(b.start),
                b.count,
                registers.data()
            );
            if (auto stop = check(err, "holding registers", b, cmds, refused))
                return stop;
        }
        return x::errors::NIL;
    }
};

/// @brief writes single bits of holding registers. The commanded bits of one register
/// go in one mask write.
class RegisterBitWriter final : public BaseWriter<channel::OutputRegisterBit> {
public:
    explicit RegisterBitWriter(std::vector<channel::OutputRegisterBit> chs):
        BaseWriter(std::move(chs)) {}

    x::errors::Error write(
        const std::shared_ptr<device::Device> &dev,
        const common::Sink::Commands &commands,
        Refusals &refused
    ) override {
        const auto cmds = this->commanded(commands);
        for (std::size_t first = 0, last = 0; first < cmds.size(); first = last) {
            const auto address = cmds[first].address;
            std::uint16_t and_mask = 0xFFFF;
            std::uint16_t or_mask = 0;
            for (last = first; last < cmds.size() && cmds[last].address == address;
                 last++) {
                const auto bit = static_cast<std::uint16_t>(1U << cmds[last].bit);
                and_mask &= ~bit;
                if (x::telem::cast<double>(command(commands, cmds[last])) != 0)
                    or_mask |= bit;
            }
            const auto err = dev->mask_write_register(address, and_mask, or_mask);
            const common::Block b{address, 1, first, last};
            if (auto stop = check(err, "holding registers", b, cmds, refused))
                return stop;
        }
        return x::errors::NIL;
    }
};

/// @returns the first channel whose addresses overlap those of ch, or nullptr.
template<typename Channel, typename Other>
const Channel *find_overlap(const std::vector<Channel> &channels, const Other &ch) {
    for (const auto &other: channels)
        if (ch.address < other.address + other.width() &&
            other.address < ch.address + ch.width())
            return &other;
    return nullptr;
}

/// @brief configuration for a Modbus write task.
struct WriteTaskConfig : ::synnax::task::PersistConfig {
    /// @brief the key of the device to write to.
    std::string device_key;
    /// @brief the properties of the device. Dynamically populated at configure.
    device::Properties props;
    /// @brief the list of writers to use for writing data to the device.
    std::vector<std::unique_ptr<Writer>> writers;

    WriteTaskConfig(
        const std::shared_ptr<synnax::Synnax> &client,
        x::json::Parser &cfg
    ):
        ::synnax::task::PersistConfig(::synnax::task::PersistConfig::parse(cfg)),
        device_key(cfg.field<std::string>("device", "")) {
        if (this->device_key.empty()) cfg.field_err("device", "this field is required");
        auto [server, server_err] = device::retrieve_server(*client, this->device_key);
        if (server_err) {
            cfg.field_err("device", server_err);
            return;
        }
        this->props = device::from_server(server);
        std::vector<channel::OutputCoil> coils;
        std::vector<channel::OutputHoldingRegister> registers;
        std::vector<channel::OutputRegisterBit> bits;
        cfg.iter("channels", [&](x::json::Parser &ch) {
            const auto parsed = ::synnax::modbus::parse_write_channel(ch);
            const auto &base = ::synnax::modbus::base(parsed);
            if (base.disabled) return;
            if (base.channel == 0) {
                ch.field_err("channel", "channel must be specified");
                return;
            }
            if (const auto *c = std::get_if<
                    ::synnax::modbus::HoldingRegisterWriteChannel>(&parsed)) {
                if (!channel::is_register_type(c->data_type)) {
                    ch.field_err(
                        "data_type",
                        "unsupported data type: " + c->data_type.name()
                    );
                    return;
                }
                const channel::OutputHoldingRegister reg(*c, this->props.connection);
                const auto max = this->props.requests.max_write_registers;
                if (this->props.requests.write_codes == device::WriteCodes::Multiple &&
                    reg.width() > max) {
                    ch.field_err(
                        "data_type",
                        "needs " + std::to_string(reg.width()) +
                            " registers, but the device writes at most " +
                            std::to_string(max) + " per request"
                    );
                    return;
                }
                if (const auto *other = find_overlap(registers, reg)) {
                    ch.field_err(
                        "address",
                        "overlaps the holding register at address " +
                            std::to_string(other->address)
                    );
                    return;
                }
                if (const auto *other = find_overlap(bits, reg)) {
                    ch.field_err(
                        "address",
                        "overlaps the holding register bit at address " +
                            std::to_string(other->address)
                    );
                    return;
                }
                registers.push_back(reg);
                return;
            }
            if (const auto *c = std::get_if<
                    ::synnax::modbus::HoldingRegisterBitWriteChannel>(&parsed)) {
                if (ch.field_has_err("bit")) return;
                const channel::OutputRegisterBit bit(*c);
                if (const auto *other = find_overlap(registers, bit)) {
                    ch.field_err(
                        "address",
                        "overlaps the holding register at address " +
                            std::to_string(other->address)
                    );
                    return;
                }
                for (const auto &other: bits)
                    if (other.address == bit.address && other.bit == bit.bit) {
                        ch.field_err(
                            "bit",
                            "another channel writes this bit of the register"
                        );
                        return;
                    }
                bits.push_back(bit);
                return;
            }
            const channel::OutputCoil coil(
                std::get<::synnax::modbus::CoilWriteChannel>(parsed)
            );
            if (const auto *other = find_overlap(coils, coil)) {
                ch.field_err(
                    "address",
                    "overlaps the coil at address " + std::to_string(other->address)
                );
                return;
            }
            coils.push_back(coil);
        });
        std::vector<synnax::channel::Key> keys;
        keys.reserve(coils.size() + registers.size() + bits.size());
        for (const auto &ch: coils)
            keys.push_back(ch.channel);
        for (const auto &ch: registers)
            keys.push_back(ch.channel);
        for (const auto &ch: bits)
            keys.push_back(ch.channel);
        auto [chs, chs_err] = client->channels.retrieve(keys);
        if (chs_err) {
            cfg.field_err("channels", chs_err);
            return;
        }
        std::unordered_map<synnax::channel::Key, synnax::channel::Channel> by_key;
        for (const auto &ch: chs)
            by_key.emplace(ch.key, ch);
        const auto bind = [&by_key](auto &outputs) {
            for (auto &out: outputs) {
                const auto &ch = by_key.at(out.channel);
                out.name = synnax::channel::display_name(ch);
                out.unit = common::unit_of(ch);
            }
        };
        bind(coils);
        bind(registers);
        bind(bits);
        if (!coils.empty())
            writers.push_back(
                std::make_unique<CoilWriter>(std::move(coils), this->props.requests)
            );
        if (!registers.empty())
            writers.push_back(
                std::make_unique<RegisterWriter>(
                    std::move(registers),
                    this->props.requests
                )
            );
        if (!bits.empty())
            writers.push_back(std::make_unique<RegisterBitWriter>(std::move(bits)));
    }

    /// @returns the output of each command channel of the task.
    [[nodiscard]] std::vector<common::Sink::Output> outputs() const {
        std::vector<common::Sink::Output> outs;
        for (const auto &writer: writers)
            for (auto &out: writer->outputs())
                outs.push_back(std::move(out));
        return outs;
    }

    /// @brief parses the configuration for the task from its JSON representation,
    /// using the provided Synnax client to retrieve device and channel information.
    /// @param client the Synnax client to use to retrieve the device and channel
    /// information.
    /// @param task the task to parse.
    /// @returns a pair containing the parsed configuration and any error that occurred.
    static std::pair<WriteTaskConfig, x::errors::Error> parse(
        const std::shared_ptr<synnax::Synnax> &client,
        const synnax::task::Task &task
    ) {
        auto parser = x::json::Parser(task.config);
        WriteTaskConfig cfg(client, parser);
        return {std::move(cfg), parser.error()};
    }
};

/// @brief implements common::Sink to write to a Modbus server.
class WriteTaskSink final : public common::Sink {
    /// @brief the configuration for the task.
    const WriteTaskConfig config;
    /// @brief shares the connection to the device with other tasks.
    const std::shared_ptr<device::Manager> devs;
    /// @brief the device to write to. Populated on start.
    std::shared_ptr<device::Device> dev;

public:
    WriteTaskSink(const std::shared_ptr<device::Manager> &devs, WriteTaskConfig cfg):
        Sink(cfg.outputs()), config(std::move(cfg)), devs(devs) {}

    x::errors::Error start(const std::string &, x::breaker::Breaker &) override {
        auto [d, err] = this->devs->acquire(
            this->config.props.connection,
            this->config.props.requests
        );
        if (err) return err;
        this->dev = std::move(d);
        return x::errors::NIL;
    }

    x::errors::Error stop() override {
        this->dev.reset();
        return x::errors::NIL;
    }

    /// @brief writes the commands in frame. A command that the unit refuses shows as a
    /// warning and does not wait for a retry, so it never holds back the others.
    x::errors::Error write(x::telem::Frame &frame) override {
        const auto &commands = this->convert(frame);
        Refusals refused;
        for (const auto &writer: this->config.writers)
            if (auto err = writer->write(this->dev, commands, refused)) return err;
        for (const auto channel: refused.channels)
            this->refuse(channel);
        if (!refused.text.empty())
            this->warn(
                {.message = "Failed to write commands",
                 .description = refused.text +
                                " Check the device, then send the command again."}
            );
        return x::errors::NIL;
    }
};
}
