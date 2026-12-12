// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <variant>

#include "client/cpp/icd/types.gen.h"

#include "driver/transport/transport.h"

namespace driver::bus {
/// @returns the frame kind that carries msg: binary for a binary payload, and text for
/// a JSON or text payload.
inline transport::FrameKind frame_kind(const synnax::icd::Message &msg) {
    if (std::holds_alternative<synnax::icd::BinaryPayload>(msg.payload))
        return transport::FrameKind::BINARY;
    return transport::FrameKind::TEXT;
}
}
