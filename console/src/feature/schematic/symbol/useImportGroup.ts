// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DisconnectedError } from "@synnaxlabs/client";
import type { UploadBody } from "@synnaxlabs/freighter";
import { Synnax } from "@synnaxlabs/pluto";

import { Import } from "@/platform/import";

const useOnImport = () => {
  const client = Synnax.use();
  return async (bundle: UploadBody) => {
    if (client == null) throw new DisconnectedError();
    const imported = await client.schematics.symbols.importGroup(bundle);
    return imported.name;
  };
};

/** A modal that imports a symbol group from a .zip export or its extracted folder. */
export const useImportGroup = Import.createModal({
  header: "Schematic.Symbols.Folder.Import",
  resourceName: "symbol folder",
  useOnImport,
});
