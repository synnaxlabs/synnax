// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { http, rack, Synnax } from "@synnaxlabs/client";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent } from "@testing-library/react";

export interface CreateHTTPServerOptions {
  rack?: rack.Key;
  address?: http.server.New["address"];
  reads?: http.server.Read[];
  writes?: http.server.Write[];
}

/** Creates an HTTP server on a new rack, or on rack, on the live Core. */
export const createHTTPServer = async (
  client: Synnax,
  { rack, address, reads, writes }: CreateHTTPServerOptions = {},
): Promise<http.server.Server> =>
  await client.http.servers.create({
    rack: rack ?? (await client.racks.create({ name: uniqueName("http_rack") })).key,
    name: uniqueName("http_server"),
    address: address ?? { host: "api.example.com" },
    reads,
    writes,
  });

/**
 * Pastes text into target, as a paste from the clipboard does.
 * @returns false when a handler stopped the text from going into target.
 */
export const pasteText = (target: Element, text: string): boolean => {
  const clipboardData = new DataTransfer();
  clipboardData.setData("text/plain", text);
  return fireEvent(
    target,
    new ClipboardEvent("paste", { clipboardData, bubbles: true, cancelable: true }),
  );
};
