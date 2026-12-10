// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { WebSocket } from "ws";

// jsdom replaces the global `Event`, but Node's native `EventTarget` rejects an event
// that it did not build from its own `Event`. Node's global `WebSocket` (undici) builds
// its "open" event from the jsdom `Event`, so a test that opens a WebSocket to a live
// Core fails. jsdom's DOM needs the jsdom `Event`, so the global cannot change. The
// `ws` package uses plain event objects, so it does not have this problem.
//
// The assignment is permanent, not `vi.stubGlobal`. A stub reverts to the native
// WebSocket at each file boundary, and a handshake in progress at that time crashes the
// run.
export const installTestWebSocket = (): void => {
  globalThis.WebSocket = WebSocket as unknown as typeof globalThis.WebSocket;
};
