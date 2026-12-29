// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { experimental_AstroContainer } from "astro/container";

import { createContainer } from "@/testutil/container";
import { type Release, Releases } from "@/util/releases";

/** @returns a stable release of the tag with no publish date. */
export const createRelease = (tag_name: string): Release => ({
  tag_name,
  prerelease: false,
  draft: false,
  published_at: null,
  assets: [],
});

/** Two trains of the Core and the Driver, newest first. */
export const RELEASES: Release[] = [
  createRelease("core/v0.62.1"),
  createRelease("core/v0.61.4"),
  createRelease("driver/v0.62.0"),
  createRelease("driver/v0.61.5"),
];

/** @returns the releases of a GitHub listing that returns the list. */
export const createReleases = (list: Release[]): Releases =>
  new Releases({ fetch: async () => Response.json(list) });

/** Renders the component with the releases of the list in its locals. */
export const renderWithReleases = async (
  component: Parameters<experimental_AstroContainer["renderToString"]>[0],
  list: Release[],
  props: Record<string, unknown> = {},
): Promise<string> =>
  await (
    await createContainer()
  ).renderToString(component, { locals: { releases: createReleases(list) }, props });
