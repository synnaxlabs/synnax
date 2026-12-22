// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <set>
#include <string>
#include <vector>

#include "client/cpp/channel/channel.h"
#include "client/cpp/errors/errors.h"
#include "client/cpp/framer/framer.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/telem/telem.h"

#include "driver/task/task.h"

namespace driver::common {
/// @brief a common base configuration result for tasks that is used across various
/// helper functions.
struct ConfigureResult {
    /// @brief the task instantiated by a specific task driver. Should be null if error
    /// is not x::errors::NIL.
    std::unique_ptr<task::Task> task;
    /// @brief whether to auto-start the task if no error occurred.
    bool auto_start = false;
};

/// @brief a problem that does not stop a task, sent as a task warning.
struct Warning {
    /// @brief what happened, in one short line.
    std::string message;
    /// @brief why it happened and what to do now.
    std::string description;

    [[nodiscard]] bool empty() const { return this->message.empty(); }

    bool operator==(const Warning &) const = default;
};

/// @returns the text of err as a sentence: its data, or its type when it has no data,
/// ending in one period.
inline std::string error_sentence(const x::errors::Error &err) {
    auto text = err.data().empty() ? err.type() : err.data();
    if (!text.empty() && text.back() != '.') text += '.';
    return text;
}

/// @brief returns the warning to show while waiting for the Core after err,
/// or an empty warning when it should show none yet. A license error shows at once, and
/// any other error once waited reaches delay.
inline Warning core_warning(
    const x::errors::Error &err,
    x::telem::TimeSpan waited,
    x::telem::TimeSpan delay
) {
    if (err.matches(synnax::errors::LICENSE))
        return {
            .message = "Waiting for a license",
            .description = "The Core refuses requests: " + error_sentence(err) +
                           " Activate a license on the Core. Work resumes when the "
                           "license is active.",
        };
    if (waited < delay) return {};
    return {
        .message = "Failed to reach the Core",
        .description = error_sentence(err) +
                       " The Driver keeps retrying. Check that the Core is running "
                       "and that this computer can reach it.",
    };
}

/// @brief tracks a wait for the Core and the warning that it shows. A wait ends only
/// once a writer or streamer stays open for the delay, so a stream that opens and then
/// fails again keeps waiting. A wait for a license ends as soon as one opens. Not safe
/// for concurrent use.
class CoreWait {
    x::telem::TimeSpan delay;
    bool license = false;
    x::telem::Timestamp since = x::telem::Timestamp(0);
    x::telem::Timestamp last_failure = x::telem::Timestamp(0);
    x::telem::Timestamp opened_at = x::telem::Timestamp(0);

public:
    explicit CoreWait(const x::telem::TimeSpan delay): delay(delay) {}

    /// @brief records a failed request to the Core at now.
    /// @returns the warning to show, or an empty warning while none should show.
    Warning failed(const x::errors::Error &err, const x::telem::Timestamp now) {
        if (this->since == x::telem::Timestamp(0) || this->recovered(now))
            this->since = now;
        this->last_failure = now;
        this->license = err.matches(synnax::errors::LICENSE);
        return core_warning(err, now - this->since, this->delay);
    }

    /// @brief records that a writer or streamer opened at now.
    void opened(const x::telem::Timestamp now) { this->opened_at = now; }

    /// @returns when the wait ends if no request fails again, or zero while no open
    /// has followed the last failure.
    [[nodiscard]] x::telem::Timestamp ends_at() const {
        if (this->opened_at <= this->last_failure) return x::telem::Timestamp(0);
        return this->license ? this->opened_at : this->opened_at + this->delay;
    }

    /// @returns whether the wait has ended at now.
    [[nodiscard]] bool recovered(const x::telem::Timestamp now) const {
        const auto ends = this->ends_at();
        return ends != x::telem::Timestamp(0) && now >= ends;
    }

    /// @brief forgets the wait, as a task does when it starts again.
    void reset() {
        this->since = x::telem::Timestamp(0);
        this->last_failure = x::telem::Timestamp(0);
        this->opened_at = x::telem::Timestamp(0);
        this->license = false;
    }
};

/// @brief returns a breaker configuration that retries without a limit, at most 5 s
/// apart, so a task waits for a lost device to return.
inline x::breaker::Config unlimited_retry_config(const std::string &name) {
    return x::breaker::Config{
        .name = name,
        .max_retries = x::breaker::RETRY_INFINITELY,
        .max_interval = 5 * x::telem::SECOND,
    };
}

/// @brief the longest time from the arrival of a command at the Driver to the start of
/// its write. After a temporary hardware error, a write task sends the newest command
/// of each channel again until it gets this old, then drops it, so that an old command
/// never moves hardware after an outage.
inline const x::telem::TimeSpan MAX_COMMAND_AGE = 5 * x::telem::SECOND;

/// @brief returns a breaker configuration for a write task, which retries at most 1 s
/// apart. A command then gets several tries within MAX_COMMAND_AGE, and hardware that
/// returns gets the newest command within about 1 s.
inline x::breaker::Config write_retry_config(
    const std::string &name,
    const int max_retries = x::breaker::RETRY_INFINITELY
) {
    return x::breaker::Config{
        .name = name,
        .base_interval = 250 * x::telem::MILLISECOND,
        .max_retries = max_retries,
        .scale = 1.5f,
        .max_interval = x::telem::SECOND,
    };
}

/// @brief converts a data_saving_disabled boolean to the appropriate WriterMode.
inline synnax::framer::WriterMode
data_saving_writer_mode(const bool data_saving_disabled) {
    if (data_saving_disabled) return synnax::framer::WriterMode::StreamOnly;
    return synnax::framer::WriterMode::PersistStream;
}

/// @brief returns a writer config for a task that times all of its channels with one
/// clock. The stored channels form one time group, and a task of only virtual
/// channels has none. The writer also opens on the index of each stored channel, in
/// no group: the Core stores the time of the group under it, and refuses a writer with
/// no start that does not hold it.
/// @param channels the channels of the task, each once, in frame order.
inline synnax::framer::WriterConfig one_group_writer_config(
    const std::vector<synnax::channel::Channel> &channels,
    const synnax::framer::WriterMode mode
) {
    synnax::framer::WriterConfig cfg{.mode = mode};
    std::vector<synnax::channel::Key> stored;
    std::set<synnax::channel::Key> indexes;
    cfg.channels.reserve(channels.size());
    for (const auto &ch: channels) {
        cfg.channels.push_back(ch.key);
        if (ch.is_virtual) continue;
        stored.push_back(ch.key);
        if (ch.index != 0) indexes.insert(ch.index);
    }
    cfg.channels.insert(cfg.channels.end(), indexes.begin(), indexes.end());
    if (!stored.empty()) cfg.time_groups.push_back(std::move(stored));
    return cfg;
}
}
