// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  arc,
  group,
  lineplot,
  ni,
  NotFoundError,
  project,
  type resource,
  task,
  UnexpectedError,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id, uuid } from "@synnaxlabs/x";
import { beforeAll, describe, expect, it } from "vitest";

import { Resource } from "@/resource";

const client = createTestClient();

const randomHandle = (): string => `h_${id.create().toLowerCase()}`;

describe("Resource handles", () => {
  let parent: project.Project;
  beforeAll(async () => {
    parent = await client.projects.create({ name: `Fridge ${id.create()}` });
  });

  const createPlot = async (handle: string): Promise<resource.ID> =>
    lineplot.resourceID(
      (
        await client.linePlots.create({
          project: parent.key,
          name: `Temps ${handle}`,
          handle,
        })
      ).key,
    );

  it("should retrieve the name and the handle of a record", async () => {
    const handle = randomHandle();
    const plot = await createPlot(handle);
    await expect(Resource.retrieveHandled(client, plot)).resolves.toMatchObject({
      handle,
    });
  });

  it.each([
    ["project", async () => project.resourceID(parent.key)],
    ["lineplot", async () => await createPlot(randomHandle())],
    [
      "group",
      async () =>
        group.resourceID(
          (await client.groups.create({ scope: "channel", name: randomHandle() })).key,
        ),
    ],
    [
      "arc",
      async () => {
        const created = await client.arcs.create({
          name: randomHandle(),
          type: "module",
        });
        return arc.resourceID(created.key);
      },
    ],
    [
      "ni_device",
      async () => {
        const rack = await client.racks.create({ name: randomHandle() });
        const created = await client.ni.devices.create({
          rack: rack.key,
          name: randomHandle(),
          resourceName: id.create(),
          model: "pxi",
          alias: "dev1",
        });
        return ni.device.resourceID(created.key);
      },
    ],
    [
      "task",
      async () => {
        const rack = await client.racks.create({ name: randomHandle() });
        const created = await rack.createTask({
          name: randomHandle(),
          type: "pagerduty_alert",
          config: {},
        });
        return task.resourceID(created.key);
      },
    ],
  ])("should change the handle of a %s", async (_, create) => {
    const target = await create();
    const next = randomHandle();
    await Resource.changeHandle(client, target, next);
    await expect(Resource.retrieveHandled(client, target)).resolves.toMatchObject({
      handle: next,
    });
  });

  it("should add no undo entry to a document", async () => {
    const plot = await createPlot(randomHandle());
    await client.linePlots.retrieve(plot.key);
    const next = randomHandle();
    await Resource.changeHandle(client, plot, next);
    await expect(client.linePlots.undo(plot.key)).resolves.toBe(false);
    await expect(Resource.retrieveHandled(client, plot)).resolves.toMatchObject({
      handle: next,
    });
  });

  it("should give the Core's reason when another record has the handle", async () => {
    const taken = randomHandle();
    await createPlot(taken);
    const before = randomHandle();
    const plot = await createPlot(before);
    await expect(Resource.changeHandle(client, plot, taken)).rejects.toThrow(
      new RegExp(`^A line plot with the handle ${taken} already exists`),
    );
    await expect(Resource.retrieveHandled(client, plot)).resolves.toMatchObject({
      handle: before,
    });
  });

  it("should give the Core's reason when a handle breaks the format", async () => {
    const before = randomHandle();
    const plot = await createPlot(before);
    await expect(Resource.changeHandle(client, plot, "Bad Handle")).rejects.toThrow(
      /^Handle must hold only letters, digits, and underscores/,
    );
    await expect(Resource.retrieveHandled(client, plot)).resolves.toMatchObject({
      handle: before,
    });
  });

  it("should throw when the record does not exist", async () => {
    await expect(
      Resource.retrieveHandled(client, lineplot.resourceID(uuid.create())),
    ).rejects.toThrow(NotFoundError);
  });

  it("should throw for a type with no handle", async () => {
    const id: resource.ID = { type: "range", key: uuid.create() };
    await expect(Resource.retrieveHandled(client, id)).rejects.toThrow(UnexpectedError);
    await expect(Resource.changeHandle(client, id, "a")).rejects.toThrow(
      UnexpectedError,
    );
  });
});
