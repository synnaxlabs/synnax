// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <map>
#include <memory>
#include <ranges>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/modbus/json.gen.h"
#include "client/cpp/synnax.h"

#include "driver/common/block.h"
#include "driver/common/claims.h"
#include "driver/common/input.h"
#include "driver/common/read_task.h"
#include "driver/common/sample_clock.h"
#include "driver/modbus/block.h"
#include "driver/modbus/channels.h"
#include "driver/modbus/device/device.h"
#include "driver/modbus/device/server.h"
#include "driver/modbus/util/util.h"

namespace driver::modbus {
/// @brief interface for reading from different types of Modbus registers/bits.
struct Reader {
    virtual ~Reader() = default;

    /// @brief read from the device, populate the frame with the response data, and
    /// increment offset by the number of series modified.
    /// @param dev the device to read from.
    /// @param fr the frame to populate with the response data.
    /// @param offset the series offset into the frame to start writing at. This is
    /// incremented by the number of series modified.
    /// @returns x::errors::NIL if successful, any other error otherwise.
    virtual x::errors::Error read(
        const std::shared_ptr<device::Device> &dev,
        x::telem::Frame &fr,
        size_t &offset
    ) = 0;

    /// @returns the inputs of the reader, in the order that read fills the frame.
    [[nodiscard]] virtual std::vector<common::Input> inputs() const = 0;
};

/// @brief base reader class for all reader types.
template<typename Channel>
struct BaseReader : Reader {
    /// @brief the channels of the reader, sorted by address.
    std::vector<Channel> channels;

    explicit BaseReader(const std::vector<Channel> &channels): channels(channels) {
        channel::sort_by_address(this->channels);
    }

    [[nodiscard]] std::vector<common::Input> inputs() const override {
        std::vector<common::Input> result;
        result.reserve(this->channels.size());
        for (const auto &channel: this->channels)
            result.push_back(channel.input);
        return result;
    }

protected:
    /// @brief names the channels and addresses of a failed block read. A lost
    /// connection is about the device, not the block, so it passes through.
    [[nodiscard]] x::errors::Error wrap(
        const x::errors::Error &err,
        const std::string &table,
        const common::Block &b
    ) const {
        if (err.matches(device::UNREACHABLE)) return err;
        std::vector<std::string> names;
        for (std::size_t i = b.first; i < b.last; i++)
            names.push_back(this->channels[i].input.ch.name);
        return block::wrap(err, table, b, names);
    }
};

/// @returns the size of the buffer that holds the largest block.
inline std::size_t max_count(const std::vector<common::Block> &blocks) {
    std::size_t count = 0;
    for (const auto &b: blocks)
        count = std::max(count, b.count);
    return count;
}

/// @brief reads from holding and input registers.
class RegisterReader final : public BaseReader<channel::InputRegister> {
    /// @brief the register type to read from. either HoldingRegister or InputRegister.
    device::RegisterType register_type;
    /// @brief the requests that cover the channels.
    std::vector<common::Block> blocks;
    /// @brief the buffer to read each block into.
    std::vector<uint16_t> buffer;

public:
    explicit RegisterReader(
        const device::RegisterType register_type,
        const std::vector<channel::InputRegister> &chs,
        const device::RequestConfig &requests = {}
    ):
        BaseReader(chs),
        register_type(register_type),
        blocks(
            common::plan_blocks(
                this->channels,
                requests.max_registers,
                requests.max_gap
            )
        ),
        buffer(max_count(this->blocks)) {}

    x::errors::Error read(
        const std::shared_ptr<device::Device> &dev,
        x::telem::Frame &fr,
        size_t &frame_offset
    ) override {
        for (const auto &b: this->blocks) {
            if (const auto err = dev->read_registers(
                    this->register_type,
                    static_cast<int>(b.start),
                    b.count,
                    this->buffer.data()
                ))
                return this->wrap(
                    err,
                    this->register_type == device::HoldingRegister ? "holding registers"
                                                                   : "input registers",
                    b
                );
            for (std::size_t i = b.first; i < b.last; i++) {
                const auto &ch = this->channels[i];
                auto [value, err] = ch.decode(
                    this->buffer.data() + (ch.address - b.start)
                );
                if (err) return err;
                auto &s = fr.series->at(frame_offset++);
                s.write(s.data_type().cast(value));
            }
        }
        return x::errors::NIL;
    }
};

/// @brief reads from coils and discrete inputs.
class BitReader final : public BaseReader<channel::InputDiscrete> {
    /// @brief the bit type to read from. either Coil or DiscreteInput.
    device::BitType bit_type;
    /// @brief the requests that cover the channels.
    std::vector<common::Block> blocks;
    /// @brief the buffer to read each block into.
    std::vector<uint8_t> buffer;

public:
    explicit BitReader(
        const device::BitType bit_type,
        const std::vector<channel::InputDiscrete> &channels,
        const device::RequestConfig &requests = {}
    ):
        BaseReader(channels),
        bit_type(bit_type),
        blocks(
            common::plan_blocks(
                this->channels,
                requests.max_read_bits,
                requests.max_gap
            )
        ),
        buffer(max_count(this->blocks)) {}

