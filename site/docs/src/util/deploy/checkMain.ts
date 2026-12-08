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

import { check, createHolds, type Served } from "./check.ts";

const VERCEL_URL = "https://api.vercel.com";

const required = (name: string): string => {
  const value = process.env[name];
  if (value == null || value === "") throw new Error(`${name} must be set`);
  return value;
};

const text = (value: unknown): string | null =>
  typeof value === "string" && value !== "" ? value : null;

const vercelToken = required("VERCEL_TOKEN");
const team = required("VERCEL_ORG_ID");

const vercel = async (path: string): Promise<Response> =>
  await fetch(`${VERCEL_URL}${path}?teamId=${team}`, {
    headers: { Authorization: `Bearer ${vercelToken}` },
  });

// The deploy workflow records docsVersion and docsCommit on each deployment. The alias
// API answers 404 when a host serves nothing yet.
const served = async (host: string): Promise<Served | null> => {
  const alias = await vercel(`/v4/aliases/${host}`);
  if (alias.status === 404) return null;
  if (!alias.ok) throw new Error(`Vercel alias API returned ${alias.status}`);
  const { deploymentId } = (await alias.json()) as { deploymentId?: unknown };
  const id = text(deploymentId);
  if (id == null) return null;
  const deployment = await vercel(`/v13/deployments/${id}`);
  if (!deployment.ok)
    throw new Error(`Vercel deployment API returned ${deployment.status}`);
  const { meta } = (await deployment.json()) as {
    meta?: { docsVersion?: unknown; docsCommit?: unknown } | null;
  };
  const version = text(meta?.docsVersion);
  const commit = text(meta?.docsCommit);
  return version == null || commit == null ? null : { version, commit };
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
  { served, holds: createHolds(process.env.GITHUB_TOKEN) },
);
if (reason != null) {
  console.error(
    `::error::${reason}. Deploy a ref that holds it, or set force to replace it.`,
  );
  process.exitCode = 1;
}
