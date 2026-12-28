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
#include <string>
#include <vector>

#include "client/cpp/channel/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/json/json.h"

#include "driver/bus/inputs.h"

namespace driver::bus {
namespace {
/// @returns the settings of each request that entries send to get message of ic, in
/// task order.
x::json::json requests_of(
    const std::vector<synnax::bus::ReadEntry> &entries,
    const synnax::icd::ICD &ic,
    const synnax::icd::MessageKey &message
) {
    auto out = x::json::json::array();
    for (const auto &e: entries) {
        if (e.icd != ic.key) continue;
        if (e.start_request.has_value())
            out.push_back(icd::settings_of(ic, *e.start_request));
        for (const auto &rq: e.requests) {
            const auto m = std::ranges::find(
                ic.messages,
                rq.message.message,
                &synnax::icd::Message::key
            );
            if (m != ic.messages.end() &&
                (m->replies.empty() || std::ranges::contains(m->replies, message)))
                out.push_back(icd::settings_of(ic, rq.message));
        }
    }
    return out;
}
}

std::vector<common::Input> inputs_of(
    const std::vector<synnax::bus::ReadEntry> &entries,
    const icd::Resources &resources,
    const std::string &device
) {
    auto inputs = resources.inputs_of(entries);
    // The reader of a task refuses two bindings that fill one channel.
    std::map<synnax::channel::Key, x::json::json *> settings;
    for (auto &input: inputs) {
        input.settings["device"] = device;
        settings[input.ch.key] = &input.settings;
    }
    for (const auto &e: entries) {
        const auto ic = std::ranges::find(
            resources.icds,
            e.icd,
            &synnax::icd::ICD::key
        );
        if (ic == resources.icds.end()) continue;
        for (const auto &rm: e.messages) {
            const auto requests = requests_of(entries, *ic, rm.message);
            for (const auto &b: rm.bindings)
                if (const auto s = settings.find(b.channel); s != settings.end())
                    (*s->second)["requests"] = requests;
        }
    }
    return inputs;
}
}
