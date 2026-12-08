// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Prints the deployments that the space-separated `VERSIONS` ask for, as JSON. `REF`
// builds one version from another ref. `CHANGED` names a train whose docs a release or
// a push to its branch changed. `FORCE=true` deploys a ref that lacks the commit its
// host serves now. `GITHUB_TOKEN` raises the GitHub API rate limit. `VERCEL_TOKEN` and
// `VERCEL_ORG_ID` read what each host serves.

import { z } from "zod";

import { type Live, plan } from "@/util/deploy/plan";
import { tokenSource } from "@/util/githubApp";
import { Releases } from "@/util/releases";
import { withSites } from "@/util/version";

const COMPARE_URL = "https://api.github.com/repos/synnaxlabs/synnax/compare";
const comparisonZ = z.object({ status: z.string() });
const VERCEL_URL = "https://api.vercel.com";
const aliasZ = z.object({ deploymentId: z.string().nullish() });
// The deploy workflow records these keys on each deployment.
const deploymentZ = z.object({
  meta: z
    .object({ docsVersion: z.string().optional(), docsCommit: z.string().optional() })
    .nullish(),
});

const token = process.env.GITHUB_TOKEN;
const headers: Record<string, string> = { Accept: "application/vnd.github+json" };
if (token != null) headers.Authorization = `Bearer ${token}`;
const releases = new Releases({ token: tokenSource({ token }) });

// The compare API answers 404 when a ref does not exist.
const holds = async (ref: string, base: string): Promise<boolean> => {
  const url = `${COMPARE_URL}/${base}...${ref}?per_page=1`;
  const response = await fetch(url, { headers });
  if (response.status === 404) return false;
  if (!response.ok) throw new Error(`GitHub compare API returned ${response.status}`);
  const { status } = comparisonZ.parse(await response.json());
  return status === "ahead" || status === "identical";
};

const vercel = async (path: string): Promise<Response> => {
  const { VERCEL_TOKEN: vercelToken, VERCEL_ORG_ID: team } = process.env;
  if (vercelToken == null || vercelToken === "" || team == null || team === "")
    throw new Error(
      "VERCEL_TOKEN and VERCEL_ORG_ID must be set to read what a host serves",
    );
  return await fetch(`${VERCEL_URL}${path}?teamId=${team}`, {
    headers: { Authorization: `Bearer ${vercelToken}` },
  });
};

// The alias API answers 404 when a host serves nothing yet.
const live = async (host: string): Promise<Live | null> => {
  const alias = await vercel(`/v4/aliases/${host}`);
  if (alias.status === 404) return null;
  if (!alias.ok) throw new Error(`Vercel alias API returned ${alias.status}`);
  const { deploymentId } = aliasZ.parse(await alias.json());
  if (deploymentId == null) return null;
  const deployment = await vercel(`/v13/deployments/${deploymentId}`);
  if (!deployment.ok)
    throw new Error(`Vercel deployment API returned ${deployment.status}`);
  const { meta } = deploymentZ.parse(await deployment.json());
  const version = meta?.docsVersion;
  const commit = meta?.docsCommit;
  return version == null || commit == null ? null : { version, commit };
};

const requested = (process.env.VERSIONS ?? "")
  .split(/\s+/)
  .filter((name) => name !== "");
const optional = (value: string | undefined): string | undefined =>
  value === "" ? undefined : value;

const deployments = await plan(
  requested,
  {
    ref: optional(process.env.REF),
    changed: optional(process.env.CHANGED),
    force: process.env.FORCE === "true",
  },
  {
    trains: async () => withSites(await releases.trains("core")),
    newest: async (train) => await releases.onTrain("core", train),
    holds,
    live,
  },
);
console.log(JSON.stringify(deployments));
