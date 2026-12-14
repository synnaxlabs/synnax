// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include "x/cpp/telem/rate.h"
#include "x/cpp/telem/time_span.h"
#include "x/cpp/telem/timestamp.h"

namespace x::telem::file_constants {
/// @returns 100 ms, from a constant that the source file makes from MILLISECOND.
TimeSpan span();
/// @returns 2 kHz, from a constant that the source file makes from KILOHERTZ.
Rate rate();
/// @returns one day after the epoch, from a constant that the source file makes from
/// DAY.
Timestamp timestamp();
}
