// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cstddef>
#include <map>
#include <memory>
#include <optional>
#include <set>
#include <span>
#include <string>
#include <type_traits>
#include <utility>
#include <variant>
#include <vector>

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/icd/json.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/telem.h"

#include "driver/bus/frame.h"
#include "driver/bus/poller.h"
#include "driver/bus/receiver.h"
#include "driver/codec/framing/framing.h"
#include "driver/common/common.h"
#include "driver/common/read_task.h"
#include "driver/errors/errors.h"
#include "driver/icd/reader.h"
#include "driver/icd/writer.h"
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

/// @returns the warning about a reply to the request named name, which arrived after
/// its reply time and which no rule claims, so the task dropped it.
common::Warning late_reply(const std::string &name) {
    return {
        .message = "Dropped late reply",
        .description = "A reply to message " + name +
                       " arrived after its reply time. It has no identifier, prefix, "
                       "or match rule, so it could be the reply to the next request. "
                       "Raise the reply time of message " +
                       name + ".",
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

/// @returns true when p has no identifier, prefix, or match rule, so a decoder takes
/// its message for a payload that no other message claims.
bool unclaimed(const synnax::icd::Payload &p) {
    return std::visit(
        []<typename P>(const P &v) {
            if constexpr (std::is_same_v<P, synnax::icd::BinaryPayload>)
                return !v.identifier.has_value();
            else if constexpr (std::is_same_v<P, synnax::icd::TextPayload>)
                return v.prefix.empty();
            else
                return !v.match.has_value();
        },
        p
    );
}

/// @returns the name of the rule that tells the messages of p apart.
std::string rule_of(const synnax::icd::Payload &p) {
    if (std::holds_alternative<synnax::icd::TextPayload>(p)) return "prefix";
    if (std::holds_alternative<synnax::icd::JSONPayload>(p)) return "match rule";
    return "identifier";
}

/// @brief Read is a message that the reader of a receiver reads.
struct Read {
    synnax::icd::Key icd;
    synnax::icd::MessageKey message;
    /// @brief position is the position of the message in the reader.
    std::size_t position = 0;
    /// @brief name names the message, and its ICD when the receiver reads several.
    std::string name;
    /// @brief rule names the rule that tells the message apart from the others.
    std::string rule;
    /// @brief unclaimed is true when the message has no identifier, prefix, or match
    /// rule.
    bool unclaimed = false;
};

/// @returns the message of ic with key, or null.
const synnax::icd::Message *
message_of(const synnax::icd::ICD &ic, const synnax::icd::MessageKey &key) {
    const auto msg = std::ranges::find(ic.messages, key, &synnax::icd::Message::key);
    return msg == ic.messages.end() ? nullptr : &*msg;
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
    for (const auto &entry: entries) {
        const auto ic = std::ranges::find(icds, entry.icd, &synnax::icd::ICD::key);
        if (ic == icds.end())
            return {
                Receiver{},
                refuse("ICD " + entry.icd.to_string() + " does not exist"),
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
        sources.push_back({.ic = *ic, .reads = entry.messages});
    }
    const bool several = std::ranges::any_of(sources, [&](const auto &src) {
        return src.ic.key != sources.front().ic.key;
    });
    const auto name_of =
        [several](const synnax::icd::ICD &ic, const synnax::icd::Message &msg) {
            return several ? msg.name + " of ICD " + ic.name : msg.name;
        };
    std::vector<Read> reads;
    std::set<std::size_t> formats;
    std::size_t positions = 0;
    for (const auto &[ic, entry_reads]: sources)
        for (const auto &rm: entry_reads) {
            const auto position = positions++;
            const auto *msg = message_of(ic, rm.message);
            if (msg != nullptr) formats.insert(msg->payload.index());
            if (msg == nullptr || std::ranges::any_of(reads, [&](const Read &rd) {
                    return rd.icd == ic.key && rd.message == rm.message;
                }))
                continue;
            reads.push_back({
                .icd = ic.key,
                .message = rm.message,
                .position = position,
                .name = name_of(ic, *msg),
                .rule = rule_of(msg->payload),
                .unclaimed = unclaimed(msg->payload),
            });
        }
    std::set<std::size_t> named;
    for (std::size_t i = 0; i < entries.size(); i++) {
        const auto &ic = sources[i].ic;
        for (const auto &rq: entries[i].requests) {
            const auto *msg = message_of(ic, rq.message.message);
            std::string name;
            std::vector<bool> replies(positions, false);
            std::vector<const Read *> unclaimed_replies;
            if (msg != nullptr) {
                name = name_of(ic, *msg);
                for (const auto &key: msg->replies) {
                    const auto rd = std::ranges::find_if(reads, [&](const Read &rd) {
                        return rd.icd == ic.key && rd.message == key;
                    });
                    if (rd == reads.end()) continue;
                    replies[rd->position] = true;
                    if (rd->unclaimed &&
                        !std::ranges::contains(unclaimed_replies, &*rd))
                        unclaimed_replies.push_back(&*rd);
                }
            }
            if (unclaimed_replies.size() > 1 && formats.size() == 1)
                return {
                    Receiver{},
                    refuse(
                        "replies " + unclaimed_replies[0]->name + " and " +
                        unclaimed_replies[1]->name + " of message " +
                        name_of(ic, *msg) + " both have no " +
                        unclaimed_replies[0]->rule +
                        ", so the task cannot tell them apart"
                    ),
                };
            std::optional<std::size_t> unclaimed;
            if (!unclaimed_replies.empty()) {
                unclaimed = unclaimed_replies.front()->position;
                named.insert(*unclaimed);
            }
            r.requests.push_back({
                .name = std::move(name),
                .replies = std::move(replies),
                .unclaimed = unclaimed,
            });
        }
    }
    std::vector<const Read *> unclaimed_reads;
    for (const auto &rd: reads)
        if (rd.unclaimed) unclaimed_reads.push_back(&rd);
    if (unclaimed_reads.size() > 1 && formats.size() == 1)
        for (std::size_t k = 0; k < unclaimed_reads.size(); k++) {
            const auto *rd = unclaimed_reads[k];
            if (named.contains(rd->position)) continue;
            const auto *first = k == 0 ? rd : unclaimed_reads[0];
            const auto *second = k == 0 ? unclaimed_reads[1] : rd;
            return {
                Receiver{},
                refuse(
                    "messages " + first->name + " and " + second->name +
                    " both have no " + first->rule + ", and no request names " +
                    rd->name + " as its reply"
                ),
            };
        }
    auto [reader, reader_err] = icd::Reader::create(
        sources,
        channels,
        enumerations,
        0,
        named
    );
    if (reader_err) return {Receiver{}, reader_err};
    r.reader = std::move(reader);
    if (!sources.empty())
        if (const auto &framing = sources.front().ic.framing; framing.has_value()) {
            auto [framer, err] = codec::framing::create(*framing);
            if (err) return {Receiver{}, err};
            r.framer = std::move(framer);
        }
    // outgoing returns the Outgoing of wm, the request of entry i that kind names,
    // after one encode checks that the framing holds it.
    const auto outgoing =
        [&](const std::size_t i,
            const synnax::icd::WriteMessage &wm,
            const std::string &kind) -> std::pair<Outgoing, x::errors::Error> {
        const auto &ic = sources[i].ic;
        auto [request, err] = icd::Request::create(wm, ic, enumerations);
        if (err) return {Outgoing{}, err};
        Outgoing out{
            .request = std::move(request),
            .kind = frame_kind(ic, *message_of(ic, wm.message)),
        };
        if (const auto encode_err = r.encode(out).second)
            return {Outgoing{}, unframed(ic, entries[i], kind, encode_err)};
        return {std::move(out), x::errors::NIL};
    };
    for (std::size_t i = 0; i < entries.size(); i++)
        if (const auto &wm = entries[i].start_request; wm.has_value()) {
            auto [start, err] = outgoing(i, *wm, "start request");
            if (err) return {Receiver{}, err};
            r.starts.push_back(std::move(start));
        }
    std::vector<Poller::Timing> timings;
    timings.reserve(r.requests.size());
    std::size_t next = 0;
    for (std::size_t i = 0; i < entries.size(); i++)
        for (const auto &rq: entries[i].requests) {
            auto [out, err] = outgoing(i, rq.message, "request");
            if (err) return {Receiver{}, err};
            r.requests[next++].outgoing = std::move(out);
            timings.push_back({
                .period = rq.rate.period(),
                .reply_time = message_of(sources[i].ic, rq.message.message)
                                  ->reply_time.value_or(REPLY_TIME),
            });
        }
    r.poller = Poller(timings);
    return {std::move(r), x::errors::NIL};
}

void Receiver::parse(
    const std::span<const std::uint8_t> payload,
    x::telem::Frame &fr,
    common::Warning &warning,
    const bool early
) {
    this->stamp = std::max(this->received, this->stamp + x::telem::NANOSECOND);
    std::optional<std::size_t> waiting;
    if (!early) waiting = this->poller.waiting();
    std::optional<std::size_t> reply;
    if (waiting.has_value()) reply = this->requests[*waiting].unclaimed;
    auto [message, err] = this->reader
                              .read(payload, this->stamp, fr, BATCH, false, reply);
    if (message.has_value() && waiting.has_value() &&
        this->requests[*waiting].replies[*message])
        this->poller.replied();
    if (early && !message.has_value() && !err && this->late.has_value() &&
        this->requests[*this->late].unclaimed.has_value() && warning.empty())
        warning = late_reply(this->requests[*this->late].name);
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
        // Frames read the bytes of the framer in order, so the next frame starts in
        // the bytes that arrived before the last request while some of them are left.
        const bool early = this->arrived - this->framer->pending() < this->before;
        const auto [frame, err] = this->framer->next();
        if (err) {
            if (warning.empty()) warning = dropped(err);
            continue;
        }
        if (!frame.has_value()) break;
        n++;
        this->parse(*frame, fr, warning, early);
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

std::pair<std::span<const std::uint8_t>, x::errors::Error>
Receiver::encode(Outgoing &out) {
    if (auto err = out.request.encode(this->payload)) return {{}, err};
    if (this->framer == nullptr) return {this->payload, x::errors::NIL};
    this->framed.clear();
    if (auto err = this->framer->encode(this->payload, this->framed)) return {{}, err};
    return {this->framed, x::errors::NIL};
}

x::errors::Error Receiver::start(transport::Transport &t) {
    for (; this->started < this->starts.size(); this->started++) {
        auto &out = this->starts[this->started];
        const auto [bytes, err] = this->encode(out);
        if (err) return err;
        if (auto write_err = t.write(bytes, out.kind, transport::WRITE_TIMEOUT))
            return write_err;
    }
    return x::errors::NIL;
}

std::pair<x::telem::TimeSpan, x::errors::Error>
Receiver::send(transport::Transport &t) {
    if (this->requests.empty()) return {READ_TIMEOUT, x::errors::NIL};
    const auto now = this->now();
    if (const auto due = this->poller.due(now); due.has_value()) {
        auto &out = this->requests[*due].outgoing;
        const auto [bytes, err] = this->encode(out);
        if (err) return {READ_TIMEOUT, err};
        if (auto write_err = t.write(bytes, out.kind, transport::WRITE_TIMEOUT))
            return {READ_TIMEOUT, write_err};
        this->late = this->poller.waiting();
        this->before = this->arrived;
        this->poller.sent(*due, now);
    }
    return {std::min(READ_TIMEOUT, this->poller.wait(now)), x::errors::NIL};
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
        this->arrived += chunk.data.size();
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
