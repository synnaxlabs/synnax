// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { fromPage } from "@synnaxlabs/site-common/util/markdown";
import type { APIRoute } from "astro";
import { getCollection } from "astro:content";

export const getStaticPaths = async () =>
  (await getCollection("blog")).map(({ id }) => ({ params: { slug: id } }));

/** Serves a post as Markdown at its URL plus ".md", for LLMs and agents. */
export const GET: APIRoute = async ({ params, rewrite, site }) => {
  const route = `/blog/${params.slug}`;
  const page = await rewrite(route);
  return new Response(fromPage(await page.text(), new URL(route, site)), {
    headers: { "Content-Type": "text/markdown; charset=utf-8" },
  });
};
