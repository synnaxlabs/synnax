// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { installation } from "@synnaxlabs/client";
import * as z from "zod";

import type { Snapshot } from "@/core/snapshot";

export const questionZ = z.enum(["stop", "restart", "port"]);
/** What the window asks before a change. */
export type Question = z.infer<typeof questionZ>;

/** @returns whether the question still makes sense. */
export const canAsk = (question: Question, { condition, state }: Snapshot): boolean => {
  if (question !== "port") return condition === "running";
  return condition === "failed" && state?.cause?.type === "port_in_use";
};

/** @returns the words of the question. */
export const describeQuestion = (
  question: Question,
  { state }: Snapshot,
): installation.Prompt => {
  const activities = state?.activities ?? [];
  switch (question) {
    case "stop":
      return installation.describeStop(activities);
    case "restart":
      return installation.describeRestart(activities);
    case "port":
      return {
        message: "Use another port",
        detail:
          "Every Console, script, and Driver that connects to this Core must then use the new port.",
      };
  }
};