    x::errors::Error read(
        const std::shared_ptr<device::Device> &dev,
        x::telem::Frame &fr,
        size_t &frame_offset
    ) override {
        for (const auto &b: this->blocks) {
            if (const auto err = dev->read_bits(
                    this->bit_type,
                    static_cast<int>(b.start),
                    b.count,
                    this->buffer.data()
                ))
                return this->wrap(
                    err,
                    this->bit_type == device::Coil ? "coils" : "discrete inputs",
                    b
                );
            for (std::size_t i = b.first; i < b.last; i++) {
                auto &s = fr.series->at(frame_offset++);
                s.write(s.data_type().cast(
                    this->buffer[this->channels[i].address - b.start]
                ));
            }
        }
        return x::errors::NIL;
    }
};

/// @brief checks the data type of a register value channel.
/// @returns false and records a field error on ch if the data type is unsupported.
inline bool
valid_value(x::json::Parser &ch, const ::synnax::modbus::RegisterValue &value) {
    if (channel::is_register_type(value.data_type)) return true;
    ch.field_err("data_type", "unsupported data type: " + value.data_type.name());
    return false;
}

/// @brief configuration for a Modbus read task.
struct ReadTaskConfig : common::BaseReadTaskConfig {
    /// @brief the inputs of the task, in the order that a read fills the frame.
    std::vector<common::Input> inputs;
    /// @brief the key of the device to read from.
    std::string device_key;
    /// @brief the list of readers to use for reading data from the device.
    std::vector<std::unique_ptr<Reader>> readers;
    /// @brief the properties of the device. Dynamically populated at configure.
    device::Properties props;
    /// @brief the number of samples per channel to read on each read() call.
    std::size_t samples_per_chan;

    ReadTaskConfig(ReadTaskConfig &&other) noexcept:
        BaseReadTaskConfig(std::move(other)),
        inputs(std::move(other.inputs)),
        device_key(std::move(other.device_key)),
        readers(std::move(other.readers)),
        props(std::move(other.props)),
        samples_per_chan(other.samples_per_chan) {}

    ReadTaskConfig(const ReadTaskConfig &) = delete;

    const ReadTaskConfig &operator=(const ReadTaskConfig &) = delete;

