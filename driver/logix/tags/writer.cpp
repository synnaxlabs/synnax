// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <cstddef>
#include <functional>
#include <string>
#include <utility>
#include <vector>

#include "x/cpp/errors/errors.h"

#include "driver/logix/address/address.h"
#include "driver/logix/connection/batch.h"
#include "driver/logix/connection/connection.h"
#include "driver/logix/errors/errors.h"
#include "driver/logix/tags/writer.h"
#include "driver/logix/value/value.h"

namespace driver::logix::tags {
Writer::Writer(
    const std::vector<address::Address> &addresses,
    connection::Config config,
    connection::Batch &batch,
    std::vector<connection::Group> connections,
    std::function<Clock::time_point()> now
):
    client(std::move(config), batch, std::move(connections)), now(std::move(now)) {
    this->targets.reserve(addresses.size());
    for (const auto &address: addresses)
        this->targets.push_back({.address = address});
}

bool Writer::Target::writes_bit() const {
    return this->address.bit.has_value() || this->type == value::Type::DWORD;
}

std::string Writer::Target::name() const {
    const auto element = this->address.element.value_or(0);
    if (this->type == value::Type::DWORD)
        return this->address.at(element / value::BITS_PER_DWORD) + "." +
               std::to_string(element % value::BITS_PER_DWORD);
    auto name = this->address.at(element);
    if (this->address.bit.has_value()) name += "." + std::to_string(*this->address.bit);
    return name;
}

void Writer::Target::forget() {
    this->handle.reset();
    this->type.reset();
    this->ready = false;
}

x::errors::Error Writer::open(const std::vector<Command *> &commands) {
    while (true) {
        bool waiting = false;
        for (const auto *command: commands) {
            auto &target = this->targets[command->position];
            if (command->error || target.ready) continue;
            waiting = true;
            if (target.handle != nullptr) continue;
            // The first element has the type of every element, and it exists in each
            // array. Element 33 of a BOOL array is in word 1, not word 33.
            target.handle = this->client.open(
                target.type.has_value() ? target.name() : target.address.at(0)
            );
        }
        if (!waiting) return x::errors::NIL;
        if (auto err = this->client.wait()) return err;
        for (auto *command: commands) {
            auto &target = this->targets[command->position];
            if (command->error || target.ready) continue;
            if (const auto err = target.handle->error()) {
                target.forget();
                if (!err.matches(errors::REFUSED)) return err;
                command->error = err;
                continue;
            }
            if (target.type.has_value()) {
                target.ready = true;
                continue;
            }
            auto [type, err] = value::parse_type(target.handle->type());
            if (!err) err = value::check(target.address, type);
            if (err) {
                target.forget();
                command->error = err;
                continue;
            }
            target.type = type;
            target.ready = target.name() == target.address.at(0);
            if (!target.ready) target.handle.reset();
        }
    }
}

std::pair<std::vector<Command *>, x::errors::Error>
Writer::send(const std::vector<Command *> &commands, const Clock::time_point latest) {
    if (auto err = this->open(commands)) return {{}, err};
    if (this->now() > latest) return {{}, this->client.unreachable()};
    for (auto *command: commands) {
        if (command->error) continue;
        auto &target = this->targets[command->position];
        bool accepted = false;
        if (target.writes_bit()) {
            const auto [on, err] = value::to_bit(command->value);
            command->error = err;
            if (!err) accepted = target.handle->set_bit(on);
        } else {
            const auto [data, err] = value::encode(target.type.value(), command->value);
            command->error = err;
            if (!err) accepted = target.handle->set(data);
        }
        if (command->error) continue;
        if (accepted)
            target.handle->write();
        else
            command->error = x::errors::Error(
                errors::REFUSED,
                "the controller holds another size of data for it"
            );
    }
    auto failure = this->client.wait();
    std::vector<Command *> refused;
    for (auto *command: commands) {
        auto &target = this->targets[command->position];
        if (command->error) continue;
        command->error = target.handle->error();
        if (!command->error) continue;
        if (command->error.matches(errors::REFUSED))
            refused.push_back(command);
        else
            failure = command->error;
        target.forget();
    }
    return {std::move(refused), failure};
}

x::errors::Error Writer::open() {
    std::vector<Command> commands(this->targets.size());
    std::vector<Command *> pending;
    pending.reserve(commands.size());
    for (std::size_t i = 0; i < commands.size(); i++) {
        commands[i].position = i;
        pending.push_back(&commands[i]);
    }
    if (auto err = this->client.wait()) return err;
    return this->open(pending);
}

x::errors::Error Writer::write(std::vector<Command> &commands) {
    const auto latest = this->now() + connection::REQUEST_TIMEOUT;
    std::vector<Command *> pending;
    pending.reserve(commands.size());
    for (auto &command: commands) {
        command.error = x::errors::NIL;
        pending.push_back(&command);
    }
    if (auto err = this->client.wait()) return err;
    const auto [refused, err] = this->send(pending, latest);
    if (err || refused.empty()) return err;
    for (auto *command: refused)
        command->error = x::errors::NIL;
    return this->send(refused, latest).second;
}
}
