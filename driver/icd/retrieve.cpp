// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <map>
#include <set>
#include <utility>
#include <variant>
#include <vector>

#include "client/cpp/channel/types.gen.h"
#include "client/cpp/enumeration/types.gen.h"
#include "client/cpp/icd/json.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "client/cpp/synnax.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"

#include "driver/codec/json.h"
#include "driver/icd/retrieve.h"

namespace driver::icd {
namespace {
/// @brief returns the key of each enumeration that a JSON field of icds links.
std::vector<synnax::enumeration::Key>
linked_enumerations(const std::vector<synnax::icd::ICD> &icds) {
    std::set<synnax::enumeration::Key> keys;
    for (const auto &ic: icds)
        for (const auto &m: ic.messages)
            if (const auto *p = std::get_if<synnax::icd::JSONPayload>(&m.payload))
                for (const auto &f: p->fields)
                    if (const auto *st = codec::states_of(f); st != nullptr)
                        keys.insert(st->enumeration);
    return {keys.begin(), keys.end()};
}

/// @returns all that changes what the fields of m hold: how the message is found, its
/// request over HTTP, and its fields without their names and limits.
x::json::json layout(const synnax::icd::Message &m) {
    auto out = synnax::icd::to_json(m.payload);
    for (auto &field: out.at("fields"))
        for (const auto *label: {"name", "min", "max"})
            field.erase(label);
    out["message"] = m.key.to_json();
    if (m.http.has_value()) out["http"] = m.http->to_json();
    return out;
}
}

x::json::json
settings_of(const synnax::icd::ICD &ic, const synnax::icd::WriteMessage &wm) {
    const auto m = std::ranges::find(
        ic.messages,
        wm.message,
        &synnax::icd::Message::key
    );
    if (m == ic.messages.end()) return {};
    return {{"layout", layout(*m)}, {"values", wm.to_json()}};
}

x::json::json Resources::field_settings(
    const synnax::icd::ICD &ic,
    const synnax::icd::MessageKey &message,
    const synnax::icd::FieldKey &field
) {
    const auto m = std::ranges::find(ic.messages, message, &synnax::icd::Message::key);
    if (m == ic.messages.end()) return {};
    auto out = layout(*m);
    if (ic.framing.has_value()) out["framing"] = synnax::icd::to_json(*ic.framing);
    // Another field changes this one only when it picks the frames that hold it: a
    // multiplexor above the field, or the identifier of the message.
    const auto all = std::exchange(out.at("fields"), x::json::json::array());
    auto &used = out.at("fields");
    const auto use = [&](const x::json::json &key) {
        const auto f = std::ranges::find_if(all, [&key](const auto &candidate) {
            return candidate.at("key") == key;
        });
        if (f == all.end() || std::ranges::find(used, *f) != used.end()) return false;
        used.push_back(*f);
        return true;
    };
    auto key = field.to_json();
    while (use(key))
        key = used.back().value("multiplexor", x::json::json());
    if (const auto id = out.find("identifier"); id != out.end())
        use(id->value("field", x::json::json()));
    return out;
}

std::pair<Resources, x::errors::Error> retrieve(
    const synnax::Synnax &client,
    const std::set<synnax::icd::Key> &icds,
    const std::set<synnax::channel::Key> &channels
) {
    Resources r;
    auto [found_icds, icd_err] = client.icds.retrieve(
        std::vector(icds.begin(), icds.end())
    );
    if (icd_err) return {Resources{}, icd_err};
    r.icds = std::move(found_icds);
    if (const auto keys = linked_enumerations(r.icds); !keys.empty()) {
        auto [found, en_err] = client.enumerations.retrieve(keys);
        if (en_err) return {Resources{}, en_err};
        for (auto &en: found)
            r.enumerations.emplace(en.key, std::move(en));
    }
    if (channels.empty()) return {std::move(r), x::errors::NIL};
    // A Where filter skips missing keys, where a retrieve by keys fails on them.
    auto [found, ch_err] = client.channels.retrieve(
        synnax::channel::Where{.key = std::vector(channels.begin(), channels.end())}
    );
    if (ch_err) return {Resources{}, ch_err};
    for (auto &ch: found)
        r.channels.emplace(ch.key, std::move(ch));
    return {std::move(r), x::errors::NIL};
}
}
