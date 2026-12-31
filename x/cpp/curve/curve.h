// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <span>

#include "x/cpp/curve/types.gen.h"

namespace x::curve {
/// @brief replaces each reading in readings with its value on curve. A NaN reading
/// gives NaN.
/// @param curve the curve, as parse_curve or curve_from_proto returns it with no
/// error.
/// @param readings the readings to replace.
void evaluate(const Curve &curve, std::span<double> readings);
}
