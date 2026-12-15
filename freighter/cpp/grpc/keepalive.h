// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <chrono>

namespace freighter::grpc {
/// @brief how a channel finds a server that stops answering while calls run.
struct Keepalive {
    /// @brief how long the channel gets no bytes from the server before it pings. A
    /// Core closes a connection that pings more often than every five seconds.
    std::chrono::milliseconds time = std::chrono::seconds(10);
    /// @brief how long the channel waits for the answer to any ping, a keepalive ping
    /// or a flow control ping, before it closes the connection, which fails its calls
    /// with UNREACHABLE. With time, it finds a silent network loss in about 30 s. A
    /// ping waits behind queued data, so a slow uplink needs this margin.
    std::chrono::milliseconds timeout = std::chrono::seconds(20);
};
}
