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
#include <cstdint>
#include <map>
#include <optional>
#include <set>
#include <string>
#include <tuple>
#include <type_traits>
#include <utility>
#include <variant>
#include <vector>

#include "client/cpp/channel/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/payload/types.gen.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"

#include "driver/codec/binding.h"
#include "driver/codec/errors.h"
#include "driver/codec/field.h"
#include "driver/codec/json.h"
#include "driver/codec/text.h"
#include "driver/errors/errors.h"
#include "driver/icd/writer.h"

namespace driver::icd {
namespace {
namespace icd = synnax::icd;

/// @brief sets the default of text field f to v. It returns the problem with v, to
/// follow the name of f, or nothing.
std::optional<std::string> set_value(icd::TextField &f, const icd::WriteValue &v) {
    const auto *value = std::get_if<icd::FloatWriteValue>(&v);
    if (value == nullptr) return " of kind float needs a value of its kind";
    std::visit([&](auto &t) { t.default_ = value->value; }, f);
    if (const auto err = codec::check_raw_limits(icd::base(f), value->value.value))
        return ": " + err.data();
    return std::nullopt;
}

/// @brief sets the default of binary field f to v. It returns the problem with v, to
/// follow the name of f, or nothing.
std::optional<std::string> set_value(icd::BinaryField &f, const icd::WriteValue &v) {
    return std::visit(
        [](auto &field, const auto &value) -> std::optional<std::string> {
            using F = std::decay_t<decltype(field)>;
            using V = std::decay_t<decltype(value)>;
            if constexpr (
                (std::is_same_v<F, icd::FloatBinaryField> &&
                 std::is_same_v<V, icd::FloatWriteValue>) ||
                (std::is_same_v<F, icd::IntegerBinaryField> &&
                 std::is_same_v<V, icd::IntegerWriteValue>) ||
                (std::is_same_v<F, icd::UnsignedBinaryField> &&
                 std::is_same_v<V, icd::UnsignedWriteValue>)
            ) {
                field.default_ = value.value;
                const auto raw = static_cast<double>(value.value.value);
                if (const auto err = codec::check_raw_limits(field, raw))
                    return ": " + err.data();
                return std::nullopt;
            } else
                return " of kind " + field.kind + " needs a value of its kind";
        },
        f,
        v
    );
}

/// @brief sets the default of field to value, and returns false when value is not of
/// the kind of field.
template<typename Field, typename Value>
bool set_default(Field &field, const Value &value) {
    if constexpr (
        std::is_same_v<Field, icd::TimestampJSONField> &&
        std::is_same_v<Value, icd::TimestampWriteValue>
    )
        field.default_ = icd::ConstantTimestampDefault{.value = value.value};
    else if constexpr (
        std::is_same_v<Field, icd::UUIDJSONField> &&
        std::is_same_v<Value, icd::UUIDWriteValue>
    )
        field.default_ = icd::ConstantUUIDDefault{.value = value.value};
    else if constexpr (requires { field.default_ = value.value; }) {
        // Kinds that share a C++ type, such as string and JSON, differ only by name.
        if (field.type != value.type) return false;
        field.default_ = value.value;
    } else
        return false;
    return true;
}

/// @brief sets the default of JSON field f to v. It returns the problem with v, to
/// follow the name of f, or nothing.
std::optional<std::string> set_value(icd::JSONField &f, const icd::WriteValue &v) {
    return std::visit(
        [](auto &field, const auto &value) -> std::optional<std::string> {
            if (!set_default(field, value))
                return " of kind " + field.type + " needs a value of its kind";
            using F = std::decay_t<decltype(field)>;
            if constexpr (
                std::is_same_v<F, icd::FloatJSONField> ||
                std::is_same_v<F, icd::IntegerJSONField> ||
                std::is_same_v<F, icd::UnsignedJSONField>
            ) {
                const auto raw = static_cast<double>(field.default_.value().value);
                // The value of a field with words is an entry value, which takes no
                // scale.
                const bool worded = field.states.has_value() &&
                                    !field.states->words.empty();
                if (const auto err = worded ? codec::check_limits(field, raw)
                                            : codec::check_raw_limits(field, raw))
                    return ": " + err.data();
            }
            return std::nullopt;
        },
        f,
        v
    );
}

/// @brief sets the value of each value binding of wm as the default of its field in
/// fields. It returns the problem, or nothing.
template<typename Field>
std::optional<std::string>
set_values(std::vector<Field> &fields, const icd::WriteMessage &wm) {
    std::map<icd::FieldKey, int> counts;
    for (const auto &b: wm.bindings)
        counts[icd::base(b).field]++;
    for (const auto &b: wm.bindings) {
        const auto *vb = std::get_if<icd::ValueWriteBinding>(&b);
        if (vb == nullptr) continue;
        const auto f = std::ranges::find(fields, vb->field, [](const Field &f) {
            return icd::base(f).key;
        });
        if (f == fields.end())
            return "field " + vb->field.to_string() + " does not exist";
        const auto &name = icd::base(*f).name;
        if (counts[vb->field] > 1)
            return "field " + name + " has more than one binding";
        if (auto problem = set_value(*f, vb->value)) return "field " + name + *problem;
    }
    return std::nullopt;
}

/// @brief returns why a write of msg that puts no field on a channel sends nothing: msg
/// has no fields, has only its identifier field, or has fields on no channel.
std::string unsent(const icd::Message &msg) {
    if (std::visit([](const auto &p) { return p.fields.empty(); }, msg.payload))
        return "has no fields";
    if (const auto *b = std::get_if<icd::BinaryPayload>(&msg.payload);
        b != nullptr && b->fields.size() == 1 && b->identifier.has_value())
        if (const auto *id = std::get_if<icd::FieldIdentifier>(&*b->identifier);
            id != nullptr && icd::base(b->fields.front()).key == id->field)
            return "has only its identifier field";
    return "has no field on a channel";
}

/// @brief Encoder encodes the payloads of one message.
using Encoder = std::
    variant<codec::BinaryEncoder, codec::TextEncoder, codec::JSONEncoder>;

/// @brief returns the encoder of msg, which wm sends, with bindings as the codec
/// bindings of the channel bindings of wm. Each value binding of wm sends its value as
/// the default of its field.
/// @returns CONFIGURATION_ERROR when a value binding names no field, a field has two
/// bindings, a value is not of its field's kind, a value decodes outside the min and
/// max of its field, or the encoder refuses the message.
std::pair<Encoder, x::errors::Error> encoder_of(
    const icd::Message &msg,
    const icd::WriteMessage &wm,
    std::vector<codec::Binding> bindings,
    const codec::Enumerations &enumerations
) {
    std::optional<std::string> problem;
    Encoder encoder;
    x::errors::Error err;
    const auto build = [&](auto m, const auto create) {
        problem = set_values(m.payload.fields, wm);
        if (!problem) std::tie(encoder, err) = create(m);
    };
    std::visit(
        [&]<typename Payload>(const Payload &payload) {
            if constexpr (std::is_same_v<Payload, icd::BinaryPayload>)
                build(
                    codec::BinaryMessage{
                        .name = msg.name,
                        .payload = payload,
                        .bindings = std::move(bindings),
                    },
                    codec::BinaryEncoder::create
                );
            else if constexpr (std::is_same_v<Payload, icd::TextPayload>)
                build(
                    codec::TextMessage{
                        .name = msg.name,
                        .payload = payload,
                        .bindings = std::move(bindings),
                    },
                    codec::TextEncoder::create
                );
            else {
                static_assert(std::is_same_v<Payload, icd::JSONPayload>);
                build(
                    codec::JSONMessage{
                        .name = msg.name,
                        .payload = payload,
                        .bindings = std::move(bindings),
                        .enumerations = enumerations,
                    },
                    codec::JSONEncoder::create
                );
            }
        },
        msg.payload
    );
    if (problem)
        return {
            Encoder{},
            x::errors::Error(
                driver::errors::CONFIGURATION_ERROR,
                "message " + msg.name + ": " + *problem
            ),
        };
    return {std::move(encoder), err};
}

/// @returns the message of ic that wm sends, or CONFIGURATION_ERROR when ic does not
/// have it.
std::pair<const icd::Message *, x::errors::Error>
message_of(const icd::WriteMessage &wm, const icd::ICD &ic) {
    const auto msg = std::ranges::find(ic.messages, wm.message, &icd::Message::key);
    if (msg == ic.messages.end())
        return {
            nullptr,
            x::errors::Error(
                driver::errors::CONFIGURATION_ERROR,
                "the ICD " + ic.name + " does not have the message"
            ),
        };
    return {&*msg, x::errors::NIL};
}

/// @returns the name of the field of msg with key, or the key when msg has no such
/// field.
std::string name_of(const icd::Message &msg, const icd::FieldKey &key) {
    std::string name = key.to_string();
    std::visit(
        [&](const auto &p) {
            for (const auto &f: p.fields)
                if (icd::base(f).key == key) name = icd::base(f).name;
        },
        msg.payload
    );
    return name;
}

/// @returns err, or, when err is the codec::UNFILLED error of a field of msg, the
/// error that a request of msg gives that field: a request fills a field with a value,
/// not a channel.
x::errors::Error unvalued(const icd::Message &msg, const x::errors::Error &err) {
    if (!err.matches(codec::UNFILLED)) return err;
    std::optional<std::string> name;
    std::visit(
        [&](const auto &p) {
            for (const auto &f: p.fields)
                if (codec::unfilled(msg.name, icd::base(f).name).data() == err.data())
                    name = icd::base(f).name;
        },
        msg.payload
    );
    if (!name.has_value()) return err;
    return {
        driver::errors::CONFIGURATION_ERROR,
        "message " + msg.name + ": field " + *name + " needs a value or a default",
    };
}

/// @brief replaces the sample of last with sample i of s, in the data type of s.
void set_last(x::telem::Series &last, const x::telem::Series &s, const std::size_t i) {
    if (last.data_type() != s.data_type()) {
        last = s.sample(static_cast<int>(i));
        return;
    }
    last.clear();
    if (s.data_type().is_variable()) {
        last.write(s.at<std::string>(static_cast<int>(i)));
        return;
    }
    const auto *bytes = reinterpret_cast<const std::uint8_t *>(s.data());
    last.write(bytes + (i * s.data_type().density()), 1);
}
}

std::pair<Writer, x::errors::Error> Writer::create(
    const icd::WriteMessage &wm,
    const icd::ICD &ic,
    const std::map<synnax::channel::Key, synnax::channel::Channel> &channels,
    const codec::Enumerations &enumerations
) {
    const auto [msg, msg_err] = message_of(wm, ic);
    if (msg_err) return {Writer{}, msg_err};
    const auto refuse = [&msg](const std::string &message) {
        return std::pair{
            Writer{},
            x::errors::Error(
                driver::errors::CONFIGURATION_ERROR,
                "message " + msg->name + ": " + message
            ),
        };
    };
    if (std::ranges::none_of(wm.bindings, [](const icd::WriteBinding &b) {
            return std::holds_alternative<icd::ChannelWriteBinding>(b);
        }))
        return {
            Writer{},
            x::errors::Error(
                driver::errors::CONFIGURATION_ERROR,
                "message \"" + msg->name + "\" " + unsent(*msg)
            ),
        };
    Writer w;
    std::vector<codec::Binding> bindings;
    for (const auto &b: wm.bindings) {
        const auto *cb = std::get_if<icd::ChannelWriteBinding>(&b);
        if (cb == nullptr) continue;
        const auto ch = channels.find(cb->channel);
        if (ch == channels.end())
            return refuse("channel " + std::to_string(cb->channel) + " does not exist");
        w.channels.push_back(cb->channel);
        w.last.emplace_back(ch->second.data_type, 1);
        w.previous.emplace_back(ch->second.data_type, 1);
        bindings.push_back({.field = cb->field, .data_type = ch->second.data_type});
    }
    auto [encoder, err] = encoder_of(*msg, wm, std::move(bindings), enumerations);
    if (err) return {Writer{}, err};
    w.encoder = std::move(encoder);
    w.commands.resize(w.channels.size());
    w.updated.resize(w.channels.size());
    return {std::move(w), x::errors::NIL};
}

std::optional<Writer::Command>
Writer::command(const std::size_t binding, std::size_t i) const {
    for (const auto *s: this->commands[binding]) {
        if (i < s->size()) return Command{.series = s, .index = i};
        i -= s->size();
    }
    return std::nullopt;
}

std::size_t Writer::gather(const x::telem::Frame &fr) {
    for (auto &series: this->commands)
        series.clear();
    for (const auto &[key, s]: fr)
        for (std::size_t b = 0; b < this->channels.size(); b++)
            if (this->channels[b] == key) this->commands[b].push_back(&s);
    std::size_t n = 0;
    for (const auto &series: this->commands) {
        std::size_t size = 0;
        for (const auto *s: series)
            size += s->size();
        n = std::max(n, size);
    }
    return n;
}

bool Writer::apply(const std::size_t row, Result &result) {
    std::swap(this->last, this->previous);
    bool good = false;
    for (std::size_t b = 0; b < this->channels.size(); b++) {
        if (const auto cmd = this->command(b, row); cmd.has_value()) {
            const auto err = this->check(b, *cmd->series, cmd->index);
            if (!err) {
                set_last(this->last[b], *cmd->series, cmd->index);
                this->updated[b] = true;
                good = true;
                continue;
            }
            if (!result.refused) result.refused = err;
            if (!std::ranges::contains(result.refused_channels, this->channels[b]))
                result.refused_channels.push_back(this->channels[b]);
        }
        if (this->updated[b]) this->last[b].copy_from(this->previous[b]);
        this->updated[b] = false;
    }
    return good;
}

Writer::Result
Writer::write(const x::telem::Frame &fr, const Send &send, x::telem::Frame *taken) {
    const auto rows = this->gather(fr);
    Result result;
    for (std::size_t row = 0; row < rows && !result.error; row++) {
        if (!this->apply(row, result)) continue;
        if (!this->ready()) {
            for (std::size_t b = 0; b < this->channels.size(); b++)
                if (this->updated[b])
                    this->waiting.try_emplace(b, this->previous[b].deep_copy());
            continue;
        }
        result.error = this->send_ready(send);
        if (result.error) this->take_back(fr, taken);
        this->waiting.clear();
    }
    return result;
}

void Writer::take_back(const x::telem::Frame &fr, x::telem::Frame *taken) {
    std::swap(this->last, this->previous);
    this->drop_waiting(fr, taken);
}

x::errors::Error Writer::check(
    const std::size_t binding,
    const x::telem::Series &s,
    const std::size_t i
) {
    return std::visit([&](auto &e) { return e.check(binding, s, i); }, this->encoder);
}

bool Writer::has_good_command(const x::telem::Frame &fr, const std::size_t binding) {
    for (const auto &[key, s]: fr)
        if (key == this->channels[binding])
            for (std::size_t i = 0; i < s.size(); i++)
                if (!this->check(binding, s, i)) return true;
    return false;
}

void Writer::drop_waiting(const x::telem::Frame &fr, x::telem::Frame *taken) {
    for (auto &[b, before]: this->waiting) {
        const auto channel = this->channels[b];
        if (taken != nullptr && !taken->contains(channel) &&
            !this->has_good_command(fr, b))
            taken->emplace(channel, this->last[b].deep_copy());
        this->last[b] = std::move(before);
        this->updated[b] = true;
    }
    this->waiting.clear();
}

Writer::Result Writer::keep(const x::telem::Frame &fr) {
    const auto rows = this->gather(fr);
    Result result;
    for (std::size_t row = 0; row < rows; row++)
        this->apply(row, result);
    return result;
}

Writer::Fields Writer::fields() const {
    Fields fields;
    fields.reserve(this->last.size());
    for (const auto &l: this->last)
        fields.push_back(l.deep_copy());
    return fields;
}

Writer::Fields Writer::sent_fields() const {
    auto fields = this->fields();
    for (const auto &[b, before]: this->waiting)
        fields[b] = before.deep_copy();
    return fields;
}

std::set<synnax::channel::Key> Writer::commanded() const {
    std::set<synnax::channel::Key> keys;
    for (std::size_t b = 0; b < this->channels.size(); b++)
        if (this->updated[b] || this->waiting.contains(b))
            keys.insert(this->channels[b]);
    return keys;
}

bool Writer::binds(const x::telem::Frame &fr) const {
    return std::ranges::any_of(this->channels, [&fr](const auto channel) {
        return fr.contains(channel);
    });
}

void Writer::restore(Fields fields) {
    this->last = std::move(fields);
    this->updated.assign(this->updated.size(), true);
    this->waiting.clear();
}

void Writer::reset() {
    for (auto &l: this->last)
        l.clear();
    this->updated.assign(this->updated.size(), true);
    this->waiting.clear();
}

bool Writer::ready() {
    return std::visit([this](auto &e) { return e.ready(this->last); }, this->encoder);
}

x::errors::Error Writer::encode(const Send &send) {
    if (!this->ready()) return x::errors::NIL;
    return this->send_ready(send);
}

x::errors::Error Writer::send_ready(const Send &send) {
    if (auto err = std::visit(
            [&](auto &e) { return e.encode(this->last, this->payload); },
            this->encoder
        ))
        return err;
    return send(this->payload);
}

std::string Writer::format() const {
    return std::visit(
        []<typename E>(const E &) -> std::string {
            if constexpr (std::is_same_v<E, codec::BinaryEncoder>)
                return x::payload::FORMAT_BINARY;
            else if constexpr (std::is_same_v<E, codec::TextEncoder>)
                return x::payload::FORMAT_TEXT;
            else {
                static_assert(std::is_same_v<E, codec::JSONEncoder>);
                return x::payload::FORMAT_JSON;
            }
        },
        this->encoder
    );
}

std::pair<Request, x::errors::Error> Request::create(
    const icd::WriteMessage &wm,
    const icd::ICD &ic,
    const codec::Enumerations &enumerations
) {
    const auto [msg, msg_err] = message_of(wm, ic);
    if (msg_err) return {Request{}, msg_err};
    for (const auto &b: wm.bindings) {
        const auto *cb = std::get_if<icd::ChannelWriteBinding>(&b);
        if (cb == nullptr) continue;
        return {
            Request{},
            x::errors::Error(
                driver::errors::CONFIGURATION_ERROR,
                "message " + msg->name + ": field " + name_of(*msg, cb->field) +
                    " of a request takes a value, not a channel"
            ),
        };
    }
    Request r;
    auto [encoder, err] = encoder_of(*msg, wm, {}, enumerations);
    if (err) return {Request{}, unvalued(*msg, err)};
    r.encoder = std::move(encoder);
    std::vector<std::uint8_t> payload;
    if (const auto encode_err = r.encode(payload))
        return {
            Request{},
            x::errors::Error(driver::errors::CONFIGURATION_ERROR, encode_err.data()),
        };
    return {std::move(r), x::errors::NIL};
}

x::errors::Error Request::encode(std::vector<std::uint8_t> &payload) {
    return std::visit([&](auto &e) { return e.encode({}, payload); }, this->encoder);
}
}
