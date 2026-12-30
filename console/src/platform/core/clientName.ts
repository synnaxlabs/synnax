// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { runtime } from "@synnaxlabs/x";

import { Session } from "@/session";

/** The name of this Console in a user's list of sessions, such as "Console on macOS". */
export const clientName = (): string => {
  const app = Session.Runtime.ENGINE === "tauri" ? "Console" : "Console in a browser";
  const os = runtime.getOS();
  return os == null ? app : `${app} on ${os}`;
};
