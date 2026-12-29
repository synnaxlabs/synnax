// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <memory>
#include <optional>
#include <set>
#include <string>
#include <tuple>
#include <unordered_map>
#include <utility>
#include <vector>

#include "client/cpp/logix/controller/types.gen.h"
#include "client/cpp/logix/json.gen.h"
#include "client/cpp/synnax.h"
#include "client/cpp/task/json.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/frame.h"

#include "driver/common/output.h"
#include "driver/common/status.h"
#include "driver/common/write_task.h"
#include "driver/errors/errors.h"
#include "driver/logix/address/address.h"
#include "driver/logix/connection/batch.h"
#include "driver/logix/connection/connection.h"
#include "driver/logix/errors/errors.h"
#include "driver/logix/locator.h"
#include "driver/logix/problems.h"
#include "driver/logix/tags/writer.h"
#include "driver/logix/value/value.h"
#include "driver/task/task.h"

namespace driver::logix {
/// @brief a tag that takes the commands of a channel.
struct OutputChan {
    /// @brief the name of the tag as the user typed it.
    std::string tag;
    address::Address address;
    /// @brief the channel whose commands the task writes to the tag.
    synnax::channel::Channel ch;
};

struct WriteTaskConfig : synnax::task::PersistConfig {
    synnax::logix::controller::Key controller;
    std::vector<OutputChan> channels;

    WriteTaskConfig(
        const std::shared_ptr<synnax::Synnax> &client,
        x::json::Parser &parser
    ):
        synnax::task::PersistConfig(synnax::task::PersistConfig::parse(parser)) {
        const auto device = parser.field<std::optional<synnax::logix::controller::Key>>(
            "device"
        );
        if (!device.has_value()) parser.field_err("device", "this field is required");
        // The tag that takes commands from each channel.
        std::unordered_map<synnax::channel::Key, std::string> claimed;
        std::set<std::tuple<
            std::string,
            std::optional<std::uint32_t>,
            std::optional<std::uint8_t>>>
            written;
        std::vector<std::pair<x::json::Parser, synnax::channel::Key>> bindings;
        parser.iter("channels", [&](x::json::Parser &cp) {
            const auto channel = synnax::logix::WriteChannel::parse(cp);
            if (channel.disabled) return;
            auto [address, err] = address::parse(channel.tag);
            if (err)
                cp.field_err("tag", err.data());
            else if (!written.emplace(address.key(), address.element, address.bit)
                          .second)
                cp.field_err("tag", "another channel in the task writes to it");
            if (channel.cmd_channel == 0)
                cp.field_err("cmd_channel", "channel must be specified");
            else if (
                const auto [it, added] = claimed.try_emplace(
                    channel.cmd_channel,
                    channel.tag
                );
                !added
            )
                cp.field_err(
                    "cmd_channel",
                    common::shared_channel_message(
                        client->channels,
                        it->first,
                        it->second,
                        channel.tag
                    )
                );
            bindings.emplace_back(cp, channel.cmd_channel);
            this->channels.push_back({channel.tag, std::move(address), {}});
        });
        if (this->channels.empty())
            parser.field_err("channels", "task must have at least one enabled channel");
        if (!parser.ok()) return;
        this->controller = device.value();
        if (const auto err = Locator(client, this->controller).locate().second)
            parser.field_err("device", common::config_err_description(err));
        std::vector<synnax::channel::Key> keys;
        keys.reserve(bindings.size());
        for (const auto &[_, key]: bindings)
            keys.push_back(key);
        auto [retrieved, err] = client->channels.retrieve(keys);
        if (err) {
            parser.field_err("channels", "failed to retrieve channels: " + err.data());
            return;
        }
        for (std::size_t i = 0; i < retrieved.size(); i++) {
            if (const auto &dt = retrieved[i].data_type; !value::is_channel_type(dt))
                bindings[i].first.field_err(
                    "cmd_channel",
                    "must be a numeric channel, not a " + dt.name() + " channel"
                );
            this->channels[i].ch = std::move(retrieved[i]);
        }
    }

