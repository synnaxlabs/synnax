// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createRequire } from "node:module";

import { describe, expect, it } from "vitest";

import vercel from "../../vercel.json";

interface Route {
  src: string;
  headers: { Location: string };
  status: number;
}

// The adapter brings the package that Vercel compiles vercel.json with.
const adapter = createRequire(import.meta.url).resolve("@astrojs/vercel");
const { getTransformedRoutes } = createRequire(adapter)("@vercel/routing-utils");
const routes: Route[] = getTransformedRoutes({ redirects: vercel.redirects }).routes;

const WWW = "https://www.synnaxlabs.com";

/** The status and target of the first redirect that matches a path. */
const redirect = (path: string) => {
  for (const { src, headers, status } of routes) {
    const match = new RegExp(src).exec(path);
    if (match == null) continue;
    const target = headers.Location.replace(
      /\$(\d)/g,
      (_, i) => match[Number(i)] ?? "",
    );
    return { status, target };
  }
  return null;
};

describe("vercel.json redirects", () => {
  it.each([
    ["/blog", "/blog/"],
    ["/blog/", "/blog/"],
    ["/blog/rigetti", "/blog/rigetti"],
    ["/blog/rigetti/", "/blog/rigetti"],
    ["/blog/rss.xml", "/blog/rss.xml"],
    ["/blog/rigetti.md", "/blog/rigetti.md"],
    ["/blog/rigetti.md/", "/blog/rigetti.md"],
    ["/guides/comparison/performance/one-billion-rows", "/blog/one-billion-rows"],
    ["/guides/comparison/performance/one-billion-rows/", "/blog/one-billion-rows"],
  ])("should send %s to the website for good", (path, target) => {
    expect(redirect(path)).toEqual({ status: 308, target: `${WWW}${target}` });
  });

  it.each([
    ["/guides", "/reference"],
    ["/guides/analyst/get-started", "/reference"],
    ["/reference/cluster", "/reference/enterprise"],
    ["/reference/cluster/quick-start", "/reference/enterprise"],
    [
      "/reference/cluster/installing-certificates",
      "/reference/enterprise/certificates",
    ],
    ["/reference/cluster/production", "/reference/enterprise/production-checklist"],
    ["/reference/cluster/systemd-service", "/reference/enterprise/service"],
    ["/reference/cluster/requirements", "/reference/enterprise/requirements"],
    ["/reference/device-drivers", "/reference/hardware"],
    ["/reference/device-drivers/get-started", "/reference/hardware"],
    ["/reference/device-drivers/standalone", "/reference/enterprise/driver/install"],
    ["/reference/device-drivers/timing", "/reference/hardware/tasks"],
    [
      "/reference/device-drivers/ni/get-started",
      "/reference/hardware/ni/configure-device",
    ],
    [
      "/reference/device-drivers/opc-ua/get-started",
      "/reference/hardware/opc-ua/connect-server",
    ],
    ["/reference/device-drivers/pagerduty/alert-task", "/reference/alarms/pagerduty"],
    [
      "/reference/device-drivers/ni/analog-read-task",
      "/reference/hardware/ni/analog-read-task",
    ],
  ])("should send %s to its new page, with or without a slash", (path, target) => {
    expect(redirect(path)).toEqual({ status: 308, target });
    expect(redirect(`${path}/`)).toEqual({ status: 308, target });
  });

  it("should leave a path that only starts like the blog", () => {
    expect(redirect("/blogs")).toBeNull();
  });
});
