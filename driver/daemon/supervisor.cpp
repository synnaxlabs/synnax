// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <fstream>
#include <sstream>
#include <string>

#include "driver/daemon/supervisor.h"

namespace driver::daemon {
namespace {
/// @brief returns the parent of pid, or 0 when /proc does not hold it.
pid_t parent_pid(const pid_t pid) {
    std::ifstream file("/proc/" + std::to_string(pid) + "/stat");
    std::string line;
    if (!std::getline(file, line)) return 0;
    // The process name, in parentheses, can hold spaces and parentheses.
    const auto name_end = line.rfind(')');
    if (name_end == std::string::npos) return 0;
    std::istringstream fields(line.substr(name_end + 1));
    char state = 0;
    pid_t parent = 0;
    fields >> state >> parent;
    return parent;
}
}

bool supervised(const pid_t pid, const std::filesystem::path &pid_file) {
    pid_t supervisor = 0;
    std::ifstream(pid_file) >> supervisor;
    return supervisor != 0 && parent_pid(pid) == supervisor;
}
}
