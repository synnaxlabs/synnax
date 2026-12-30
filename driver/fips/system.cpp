// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <sstream>
#include <string>

#include "x/cpp/strings/strings.h"

#include "driver/fips/fips.h"

namespace driver::fips {
bool tested_on(const std::string &os_release) {
    std::istringstream lines(os_release);
    std::string line;
    while (std::getline(lines, line))
        if (line.starts_with("ID=")) {
            const auto id = x::strings::unquote(line.substr(3));
            return id == "ubuntu" || id == "debian";
        }
    return false;
}
}
