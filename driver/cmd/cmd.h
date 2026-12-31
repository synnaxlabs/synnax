// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

// winsock2.h must be the first include in this file, or the link fails.
#ifdef _WIN32
#include <winsock2.h>
#endif

namespace driver::cmd {
/// @brief exec runs the CLI command.
int exec(int argc, char **argv);
}
