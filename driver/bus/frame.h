// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <optional>
#include <variant>

#include "client/cpp/icd/types.gen.h"
#include "x/cpp/strings/strings.h"

#include "driver/transport/transport.h"

namespace driver::bus {
/// @returns true when framing keeps UTF-8 text valid: no framing, a fixed length, which
/// adds no bytes, or a delimiter that is valid UTF-8. The bytes that COBS, SLIP, and a
/// sync header add are not UTF-8.
inline bool keeps_text(const std::optional<synnax::icd::Framing> &framing) {
    if (!framing.has_value()) return true;
    if (std::holds_alternative<synnax::icd::FixedFraming>(*framing)) return true;
    const auto *delimited = std::get_if<synnax::icd::DelimitedFraming>(&*framing);
    return delimited != nullptr && x::strings::valid_utf8(delimited->delimiter);
}

/// @returns the frame kind that carries msg of ic in the framing of ic: text for a
/// JSON or text payload in a framing that keeps_text, and binary otherwise, since a
/// WebSocket server closes the connection on a text frame that is not UTF-8.
inline transport::FrameKind
frame_kind(const synnax::icd::ICD &ic, const synnax::icd::Message &msg) {
    if (std::holds_alternative<synnax::icd::BinaryPayload>(msg.payload) ||
        !keeps_text(ic.framing))
        return transport::FrameKind::BINARY;
    return transport::FrameKind::TEXT;
}
}
