// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstddef>
#include <optional>
#include <utility>
#include <vector>

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/icd/types.gen.h"

#include "driver/bus/poller.h"

namespace driver::bus {
/// @brief Reads holds the ICD and the key of each message that a task reads, by the
/// position that the reader of the task counts it at.
using Reads = std::vector<std::pair<synnax::icd::Key, synnax::icd::MessageKey>>;

/// @returns the Reads of entries, in task order.
Reads reads_of(const std::vector<synnax::bus::ReadEntry> &entries);

/// @brief Polled is a request of a read entry as a task polls it.
struct Polled {
    /// @brief message is the message that the request sends.
    const synnax::icd::Message *message = nullptr;
    /// @brief replies holds, for each position of Reads, whether message names that
    /// read as its reply.
    std::vector<bool> replies;
    /// @brief timing is the rate of the request and the reply time of message, or
    /// REPLY_TIME when message states none.
    Poller::Timing timing;
};

/// @returns the Polled of rq, a request of an entry that reads from ic, against
/// reads, or nothing when ic has no message of rq.
std::optional<Polled>
polled(const synnax::bus::Request &rq, const synnax::icd::ICD &ic, const Reads &reads);
}
