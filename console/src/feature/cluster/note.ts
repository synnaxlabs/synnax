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

import type { Member } from "@/feature/cluster/members";
import { CoreLink } from "@/platform/core-link";
import { Version } from "@/platform/version";

export interface Note {
  text: string;
  variant?: "error";
}

/** The worst problem of a Core that is up, or since when one is away. */
export const noteOf = (
  { state, since, version, failed }: Member,
  now: TimeStamp,
): Note => {
  if (failed.length > 0)
    return {
      text: `${pluralize("task", failed.length, true)} failed`,
      variant: "error",
    };
  if (since != null) return { text: `Since ${CoreLink.formatSince(since, now)}` };
  if (state === "other_release" && version != null)
    return { text: Version.format(version) };
  return { text: "" };
};
