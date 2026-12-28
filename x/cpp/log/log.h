// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <string>

#include "absl/log/log_entry.h"
#include "absl/log/log_sink.h"

namespace x::log {
/// @brief absl::LogSink writing log lines to stderr. When constructed with color
/// enabled, the whole line is colored by severity: WARNING yellow, ERROR and FATAL red.
class StderrSink final : public absl::LogSink {
public:
    explicit StderrSink(bool enable_color);
    void Send(const absl::LogEntry &entry) override;
    void Flush() override;

private:
    /// @brief whether lines are wrapped in ANSI severity colors.
    bool color;
};

/// @brief initializes absl logging and installs a StderrSink in place of the default
/// stderr output. Call at process start, before other threads log. Calls after the
/// first are no-ops.
void init(bool enable_color);

/// @brief returns whether ANSI color output is enabled.
bool color_enabled();

/// @brief returns whether stderr is attached to a terminal.
bool stderr_is_terminal();

inline std::string get_color(const std::string &color) {
    return color_enabled() ? color : "";
}

inline std::string RED() {
    return get_color("\033[1;31m");
}
inline std::string GREEN() {
    return get_color("\033[1;32m");
}
inline std::string RESET() {
    return get_color("\033[0m");
}
inline std::string BLUE() {
    return get_color("\033[1;34m");
}
inline std::string SHALE() {
    return get_color("\033[1;38;2;112;128;144m");
}

inline std::string bool_to_str(const bool b) {
    return b ? "true" : "false";
}

/// @brief returns what a log shows in place of a secret. It is empty for an empty s,
/// and has one length for every other s, so a log does not give the length of a secret.
inline std::string sensitive_string(const std::string &s) {
    return s.empty() ? "" : "********";
}
}
