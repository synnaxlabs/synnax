// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { manifest, version } from "@/pages/releases/_manifest";
import { Releases } from "@/util/releases";

const listing = (...tags: string[]): Releases =>
  new Releases({
    fetch: async () =>
      Response.json(
        tags.map((tag_name) => ({
          tag_name,
          draft: false,
          prerelease: false,
          published_at: null,
        })),
      ),
  });

const failing = new Releases({
  fetch: async () => new Response(null, { status: 500 }),
  retry: { maxRetries: 0 },
});

describe("releases manifest", () => {
  describe("version", () => {
    it("should answer the highest stable version to any origin", async () => {
      const res = await version(
        listing("core/v0.61.0", "core/v0.62.0-rc.1", "console/v0.63.0"),
        "core",
        "stable",
      );
      expect(res.status).toEqual(200);
      expect(await res.json()).toEqual({ version: "0.61.0" });
      expect(res.headers.get("Access-Control-Allow-Origin")).toEqual("*");
    });

    it("should answer 503 when the lookup fails", async () => {
      const res = await version(failing, "core", "stable");
      expect(res.status).toEqual(503);
      expect(await res.text()).toEqual("GitHub releases API returned 500");
    });
  });

  describe("manifest", () => {
    it("should redirect to the manifest of the highest release", async () => {
      const res = await manifest(listing("console/v0.61.0"), "console", "stable");
      expect(res.status).toEqual(302);
      expect(res.headers.get("Location")).toEqual(
        "https://github.com/synnaxlabs/synnax/releases/download/console/v0.61.0/latest.json",
      );
    });

    describe("on a train", () => {
      const releases = listing(
        "console/v0.58.4",
        "console/v0.58.10",
        "console/v0.58.11-rc.1",
        "console/v0.62.1",
        "console/v0.63.0-rc.1",
        "core/v0.58.12",
      );
      const base = "https://github.com/synnaxlabs/synnax/releases/download";

      it("should redirect to the highest stable release on the train", async () => {
        const res = await manifest(releases, "console", "stable", "0.58");
        expect(res.status).toEqual(302);
        expect(res.headers.get("Location")).toEqual(
          `${base}/console/v0.58.10/latest.json`,
        );
      });

      it("should include candidates on the train for next", async () => {
        const res = await manifest(releases, "console", "next", "0.58");
        expect(res.headers.get("Location")).toEqual(
          `${base}/console/v0.58.11-rc.1/latest.json`,
        );
      });

      it("should answer 503 when the train has no release", async () => {
        const res = await manifest(releases, "console", "stable", "0.59");
        expect(res.status).toEqual(503);
        expect(await res.text()).toEqual(
          "GitHub lists no stable console release on train 0.59",
        );
      });

      it("should answer 404 for a malformed train", async () => {
        const res = await manifest(releases, "console", "stable", "latest");
        expect(res.status).toEqual(404);
      });
    });

    describe("on a Desktop train", () => {
      const releases = listing(
        "desktop/v1.0.4",
        "desktop/v1.0.5",
        "desktop/v1.1.2",
        "desktop/v1.2.0",
        "console/v1.0.9",
      );

      it("should redirect to the highest stable Desktop release on the train", async () => {
        const res = await manifest(releases, "desktop", "stable", "1.0");
        expect(res.status).toEqual(302);
        expect(res.headers.get("Location")).toEqual(
          "https://github.com/synnaxlabs/synnax/releases/download/desktop/v1.0.5/latest.json",
        );
      });
    });
  });
});
