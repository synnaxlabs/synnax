// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Fails if a deployment would remove pages that its host serves now. `DOCS_VERSION`,
// `REF`, `COMMIT`, and `HOST` name the deployment, and `REFS` holds the plan's JSON map
// from each train to its ref. `VERCEL_TOKEN` and `VERCEL_ORG_ID` read what the host
// serves, and `GITHUB_TOKEN` raises the GitHub API rate limit. It imports only files
// that import no packages, so the deploy job can run it from the workflow's commit.

import { check, createHolds, createServed } from "./check.ts";

const required = (name: string): string => {
  const value = process.env[name];
  if (value == null || value === "") throw new Error(`${name} must be set`);
  return value;
};

const refs: unknown = JSON.parse(required("REFS"));
if (
  refs == null ||
  typeof refs !== "object" ||
  !Object.values(refs).every((ref) => typeof ref === "string")
)
  throw new Error("REFS must map each train to a ref");

const reason = await check(
  {
    version: required("DOCS_VERSION"),
    ref: required("REF"),
    commit: required("COMMIT"),
    host: required("HOST"),
    refs: refs as Record<string, string>,
  },
  {
    served: createServed({
      token: required("VERCEL_TOKEN"),
      team: required("VERCEL_ORG_ID"),
    }),
    holds: createHolds({ token: process.env.GITHUB_TOKEN }),
  },
);
if (reason != null) {
  console.error(
    `::error::${reason}. Deploy a ref that holds it, or set force to replace it.`,
  );
  process.exitCode = 1;
}
