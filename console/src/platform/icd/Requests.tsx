// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { bus } from "@synnaxlabs/client";
import { deep, type payload } from "@synnaxlabs/x";
import type { FC, ReactElement } from "react";
import type { z } from "zod";

import { PollFields } from "@/platform/icd/Poll";
import { StartRequestField } from "@/platform/icd/StartRequest";

export interface EntryRequestsProps {
  /** The key of the entry. */
  entry: string;
  /** The format of the messages of the entry. Absent when it reads none. */
  format?: payload.Format;
}

/** What a read task can send the device of each entry. */
export interface EntryRequests {
  /** The schema of an entry, which gives a new entry its defaults. */
  schema: z.ZodType<bus.BaseReadEntry>;
  /** Edits the requests of an entry. Absent when the task sends none. */
  Fields?: FC<EntryRequestsProps>;
}

const ENTRIES = deep.path<{ config: { entries: bus.ReadEntry[] } }>().config.entries;

const StreamRequestFields = ({ entry, format }: EntryRequestsProps): ReactElement => {
  const path = ENTRIES[entry];
  return (
    <>
      <StartRequestField path={path} hex={format === "binary"} />
      <PollFields path={path} />
    </>
  );
};

/**
 * The requests of a port or a socket: a start request each time the connection opens,
 * and a query that polls the device.
 */
export const STREAM_REQUESTS: EntryRequests = {
  schema: bus.readEntryZ,
  Fields: StreamRequestFields,
};
