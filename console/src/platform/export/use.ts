// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  DisconnectedError,
  imex,
  type resource,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";

import { Runtime } from "@/platform/runtime";

export interface Params {
  /** Retrieves the resource's export stream from the Core. */
  stream: (client: Client) => Promise<ReadableStream<Uint8Array>>;
  /** The resource name. It names the exported file and the failure status. */
  name: string;
  /** The extension of the exported file, without a leading dot. */
  extension: string;
}

/**
 * Returns a callback that exports something to a file, streaming the Core-serialized
 * data to a file the user picks.
 */
export const use = (): ((params: Params) => void) => {
  const client = Synnax.use();
  const handleError = Status.useErrorHandler();
  const download = Runtime.useDownload();
  return ({ stream, name, extension }: Params) => {
    handleError(
      async () => {
        if (client == null) throw new DisconnectedError();
        await download({
          stream: async () => await stream(client),
          name,
          extension,
        });
      },
      { message: "Failed to export", name },
    );
  };
};

/**
 * Returns a callback that exports the resource identified by the given resource ID,
 * streaming its Core-serialized JSON envelope to a file named after the resource.
 */
export const useResource = (): ((id: resource.ID) => void) => {
  const client = Synnax.use();
  const export_ = use();
  const handleError = Status.useErrorHandler();
  return (id: resource.ID) => {
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      const { name } = await client.resources.retrieve(id);
      export_({
        stream: async (client) => await client.imex.export(id, imex.JSON_OPTIONS),
        name,
        extension: "json",
      });
    }, "Failed to export resource");
  };
};
