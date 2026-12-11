// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { ICD } from "@synnaxlabs/pluto";

import { useOpen } from "@/feature/icd/useOpen";
import { Runtime } from "@/platform/runtime";

interface Picked {
  /** The name of the file, without its extension. */
  name: string;
  format: icd.ImportFormat;
  data: Uint8Array;
}

/** The file extension of each import format. */
const EXTENSIONS: Record<icd.ImportFormat, string> = {
  dbc: "dbc",
  csv: "csv",
  xlsx: "xlsx",
  xtce: "xml",
};

/**
 * Asks for a DBC, CSV, XLSX, or XTCE file. The file's extension selects the format.
 * @throws {Error} if the file has an extension that no format uses.
 */
const pick = async (): Promise<Picked | null> => {
  const file = await Runtime.pickFiles({
    title: "Import ICD",
    extension: icd.IMPORT_FORMATS.map((f) => EXTENSIONS[f]),
  });
  if (file == null) return null;
  const dot = file.path.lastIndexOf(".");
  const extension = file.path.slice(dot + 1).toLowerCase();
  const format = icd.IMPORT_FORMATS.find((f) => EXTENSIONS[f] === extension);
  if (format == null) throw new Error(`Cannot import a .${extension} file`);
  return {
    name: file.path.slice(0, dot),
    format,
    data: await Runtime.toBytes(await file.read()),
  };
};

/**
 * @returns a function that asks for a DBC, CSV, XLSX, or XTCE file and imports it into
 * the ICD with the given key.
 */
export const useImport = (): ((key: icd.Key) => void) => {
  const handleError = Status.useErrorHandler();
  const { updateAsync } = ICD.useImport();
  return (key: icd.Key) =>
    handleError(async () => {
      const picked = await pick();
      if (picked == null) return;
      const { format, data } = picked;
      await updateAsync({ key, format, data });
    }, "Failed to import ICD");
};

/**
 * @returns a function that asks for a DBC, CSV, XLSX, or XTCE file, creates an ICD
 * named after the file, and opens the ICD in a tab.
 */
export const useImportNew = (): (() => void) => {
  const handleError = Status.useErrorHandler();
  const open = useOpen();
  const { updateAsync } = ICD.useImportNew({
    afterSuccess: ({ data: { key } }) => open(key),
  });
  return () =>
    handleError(async () => {
      const picked = await pick();
      if (picked != null) await updateAsync(picked);
    }, "Failed to import ICD");
};
