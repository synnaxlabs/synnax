// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include "client/cpp/ethercat/master/master.h"
#include "client/cpp/ethercat/slave/slave.h"

namespace synnax::ethercat {
/// @brief the clients of the EtherCAT resources in a Core.
struct Client {
    /// @brief creates, retrieves, dispatches actions to, and deletes EtherCAT masters.
    master::Client masters;
    /// @brief creates, retrieves, dispatches actions to, and deletes EtherCAT slaves.
    slave::Client slaves;
};
}
