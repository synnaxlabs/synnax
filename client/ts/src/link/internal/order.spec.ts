// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Unreachable } from "@synnaxlabs/freighter";
import { TimeSpan, TimeStamp, url } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import {
  AccessDeniedError,
  LinkDownError,
  LinkReleaseError,
  ValidationError,
} from "@/index";
import { link } from "@/link/internal";
import { ScriptedCore } from "@/link/internal/testutil";
import type { rack } from "@/rack";

const OLD = "0.64.0";
const NEW = "0.65.0";

const plan = (
  core: ScriptedCore,
  path: string[],
  overrides: Partial<link.PlannedCore> = {},
): link.PlannedCore => ({
  key: core.name,
  path,
  name: core.name,
  version: core.version,
  activities: [],
  drivers: [],
  obstacles: [],
  hasUnreadLinks: false,
  ...overrides,
});

const DRIVER: link.PlannedDriver = {
  key: 7,
  name: "Driver",
  tasks: [{ key: "0f3b7c55-8f0f-4d2e-9d0b-0a3f1f0f7c11", name: "Read" }],
};

const lost = (): Error => new Unreachable({ url: new url.URL({ host: "a", port: 1 }) });

/** Updates one Core over one link, and returns where it is at the end. */
const updateOne = async (
  core: ScriptedCore,
  params: Partial<link.UpdateInOrderParams> = {},
  overrides: Partial<link.PlannedCore> = {},
): Promise<link.CoreProgress | undefined> => {
  const own = new ScriptedCore("Core B", OLD);
  own.linkTo("a", core);
  const [progress] = await link.updateInOrder({
    client: own,
    cores: [plan(core, ["a"], overrides)],
    version: NEW,
    interval: 1,
    ...params,
  });
  return progress;
};

/** Ends the wait for a Core that never becomes healthy. */
const IMPATIENT = { patience: TimeSpan.milliseconds(20) };

