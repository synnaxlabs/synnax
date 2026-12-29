// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "x/cpp/process/process.h"

namespace x::process {
std::pair<std::filesystem::path, errors::Error> executable() {
    // Unlike the path that it links to, it works after an update replaced the file.
    return {"/proc/self/exe", errors::NIL};
}
}