    explicit ReadTaskConfig(
        const std::shared_ptr<synnax::Synnax> &client,
        x::json::Parser &cfg
    ):
        BaseReadTaskConfig(cfg),
        device_key(cfg.field<std::string>("device")),
        samples_per_chan(this->chan_samples_per_read()) {
        std::vector<channel::InputRegister> holding_registers;
        std::vector<channel::InputRegister> input_registers;
        std::vector<channel::InputDiscrete> coils;
        std::vector<channel::InputDiscrete> discrete_inputs;

        auto [server, server_err] = device::retrieve_server(*client, this->device_key);
        if (server_err) {
            cfg.field_err("device", server_err.data());
            return;
        }
        this->props = device::from_server(server);

        std::map<synnax::channel::Key, common::Input> bound_inputs;
        common::ChannelClaims claims;
        std::vector<std::pair<x::json::Parser, synnax::channel::Key>> bindings;
        std::vector<std::pair<x::json::Parser, synnax::channel::Key>> strings;
        const auto max_registers = this->props.requests.max_registers;
        const auto fits =
            [max_registers](x::json::Parser &ch, const channel::InputRegister &reg) {
                if (reg.width() <= max_registers) return true;
                ch.field_err(
                    reg.value_type == x::telem::STRING_T ? "length" : "data_type",
                    "needs " + std::to_string(reg.width()) +
                        " registers, but the device reads at most " +
                        std::to_string(max_registers) + " per request"
                );
                return false;
            };
        cfg.iter("channels", [&, this](x::json::Parser &ch) {
            const auto parsed = ::synnax::modbus::parse_read_channel(ch);
            const auto &base = ::synnax::modbus::base(parsed);
            if (base.disabled) return;
            if (base.channel == 0) {
                ch.field_err("channel", "channel must be specified");
                return;
            }
            const auto name = channel::display_name(parsed);
            if (!claims.claim(client->channels, ch, "channel", base.channel, name))
                return;
            const auto bound_input = bound_inputs.try_emplace(base.channel).first;
            auto &settings = bound_input->second.settings;
            settings = common::reading_settings(ch.get_json(), this->device_key);
            settings["swap_bytes"] = this->props.connection.bytes_swapped;
            settings["swap_words"] = this->props.connection.words_swapped;
            auto *bound = &bindings;
            if (const auto *c = std::get_if<
                    ::synnax::modbus::HoldingRegisterReadChannel>(&parsed)) {
                if (!valid_value(ch, *c)) return;
                channel::InputRegister reg(*c, this->props.connection);
                if (!fits(ch, reg)) return;
                bound_input->second.scale = c->scale;
                bound_input->second.raw = c->raw;
                holding_registers.push_back(std::move(reg));
            } else if (
                const auto *c = std::get_if<::synnax::modbus::InputRegisterReadChannel>(
                    &parsed
                )
            ) {
                if (!valid_value(ch, *c)) return;
                channel::InputRegister reg(*c, this->props.connection);
                if (!fits(ch, reg)) return;
                bound_input->second.scale = c->scale;
                bound_input->second.raw = c->raw;
                input_registers.push_back(std::move(reg));
            } else if (
                const auto *c = std::get_if<
                    ::synnax::modbus::HoldingRegisterStringReadChannel>(&parsed)
            ) {
                if (ch.field_has_err("length")) return;
                channel::InputRegister reg(*c, this->props.connection);
                if (!fits(ch, reg)) return;
                bound = &strings;
                holding_registers.push_back(std::move(reg));
            } else if (
                const auto *c = std::get_if<
                    ::synnax::modbus::InputRegisterStringReadChannel>(&parsed)
            ) {
                if (ch.field_has_err("length")) return;
                channel::InputRegister reg(*c, this->props.connection);
                if (!fits(ch, reg)) return;
                bound = &strings;
                input_registers.push_back(std::move(reg));
            } else if (
                const auto *c = std::get_if<
                    ::synnax::modbus::HoldingRegisterBitReadChannel>(&parsed)
            ) {
                if (ch.field_has_err("bit")) return;
                holding_registers.emplace_back(*c);
            } else if (
                const auto *c = std::get_if<
                    ::synnax::modbus::InputRegisterBitReadChannel>(&parsed)
            ) {
                if (ch.field_has_err("bit")) return;
                input_registers.emplace_back(*c);
            } else if (
                const auto *c = std::get_if<::synnax::modbus::CoilReadChannel>(&parsed)
            )
                coils.emplace_back(*c);
            else
                discrete_inputs.emplace_back(
                    std::get<::synnax::modbus::DiscreteInputReadChannel>(parsed)
                );
            bound->emplace_back(ch, base.channel);
        });
        if (cfg.ok() && bound_inputs.empty()) {
            cfg.field_err("channels", "task must have at least one enabled channel");
            return;
        }
        check_read_size(cfg, this->samples_per_chan, bound_inputs.size());

        const auto keys = bound_inputs | std::views::keys;
        auto [synnax_channels, err] = client->channels.retrieve(
            std::vector(keys.begin(), keys.end())
        );
        if (err) {
            cfg.field_err("channels", err.data());
            return;
        }
        for (auto &ch: synnax_channels) {
            auto &input = bound_inputs.at(ch.key);
            input.ch = std::move(ch);
        }
        for (auto &[ch, key]: bindings)
            if (const auto &dt = bound_inputs.at(key).ch.data_type;
                !channel::is_register_type(dt))
                ch.field_err(
                    "channel",
                    "must be a numeric channel, not a " + dt.name() + " channel"
                );
        for (auto &[ch, key]: strings)
            if (bound_inputs.at(key).ch.data_type != x::telem::STRING_T)
                ch.field_err("channel", "a string must read into a string channel");
        if (const auto scale_err = common::bind_inputs(
                client->channels,
                client->scales,
                bound_inputs | std::views::values
            )) {
            cfg.field_err("channels", scale_err.data());
            return;
        }
        for (auto &ch: holding_registers)
            ch.input = bound_inputs.at(ch.synnax_key);
        for (auto &ch: input_registers)
            ch.input = bound_inputs.at(ch.synnax_key);
        for (auto &ch: coils)
            ch.input = bound_inputs.at(ch.synnax_key);
        for (auto &ch: discrete_inputs)
            ch.input = bound_inputs.at(ch.synnax_key);

        const auto &requests = this->props.requests;
        if (!holding_registers.empty())
            readers.push_back(
                std::make_unique<RegisterReader>(
                    device::HoldingRegister,
                    std::move(holding_registers),
                    requests
                )
            );
        if (!input_registers.empty())
            readers.push_back(
                std::make_unique<RegisterReader>(
                    device::InputRegister,
                    std::move(input_registers),
                    requests
                )
            );
        if (!coils.empty())
            readers.push_back(
                std::make_unique<BitReader>(device::Coil, std::move(coils), requests)
            );
        if (!discrete_inputs.empty())
            readers.push_back(
                std::make_unique<BitReader>(
                    device::DiscreteInput,
                    std::move(discrete_inputs),
                    requests
                )
            );
        for (const auto &reader: this->readers)
            for (auto &input: reader->inputs())
                this->inputs.push_back(std::move(input));
    }

