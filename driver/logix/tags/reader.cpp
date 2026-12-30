// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <chrono>
#include <cstddef>
#include <cstdint>
#include <functional>
#include <memory>
#include <string>
#include <unordered_map>
#include <utility>
#include <vector>

#include "x/cpp/errors/errors.h"

#include "driver/common/block.h"
#include "driver/logix/address/address.h"
#include "driver/logix/connection/batch.h"
#include "driver/logix/connection/connection.h"
#include "driver/logix/errors/errors.h"
#include "driver/logix/tags/reader.h"
#include "driver/logix/value/value.h"

namespace driver::logix::tags {
Reader::Reader(
    const std::vector<address::Address> &addresses,
    connection::Config config,
    connection::Batch &batch,
    std::vector<connection::Group> connections,
    std::function<Clock::time_point()> now
):
    client(std::move(config), batch, std::move(connections)),
    now(std::move(now)),
    readings(addresses.size()) {
    std::unordered_map<std::string, std::size_t> places;
    for (std::size_t i = 0; i < addresses.size(); i++) {
        const auto [place, added] = places.try_emplace(
            addresses[i].key(),
            this->groups.size()
        );
        if (added) this->groups.emplace_back();
        this->groups[place->second].members.push_back({addresses[i], i});
    }
    for (auto &group: this->groups)
        forget(group);
}

void Reader::forget(Group &group) {
    group.type.reset();
    group.requests.clear();
    group.requests.emplace_back();
}

void Reader::fail(const std::vector<Field> &fields, const x::errors::Error &err) {
    for (const auto &field: fields)
        this->readings[field.position].error = err;
}

void Reader::plan(
    Group &group,
    const value::Type type,
    std::unique_ptr<connection::Handle> probe
) {
    group.type = type;
    group.requests.clear();
    std::vector<Field> fields;
    for (const auto &[address, position]: group.members) {
        auto &reading = this->readings[position];
        reading.error = value::check(address, type);
        if (reading.error) continue;
        Field field{
            .position = position,
            .address = address.element.value_or(0),
            .bit = address.bit,
        };
        if (type == value::Type::DWORD) {
            field.bit = field.address % value::BITS_PER_DWORD;
            field.address /= value::BITS_PER_DWORD;
        }
        fields.push_back(field);
    }
    if (fields.empty()) {
        group.retry_at = this->now() + RETRY_DELAY;
        return;
    }
    std::ranges::stable_sort(fields, {}, &Field::address);
    for (const auto &block:
         common::plan_blocks(fields, MAX_BLOCK_SIZE / value::size(type), MAX_GAP))
        group.requests.push_back({
            .fields = std::vector(
                fields.begin() + static_cast<std::ptrdiff_t>(block.first),
                fields.begin() + static_cast<std::ptrdiff_t>(block.last)
            ),
            .start = block.start,
            .count = block.count,
        });
    // The request that found the type reads the first element, which is often the only
    // one that the group needs.
    auto &first = group.requests.front();
    if (first.start != 0 || first.count != 1) return;
    first.handle = std::move(probe);
    first.accepted = true;
}

x::errors::Error Reader::settle(Request &request, std::vector<Request> &next) {
    const auto err = request.handle->error();
    if (!err) {
        request.accepted = true;
        next.push_back(std::move(request));
        return x::errors::NIL;
    }
    // A handle that the controller refused stays refused, so a new one asks again.
    request.handle.reset();
    if (!err.matches(errors::REFUSED)) {
        next.push_back(std::move(request));
        return err;
    }
    if (request.count > 1 && request.fields.size() > 1) {
        // An index past the end of the array refuses the whole block. Halving it finds
        // the bad ones and keeps the rest together.
        const auto middle = request.fields.begin() +
                            static_cast<std::ptrdiff_t>(request.fields.size() / 2);
        for (const auto &half:
             {std::vector(request.fields.begin(), middle),
              std::vector(middle, request.fields.end())})
            next.push_back({
                .fields = half,
                .start = half.front().address,
                .count = half.back().address - half.front().address + 1,
            });
        return x::errors::NIL;
    }
    request.refusal = err;
    request.retry_at = this->now() + RETRY_DELAY;
    next.push_back(std::move(request));
    return x::errors::NIL;
}

x::errors::Error Reader::open() {
    const auto now = this->now();
    for (auto &group: this->groups)
        if (group.requests.empty() && group.retry_at <= now) forget(group);
    while (true) {
        bool waiting = false;
        for (auto &group: this->groups)
            for (auto &request: group.requests) {
                if (request.accepted) continue;
                if (request.handle == nullptr && request.retry_at <= now) {
                    const auto &address = group.members.front().address;
                    request.handle = this->client.open(
                        address.at(request.start),
                        request.count
                    );
                }
                waiting = waiting || request.handle != nullptr;
            }
        if (!waiting) return x::errors::NIL;
        if (auto err = this->client.wait()) return err;
        x::errors::Error failure;
        for (auto &group: this->groups) {
            const bool settled = std::ranges::none_of(
                group.requests,
                [](const Request &r) { return !r.accepted && r.handle != nullptr; }
            );
            if (settled) continue;
            std::vector<Request> next;
            for (auto &request: group.requests) {
                if (request.accepted || request.handle == nullptr) {
                    next.push_back(std::move(request));
                    continue;
                }
                if (auto err = this->settle(request, next)) failure = err;
            }
            group.requests = std::move(next);
            if (group.type.has_value() || !group.requests.front().accepted) continue;
            auto &probe = group.requests.front();
            const auto [type, err] = value::parse_type(probe.handle->type());
            if (err) {
                probe.accepted = false;
                probe.handle.reset();
                probe.refusal = err;
                probe.retry_at = now + RETRY_DELAY;
                continue;
            }
            this->plan(group, type, std::move(probe.handle));
        }
        if (failure) return failure;
    }
}

x::errors::Error Reader::collect(Group &group) {
    if (!group.type.has_value()) {
        for (const auto &member: group.members)
            this->readings[member.position].error = group.requests.front().refusal;
        return x::errors::NIL;
    }
    const auto type = *group.type;
    const auto size = value::size(type);
    bool changed = false;
    for (const auto &request: group.requests) {
        if (!request.accepted) {
            this->fail(request.fields, request.refusal);
            continue;
        }
        if (const auto err = request.handle->error()) {
            if (!err.matches(errors::REFUSED)) return err;
            this->fail(request.fields, err);
            // A block that worked before can hold an index past the end of an array
            // that a download made smaller.
            changed = changed || err.matches(errors::TYPE_CHANGED) || request.count > 1;
            continue;
        }
        this->buffer.resize(request.count * size);
        if (!request.handle->get(this->buffer)) {
            this->fail(
                request.fields,
                {errors::REFUSED, "the controller sent too little data"}
            );
            changed = true;
            continue;
        }
        for (const auto &field: request.fields) {
            auto &reading = this->readings[field.position];
            const auto *data = this->buffer.data() +
                               (field.address - request.start) * size;
            if (field.bit.has_value())
                reading.value = static_cast<std::uint8_t>(
                    value::decode_bit(data, *field.bit)
                );
            else
                reading.value = value::decode(type, data);
            reading.error = x::errors::NIL;
        }
    }
    if (changed) forget(group);
    return x::errors::NIL;
}

x::errors::Error Reader::read() {
    // A read that gave up can leave requests in flight.
    if (auto err = this->client.wait()) return err;
    if (auto err = this->open()) return err;
    for (auto &group: this->groups)
        for (auto &request: group.requests)
            if (request.accepted) request.handle->read();
    if (auto err = this->client.wait()) return err;
    for (auto &group: this->groups)
        if (auto err = this->collect(group)) return err;
    return x::errors::NIL;
}
}
