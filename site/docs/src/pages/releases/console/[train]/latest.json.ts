// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { APIRoute, GetStaticPaths } from "astro";

import { manifest } from "@/pages/releases/_manifest";

export const prerender = false;

// The link check prerenders every route, and a prerendered route with a parameter needs
// its paths. A feed has no links to check.
export const getStaticPaths: GetStaticPaths = () => [];

export const GET: APIRoute = async ({ locals, params }) =>
  await manifest(locals.releases, "console", "stable", params.train);
