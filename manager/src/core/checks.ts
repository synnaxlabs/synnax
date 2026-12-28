// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client";

export interface Check {
  label: string;
  /** What the step found, in one or two words. */
  result?: string;
  /** A step that is `skipped` did not start, and can still come. */
  outcome: "passed" | "active" | "failed" | "skipped";
}

interface Step {
  key: installation.Step;
  label: string;
  passed: string;
}

// In the order that the Core takes them.
const STEPS: Step[] = [
  { key: "config", label: "Settings", passed: "Read" },
  { key: "data", label: "Data", passed: "Opened" },
  { key: "services", label: "Channels and users", passed: "Loaded" },
  { key: "port", label: "Port", passed: "Opened" },
  { key: "driver", label: "Driver", passed: "Started" },
];

/** @returns what each step found, for the state of a Core that failed to start. */
export const listChecks = ({ step, cause }: installation.State): Check[] => {
  const failed = STEPS.findIndex(({ key }) => key === step);
  return STEPS.map(({ key, label, passed }, i) => {
    if (i < failed) return { label, result: passed, outcome: "passed" };
    if (i > failed) return { label, result: "Not reached", outcome: "skipped" };
    if (key !== "port" || cause?.type !== "port_in_use")
      return { label, result: "Failed", outcome: "failed" };
    const { port, program } = cause;
    return {
      label: `Port ${port}`,
      result: `Used by ${program ?? "another program"}`,
      outcome: "failed",
    };
  });
};