    /// @returns the command channels.
    [[nodiscard]] std::vector<synnax::channel::Channel> cmd_channels() const {
        std::vector<synnax::channel::Channel> chs;
        chs.reserve(this->channels.size());
        for (const auto &ch: this->channels)
            chs.push_back(ch.ch);
        return chs;
    }

    static std::pair<WriteTaskConfig, x::errors::Error> parse(
        const std::shared_ptr<synnax::Synnax> &client,
        const synnax::task::Task &task
    ) {
        auto parser = x::json::Parser(task.config);
        WriteTaskConfig cfg(client, parser);
        return {std::move(cfg), parser.error()};
    }
};

/// @brief writes the commands of a task to the tags of one controller.
class WriteTaskSink final : public common::Sink {
    const WriteTaskConfig cfg;
    /// @brief the position of the output of each command channel in the config.
    std::unordered_map<synnax::channel::Key, std::size_t> positions;
    Locator locator;
    const std::vector<connection::Group> groups;
    /// @brief outlives writer, whose requests count in it.
    connection::Batch batch;
    /// @brief where writer looks for the controller.
    connection::Config config;
    std::unique_ptr<tags::Writer> writer;
    /// @brief whether the last write lost the controller, which can have moved.
    bool lost = false;

    /// @brief points the writer at the address of the controller in the Core.
    x::errors::Error locate() {
        auto [found, err] = this->locator.locate();
        if (err) return err;
        if (this->writer != nullptr && found == this->config) return x::errors::NIL;
        std::vector<address::Address> addresses;
        addresses.reserve(this->cfg.channels.size());
        for (const auto &ch: this->cfg.channels)
            addresses.push_back(ch.address);
        this->writer = std::make_unique<tags::Writer>(
            addresses,
            found,
            this->batch,
            this->groups
        );
        this->config = std::move(found);
        return x::errors::NIL;
    }

public:
    /// @param groups the connections that the task may open.
    WriteTaskSink(
        std::shared_ptr<synnax::Synnax> client,
        WriteTaskConfig cfg,
        std::vector<connection::Group> groups
    ):
        Sink(cfg.cmd_channels()),
        cfg(std::move(cfg)),
        locator(std::move(client), this->cfg.controller),
        groups(std::move(groups)) {
        for (std::size_t i = 0; i < this->cfg.channels.size(); i++)
            this->positions[this->cfg.channels[i].ch.key] = i;
    }

    /// @brief retrieves the controller again, so a new address takes effect, and finds
    /// its tags. A controller that is off does not stop the start, since each command
    /// connects again.
    x::errors::Error start(const std::string &, x::breaker::Breaker &) override {
        this->locator.forget();
        if (auto err = this->locate()) return err;
        const auto err = this->writer->open();
        this->lost = err.matches(errors::TEMPORARY_ERROR);
        return this->lost ? x::errors::NIL : err;
    }

    x::errors::Error stop() override {
        this->writer.reset();
        return x::errors::NIL;
    }

    /// @brief writes the last command of each channel in the frame. A command that the
    /// controller refuses does not stop the others.
    /// @returns errors::UNREACHABLE or errors::BAD_PATH when the connection fails. The
    /// pipeline then checks the age of the commands before it writes them again.
    x::errors::Error write(x::telem::Frame &frame) override {
        if (this->lost)
            if (auto err = this->locate()) return err;
        std::vector<tags::Command> commands;
        for (const auto &[key, series]: frame)
            if (const auto it = this->positions.find(key);
                it != this->positions.end() && !series.empty())
                commands.push_back({
                    .position = it->second,
                    .value = series.at(-1),
                });
        if (commands.empty()) return x::errors::NIL;
        const auto err = this->writer->write(commands);
        this->lost = err.matches(errors::TEMPORARY_ERROR);
        if (err) return err;
        Problems problems;
        for (const auto &command: commands) {
            if (!command.error) continue;
            const auto &[tag, _, ch] = this->cfg.channels[command.position];
            this->refuse(ch.key);
            problems.add(ch.name, tag, command.error);
        }
        if (auto warning = problems.warning("Failed to write commands");
            !warning.empty())
            this->warn(std::move(warning));
        return x::errors::NIL;
    }
};
}
