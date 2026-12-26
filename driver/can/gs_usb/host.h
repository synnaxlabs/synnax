// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <memory>

#include "driver/can/gs_usb/usb.h"

namespace driver::can::gs_usb {
/// @returns the USB devices of this host, through the USB driver of its operating
/// system.
std::shared_ptr<Host> create_host();
}
