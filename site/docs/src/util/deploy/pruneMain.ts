// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Removes the docs production deployments that no host serves. `VERCEL_TOKEN`,
// `VERCEL_ORG_ID`, and `VERCEL_PROJECT_ID` name the project.

import { createVercel, prune } from "./prune.ts";

const DAY = 24 * 60 * 60 * 1000;

const required = (name: string): string => {
  const value = process.env[name];
  if (value == null || value === "") throw new Error(`${name} must be set`);
  return value;
};

const removed = await prune(
  createVercel({
    token: required("VERCEL_TOKEN"),
    team: required("VERCEL_ORG_ID"),
    project: required("VERCEL_PROJECT_ID"),
  }),
  { now: Date.now(), keep: 7 * DAY, limit: 200 },
);
console.log(`Removed ${removed.length} deployments that no host serves`);
for (const id of removed) console.log(id);
