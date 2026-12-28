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
#include <optional>
#include <vector>

#include "driver/bus/requests.h"

namespace driver::bus {
Reads reads_of(const std::vector<synnax::bus::ReadEntry> &entries) {
    Reads reads;
    for (const auto &e: entries)
        for (const auto &rm: e.messages)
            reads.emplace_back(e.icd, rm.message);
    return reads;
}

std::optional<Polled>
polled(const synnax::bus::Request &rq, const synnax::icd::ICD &ic, const Reads &reads) {
    const auto msg = std::ranges::find(
        ic.messages,
        rq.message.message,
        &synnax::icd::Message::key
    );
    if (msg == ic.messages.end()) return std::nullopt;
    Polled p{
        .message = &*msg,
        .replies = std::vector<bool>(reads.size(), false),
        .timing = {
            .period = rq.rate.period(),
            .reply_time = msg->reply_time.value_or(REPLY_TIME),
        },
    };
    for (std::size_t i = 0; i < reads.size(); i++)
        p.replies[i] = reads[i].first == ic.key &&
                       std::ranges::contains(msg->replies, reads[i].second);
    return p;
}
}
