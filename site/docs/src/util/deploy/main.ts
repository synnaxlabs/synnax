// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Prints the plan for the space-separated `VERSIONS` as JSON: the deployments, and the
// ref that builds each train. `REF` builds one version from another ref. `CHANGED`
// names a train whose docs a release changed, and `PUSHED` a release branch whose push
// changed its train's docs. `GITHUB_TOKEN` raises the GitHub API rate limit.

import { createHolds } from "@/util/deploy/check";
import { plan } from "@/util/deploy/plan";
import { tokenSource } from "@/util/githubApp";
import { Releases } from "@/util/releases";
import { withSites } from "@/util/version";

const token = process.env.GITHUB_TOKEN;
const releases = new Releases({ token: tokenSource({ token }) });

const requested = (process.env.VERSIONS ?? "")
  .split(/\s+/)
  .filter((name) => name !== "");
const optional = (value: string | undefined): string | undefined =>
  value === "" ? undefined : value;

const planned = await plan(
  requested,
  {
    ref: optional(process.env.REF),
    changed: optional(process.env.CHANGED),
    pushed: optional(process.env.PUSHED),
  },
  {
    trains: async () => withSites(await releases.trains("core")),
    newest: async (train) => await releases.onTrain("core", train),
    holds: createHolds({ token }),
  },
);
console.log(JSON.stringify(planned));
