// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { FileTransport, UnaryClient } from "@synnaxlabs/freighter";
import { TimeStamp } from "@synnaxlabs/x";
import type { z } from "zod";

import { LinkDownError, NotFoundError } from "@/errors";
import { installation } from "@/installation";
import type { LinkedCaller, OwnCaller } from "@/link/internal/caller";
import type { rack } from "@/rack";

type Step = () => void;

const INSTANCE = "4b0f2f0e-5f43-4a0e-9d43-3f5a5a6f1c01";
const REQUEST = "4b0f2f0e-5f43-4a0e-9d43-3f5a5a6f1c02";

/** The one Driver of a {@link ScriptedCore}. */
class ScriptedDriver {
  version = "";
  isUpdatable = true;
  /** How many reads from now do not show the Driver. */
  offReads = 0;
  /** Whether the Driver stops for a request and never comes back. */
  isLost = false;
  /** Fails each read. */
  error?: Error;
  /** Why the Driver does not do what a person asks for. */
  failure?: rack.update.Failure;
  requested?: Pick<rack.update.Request, "version" | "tasks">;
  /** Whether the last read showed the request. */
  private isShown = false;

  request(request: Pick<rack.update.Request, "version" | "tasks">): void {
    this.requested = request;
  }

  read(version: string): rack.update.State {
    if (this.error != null) throw this.error;
    if (this.offReads > 0) {
      this.offReads--;
      return { version, waiting: true };
    }
    const check = {
      version: this.version,
      platform: "linux",
      instance: INSTANCE,
      updatable: this.isUpdatable,
      stopping: false,
    };
    if (this.requested == null) return { version, waiting: false, check };
    const request = { key: REQUEST, ...this.requested };
    // The Core keeps a request that the Driver works on, also when the Driver is gone.
    if (this.isLost) return { version, waiting: false, requested: request };
    if (!this.isShown) {
      this.isShown = true;
      return { version, waiting: false, check, requested: request };
    }
    if (this.failure == null) this.version = request.version;
    return {
      version,
      waiting: false,
      check: { ...check, version: this.version },
      ended: { request, failure: this.failure },
    };
  }
}

/**
 * A Core with a service, for specs of an update. No test Core can install a release, so
 * this one follows a script. Its clients check each request and answer against the
 * schemas, as real ones do.
 */
export class ScriptedCore implements OwnCaller, LinkedCaller {
  readonly name: string;
  readonly installation: installation.Client;
  version: string;
  phase = "running";
  diskFull = false;
  blocks: string[] = [];
  refusedVersion?: string;
  isService = true;
  /** What an update of the Core interrupts. */
  activities: installation.UpdateState["state"]["activities"] = [];
  isOff = false;
  update?: NonNullable<installation.UpdateState["update"]>;
  /** What happens before each of the next reads. */
  steps: Step[] = [];
  /** The steps after the Core gets a request for an update. */
  onUpdate: Step[] = [() => this.finish()];
  /** Answers a request for an update, or fails it. */
  answerUpdate: Step = () => {};
  readonly driver = new ScriptedDriver();
  /** Each request for an update that the Core got. */
  readonly requests: string[] = [];
  log: string[] = [];
  /** The number of its clients that nobody closed. */
  private clients = 0;
  private readonly linked: { key: string; core: ScriptedCore }[] = [];
  private updates = 0;

  constructor(name: string, version: string) {
    this.name = name;
    this.version = version;
    const unary: UnaryClient = {
      use: () => {},
      send: async <RQ extends z.ZodType, RS extends z.ZodType>(
        target: string,
        req: z.input<RQ> | z.infer<RQ>,
        reqSchema: RQ,
        resSchema: RS,
      ): Promise<z.infer<RS>> => {
        reqSchema.parse(req);
        return await resSchema.parseAsync(this.answer(target));
      },
    };
    const file: FileTransport = {
      use: () => {},
      upload: async () => await Promise.reject(new NotFoundError("no file")),
      download: async () => await Promise.reject(new NotFoundError("no file")),
    };
    this.installation = new installation.Client({ unary, file });
  }

  get isOpen(): boolean {
    return this.clients > 0;
  }

  /** Adds a link with the key that leads to the Core. */
  linkTo(key: string, core: ScriptedCore): void {
    this.linked.push({ key, core });
  }

  /** Shows an update that goes on or waits. */
  work(step: string, phase = "running", to = "0.65.0"): void {
    this.update = {
      from: this.version,
      to,
      phase,
      step,
      undo: false,
      started:
        this.update == null || ["failed", "done"].includes(this.update.phase)
          ? new TimeStamp(++this.updates)
          : this.update.started,
    };
  }

  /** Ends the update with an error. */
  fail(error: string): void {
    if (this.update == null) this.work("install");
    if (this.update != null) this.update = { ...this.update, phase: "failed", error };
  }

  /** Comes back with the release of the update, and still shows the update. */
  finish(): void {
    if (this.update == null || this.update.phase === "done") this.work("start");
    if (this.update == null) return;
    this.version = this.update.to ?? "0.65.0";
    this.update = { ...this.update, phase: "done", step: "start" };
  }

  private answer(target: string): unknown {
    if (this.isOff) throw new LinkDownError(`${this.name} is off`);
    if (target === "/installation/retrieve") {
      this.steps.shift()?.();
      if (this.isOff) throw new LinkDownError(`${this.name} is off`);
      if (!this.isService) return { installation: null };
      const { version, phase, diskFull, activities, update, refusedVersion } = this;
      return {
        installation: {
          state: { version, phase, diskFull, activities },
          update,
          updateBlocks: this.blocks,
          refusedVersion,
        },
      };
    }
    const request = target.endsWith("/resume") ? "resume" : "update";
    this.requests.push(request);
    this.log.push(`${this.name}: ${request}`);
    this.steps = [...this.onUpdate];
    this.answerUpdate();
    return {};
  }

  readonly racks: OwnCaller["racks"] = {
    retrieve: async () =>
      await Promise.resolve(
        this.driver.version === "" ? [] : [{ key: 7, name: "Driver" }],
      ),
    retrieveUpdate: async () => await Promise.resolve(this.driver.read(this.version)),
    requestUpdate: async (_, request) => {
      this.requests.push("driver");
      this.driver.request(request);
      await Promise.resolve();
    },
  };

  /** The tasks of the Driver. */
  running: { key: string; name: string; status?: { details: { running: boolean } } }[] =
    [];

  readonly tasks: OwnCaller["tasks"] = {
    retrieve: async () => await Promise.resolve(this.running),
  };

  /** Fails each read of the links. */
  linksError?: Error;

  /** Fails each open of a link. */
  openError?: Error;

  readonly links: OwnCaller["links"] = {
    retrieve: async () => {
      if (this.linksError != null) throw this.linksError;
      return await Promise.resolve(
        this.linked.map(({ key, core }) => ({
          key,
          name: core.name,
          status: { details: { cluster: core.name, version: core.version } },
        })),
      );
    },
    open: async (key) => {
      if (this.openError != null) throw this.openError;
      const found = this.linked.find((l) => l.key === key);
      if (found == null) throw new NotFoundError(`no link ${key}`);
      found.core.clients++;
      return await Promise.resolve(found.core);
    },
  };

  connect: OwnCaller["connect"] = async () =>
    await Promise.resolve({
      details: {
        clusterKey: this.name,
        coreName: this.name,
        nodeVersion: this.version,
      },
    });

  async close(): Promise<void> {
    this.clients--;
    await Promise.resolve();
  }
}
