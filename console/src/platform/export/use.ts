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
import pluralize from "pluralize";

import { Runtime } from "@/platform/runtime";

/** The contents of an exported file. */
export interface Source {
  stream: ReadableStream<Uint8Array>;
  /** The links that the file leaves out. */
  unnamed?: imex.UnnamedLink[];
}

export interface Params {
  /** Retrieves the contents of the file from the Core. */
  source: (client: Client) => Promise<Source>;
  /** The resource name. It names the exported file and the statuses. */
  name: string;
  /** The extension of the exported file, without a leading dot. */
  extension: string;
}

const describeUnnamed = ({ path, field, name }: imex.UnnamedLink): string => {
  const target = name ?? "A record that you cannot read, or that is gone";
  return `${target}: ${Status.inlineCode(field)} in ${Status.inlineCode(path)}`;
};

/**
 * Returns a callback that exports something to a file, streaming the Core-serialized
 * data to a file the user picks. A warning lists each link that a saved file leaves
 * out.
 */
export const use = (): ((params: Params) => void) => {
  const client = Synnax.use();
  const addStatus = Status.useAdder();
  const handleError = Status.useErrorHandler();
  const download = Runtime.useDownload();
  return ({ source, name, extension }: Params) => {
    handleError(
      async () => {
        if (client == null) throw new DisconnectedError();
        const { stream, unnamed = [] } = await source(client);
        let saved = false;
        const onDownloadStart = () => {
          saved = true;
        };
        await download({ stream, name, extension, onDownloadStart });
        if (!saved || unnamed.length === 0) return;
        addStatus({
          variant: "warning",
          name,
          message: `Export left out ${pluralize("link", unnamed.length, true)}`,
          description: [
            "The file cannot name these records, so an import leaves out these links, " +
              "and each panel tab that shows one.",
            ...unnamed.map(describeUnnamed),
          ].join("\n"),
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
        source: async (client) => ({
          stream: await client.imex.export(id, imex.JSON_OPTIONS),
        }),
        name,
        extension: "json",
      });
    }, "Failed to export resource");
  };
};
