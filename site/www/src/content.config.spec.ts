// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment node

import { describe, expect, it } from "vitest";
import type { z } from "zod";

import { collections } from "@/content.config";

const IMAGE = "https://synnax.nyc3.cdn.digitaloceanspaces.com/docs/blog/a-post/og.png";

const POST = {
  title: "A post",
  description: "A post.",
  published: "2024-10-15",
};

const blog = collections.blog.schema as z.ZodType;

describe("blog", () => {
  it("should keep the Open Graph image of a post", () => {
    expect(blog.parse({ ...POST, image: IMAGE })).toMatchObject({ image: IMAGE });
  });

  it("should leave the image out of a post that sets none", () => {
    expect(blog.parse(POST)).not.toHaveProperty("image");
  });

  it("should reject a feed id that is not a URL", () => {
    expect(() => blog.parse({ ...POST, guid: "a-post" })).toThrow();
  });

  it("should reject an image that is not a URL", () => {
    expect(() => blog.parse({ ...POST, image: "og.png" })).toThrow();
  });
});
