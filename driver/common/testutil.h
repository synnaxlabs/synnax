// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <functional>
#include <mutex>
#include <string>
#include <utility>
#include <vector>

#include "absl/base/log_severity.h"
#include "absl/log/log_entry.h"
#include "absl/log/log_sink.h"
#include "absl/log/log_sink_registry.h"
#include "gtest/gtest.h"

#include "x/cpp/json/json.h"

#include "driver/common/input.h"
#include "driver/common/tare.h"

namespace driver::common {
/// @brief captures the text of every line logged at Severity while in scope.
template<absl::LogSeverity Severity>
class SeveritySink final : public absl::LogSink {
    std::mutex mu;
    std::vector<std::string> lines;

public:
    SeveritySink() { absl::AddLogSink(this); }

    SeveritySink(const SeveritySink &) = delete;
    SeveritySink &operator=(const SeveritySink &) = delete;

    ~SeveritySink() override { absl::RemoveLogSink(this); }

    void Send(const absl::LogEntry &entry) override {
        if (entry.log_severity() != Severity) return;
        std::lock_guard lock(this->mu);
        this->lines.emplace_back(entry.text_message());
    }

    /// @brief returns the number of captured lines that contain text.
    size_t count(const std::string &text) {
        std::lock_guard lock(this->mu);
        return std::ranges::count_if(this->lines, [&](const std::string &line) {
            return line.contains(text);
        });
    }
};

using InfoSink = SeveritySink<absl::LogSeverity::kInfo>;
using WarningSink = SeveritySink<absl::LogSeverity::kWarning>;
using ErrorSink = SeveritySink<absl::LogSeverity::kError>;

/// @brief an edit of the config of a task: a JSON pointer, and the value it sets there.
using ConfigEdit = std::pair<std::string, x::json::json>;

/// @brief expects a stored tare to end with each of changes to config, and to stay with
/// each of keeps.
/// @param input_of returns the input that a config gives the channel of the tare.
inline void expect_tare_ends(
    const x::json::json &config,
    const std::function<Input(const x::json::json &)> &input_of,
    const std::vector<ConfigEdit> &changes,
    const std::vector<ConfigEdit> &keeps
) {
    const auto before = hash(input_of(config));
    const auto after = [&](const ConfigEdit &edit) {
        auto edited = config;
        edited[x::json::json::json_pointer(edit.first)] = edit.second;
        return hash(input_of(edited));
    };
    for (const auto &edit: changes)
        EXPECT_NE(after(edit), before) << edit.first << " = " << edit.second;
    for (const auto &edit: keeps)
        EXPECT_EQ(after(edit), before) << edit.first << " = " << edit.second;
}
}