describe("updateInOrder", () => {
  it("should update the farthest Core first and its own Core last", async () => {
    const far = new ScriptedCore("Far", OLD);
    const middle = new ScriptedCore("Middle", OLD);
    const own = new ScriptedCore("Own", OLD);
    const log: string[] = [];
    for (const core of [far, middle, own]) core.log = log;
    middle.linkTo("far", far);
    own.linkTo("middle", middle);
    const progress = await link.updateInOrder({
      client: own,
      cores: [plan(own, []), plan(middle, ["middle"]), plan(far, ["middle", "far"])],
      version: NEW,
      interval: 1,
    });
    expect(log).toEqual(["Far", "Middle", "Own"].map((name) => `${name}: update`));
    expect(progress.map(({ core, stage }) => [core.name, stage])).toEqual([
      ["Far", "done"],
      ["Middle", "done"],
      ["Own", "done"],
    ]);
    expect([far.isOpen, middle.isOpen]).toEqual([false, false]);
  });

  it("should stop at the first Core that is not healthy", async () => {
    const far = new ScriptedCore("Far", OLD);
    const own = new ScriptedCore("Own", OLD);
    own.linkTo("far", far);
    far.onUpdate = [() => far.fail("The signature is wrong")];
    const progress = await link.updateInOrder({
      client: own,
      cores: [plan(far, ["far"]), plan(own, [])],
      version: NEW,
      interval: 1,
    });
    expect(progress).toMatchObject([
      { stage: "stopped", stop: "failed", detail: "The signature is wrong" },
      { stage: "waiting" },
    ]);
    expect(own.requests).toEqual([]);
  });

  it("should tell each step of the update", async () => {
    const core = new ScriptedCore("Core A", OLD);
    core.onUpdate = [
      () => core.work("download"),
      () => core.work("install"),
      () => core.finish(),
    ];
    const seen: string[] = [];
    await updateOne(core, {
      onChange: ([progress]) =>
        seen.push(`${progress?.stage} ${progress?.step ?? ""}`.trim()),
    });
    expect(seen).toEqual(["updating", "updating download", "updating install", "done"]);
  });

  describe("the request", () => {
    it.each([
      ["is lost", lost()],
      ["is an error that the Core has no type for", new Error("can still begin")],
    ])("should go out once when its answer %s", async (_, error) => {
      const core = new ScriptedCore("Core A", OLD);
      core.answerUpdate = () => {
        throw error;
      };
      await expect(updateOne(core)).resolves.toMatchObject({ stage: "done" });
      expect(core.requests).toEqual(["update"]);
    });

    it("should go out once when the Core never works on it", async () => {
      const core = new ScriptedCore("Core A", OLD);
      core.answerUpdate = () => {
        throw lost();
      };
      core.onUpdate = [];
      await expect(updateOne(core, IMPATIENT)).resolves.toMatchObject({
        stage: "stopped",
        stop: "not_started",
      });
      expect(core.requests).toEqual(["update"]);
    });

    it.each([
      ["refused", new ValidationError("not newer")],
      ["unreachable", new LinkDownError("the link is down")],
    ])("should end the order as %s", async (stop, error) => {
      const core = new ScriptedCore("Core A", OLD);
      core.answerUpdate = () => {
        throw error;
      };
      await expect(updateOne(core)).resolves.toMatchObject({
        stage: "stopped",
        stop,
        detail: error.message,
      });
    });

    it("should not go out to a Core that has the release", async () => {
      const core = new ScriptedCore("Core A", NEW);
      await expect(updateOne(core)).resolves.toMatchObject({ stage: "done" });
      expect(core.requests).toEqual([]);
    });

    it("should not go out while the Core works on this update", async () => {
      const core = new ScriptedCore("Core A", OLD);
      core.work("download");
      core.steps = [() => core.work("install"), () => core.finish()];
      await expect(updateOne(core)).resolves.toMatchObject({ stage: "done" });
      expect(core.requests).toEqual([]);
    });

    it.each([
      ["", undefined],
      [" of an update that waits", "waiting"],
    ])("should not go out%s when something new would stop", async (_, phase) => {
      const started = TimeStamp.now();
      const core = new ScriptedCore("Core A", OLD);
      if (phase != null) core.work("download", phase);
      const activity = { name: "Read", started, autoStart: true };
      core.activities = [
        // A task of the plan that started again is no news.
        { ...activity, type: "task", started: started.add(1) },
        { ...activity, type: "task", name: "Pressures" },
        { ...activity, type: "writer" },
      ];
      await expect(
        updateOne(core, {}, { activities: [{ ...activity, type: "task" }] }),
      ).resolves.toMatchObject({
        stage: "stopped",
        stop: "new_activity",
        detail: "The update would also stop Pressures and Read.",
      });
      expect(core.requests).toEqual([]);
    });

    it("should install an update to the release that waits", async () => {
      const core = new ScriptedCore("Core A", OLD);
      core.work("download", "waiting");
      await expect(updateOne(core)).resolves.toMatchObject({ stage: "done" });
      expect(core.requests).toEqual(["resume"]);
    });

    it("should end the order when the update still waits after it", async () => {
      const core = new ScriptedCore("Core A", OLD);
      core.work("download", "waiting");
      const held = new Error("an administrator holds the Core");
      core.answerUpdate = () => {
        core.work("download", "waiting");
        throw held;
      };
      core.onUpdate = [];
      await expect(updateOne(core, IMPATIENT)).resolves.toMatchObject({
        stage: "stopped",
        stop: "not_started",
        detail: held.message,
      });
      expect(core.requests).toEqual(["resume"]);
    });

    it("should not take the update before it for progress", async () => {
      const core = new ScriptedCore("Core A", OLD);
      core.work("install", "running", OLD);
      core.finish();
      core.answerUpdate = () => {
        throw new Error("the answer was lost");
      };
      core.onUpdate = [];
      const progress = await updateOne(core, IMPATIENT);
      expect(progress).toMatchObject({
        stage: "stopped",
        stop: "not_started",
        detail: "the answer was lost",
      });
      expect(progress?.step).toBeUndefined();
    });

    it("should keep its error when a later read fails once", async () => {
      const core = new ScriptedCore("Core A", OLD);
      core.answerUpdate = () => {
        throw new Error("can still begin");
      };
      core.onUpdate = [
        () => {
          throw lost();
        },
      ];
      await expect(updateOne(core, IMPATIENT)).resolves.toMatchObject({
        stop: "not_started",
        detail: "can still begin",
      });
    });

    it.each<[link.UpdateStop, string, (core: ScriptedCore) => void]>([
      [
        "busy",
        "installs another release",
        (core) => {
          core.work("install", "running", "0.64.9");
        },
      ],
      [
        "busy",
        "goes back",
        (core) => {
          core.work("install");
          if (core.update != null) core.update.undo = true;
        },
      ],
      [
        "blocked",
        "does not let this connection update it",
        (core) => {
          core.blocks = ["setting_off"];
        },
      ],
      [
        "blocked",
        "has a newer release",
        (core) => {
          core.version = "0.66.0";
        },
      ],
      [
        "blocked",
        "is no service",
        (core) => {
          core.isService = false;
        },
      ],
      [
        "refused",
        "went back from the release",
        (core) => {
          core.refusedVersion = NEW;
        },
      ],
      [
        "blocked",
        "takes the person for no administrator",
        (core) => {
          core.steps = [
            () => {
              throw new AccessDeniedError("no administrator");
            },
          ];
        },
      ],
      [
        "unreachable",
        "does not answer",
        (core) => {
          core.steps = [
            () => {
              throw lost();
            },
          ];
        },
      ],
    ])("should not go out, as %s, to a Core that %s", async (stop, _, set) => {
      const core = new ScriptedCore("Core A", OLD);
      set(core);
      await expect(updateOne(core)).resolves.toMatchObject({ stage: "stopped", stop });
      expect(core.requests).toEqual([]);
    });
  });

  describe("the health of a Core", () => {
    it("should wait while the Core is off and while it starts", async () => {
      const core = new ScriptedCore("Core A", OLD);
      core.onUpdate = [
        () => core.work("stop"),
        () => {
          throw lost();
        },
        () => {
          throw new LinkDownError("the link is down");
        },
        () => {
          core.finish();
          core.phase = "starting";
        },
        () => {
          core.phase = "running";
        },
      ];
      await expect(updateOne(core)).resolves.toMatchObject({ stage: "done" });
      expect(core.steps).toEqual([]);
    });

    it.each<[link.UpdateStop, string, (core: ScriptedCore) => void]>([
      [
        "disk_full",
        "saves no data",
        (core) => {
          core.finish();
          core.diskFull = true;
        },
      ],
      [
        "not_back",
        "never serves",
        (core) => {
          core.finish();
          core.phase = "starting";
        },
      ],
      [
        "not_back",
        "never answers again",
        (core) => {
          core.isOff = true;
        },
      ],
    ])("should be %s for a Core that %s", async (stop, _, set) => {
      const core = new ScriptedCore("Core A", OLD);
      core.onUpdate = [() => set(core)];
      await expect(updateOne(core, IMPATIENT)).resolves.toMatchObject({
        stage: "stopped",
        stop,
      });
    });

    it("should not read the failure of an earlier update as its own", async () => {
      const core = new ScriptedCore("Core A", OLD);
      core.work("install");
      core.fail("The disk was full");
      core.onUpdate = [() => {}, () => core.work("install"), () => core.finish()];
      await expect(updateOne(core)).resolves.toMatchObject({ stage: "done" });
    });

    it("should be failed when the update fails again", async () => {
      const core = new ScriptedCore("Core A", OLD);
      core.work("install");
      core.fail("The disk was full");
      core.onUpdate = [
        () => {},
        () => {
          core.work("install");
          core.fail("The signature is wrong");
        },
      ];
      await expect(updateOne(core)).resolves.toMatchObject({
        stage: "stopped",
        stop: "failed",
        detail: "The signature is wrong",
      });
    });
  });

  describe("the Drivers", () => {
    const updateDriver = async (
      set: (core: ScriptedCore) => void,
      params: Partial<link.UpdateInOrderParams> = {},
    ): Promise<{ core: ScriptedCore; progress?: link.CoreProgress }> => {
      const core = new ScriptedCore("Core A", OLD);
      core.driver.version = OLD;
      set(core);
      const progress = await updateOne(core, params, { drivers: [DRIVER] });
      return { core, progress };
    };

    it("should update after their Core, with the tasks of the plan", async () => {
      const { core, progress } = await updateDriver(() => {});
      expect(progress).toMatchObject({ stage: "done", drivers: [{ stage: "done" }] });
      expect(core.requests).toEqual(["update", "driver"]);
      expect(core.driver.requested).toEqual({
        version: NEW,
        tasks: DRIVER.tasks.map(({ key }) => key),
      });
    });

    it("should wait for a Driver that connects again", async () => {
      const { core, progress } = await updateDriver((core) => {
        core.driver.offReads = 3;
      });
      expect(progress).toMatchObject({ stage: "done", drivers: [{ stage: "done" }] });
      expect(core.requests).toEqual(["update", "driver"]);
    });

    it("should not ask a Driver that has the release", async () => {
      const { core, progress } = await updateDriver((core) => {
        core.driver.version = NEW;
      });
      expect(progress).toMatchObject({ drivers: [{ stage: "done" }] });
      expect(core.requests).toEqual(["update"]);
    });

    it.each<[string, (core: ScriptedCore) => void]>([
      [
        "a link that passes no Driver update",
        (core) => {
          core.driver.error = new LinkReleaseError("Core A runs 0.65.0");
        },
      ],
      [
        "a Driver that cannot replace itself",
        (core) => {
          core.driver.isUpdatable = false;
        },
      ],
    ])("should be left, and not stop the order, for %s", async (_, set) => {
      const { core, progress } = await updateDriver(set);
      expect(progress).toMatchObject({ stage: "done", drivers: [{ stage: "left" }] });
      expect(core.requests).toEqual(["update"]);
    });

    it("should stop the order with the reason of the Driver", async () => {
      const failure: rack.update.Failure = {
        message: "Failed to download",
        description: "The disk is full.",
      };
      const { core, progress } = await updateDriver((core) => {
        core.driver.failure = failure;
      });
      expect(progress).toMatchObject({
        stage: "stopped",
        stop: "driver",
        detail: "Failed to download. The disk is full.",
        drivers: [{ stage: "stopped" }],
      });
      expect(core.requests).toEqual(["update", "driver"]);
    });

    it("should stop the order when a Driver does not come back", async () => {
      const { progress } = await updateDriver((core) => {
        core.driver.offReads = Infinity;
      }, IMPATIENT);
      expect(progress).toMatchObject({ stage: "stopped", stop: "driver" });
    });

    it("should stop the order when a Driver stops for it and is gone", async () => {
      const { progress } = await updateDriver((core) => {
        core.driver.isLost = true;
      }, IMPATIENT);
      expect(progress).toMatchObject({ stage: "stopped", stop: "driver" });
    });
  });

  describe("a Driver behind a link between two minor releases", () => {
    const REFUSED = new LinkReleaseError("Far runs 0.65.0");

    /** Updates Far and then Own, whose link passes no update of the Driver of Far. */
    const updateBoth = async (
      set: (cores: { far: ScriptedCore; own: ScriptedCore }) => void,
      params: Partial<link.UpdateInOrderParams> = {},
    ): Promise<{ log: string[]; progress: link.CoreProgress[] }> => {
      const far = new ScriptedCore("Far", OLD);
      const own = new ScriptedCore("Own", OLD);
      own.linkTo("far", far);
      far.driver.version = OLD;
      far.driver.error = REFUSED;
      set({ far, own });
      const progress = await link.updateInOrder({
        client: own,
        cores: [plan(far, ["far"], { drivers: [DRIVER] }), plan(own, [])],
        version: NEW,
        interval: 1,
        ...params,
      });
      return { log: [...far.requests, ...own.requests], progress };
    };

    it("should update after the last Core", async () => {
      const seen: string[] = [];
      const { log, progress } = await updateBoth(
        ({ far, own }) => {
          own.onUpdate = [
            () => {
              own.finish();
              far.driver.error = undefined;
            },
          ];
        },
        {
          onChange: ([far, own]) =>
            seen.push(`${far?.drivers[0]?.stage} ${own?.stage}`),
        },
      );
      expect(log).toEqual(["update", "driver", "update"]);
      expect(seen).toContain("later updating");
      expect(progress).toMatchObject([
        { stage: "done", drivers: [{ stage: "done" }] },
        { stage: "done" },
      ]);
    });

    it("should wait for the link, which is down after the last Core", async () => {
      let opens = 0;
      const { progress } = await updateBoth(({ far, own }) => {
        own.onUpdate = [
          () => {
            own.finish();
            far.driver.error = undefined;
            const { open } = own.links;
            own.links.open = async (key) => {
              if (++opens < 3) throw new LinkDownError("Far: the link is down");
              return await open(key);
            };
          },
        ];
      });
      expect(opens).toBe(3);
      expect(progress[0]).toMatchObject({ drivers: [{ stage: "done" }] });
    });

    it("should be left when the link still does not pass its update", async () => {
      const { log, progress } = await updateBoth(() => {});
      expect(log).toEqual(["update", "update"]);
      expect(progress[0]).toMatchObject({
        stage: "done",
        drivers: [{ stage: "left", detail: REFUSED.message }],
      });
    });

    it("should be left behind a Core that the person left out", async () => {
      const far = new ScriptedCore("Far", OLD);
      const middle = new ScriptedCore("Middle", OLD);
      const own = new ScriptedCore("Own", OLD);
      middle.linkTo("far", far);
      own.linkTo("middle", middle);
      far.driver.version = OLD;
      far.driver.error = REFUSED;
      own.onUpdate = [
        () => {
          own.finish();
          // The link to Middle now joins two minor releases, so it passes no read.
          middle.openError = new LinkReleaseError("Middle runs 0.64.0");
        },
      ];
      const progress = await link.updateInOrder({
        client: own,
        cores: [plan(far, ["middle", "far"], { drivers: [DRIVER] }), plan(own, [])],
        version: NEW,
        interval: 1,
        ...IMPATIENT,
      });
      expect(progress).toMatchObject([
        { stage: "done", drivers: [{ stage: "left" }] },
        { stage: "done" },
      ]);
    });

    it("should update past one behind a Core that the person left out", async () => {
      const far = new ScriptedCore("Far", OLD);
      const middle = new ScriptedCore("Middle", OLD);
      const near = new ScriptedCore("Near", OLD);
      const own = new ScriptedCore("Own", OLD);
      middle.linkTo("far", far);
      own.linkTo("middle", middle);
      own.linkTo("near", near);
      for (const { driver } of [far, near]) {
        driver.version = OLD;
        driver.error = REFUSED;
      }
      own.onUpdate = [
        () => {
          own.finish();
          middle.openError = new LinkReleaseError("Middle runs 0.64.0");
          near.driver.error = undefined;
        },
      ];
      const progress = await link.updateInOrder({
        client: own,
        cores: [
          plan(far, ["middle", "far"], { drivers: [DRIVER] }),
          plan(near, ["near"], { drivers: [DRIVER] }),
          plan(own, []),
        ],
        version: NEW,
        interval: 1,
        ...IMPATIENT,
      });
      expect(progress).toMatchObject([
        { core: { name: "Far" }, stage: "done", drivers: [{ stage: "left" }] },
        { core: { name: "Near" }, stage: "done", drivers: [{ stage: "done" }] },
        { core: { name: "Own" }, stage: "done" },
      ]);
      expect(near.driver.version).toBe(NEW);
    });

    it("should be left when the order stops before", async () => {
      const { progress } = await updateBoth(({ own }) => {
        own.onUpdate = [() => own.fail("The signature is wrong")];
      });
      expect(progress).toMatchObject([
        { stage: "done", drivers: [{ stage: "left" }] },
        { stage: "stopped", stop: "failed" },
      ]);
    });

    it("should stop the order when it does not update then", async () => {
      const { progress } = await updateBoth(({ far, own }) => {
        own.onUpdate = [
          () => {
            own.finish();
            far.driver.error = undefined;
            far.driver.failure = {
              message: "Failed to download",
              description: "Full.",
            };
          },
        ];
      });
      expect(progress[0]).toMatchObject({
        stage: "stopped",
        stop: "driver",
        drivers: [{ stage: "stopped" }],
      });
    });
  });

  describe("the signal", () => {
    it("should watch the Core in work to its end and start no other", async () => {
      const far = new ScriptedCore("Far", OLD);
      const own = new ScriptedCore("Own", OLD);
      own.linkTo("far", far);
      far.driver.version = OLD;
      const controller = new AbortController();
      far.onUpdate = [
        () => {
          far.work("install");
          controller.abort();
        },
        () => far.finish(),
      ];
      const progress = await link.updateInOrder({
        client: own,
        cores: [plan(far, ["far"], { drivers: [DRIVER] }), plan(own, [])],
        version: NEW,
        interval: 1,
        signal: controller.signal,
      });
      expect(progress).toMatchObject([
        { stage: "done", drivers: [{ stage: "done" }] },
        { stage: "waiting" },
      ]);
      expect(far.requests).toEqual(["update", "driver"]);
      expect(own.requests).toEqual([]);
      expect(far.isOpen).toBe(false);
    });

    it("should tell that the Core in work did not come back", async () => {
      const core = new ScriptedCore("Core A", OLD);
      const controller = new AbortController();
      core.onUpdate = [
        () => {
          core.isOff = true;
          controller.abort();
        },
      ];
      await expect(
        updateOne(core, { ...IMPATIENT, signal: controller.signal }),
      ).resolves.toMatchObject({ stage: "stopped", stop: "not_back" });
    });

    it("should start nothing when it is over before", async () => {
      const core = new ScriptedCore("Core A", OLD);
      const progress = await updateOne(core, { signal: AbortSignal.abort() });
      expect(progress).toMatchObject({ stage: "waiting" });
      expect(core.requests).toEqual([]);
    });
  });

  it("should close each client when a link does not open", async () => {
    const own = new ScriptedCore("Own", OLD);
    const middle = new ScriptedCore("Middle", OLD);
    own.linkTo("middle", middle);
    const [progress] = await link.updateInOrder({
      client: own,
      cores: [plan(new ScriptedCore("Far", OLD), ["middle", "gone"])],
      version: NEW,
      interval: 1,
    });
    expect(progress).toMatchObject({ stage: "stopped", stop: "unreachable" });
    expect(middle.isOpen).toBe(false);
  });
});

describe("sortUpdates", () => {
  const at = (name: string, ...path: string[]): link.PlannedCore =>
    plan(new ScriptedCore(name, OLD), path);

  it("should sort equally far Cores by name, and keep its own Core last", () => {
    const cores = [
      at("Central"),
      at("Valves", "1"),
      at("engine", "2"),
      at("Zeta", "1", "4"),
      at("Turbines", "3"),
    ];
    const want = ["Zeta", "engine", "Turbines", "Valves", "Central"];
    for (const given of [cores, cores.toReversed()])
      expect(link.sortUpdates(given).map(({ name }) => name)).toEqual(want);
  });

  it("should put a Core before the Cores on its path", () => {
    const sorted = link.sortUpdates([at("own"), at("b", "1"), at("c", "1", "2")]);
    expect(sorted.map(({ name }) => name)).toEqual(["c", "b", "own"]);
  });
});
