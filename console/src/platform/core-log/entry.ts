// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client";
import type { TimeStamp } from "@synnaxlabs/x";

/** One line of the log of a Core or a Driver. A line with no structure has only text. */
export interface Entry {
  /** The level as the program wrote it, such as "info" or "error". */
  level: string | null;
  time: TimeStamp | null;
  logger: string;
  /** The message, then the other fields of the entry as key=value pairs. */
  text: string;
}

/** Converts an entry that the Core sends to one that the view shows. */
export const fromInstallation = ({
  level,
  time,
  logger,
  message,
  error,
  fields,
}: installation.LogEntry): Entry => {
  const parts = [message, error == null ? undefined : `error=${error}`, fields];
  return { level, time, logger, text: parts.filter((part) => part != null).join(" ") };
};

/** @returns the entries as plain text, with full UTC times for a reader elsewhere. */
export const toText = (entries: Entry[]): string =>
  entries
    .map(({ level, time, logger, text }) =>
      [time?.toString("ISO", "UTC"), level?.toUpperCase(), logger, text]
        .filter((part) => part != null && part !== "")
        .join(" "),
    )
    .join("\n");
