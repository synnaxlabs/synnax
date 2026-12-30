// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { RTSP } from "@/feature/rtsp";

const VALID = {
  ...RTSP.Task.READ_SCHEMAS.config.parse({}),
  device: "6f1c2a4e-8b3d-4c5f-9a7e-0d2b4c6e8f1a",
  path: "/live",
};

const issuesOf = (config: unknown) =>
  RTSP.Task.deployReadConfigZ.safeParse(config).error?.issues ?? [];

describe("RTSP.Task.deployReadConfigZ", () => {
  it("should accept a camera and a path with a query", () => {
    expect(
      issuesOf({ ...VALID, path: "/cam/realmonitor?channel=1&subtype=0" }),
    ).toEqual([]);
  });

  it("should require a camera", () => {
    expect(issuesOf({ ...VALID, device: undefined })).toHaveLength(1);
  });

  it("should require a path", () => {
    expect(issuesOf({ ...VALID, path: "" }).map((i) => i.message)).toEqual([
      "Path is required",
    ]);
  });

  it("should refuse a path with no leading slash", () => {
    expect(issuesOf({ ...VALID, path: "live" })).toHaveLength(1);
  });

  it.each(["/live?user=viewer&password=x", "/live?PWD=x"])(
    "should only warn of the password in %s",
    (path) => {
      expect(issuesOf({ ...VALID, path })).toEqual([
        expect.objectContaining({ path: ["path"], params: { variant: "warning" } }),
      ]);
    },
  );
});
