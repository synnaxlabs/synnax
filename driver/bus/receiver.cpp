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
#include <map>
#include <memory>
#include <optional>
#include <span>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/icd/json.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/telem.h"

#include "driver/bus/frame.h"
#include "driver/bus/receiver.h"
#include "driver/codec/framing/framing.h"
#include "driver/common/common.h"
#include "driver/common/read_task.h"
#include "driver/errors/errors.h"
#include "driver/icd/reader.h"
#include "driver/transport/transport.h"

namespace driver::bus {
namespace {
common::Warning dropped(const x::errors::Error &err) {
    return {.message = "Dropped invalid data", .description = err.data()};
}

/// @returns the warning about the line errors and overruns of chunk. It names only the
/// kinds that occurred, so its text stays the same from read to read.
common::Warning line_errors(const transport::Chunk &chunk) {
    std::string kinds;
    if (chunk.errors > 0) kinds = "parity errors, framing errors, or breaks";
    if (chunk.overruns > 0)
        kinds += kinds.empty() ? "receive overruns" : ", and receive overruns";
    return {
        .message = "Received serial line errors",
        .description = "The port reported " + kinds +
                       ". Check that the baud rate, parity, and data bits match the "
                       "device.",
    };
}

/// @returns the warning about the messages that a transport dropped.
common::Warning dropped_messages() {
    return {
        .message = "Dropped messages",
        .description = "The device sent messages larger than its maximum message "
                       "size, or more messages than it holds before the task reads "
                       "them. Raise the maximum message size of the device.",
    };
}

x::errors::Error refuse(const std::string &text) {
    return {driver::errors::CONFIGURATION_ERROR, text};
}

/// @brief returns the framing of ic as JSON, or null when it has none.
x::json::json framing_of(const synnax::icd::ICD &ic) {
    if (!ic.framing.has_value()) return nullptr;
    return synnax::icd::to_json(*ic.framing);
}

/// @brief names the messages of ic that entry reads, such as message "a", messages
/// "a", "b", or no messages. Two entries of one ICD read different messages, so the
/// names tell them apart.
std::string reads_of(const synnax::icd::ICD &ic, const synnax::bus::ReadEntry &entry) {
    std::string names;
    std::size_t count = 0;
    for (const auto &read: entry.messages) {
        const auto msg = std::ranges::find(
            ic.messages,
            read.message,
            &synnax::icd::Message::key
        );
        if (msg == ic.messages.end()) continue;
        if (count++ > 0) names += ", ";
        names += "\"" + msg->name + "\"";
    }
    if (count == 0) return "no messages";
    return (count == 1 ? "message " : "messages ") + names;
}

/// @returns the frame kind of the first message of ic that entry reads, or of a text
/// message when it reads none.
transport::FrameKind
kind_of(const synnax::icd::ICD &ic, const synnax::bus::ReadEntry &entry) {
    const auto fallback = keeps_text(ic.framing) ? transport::FrameKind::TEXT
                                                 : transport::FrameKind::BINARY;
    if (entry.messages.empty()) return fallback;
    const auto msg = std::ranges::find(
        ic.messages,
        entry.messages.front().message,
        &synnax::icd::Message::key
    );
    if (msg == ic.messages.end()) return fallback;
    return frame_kind(ic, *msg);
}

/// @returns the error that the framing of ic cannot hold the request of entry, named
/// kind, for the reason err.
x::errors::Error unframed(
    const synnax::icd::ICD &ic,
    const synnax::bus::ReadEntry &entry,
    const std::string &kind,
    const x::errors::Error &err
) {
    return refuse(
        "the framing of ICD " + ic.name + " cannot hold the " + kind +
        " of the entry that reads " + reads_of(ic, entry) + ": " + err.data()
    );
}
}

std::pair<Receiver, x::errors::Error> Receiver::create(
    const std::vector<synnax::bus::ReadEntry> &entries,
    const std::vector<synnax::icd::ICD> &icds,
    const std::map<synnax::channel::Key, synnax::channel::Channel> &channels,
    const codec::Enumerations &enumerations,
    const bool datagram,
    transport::Clock now
) {
    Receiver r;
    r.datagram = datagram;
    r.now = std::move(now);
    std::vector<icd::Reader::Source> sources;
    sources.reserve(entries.size());
    for (std::size_t i = 0; i < entries.size(); i++) {
        const auto ic = std::ranges::find(icds, entries[i].icd, &synnax::icd::ICD::key);
        if (ic == icds.end())
            return {
                Receiver{},
                refuse("ICD " + entries[i].icd.to_string() + " does not exist"),
            };
        if (!datagram && !ic->framing.has_value())
            return {
                Receiver{},
                refuse("ICD " + ic->name + " has no framing to split the stream with"),
            };
        if (!sources.empty() && framing_of(sources.front().ic) != framing_of(*ic))
            return {
                Receiver{},
                refuse(
                    "ICDs " + sources.front().ic.name + " and " + ic->name +
                    " frame the stream differently"
                ),
            };
        sources.push_back({.ic = *ic, .reads = entries[i].messages});
        r.owners.insert(r.owners.end(), entries[i].messages.size(), i);
    }
    auto [reader, reader_err] = icd::Reader::create(sources, channels, enumerations);
    if (reader_err) return {Receiver{}, reader_err};
    r.reader = std::move(reader);
    if (!sources.empty())
        if (const auto &framing = sources.front().ic.framing; framing.has_value()) {
            auto [framer, err] = codec::framing::create(*framing);
            if (err) return {Receiver{}, err};
            r.framer = std::move(framer);
        }
    for (std::size_t i = 0; i < entries.size(); i++) {
        const auto &request = entries[i].start_request;
        if (request.empty()) continue;
        Request start{.kind = kind_of(sources[i].ic, entries[i])};
        if (r.framer == nullptr)
            start.bytes = request;
        else if (const auto err = r.framer->encode(request, start.bytes))
            return {
                Receiver{},
                unframed(sources[i].ic, entries[i], "start request", err)
            };
        r.starts.push_back(std::move(start));
    }
    for (std::size_t i = 0; i < entries.size(); i++) {
        const auto &entry_poll = entries[i].poll;
        if (!entry_poll.has_value()) continue;
        const auto &poll = *entry_poll;
        Poll p{
            .entry = i,
            .query = {.kind = kind_of(sources[i].ic, entries[i])},
            .period = poll.rate.period(),
        };
        if (r.framer == nullptr)
            p.query.bytes = poll.query;
        else if (const auto err = r.framer->encode(poll.query, p.query.bytes))
            return {Receiver{}, unframed(sources[i].ic, entries[i], "poll query", err)};
        r.polls.push_back(std::move(p));
    }
    return {std::move(r), x::errors::NIL};
}

void Receiver::parse(
    const std::span<const std::uint8_t> payload,
    x::telem::Frame &fr,
    common::Warning &warning
) {
    this->stamp = std::max(this->received, this->stamp + x::telem::NANOSECOND);
    auto [message, err] = this->reader.read(payload, this->stamp, fr, BATCH);
    if (message.has_value() && this->reply.has_value() &&
        this->reply->entry == this->owners[*message])
        this->reply.reset();
    if (!err && !this->reader.failures().empty())
        err = this->reader.failures().front().error;
    if (err && warning.empty())
        warning = {.message = "Failed to decode message", .description = err.data()};
    if (auto stall = this->reader.stall_warning(); !stall.empty() && warning.empty())
        warning = {
            .message = "Index timestamps not increasing",
            .description = std::move(stall),
        };
}

std::size_t
Receiver::drain(std::size_t n, x::telem::Frame &fr, common::Warning &warning) {
    while (n < BATCH) {
        const auto [frame, err] = this->framer->next();
        if (err) {
            if (warning.empty()) warning = dropped(err);
            continue;
        }
        if (!frame.has_value()) break;
        n++;
        this->parse(*frame, fr, warning);
    }
    return n;
}

std::size_t Receiver::decode(x::telem::Frame &fr, common::Warning &warning) {
    auto n = this->drain(0, fr, warning);
    if (!this->datagram) return n;
    while (n < BATCH && this->framer->pending() > 0) {
        const auto err = this->framer->idle();
        if (!err) break;
        if (warning.empty()) warning = dropped(err);
        n = this->drain(n, fr, warning);
    }
    if (n == BATCH) return n;
    if (const auto left = this->framer->pending(); left > 0 && warning.empty())
        warning = dropped(
            x::errors::Error(
                x::errors::VALIDATION,
                "dropped " + std::to_string(left) +
                    " bytes of a partial frame at the end of a datagram"
            )
        );
    this->framer->clear();
    return n;
}

x::errors::Error Receiver::start(transport::Transport &t) {
    for (; this->started < this->starts.size(); this->started++) {
        const auto &[bytes, kind] = this->starts[this->started];
        if (auto err = t.write(bytes, kind, transport::WRITE_TIMEOUT)) return err;
    }
    return x::errors::NIL;
}

std::pair<x::telem::TimeSpan, x::errors::Error>
Receiver::send(transport::Transport &t) {
    if (this->polls.empty()) return {READ_TIMEOUT, x::errors::NIL};
    const auto now = this->now();
    if (this->reply.has_value() && now >= this->reply->deadline) this->reply.reset();
    if (const auto p = std::ranges::min_element(this->polls, {}, &Poll::next);
        !this->reply.has_value() && now >= p->next) {
        if (auto err = t.write(p->query.bytes, p->query.kind, transport::WRITE_TIMEOUT))
            return {READ_TIMEOUT, err};
        this->reply = Reply{
            .entry = p->entry,
            .deadline = now + REPLY_TIMEOUT.chrono()
        };
        p->next += p->period.chrono();
        if (p->next <= now) p->next = now + p->period.chrono();
    }
    auto ready = std::ranges::min_element(this->polls, {}, &Poll::next)->next;
    if (this->reply.has_value()) ready = std::max(ready, this->reply->deadline);
    return {std::min(READ_TIMEOUT, x::telem::TimeSpan(ready - now)), x::errors::NIL};
}

std::vector<synnax::channel::Key> Receiver::channels() const {
    return this->reader.channels();
}

std::vector<std::vector<synnax::channel::Key>> Receiver::time_groups() const {
    return this->reader.time_groups();
}

std::vector<synnax::channel::Key> Receiver::indexes() const {
    return this->reader.indexes();
}

void Receiver::drop() {
    if (this->framer != nullptr) this->framer->clear();
}

void Receiver::reopen() {
    this->drop();
    this->started = 0;
}

common::ReadResult Receiver::fail(const x::errors::Error &err) {
    this->drop();
    return {.error = err};
}

common::ReadResult Receiver::read(transport::Transport &t, x::telem::Frame &fr) {
    common::ReadResult res;
    if (const auto start_err = this->start(t)) return this->fail(start_err);
    const auto [timeout, send_err] = this->send(t);
    if (send_err) return this->fail(send_err);
    if (this->framer != nullptr && this->decode(fr, res.warning) > 0) return res;
    const auto [chunk, err] = t.read(timeout);
    if (err) return this->fail(err);
    if ((chunk.errors > 0 || chunk.overruns > 0) && res.warning.empty())
        res.warning = line_errors(chunk);
    if (chunk.dropped > 0 && res.warning.empty()) res.warning = dropped_messages();
    if (this->framer == nullptr) {
        this->received = chunk.time;
        if (!chunk.data.empty()) this->parse(chunk.data, fr, res.warning);
        return res;
    }
    if (!chunk.data.empty()) {
        this->quiet = x::telem::TimeSpan::ZERO();
        this->framer->write(chunk.data);
        this->received = chunk.time;
    } else if (!this->datagram) {
        this->quiet += timeout;
        if (this->quiet >= READ_TIMEOUT) {
            this->quiet = x::telem::TimeSpan::ZERO();
            if (const auto idle_err = this->framer->idle();
                idle_err && res.warning.empty())
                res.warning = dropped(idle_err);
        }
    }
    this->decode(fr, res.warning);
    return res;
}
}
