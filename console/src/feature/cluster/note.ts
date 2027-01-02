// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { TimeStamp } from "@synnaxlabs/x";
import pluralize from "pluralize";

import { diskNoteOf } from "@/feature/cluster/load";
import type { Member } from "@/feature/cluster/members";
import { CoreLink } from "@/platform/core-link";
import { Version } from "@/platform/version";

export interface Note {
  text: string;
  /** The same in a circle with no room for the whole text. */
  short?: string;
  variant?: "warning" | "error";
}

/** The worst problem of a Core that is up, or since when one is away. */
export const noteOf = (
  { state, since, version, failed, load, kept }: Member,
  now: TimeStamp,
): Note => {
  if (failed.length > 0)
    return {
      text: `${pluralize("task", failed.length, true)} failed`,
      short: `${failed.length} failed`,
      variant: "error",
    };
  const disk = load == null ? null : diskNoteOf(load);
  if (disk != null) return disk;
  if (since != null) return { text: `Since ${CoreLink.formatSince(since, now)}` };
  if (kept.some(({ status }) => status?.variant === "error"))
    return { text: "Backup failed", variant: "error" };
  if (state === "other_release" && version != null)
    return { text: Version.format(version) };
  return { text: "" };
};
