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
#include <limits>
#include <map>
#include <optional>
#include <set>
#include <span>
#include <string>
#include <string_view>
#include <type_traits>
#include <unordered_map>
#include <utility>
#include <variant>
#include <vector>

#include "client/cpp/channel/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/strings/strings.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"

#include "driver/codec/binary.h"
#include "driver/codec/json.h"
#include "driver/codec/text.h"
#include "driver/errors/errors.h"
#include "driver/icd/reader.h"

namespace driver::icd {
namespace {
/// @brief maps each channel that a read writes to the message that writes it.
using Writers = std::unordered_map<synnax::channel::Key, std::string>;

/// @brief records that the message name writes to key, which no other binding may.
x::errors::Error
claim(Writers &writers, const synnax::channel::Key key, const std::string &name) {
    const auto [other, claimed] = writers.try_emplace(key, name);
    if (claimed) return x::errors::NIL;
    const auto ch = std::to_string(key);
    if (other->second == name)
        return x::errors::Error(
            driver::errors::CONFIGURATION_ERROR,
            "message " + name + " writes to channel " + ch + " twice"
        );
    return x::errors::Error(
        driver::errors::CONFIGURATION_ERROR,
        "messages " + other->second + " and " + name + " write to the same channel " +
            ch
    );
}

/// @brief reports whether a read fills a missing value of the field f, a variant of
/// field kinds, from its default. A now or random default is the value of a send, so a
/// read ignores it.
template<typename Field>
bool has_read_default(const Field &f) {
    return std::visit(
        []<typename F>(const F &v) {
            if (!v.default_.has_value()) return false;
            if constexpr (std::is_same_v<F, synnax::icd::TimestampJSONField>)
                return std::holds_alternative<synnax::icd::ConstantTimestampDefault>(
                    *v.default_
                );
            else if constexpr (std::is_same_v<F, synnax::icd::UUIDJSONField>)
                return std::holds_alternative<synnax::icd::ConstantUUIDDefault>(
                    *v.default_
                );
            else
                return true;
        },
        f
    );
}

/// @brief returns the error text of a read of msg that reads no fields. It says whether
/// msg has no fields or the read reads none of them. of names the ICD of msg, or is
/// empty.
std::string unbound(const synnax::icd::Message &msg, const std::string &of) {
    const auto quoted = "message \"" + msg.name + "\"" + of;
    if (std::visit([](const auto &p) { return p.fields.empty(); }, msg.payload))
        return quoted + " has no fields";
    return "the task reads no fields of " + quoted;
}

/// @brief returns the field of payload with key, or nullptr when payload has none.
template<typename Payload>
const auto *find_field(const Payload &payload, const synnax::icd::FieldKey &key) {
    const auto f = std::ranges::find_if(payload.fields, [&key](const auto &v) {
        return synnax::icd::base(v).key == key;
    });
    return f == payload.fields.end() ? nullptr : &*f;
}

/// @brief returns how a failure names the field of payload with key: its pointer in a
/// JSON message, or else its name. Returns key when payload has no such field.
template<typename Payload>
std::string field_label(const Payload &payload, const synnax::icd::FieldKey &key) {
    const auto *f = find_field(payload, key);
    if (f == nullptr) return key.to_string();
    if constexpr (std::is_same_v<Payload, synnax::icd::JSONPayload>)
        return synnax::icd::base(*f).pointer;
    else
        return synnax::icd::base(*f).name;
}

/// @brief returns the name of the field of payload with key, or key when payload has no
/// such field.
template<typename Payload>
std::string field_name(const Payload &payload, const synnax::icd::FieldKey &key) {
    const auto *f = find_field(payload, key);
    return f == nullptr ? key.to_string() : synnax::icd::base(*f).name;
}

/// @brief rejects a time field that payload does not hold, that is not a timestamp
/// field, or that takes a constant default, and a field of indexed, the fields that
/// write index channels, that takes a constant default. Each payload that leaves out
/// such a field would write the same time again.
template<typename Payload>
x::errors::Error check_time(
    const synnax::icd::ReadMessage &rm,
    const Payload &payload,
    const std::vector<synnax::icd::FieldKey> &indexed
) {
    if (rm.time.has_value()) {
        const auto *f = find_field(payload, *rm.time);
        if (f == nullptr)
            return x::errors::Error(
                driver::errors::CONFIGURATION_ERROR,
                "the time field " + rm.time->to_string() + " does not exist"
            );
        const auto &name = synnax::icd::base(*f).name;
        const bool timestamp = std::visit(
            []<typename F>(const F &) {
                return std::is_same_v<F, synnax::icd::TimestampJSONField>;
            },
            *f
        );
        if (!timestamp)
            return x::errors::Error(
                driver::errors::CONFIGURATION_ERROR,
                "the time field " + name + " must be a timestamp field"
            );
        if (has_read_default(*f))
            return x::errors::Error(
                driver::errors::CONFIGURATION_ERROR,
                "the time field " + name + " cannot take a constant default"
            );
    }
    for (const auto &key: indexed)
        if (const auto *f = find_field(payload, key);
            f != nullptr && has_read_default(*f))
            return x::errors::Error(
                driver::errors::CONFIGURATION_ERROR,
                "field " + synnax::icd::base(*f).name +
                    " writes to an index channel, so it cannot take a constant "
                    "default"
            );
    return x::errors::NIL;
}

/// @brief returns the multiplexor values that select f, or nothing when every frame of
/// its message holds a sample for it.
std::optional<Selection> selection(const synnax::icd::BinaryField &f) {
    const auto &b = synnax::icd::base(f);
    if (!b.multiplexor.has_value() || has_read_default(f)) return std::nullopt;
    auto values = b.multiplex_values;
    std::ranges::sort(values);
    return std::pair{*b.multiplexor, std::move(values)};
}

/// @brief returns the multiplexor values that select the field of payload with key, or
/// nothing when each payload holds the field.
std::optional<Selection>
selection_in(const synnax::icd::Payload &payload, const synnax::icd::FieldKey &key) {
    const auto *p = std::get_if<synnax::icd::BinaryPayload>(&payload);
    if (p == nullptr) return std::nullopt;
    const auto *f = find_field(*p, key);
    return f == nullptr ? std::nullopt : selection(*f);
}

/// @brief rejects two bound fields on one index channel that different multiplexor
/// values select, since a frame would then write one without the other. groups holds
/// the group of each binding of rm, and indexes the index channel of each group.
x::errors::Error check_selections(
    const synnax::icd::ReadMessage &rm,
    const synnax::icd::BinaryPayload &payload,
    const std::vector<std::optional<std::size_t>> &groups,
    const std::vector<synnax::channel::Key> &indexes
) {
    std::map<
        std::size_t,
        std::pair<const synnax::icd::BinaryField *, std::optional<Selection>>>
        first;
    for (std::size_t k = 0; k < rm.bindings.size(); k++) {
        const auto group = groups[k];
        if (!group.has_value()) continue;
        const auto f = std::ranges::find(
            payload.fields,
            rm.bindings[k].field,
            [](const synnax::icd::BinaryField &v) { return synnax::icd::base(v).key; }
        );
        if (f == payload.fields.end()) continue;
        auto sel = selection(*f);
        const auto [seen, added] = first.try_emplace(*group, &*f, sel);
        if (added || seen->second.second == sel) continue;
        return x::errors::Error(
            driver::errors::CONFIGURATION_ERROR,
            "fields " + synnax::icd::base(*seen->second.first).name + " and " +
                synnax::icd::base(*f).name + " share index channel " +
                std::to_string(indexes[*group]) +
                ", but different multiplexor values select them"
        );
    }
    return x::errors::NIL;
}

/// @brief returns the series of fr for key, after adding an empty series of dt that
/// holds cap samples when fr has none.
/// @param at the position of the series in fr at the last call for key, which series
/// checks before it scans fr, and then sets.
x::telem::Series &series(
    x::telem::Frame &fr,
    const synnax::channel::Key key,
    const x::telem::DataType &dt,
    const std::size_t cap,
    std::size_t &at
) {
    if (at < fr.size() && (*fr.channels)[at] == key) return (*fr.series)[at];
    const auto n = fr.size();
    std::size_t i = 0;
    while (i < n && (*fr.channels)[i] != key)
        i++;
    if (i == n) fr.emplace(key, x::telem::Series(dt, cap));
    at = i;
    return (*fr.series)[i];
}

/// @brief returns the time of group in fr, after adding an empty time that holds cap
/// samples when fr has none.
/// @param at the position of the time in the times of fr at the last call for group,
/// which time_of checks before it scans fr, and then sets.
x::telem::Series &time_of(
    x::telem::Frame &fr,
    const std::uint32_t group,
    const std::size_t cap,
    std::size_t &at
) {
    const auto n = fr.times == nullptr ? 0 : fr.times->size();
    if (at < n && (*fr.times)[at].group == group) return (*fr.times)[at].series;
    std::size_t i = 0;
    while (i < n && (*fr.times)[i].group != group)
        i++;
    if (i == n) fr.emplace_time(group, x::telem::Series(x::telem::TIMESTAMP_T, cap));
    at = i;
    return (*fr.times)[i].series;
}

/// @brief Decoded holds the codec messages of each format of a reader.
struct Decoded {
    std::vector<codec::BinaryMessage> binary;
    std::vector<codec::TextMessage> text;
    std::vector<codec::JSONMessage> json;
};
}

std::pair<std::vector<codec::Binding>, x::errors::Error> Reader::bind(
    const synnax::icd::ReadMessage &rm,
    const synnax::icd::Message &msg,
    const std::map<synnax::channel::Key, synnax::channel::Channel> &channels,
    Message &m
) {
    std::vector<codec::Binding> bindings;
    bindings.reserve(rm.bindings.size() + 1);
    const auto group_of = [&m](
                              const synnax::channel::Key index,
                              const std::optional<Selection> &sel = std::nullopt
                          ) -> Group & {
        const auto g = std::ranges::find_if(m.groups, [&](const Group &v) {
            return v.index == index && v.selection == sel;
        });
        if (g != m.groups.end()) return *g;
        return m.groups.emplace_back(Group{.index = index, .selection = sel});
    };
    const auto label = [&](const synnax::icd::FieldKey &key) {
        return std::visit(
            [&](const auto &p) { return field_label(p, key); },
            msg.payload
        );
    };
    std::optional<std::size_t> time;
    bool time_writes_index = false;
    for (std::size_t i = 0; i < rm.bindings.size(); i++) {
        const auto &b = rm.bindings[i];
        const auto found = channels.find(b.channel);
        if (found == channels.end())
            return {
                {},
                x::errors::Error(
                    driver::errors::CONFIGURATION_ERROR,
                    "channel " + std::to_string(b.channel) + " does not exist"
                ),
            };
        const auto &ch = found->second;
        bindings.push_back({.field = b.field, .data_type = ch.data_type});
        m.channels.push_back(ch.key);
        m.fields.push_back(label(b.field));
        if (rm.time == b.field) {
            time = i;
            time_writes_index = time_writes_index || ch.is_index;
        }
        if (ch.is_index) {
            // A second binding to the index channel fails its claim in create.
            if (auto &g = group_of(ch.key); !g.field.has_value()) {
                g.field = i;
                g.name = ch.name;
            }
            m.members.emplace_back();
            m.times_only.push_back(true);
            continue;
        }
        m.times_only.push_back(false);
        if (ch.is_virtual) {
            m.members.emplace_back();
            continue;
        }
        // A payload holds only the fields that its multiplexors select, so channels
        // with no index channel share a time only when the same values select them.
        auto &g = group_of(
            ch.index,
            ch.index == 0 ? selection_in(msg.payload, b.field) : std::nullopt
        );
        g.channels.push_back(ch.key);
        m.members.emplace_back(&g - m.groups.data());
    }
    const auto takes_time = [&](const Group &g) {
        return !g.field.has_value() && (g.index == 0 || !time_writes_index);
    };
    if (!rm.time.has_value() || !std::ranges::any_of(m.groups, takes_time))
        return {std::move(bindings), x::errors::NIL};
    if (!time.has_value()) {
        time = bindings.size();
        bindings.push_back({.field = *rm.time, .data_type = x::telem::TIMESTAMP_T});
        m.channels.push_back(0);
        m.fields.push_back(label(*rm.time));
        m.members.emplace_back();
        m.times_only.push_back(true);
    }
    const auto name = std::visit(
        [&](const auto &p) { return field_name(p, *rm.time); },
        msg.payload
    );
    for (auto &g: m.groups)
        if (takes_time(g)) {
            g.field = time;
            g.name = name;
        }
    return {std::move(bindings), x::errors::NIL};
}

std::pair<Reader, x::errors::Error> Reader::create(
    const std::vector<Source> &sources,
    const std::map<synnax::channel::Key, synnax::channel::Channel> &channels,
    const codec::Enumerations &enumerations,
    const std::uint32_t first_group,
    const std::set<std::size_t> &replies
) {
    Reader r;
    Decoded decoded;
    Writers writers;
    auto next_group = first_group;
    const bool several = std::ranges::any_of(sources, [&](const Source &src) {
        return src.ic.key != sources.front().ic.key;
    });
    std::optional<std::string> first;
    std::size_t format = 0;
    std::vector<std::pair<synnax::icd::Key, synnax::icd::MessageKey>> seen;
    for (const auto &[ic, reads]: sources)
        for (const auto &rm: reads) {
            const auto msg = std::ranges::find(
                ic.messages,
                rm.message,
                &synnax::icd::Message::key
            );
            if (msg == ic.messages.end())
                return {
                    Reader{},
                    x::errors::Error(
                        driver::errors::CONFIGURATION_ERROR,
                        "the ICD " + ic.name + " does not have the message"
                    ),
                };
            const auto name = several ? msg->name + " of ICD " + ic.name : msg->name;
            if (std::ranges::contains(seen, std::pair{ic.key, rm.message}))
                return {
                    Reader{},
                    x::errors::Error(
                        driver::errors::CONFIGURATION_ERROR,
                        "message " + name + " is read twice"
                    ),
                };
            seen.emplace_back(ic.key, rm.message);
            if (!first.has_value()) {
                first = name;
                format = msg->payload.index();
            }
            if (format != msg->payload.index())
                return {
                    Reader{},
                    x::errors::Error(
                        driver::errors::CONFIGURATION_ERROR,
                        "messages " + *first + " and " + name +
                            " have different formats"
                    ),
                };
            if (rm.bindings.empty())
                return {
                    Reader{},
                    x::errors::Error(
                        driver::errors::CONFIGURATION_ERROR,
                        unbound(*msg, several ? " of ICD " + ic.name : "")
                    ),
                };
            Message m;
            auto [bindings, err] = bind(rm, *msg, channels, m);
            if (!err) {
                std::vector<synnax::icd::FieldKey> indexed;
                for (std::size_t k = 0; k < rm.bindings.size(); k++)
                    if (m.times_only[k]) indexed.push_back(rm.bindings[k].field);
                err = std::visit(
                    [&](const auto &p) { return check_time(rm, p, indexed); },
                    msg->payload
                );
            }
            if (const auto *p = std::get_if<synnax::icd::BinaryPayload>(&msg->payload);
                p != nullptr && !err) {
                std::vector<synnax::channel::Key> keys;
                keys.reserve(m.groups.size());
                for (const auto &g: m.groups)
                    keys.push_back(g.index);
                err = check_selections(rm, *p, m.members, keys);
            }
            if (err) return {Reader{}, err.wrap("message " + name)};
            for (const auto key: m.channels)
                if (key != 0)
                    if (auto claim_err = claim(writers, key, name))
                        return {Reader{}, claim_err};
            for (const auto &g: m.groups)
                if (g.index != 0 && !std::ranges::contains(m.channels, g.index))
                    if (auto claim_err = claim(writers, g.index, name))
                        return {Reader{}, claim_err};
            for (auto &g: m.groups)
                if (!g.channels.empty()) g.time_group = next_group++;
            std::visit(
                [&]<typename P>(const P &p) {
                    if constexpr (std::is_same_v<P, synnax::icd::BinaryPayload>)
                        decoded.binary.push_back(
                            {.name = name,
                             .payload = p,
                             .bindings = std::move(bindings)}
                        );
                    else if constexpr (std::is_same_v<P, synnax::icd::TextPayload>)
                        decoded.text.push_back(
                            {.name = name,
                             .payload = p,
                             .bindings = std::move(bindings)}
                        );
                    else
                        decoded.json.push_back(
                            {.name = name,
                             .payload = p,
                             .bindings = std::move(bindings),
                             .enumerations = enumerations}
                        );
                },
                msg->payload
            );
            m.positions.assign(m.channels.size(), 0);
            r.messages.push_back(std::move(m));
        }
    // With no messages, the reader holds a Binary decoder, which matches no payload.
    x::errors::Error err;
    if (!decoded.json.empty()) {
        auto [d, d_err] = codec::JSON::create(decoded.json, replies);
        r.decoder = std::move(d);
        err = d_err;
    } else if (!decoded.text.empty()) {
        auto [d, d_err] = codec::Text::create(decoded.text, replies);
        r.decoder = std::move(d);
        err = d_err;
    } else {
        auto [d, d_err] = codec::Binary::create(decoded.binary, replies);
        r.decoder = std::move(d);
        err = d_err;
    }
    if (err) return {Reader{}, err};
    return {std::move(r), x::errors::NIL};
}

std::vector<synnax::channel::Key> Reader::channels() const {
    std::vector<synnax::channel::Key> keys;
    for (const auto &m: this->messages)
        for (std::size_t k = 0; k < m.channels.size(); k++) {
            const auto key = m.channels[k];
            if (key == 0) continue;
            if (m.times_only[k] &&
                std::ranges::find(m.groups, key, &Group::index)->time_group.has_value())
                continue;
            keys.push_back(key);
        }
    return keys;
}

std::vector<std::vector<synnax::channel::Key>> Reader::time_groups() const {
    std::vector<std::vector<synnax::channel::Key>> groups;
    for (const auto &m: this->messages)
        for (const auto &g: m.groups)
            if (g.time_group.has_value()) groups.push_back(g.channels);
    return groups;
}

std::vector<synnax::channel::Key> Reader::indexes() const {
    std::vector<synnax::channel::Key> keys;
    for (const auto &m: this->messages)
        for (const auto &g: m.groups)
            if (g.time_group.has_value() && g.index != 0) keys.push_back(g.index);
    return keys;
}

std::pair<std::optional<std::size_t>, x::errors::Error> Reader::read(
    const std::span<const std::uint8_t> payload,
    const x::telem::Timestamp received,
    x::telem::Frame &fr,
    const std::size_t cap,
    const bool nan_filled,
    const std::optional<std::size_t> reply
) {
    const std::string_view text(
        reinterpret_cast<const char *>(payload.data()),
        payload.size()
    );
    const auto [i, err] = std::visit(
        [&]<typename D>(D &d)
            -> std::pair<std::optional<std::size_t>, x::errors::Error> {
            if constexpr (std::is_same_v<D, codec::Binary>)
                return d.decode(payload, reply);
            else if constexpr (std::is_same_v<D, codec::Text>)
                return {d.decode(text, reply), x::errors::NIL};
            else
                return d.decode(text, reply);
        },
        this->decoder
    );
    this->failed.clear();
    this->dropped.clear();
    if (err || !i.has_value()) return {i, err};
    this->add(*i, received, fr, cap, nan_filled);
    return {i, x::errors::NIL};
}

std::pair<std::optional<std::size_t>, x::errors::Error> Reader::read(
    const std::uint32_t id,
    const bool extended,
    const std::span<const std::uint8_t> payload,
    const x::telem::Timestamp received,
    x::telem::Frame &fr,
    const std::size_t cap,
    const bool nan_filled
) {
    this->failed.clear();
    this->dropped.clear();
    auto *binary = std::get_if<codec::Binary>(&this->decoder);
    if (binary == nullptr)
        return {
            std::nullopt,
            x::errors::Error(
                x::errors::VALIDATION,
                "a CAN frame cannot match a message that is not binary"
            ),
        };
    const auto [i, err] = binary->decode(id, extended, payload);
    if (err || !i.has_value()) return {i, err};
    this->add(*i, received, fr, cap, nan_filled);
    return {i, x::errors::NIL};
}

void Reader::add(
    const std::size_t msg,
    const x::telem::Timestamp received,
    x::telem::Frame &fr,
    const std::size_t cap,
    const bool nan_filled
) {
    auto &m = this->messages[msg];
    const auto &samples = std::visit(
        [msg](const auto &d) -> const std::vector<x::telem::Series> & {
            return d.samples(msg);
        },
        this->decoder
    );
    const auto &failures = std::visit(
        [msg](const auto &d) -> const std::vector<codec::Failure> & {
            return d.failures(msg);
        },
        this->decoder
    );
    this->filled.assign(samples.size(), false);
    for (const auto &f: failures) {
        this->failed.push_back({
            .channel = m.channels[f.binding],
            .field = m.fields[f.binding],
            .missing = f.missing,
            .error = f.error,
        });
        if (const auto &dt = samples[f.binding].data_type();
            nan_filled && (dt == x::telem::FLOAT32_T || dt == x::telem::FLOAT64_T))
            this->filled[f.binding] = true;
    }
    this->present.assign(m.groups.size(), true);
    for (std::size_t k = 0; k < samples.size(); k++)
        if (const auto group = m.members[k];
            samples[k].empty() && !this->filled[k] && group.has_value())
            this->present[*group] = false;
    for (std::size_t g = 0; g < m.groups.size(); g++) {
        if (!this->present[g]) continue;
        auto &grp = m.groups[g];
        if (grp.field.has_value() && samples[*grp.field].empty()) {
            this->present[g] = false;
            continue;
        }
        const auto ts = grp.field.has_value()
                          ? samples[*grp.field].at<x::telem::Timestamp>(0)
                          : received;
        if (grp.field.has_value() && grp.last.has_value() && ts <= *grp.last) {
            this->present[g] = false;
            this->dropped.push_back(
                {.channel = grp.index,
                 .name = grp.name,
                 .stalled = received - grp.written}
            );
            continue;
        }
        grp.last = ts;
        grp.written = received;
        if (grp.time_group.has_value())
            time_of(fr, *grp.time_group, cap, grp.position).write(ts);
        else
            series(fr, grp.index, x::telem::TIMESTAMP_T, cap, grp.position).write(ts);
    }
    for (std::size_t k = 0; k < samples.size(); k++) {
        if (m.times_only[k]) continue;
        if (const auto group = m.members[k];
            group.has_value() && !this->present[*group])
            continue;
        const auto &dt = samples[k].data_type();
        if (this->filled[k])
            series(fr, m.channels[k], dt, cap, m.positions[k])
                .write(dt.cast(std::numeric_limits<double>::quiet_NaN()));
        else if (!samples[k].empty())
            series(fr, m.channels[k], dt, cap, m.positions[k]).write(samples[k]);
    }
}

std::string Reader::stall_warning(const x::telem::TimeSpan delay) const {
    std::vector<std::string> names;
    for (const auto &d: this->dropped)
        if (d.stalled >= delay && !std::ranges::contains(names, d.name))
            names.push_back(d.name);
    if (names.empty()) return "";
    return "The timestamps of " + x::strings::join(names, ", ") +
           " have not increased for " + delay.to_string() +
           " or more, so the Driver drops their samples. Check that the device "
           "updates its clock";
}

void Reader::reset() {
    for (auto &m: this->messages)
        for (auto &g: m.groups)
            g.last.reset();
}
}
