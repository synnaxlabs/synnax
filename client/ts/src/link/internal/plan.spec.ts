// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { AccessDeniedError, LinkDownError, LinkReleaseError } from "@/index";
import { link } from "@/link/internal";
import { ScriptedCore } from "@/link/internal/testutil";
import { createTestClient } from "@/testutil";

const OLD = "0.64.0";
const NEW = "0.65.0";

const names = (cores: link.PlannedCore[]): string[] => cores.map(({ name }) => name);

describe("planUpdate", () => {
  it("should put the farthest Core first and its own Core last", async () => {
    const own = new ScriptedCore("Own", OLD);
    const middle = new ScriptedCore("Middle", OLD);
    const far = new ScriptedCore("Far", OLD);
    const near = new ScriptedCore("Near", OLD);
    own.linkTo("middle", middle);
    own.linkTo("near", near);
    middle.linkTo("far", far);
    const cores = await link.planUpdate(own, NEW);
    expect(names(cores)).toEqual(["Far", "Middle", "Near", "Own"]);
    expect(cores[0]?.path).toEqual(["middle", "far"]);
    expect([middle, far, near].some(({ isOpen }) => isOpen)).toBe(false);
  });

  it("should name a Core once when links go in a circle", async () => {
    const a = new ScriptedCore("A", OLD);
    const b = new ScriptedCore("B", OLD);
    const c = new ScriptedCore("C", OLD);
    a.linkTo("b", b);
    b.linkTo("c", c);
    c.linkTo("a", a);
    c.linkTo("b", b);
    expect(names(await link.planUpdate(a, NEW))).toEqual(["C", "B", "A"]);
  });

  it("should take the shortest path to a Core", async () => {
    const own = new ScriptedCore("Own", OLD);
    const b = new ScriptedCore("B", OLD);
    const c = new ScriptedCore("C", OLD);
    own.linkTo("b", b);
    own.linkTo("c", c);
    b.linkTo("c by b", c);
    const cores = await link.planUpdate(own, NEW);
    expect(cores.find(({ name }) => name === "C")?.path).toEqual(["c"]);
  });

  it("should name a Core that does not answer", async () => {
    const own = new ScriptedCore("Own", OLD);
    const off = new ScriptedCore("Off", OLD);
    off.isOff = true;
    own.linkTo("off", off);
    const [core] = await link.planUpdate(own, NEW);
    expect(core).toMatchObject({
      name: "Off",
      version: OLD,
      drivers: null,
      obstacles: ["unreachable"],
    });
  });

  it("should name a Core when the one before it goes away", async () => {
    const own = new ScriptedCore("Own", OLD);
    const middle = new ScriptedCore("Middle", OLD);
    own.linkTo("middle", middle);
    middle.linkTo("far", new ScriptedCore("Far", OLD));
    middle.openError = new LinkDownError("Middle: the link is down");
    await expect(link.planUpdate(own, NEW)).resolves.toMatchObject([
      { name: "Far", version: OLD, obstacles: ["unreachable"], hasUnreadLinks: true },
      { name: "Middle", obstacles: [] },
      { name: "Own", obstacles: [] },
    ]);
    expect(middle.isOpen).toBe(false);
  });

  it("should tell when it cannot read the links of a Core", async () => {
    const own = new ScriptedCore("Own", OLD);
    const middle = new ScriptedCore("Middle", NEW);
    own.linkTo("middle", middle);
    middle.linkTo("far", new ScriptedCore("Far", OLD));
    middle.linksError = new LinkReleaseError("Middle runs 0.65.0");
    await expect(link.planUpdate(own, NEW)).resolves.toMatchObject([
      { name: "Middle", obstacles: [], hasUnreadLinks: true },
      { name: "Own", hasUnreadLinks: false },
    ]);
  });

  it.each<[string, (core: ScriptedCore) => void]>([
    [
      "no_service",
      (core) => {
        core.isService = false;
      },
    ],
    [
      "setting_off",
      (core) => {
        core.blocks = ["setting_off"];
      },
    ],
    [
      "a block of a newer release",
      (core) => {
        core.blocks = ["a block of a newer release"];
      },
    ],
    [
      "newer",
      (core) => {
        core.version = "0.66.0";
      },
    ],
    [
      "refused",
      (core) => {
        core.refusedVersion = NEW;
      },
    ],
    [
      "denied",
      (core) => {
        core.steps = [
          () => {
            throw new AccessDeniedError("no administrator");
          },
        ];
      },
    ],
  ])("should give the obstacle %s", async (obstacle, set) => {
    const own = new ScriptedCore("Own", OLD);
    set(own);
    const [core] = await link.planUpdate(own, NEW);
    expect(core?.obstacles).toEqual([obstacle]);
  });

  it("should list the Drivers that are on, with the tasks that run", async () => {
    const own = new ScriptedCore("Own", OLD);
    own.driver.version = OLD;
    own.running = [
      { key: "1", name: "Runs", status: { details: { running: true } } },
      { key: "2", name: "Stopped", status: { details: { running: false } } },
      { key: "3", name: "Never started" },
    ];
    const [core] = await link.planUpdate(own, NEW);
    expect(core?.drivers).toEqual([
      { key: 7, name: "Driver", tasks: [{ key: "1", name: "Runs" }] },
    ]);
  });

  it("should leave out a Driver that is off", async () => {
    const own = new ScriptedCore("Own", OLD);
    own.driver.version = OLD;
    own.driver.offReads = 1;
    const [core] = await link.planUpdate(own, NEW);
    expect(core?.drivers).toEqual([]);
  });

  it("should plan a Core whose Drivers it cannot read", async () => {
    const own = new ScriptedCore("Own", OLD);
    own.driver.version = OLD;
    own.driver.error = new LinkReleaseError("Own runs 0.65.0");
    const [core] = await link.planUpdate(own, NEW);
    expect(core).toMatchObject({ drivers: null, obstacles: [] });
  });

  it("should plan a real Core with a real client", async () => {
    const client = createTestClient();
    const { details } = await client.connect();
    const cores = await link.planUpdate(client, "99.0.0");
    // The test Core starts from a terminal, so it is no service.
    expect(cores.at(-1)).toMatchObject({
      key: details.clusterKey,
      path: [],
      obstacles: ["no_service"],
    });
  });
});
