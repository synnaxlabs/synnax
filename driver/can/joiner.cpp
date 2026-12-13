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
#include <iterator>
#include <memory>
#include <span>
#include <utility>
#include <vector>

#include "driver/can/frame.h"
#include "driver/can/joiner.h"
#include "driver/can/port.h"

namespace driver::can {
namespace {
/// @brief PDU1_MASK and PDU2_MASK hold the bits of a J1939 identifier that give its
/// group: a PDU1 group has a destination address below them, and a PDU2 group has none.
constexpr std::uint32_t PDU1_MASK = 0x03FF0000U;
constexpr std::uint32_t PDU2_MASK = 0x03FFFF00U;
/// @brief CONTROL_GROUP and DATA_GROUP are the groups of the frames that open and
/// manage a J1939 transfer, and of the frames that carry its data.
constexpr std::uint32_t CONTROL_GROUP = 0x00EC0000U;
constexpr std::uint32_t DATA_GROUP = 0x00EB0000U;
/// @brief GLOBAL is the destination address of every node.
constexpr std::uint32_t GLOBAL = 0xFF;
/// @brief MIN_PDU2_FORMAT is the smallest PDU format of a PDU2 group.
constexpr std::uint32_t MIN_PDU2_FORMAT = 240;

/// @brief The first byte of a connection management frame says what it does.
constexpr std::uint8_t REQUEST_TO_SEND = 16;
constexpr std::uint8_t CLEAR_TO_SEND = 17;
constexpr std::uint8_t END_OF_MESSAGE = 19;
constexpr std::uint8_t BROADCAST = 32;
constexpr std::uint8_t ABORT = 255;

/// @brief DATA_BYTES is the number of bytes of a message in each data frame.
constexpr std::size_t DATA_BYTES = 7;
/// @brief START_BYTES is the number of bytes of a message in the first frame of a fast
/// packet.
constexpr std::size_t START_BYTES = 6;

/// @returns true when the group of the J1939 identifier id is a PDU1 group.
bool is_pdu1(const std::uint32_t id) {
    return (id >> 16 & 0xFFU) < MIN_PDU2_FORMAT;
}

/// @returns the bits of the J1939 identifier id that give its group.
std::uint32_t group_of(const std::uint32_t id) {
    return id & (is_pdu1(id) ? PDU1_MASK : PDU2_MASK);
}

/// @returns the key of the J1939 transfer from sender to receiver.
std::uint64_t j1939_key(const std::uint32_t sender, const std::uint32_t receiver) {
    return std::uint64_t{1} << 40 | sender << 8 | receiver;
}

/// @returns the key of the fast packet of sequence with the identifier id.
std::uint64_t packet_key(const std::uint32_t id, const std::uint8_t sequence) {
    return static_cast<std::uint64_t>(id & ~PRIORITY_MASK) << 3 | sequence;
}

/// @returns the filter of the data frames of a J1939 transport protocol group.
Filter protocol_filter(const std::uint32_t group) {
    return {
        .id = group | EXTENDED_FLAG,
        .mask = PDU1_MASK | EXTENDED_FLAG | REMOTE_FLAG,
    };
}

/// @returns true when one of filters selects a message with the identifier id.
bool selects(const std::vector<Filter> &filters, const std::uint32_t id) {
    return std::ranges::any_of(filters, [id](const Filter &f) {
        return f.matches(id);
    });
}
}

std::vector<Filter> port_filters(const std::vector<Selector> &selectors) {
    std::vector<Filter> out;
    const auto add = [&out](const Filter &f) {
        if (std::ranges::find(out, f) == out.end()) out.push_back(f);
    };
    for (const auto &s: selectors)
        add(s.filter);
    if (std::ranges::find(selectors, Transport::J1939, &Selector::transport) !=
        selectors.end()) {
        add(protocol_filter(CONTROL_GROUP));
        add(protocol_filter(DATA_GROUP));
    }
    return out;
}

void Joiner::select(const std::vector<Selector> &selectors) {
    this->groups.clear();
    this->packets.clear();
    for (const auto &s: selectors)
        if (s.transport == Transport::J1939)
            this->groups.push_back(s.filter);
        else if (s.transport == Transport::FAST_PACKET)
            this->packets.push_back(s.filter);
    if (this->idle()) this->clear();
}

void Joiner::clear() {
    this->by_key.clear();
    this->transfers.clear();
}

const std::vector<Ended> &
Joiner::join(const std::vector<Frame> &frames, const Time now) {
    this->ended.clear();
    for (std::size_t at = 0; at < frames.size(); at++) {
        const auto &f = frames[at];
        if (!f.extended || f.remote || f.fd) continue;
        const auto group = f.id & PDU1_MASK;
        if (group == CONTROL_GROUP && !this->groups.empty())
            this->control(f, at, now);
        else if (group == DATA_GROUP && !this->groups.empty())
            this->transfer(f, at, now);
        else if (selects(this->packets, f.id))
            this->packet(f, at, now);
    }
    if (frames.size() >= BATCH_SIZE) return this->ended;
    for (auto t = this->transfers.begin();
         t != this->transfers.end() && now - t->active >= BROADCAST_TIMEOUT.chrono();) {
        const auto late = t++;
        if (late->ordered || now - late->active >= CONNECTION_TIMEOUT.chrono())
            this->lose(late, frames.size());
    }
    return this->ended;
}

void Joiner::control(const Frame &f, const std::size_t at, const Time now) {
    if (f.length < MAX_CLASSIC_LENGTH) return;
    const auto source = f.id & 0xFFU;
    const auto destination = f.id >> 8 & 0xFFU;
    const auto &d = f.data;
    const auto group = group_of(
        std::uint32_t{d[5]} << 8 | std::uint32_t{d[6]} << 16 | std::uint32_t{d[7]} << 24
    );
    const auto action = d[0];
    if (action == REQUEST_TO_SEND || action == BROADCAST) {
        // A broadcast goes to every node, and a connection to one.
        if ((action == BROADCAST) != (destination == GLOBAL)) return;
        const auto id = group | (is_pdu1(group) ? destination << 8 : 0U) | source;
        const auto size = std::size_t{d[1]} | std::size_t{d[2]} << 8;
        const auto key = j1939_key(source, destination);
        this->replace(key, id, size, at);
        if (size <= MAX_CLASSIC_LENGTH || size > MAX_J1939_LENGTH ||
            d[3] != (size + DATA_BYTES - 1) / DATA_BYTES || !selects(this->groups, id))
            return;
        this->open(
            {.key = key,
             .transport = Transport::J1939,
             .id = id,
             .ordered = action == BROADCAST,
             .missing = size,
             .data = std::vector<std::uint8_t>(size)},
            at,
            now
        );
        return;
    }
    // The receiver answers the sender, so the addresses change places.
    const auto answered = this->find(j1939_key(destination, source));
    const bool answers = answered != this->transfers.end() &&
                         group_of(answered->id) == group;
    if (action == CLEAR_TO_SEND && answers)
        this->touch(answered, now);
    else if ((action == END_OF_MESSAGE || action == ABORT) && answers)
        this->lose(answered, at);
    if (action != ABORT) return;
    const auto sent = this->find(j1939_key(source, destination));
    if (sent != this->transfers.end() && group_of(sent->id) == group)
        this->lose(sent, at);
}

void Joiner::transfer(const Frame &f, const std::size_t at, const Time now) {
    const auto t = this->find(j1939_key(f.id & 0xFFU, f.id >> 8 & 0xFFU));
    if (t == this->transfers.end() || f.length == 0) return;
    const auto number = f.data[0];
    const auto offset = (std::size_t{number} - 1) * DATA_BYTES;
    // A number of 0 gives an offset past every message.
    if (offset >= t->data.size())
        this->lose(t, at);
    else
        this->place(t, f, number, offset, f.payload().subspan(1), at, now);
}

void Joiner::packet(const Frame &f, const std::size_t at, const Time now) {
    if (f.length == 0) return;
    const auto key = packet_key(f.id, f.data[0] >> 5);
    const auto number = static_cast<std::uint8_t>(f.data[0] & 0x1FU);
    if (number > 0) {
        const auto t = this->find(key);
        if (t == this->transfers.end()) return;
        const auto offset = START_BYTES + (std::size_t{number} - 1) * DATA_BYTES;
        if (offset >= t->data.size())
            this->lose(t, at);
        else
            this->place(t, f, number, offset, f.payload().subspan(1), at, now);
        return;
    }
    const std::size_t size = f.length > 1 ? f.data[1] : 0;
    this->replace(key, f.id, size, at);
    if (size == 0 || size > MAX_FAST_PACKET_LENGTH ||
        f.length < 2 + std::min(START_BYTES, size))
        return;
    const auto t = this->open(
        {.key = key,
         .transport = Transport::FAST_PACKET,
         .id = f.id,
         .missing = size,
         .data = std::vector<std::uint8_t>(size)},
        at,
        now
    );
    this->place(t, f, 0, 0, f.payload().subspan(2), at, now);
}

Joiner::Transfers::iterator Joiner::find(const std::uint64_t key) {
    const auto it = this->by_key.find(key);
    return it == this->by_key.end() ? this->transfers.end() : it->second;
}

void Joiner::replace(
    const std::uint64_t key,
    const std::uint32_t id,
    const std::size_t size,
    const std::size_t at
) {
    const auto t = this->find(key);
    if (t == this->transfers.end()) return;
    // A sender repeats a request that no one answered.
    if (!t->began && t->id == id && t->data.size() == size)
        this->erase(t);
    else
        this->lose(t, at);
}

Joiner::Transfers::iterator
Joiner::open(Transfer t, const std::size_t at, const Time now) {
    if (this->transfers.size() >= MAX_TRANSFERS)
        this->lose(this->transfers.begin(), at);
    t.active = now;
    this->transfers.push_back(std::move(t));
    const auto it = std::prev(this->transfers.end());
    this->by_key.emplace(it->key, it);
    return it;
}

void Joiner::place(
    const Transfers::iterator t,
    const Frame &f,
    const std::uint8_t number,
    const std::size_t offset,
    const std::span<const std::uint8_t> bytes,
    const std::size_t at,
    const Time now
) {
    this->touch(t, now);
    // A controller can receive one frame twice, and a connection sends frames again.
    if (t->got.test(number) && (!t->ordered || number == t->last)) return;
    const auto room = number == 0 ? START_BYTES : DATA_BYTES;
    const auto n = std::min(room, t->data.size() - offset);
    const bool whole = bytes.size() >= n;
    if (t->ordered && (!whole || (number != 0 && number != t->last + 1))) {
        this->lose(t, at);
        return;
    }
    // The receiver of a connection asks for a frame that is too short again.
    if (!whole) return;
    std::ranges::copy(
        bytes.first(n),
        t->data.begin() + static_cast<std::ptrdiff_t>(offset)
    );
    t->got.set(number);
    t->last = number;
    t->began = number != 0;
    t->missing -= n;
    if (t->missing > 0) return;
    this->ended.push_back({
        .at = at,
        .transport = t->transport,
        .message = {
            .id = t->id,
            .data = std::make_shared<const std::vector<std::uint8_t>>(
                std::move(t->data)
            ),
            .time = f.time,
        },
    });
    this->erase(t);
}

void Joiner::touch(const Transfers::iterator t, const Time now) {
    t->active = now;
    this->transfers.splice(this->transfers.end(), this->transfers, t);
}

void Joiner::lose(const Transfers::iterator t, const std::size_t at) {
    this->ended.push_back(
        {.at = at, .transport = t->transport, .message = {.id = t->id}}
    );
    this->erase(t);
}

void Joiner::erase(const Transfers::iterator t) {
    this->by_key.erase(t->key);
    this->transfers.erase(t);
}
}