    /// @brief parses the configuration for the task from its JSON representation,
    /// using the provided Synnax client to retrieve the device and channel information.
    /// @param client the Synnax client to use to retrieve the device and channel
    /// information.
    /// @param task the task to parse.
    /// @returns a pair containing the parsed configuration and any error that occurred.
    static std::pair<ReadTaskConfig, x::errors::Error> parse(
        const std::shared_ptr<synnax::Synnax> &client,
        const synnax::task::Task &task
    ) {
        auto parser = x::json::Parser(task.config);
        ReadTaskConfig cfg(client, parser);
        return {std::move(cfg), parser.error()};
    }

    /// @brief configuration for opening a synnax writer for the task. One read times
    /// every channel, so the stored channels share one time group.
    [[nodiscard]] synnax::framer::WriterConfig writer_config() const {
        return common::one_group_writer_config(
            common::channels_of(this->inputs),
            common::data_saving_writer_mode(this->data_saving_disabled)
        );
    }
};

/// @brief implements common::Source to read from a Modbus server.
class ReadTaskSource final : public common::Source {
    /// @brief the configuration for the task.
    const ReadTaskConfig config;
    /// @brief shares the connection to the device with other tasks.
    const std::shared_ptr<device::Manager> devs;
    /// @brief the device to read from. Populated on start.
    std::shared_ptr<device::Device> dev;
    /// @brief the sample clock to regulate the read rate.
    common::SoftwareTimedSampleClock sample_clock;
    /// @brief the number of time groups of the writer: 1, or 0 when every channel is
    /// virtual.
    const size_t groups;

public:
    explicit ReadTaskSource(
        const std::shared_ptr<device::Manager> &devs,
        ReadTaskConfig cfg
    ):
        config(std::move(cfg)),
        devs(devs),
        sample_clock(this->config.sample_rate),
        groups(this->config.writer_config().time_groups.size()) {}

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

    void interrupt() override {
        if (this->dev != nullptr) this->dev->interrupt();
    }

    common::ReadResult
    read(x::breaker::Breaker &breaker, x::telem::Frame &fr) override {
        common::ReadResult res;
        const auto n_samples = this->config.samples_per_chan;
        common::initialize_frame(fr, this->config.inputs, this->groups, n_samples);
        for (auto &ser: *fr.series)
            ser.clear();
        if (fr.times != nullptr)
            for (auto &t: *fr.times)
                t.series.clear();
        for (size_t i = 0; i < n_samples; ++i) {
            size_t offset = 0;
            const auto start = this->sample_clock.wait(breaker);
            for (const auto &op: this->config.readers)
                if (res.error = op->read(this->dev, fr, offset); res.error) {
                    fr.clear();
                    if (!breaker.running())
                        res.error = driver::errors::NOMINAL_SHUTDOWN_ERROR;
                    return res;
                }
            const auto end = this->sample_clock.end();
            if (fr.times != nullptr)
                for (auto &t: *fr.times)
                    t.series.write(x::telem::Timestamp(end - (end - start) / 2));
        }
        return res;
    }

    [[nodiscard]] synnax::framer::WriterConfig writer_config() const override {
        return this->config.writer_config();
    }

    [[nodiscard]] std::vector<common::Input> inputs() const override {
        return this->config.inputs;
    }
};
}
