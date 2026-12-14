// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "x/cpp/telem/file_constants.h"

namespace x::telem::file_constants {
namespace {
// An optimized Clang build reads zero from an inline constant that startup code sets
// (llvm/llvm-project#116950). It does so only in a file where it can work out every
// constant, so this file holds no spec, DataType, or Error.
const TimeSpan SPAN = 100 * MILLISECOND;
const Rate RATE = 2 * KILOHERTZ;
const Timestamp TIMESTAMP(DAY);
}

TimeSpan span() {
    return SPAN;
}

Rate rate() {
    return RATE;
}

Timestamp timestamp() {
    return TIMESTAMP;
}
}
