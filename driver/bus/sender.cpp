// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cstdint>
#include <map>
#include <memory>
#include <span>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/telem.h"

#include "driver/bus/frame.h"
#include "driver/bus/sender.h"
#include "driver/codec/framing/framing.h"
#include "driver/common/common.h"
#include "driver/errors/errors.h"
#include "driver/icd/writer.h"
#include "driver/transport/errors.h"
#include "driver/transport/transport.h"

namespace driver::bus {
namespace {
x::errors::Error refuse(const std::string &text) {
    return {driver::errors::CONFIGURATION_ERROR, text};
}
}

std::pair<Sender, x::errors::Error> Sender::create(
    const std::vector<synnax::bus::WriteTarget> &targets,
    const std::vector<synnax::icd::ICD> &icds,
    const std::map<synnax::channel::Key, synnax::channel::Channel> &channels,
    const codec::Enumerations &enumerations,
    const bool datagram,
    transport::Clock now,
    const Header &header
) {
    Sender s;
    s.now = std::move(now);
    for (const auto &target: targets) {
        const auto ic = std::ranges::find(icds, target.icd, &synnax::icd::ICD::key);
        if (ic == icds.end())
            return {
                Sender{},
                refuse("ICD " + target.icd.to_string() + " does not exist"),
            };
        if (!datagram && !ic->framing.has_value())
            return {
                Sender{},
                refuse("ICD " + ic->name + " has no framing to split the stream with"),
            };
        auto [writer, err] = icd::Writer::create(
            target.message,
            *ic,
            channels,
            enumerations
        );
        if (err) return {Sender{}, err};
        const auto msg = std::ranges::find(
            ic->messages,
            target.message.message,
            &synnax::icd::Message::key
        );
        Delivery d{
            .writer = std::move(writer),
            .kind = frame_kind(*ic, *msg),
            .period = target.period,
        };
        if (header != nullptr) {
            auto [encode, header_err] = header(*ic, *msg);
            if (header_err) return {Sender{}, header_err};
            d.encode = std::move(encode);
        } else if (ic->framing.has_value()) {
            auto [framer, framer_err] = codec::framing::create(*ic->framing);
            if (framer_err)
                return {
                    Sender{},
                    x::errors::Error(
                        framer_err,
                        "ICD " + ic->name + ": " + framer_err.data()
                    ),
                };
            d.encode = [framer = std::shared_ptr(std::move(framer))](
                           const std::span<const std::uint8_t> payload,
                           std::vector<std::uint8_t> &out
                       ) { return framer->encode(payload, out); };
        }
        s.deliveries.push_back(std::move(d));
    }
    return {std::move(s), x::errors::NIL};
}

std::pair<std::span<const std::uint8_t>, x::errors::Error>
Sender::frame(const Delivery &d, const std::span<const std::uint8_t> payload) {
    if (!d.encode) return {payload, x::errors::NIL};
    this->framed.clear();
    if (auto err = d.encode(payload, this->framed)) return {{}, err};
    return {this->framed, x::errors::NIL};
}

std::pair<common::Warning, x::errors::Error> Sender::write(
    const std::pair<transport::Transport *, x::errors::Error> &t,
    const x::telem::Frame &fr,
    x::telem::Frame *taken
) {
    const auto &[transport, closed] = t;
    x::errors::Error transport_err;
    x::errors::Error error;
    x::errors::Error refused;
    this->refused_channels.clear();
    const auto record = [&](const icd::Writer::Result &res) {
        if (!refused) refused = res.refused;
        for (const auto ch: res.refused_channels)
            if (!std::ranges::contains(this->refused_channels, ch))
                this->refused_channels.push_back(ch);
        if (transport::closes(res.error))
            transport_err = res.error;
        else if (!error)
            error = res.error;
    };
    for (auto &d: this->deliveries)
        if (!d.period.has_value() && !transport_err)
            record(d.writer.write(
                fr,
                [&](const auto payload) {
                    if (closed) return closed;
                    const auto [bytes, err] = this->frame(d, payload);
                    if (err) return err;
                    return transport->write(bytes, d.kind, transport::WRITE_TIMEOUT);
                },
                taken
            ));
    // These go last, so that they keep no command of a write that closes the transport.
    for (auto &d: this->deliveries)
        if (d.period.has_value())
            record(d.writer.keep(fr, transport_err ? transport_err : closed));
    common::Warning warning;
    if (refused)
        warning = {.message = "Skipped invalid command", .description = refused.data()};
    const auto err = transport_err ? transport_err : error;
    if (err)
        // The caller sends fr and taken again or drops them, so no command may wait
        // past the failure and go out later with another one.
        for (auto &d: this->deliveries)
            if (!d.period.has_value() && d.writer.binds(fr))
                d.writer.drop_waiting(fr, taken);
    return {warning, err};
}

std::pair<x::telem::TimeSpan, x::errors::Error> Sender::send(transport::Transport &t) {
    auto wait = x::telem::TimeSpan::max();
    x::errors::Error error;
    x::errors::Error transport_err;
    const auto now = this->now();
    for (auto &d: this->deliveries) {
        if (!d.period.has_value()) continue;
        const auto period = d.period->chrono();
        if (now >= d.next) {
            if (!transport_err) {
                const auto err = d.writer.encode([&](const auto payload) {
                    const auto [bytes, frame_err] = this->frame(d, payload);
                    if (frame_err) return frame_err;
                    return t.write(bytes, d.kind, transport::WRITE_TIMEOUT);
                });
                if (transport::closes(err))
                    transport_err = err;
                else if (!error)
                    error = err;
            }
            d.next += period;
            if (d.next <= now) d.next = now + period;
        }
        wait = std::min(wait, x::telem::TimeSpan(d.next - now));
    }
    return {wait, transport_err ? transport_err : error};
}

void Sender::reset() {
    for (auto &d: this->deliveries) {
        d.writer.reset();
        d.next = {};
    }
}

bool Sender::periodic() const {
    return std::ranges::any_of(this->deliveries, [](const Delivery &d) {
        return d.period.has_value();
    });
}
}
