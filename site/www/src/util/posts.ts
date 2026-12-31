// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { compare } from "@synnaxlabs/x";
import { getCollection } from "astro:content";

export interface Post {
  /** The path of the post, such as `/blog/introducing-arc`. */
  route: string;
  title: string;
  description: string;
  published: Date;
  /** The id of the post in the RSS feed. Defaults to its URL. */
  guid?: string;
}

/** The blog posts, newest first. */
export const POSTS: Post[] = (await getCollection("blog"))
  .map(({ id, data: { title, heading, description, published, guid } }) => ({
    route: `/blog/${id}`,
    title: (heading ?? title).replace(/`/g, ""),
    description,
    published,
    guid,
  }))
  .sort(compare.reverse(compare.by((post) => post.published.toISOString())));
