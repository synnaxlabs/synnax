// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { impact, type resource } from "@synnaxlabs/client";

import { Impact } from "@/platform/impact";
import { Runtime } from "@/platform/runtime";

/** A JSON file to import, and where the imported record goes. */
export interface ImportFileParams {
  /** data is the file, as a picker or a drop reads it. */
  data: Uint8Array<ArrayBuffer> | File;
  /** filename names the imported record when the file holds no name. */
  filename: string;
  /** parent is the record to create the imported record under. */
  parent?: resource.ID;
}

/** Imports a JSON file, and resolves the record it made, or nothing on a cancel. */
export interface ImportFile {
  (params: ImportFileParams): Promise<resource.ID | undefined>;
}

/**
 * Returns a function that imports a JSON file through the change dialog. The dialog
 * lists each channel that the file names by key, with the channel that the key links to
 * on this Core. A file whose plan lists nothing, such as one that names each channel by
 * path, imports with no dialog.
 */
export const useImportFile = (): ImportFile => {
  const plan = Impact.useDialog();
  return async ({ data, filename, parent }) => {
    const text = new TextDecoder().decode(await Runtime.toBytes(data));
    const applied = await plan({
      change: impact.importFile(text, { filename, parent }),
      names: [filename],
    });
    return applied?.records[0];
  };
};
