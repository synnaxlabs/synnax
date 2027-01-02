// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { glob } from "astro/loaders";
import { defineCollection } from "astro:content";
import * as z from "zod";

/** The blog posts. Each id is the post's slug. */
const blog = defineCollection({
  loader: glob({
    pattern: "*/index.mdx",
    base: "./src/blog",
    generateId: ({ entry }) => entry.replace(/\/index\.mdx$/, ""),
  }),
  schema: z.object({
    title: z.string(),
    /** The page heading, when it differs from the title. */
    heading: z.string().optional(),
    description: z.string(),
    published: z.coerce.date(),
    /**
     * The id of the post in the RSS feed, for a post that first shipped at another URL.
     * A feed reader shows a post again when its id changes. Defaults to the post's URL.
     */
    guid: z.url().optional(),
    author: z.string().optional(),
    authorImage: z.url().optional(),
    authorLink: z.url().optional(),
    /** The Open Graph image. Defaults to the Synnax card. */
    image: z.url().optional(),
    /** A full-width cover that holds the title, the description, and the byline. */
    cover: z
      .object({
        /** The CDN id of the photo, as the shared `Image` component takes it. */
        image: z.string(),
        extension: z.enum(["png", "jpg", "jpeg", "webp"]).default("jpg"),
        alt: z.string(),
        /** The credit line under the photo. */
        credit: z.string(),
        /** A short line above the title. */
        kicker: z.string().optional(),
        /** The title as the cover sets it, one entry per line. */
        lines: z.array(z.string()).min(1),
      })
      .optional(),
  }),
});

export const collections = { blog };
