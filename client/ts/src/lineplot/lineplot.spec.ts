// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id, uuid } from "@synnaxlabs/x";
import { describe, expect, it, test } from "vitest";

import { color } from "@/color";
import { NotFoundError } from "@/index";
import { lineplot } from "@/lineplot";
import { project } from "@/project";
import { query } from "@/query";
import {
  createTestClient,
  expectDeleted,
  expectLive,
  waitForStreamLive,
} from "@/testutil";
import { text } from "@/text";

const client = createTestClient();

describe("LinePlot", () => {
  describe("create", () => {
    test("create one", async () => {
      const proj = await client.projects.create({
        name: `Line Plot ${id.create()}`,
      });
      const linePlot = await client.linePlots.create({
        project: proj.key,
        name: "Line Plot",
      });
      expect(linePlot.name).toEqual("Line Plot");
      expect(linePlot.key).not.toEqual(uuid.ZERO);
    });
  });
  describe("rename", () => {
    test("rename one", async () => {
      const proj = await client.projects.create({
        name: `Line Plot ${id.create()}`,
      });
      const linePlot = await client.linePlots.create({
        project: proj.key,
        name: "Line Plot",
      });
      await client.linePlots.rename(linePlot.key, "Line Plot2");
      const res = await client.linePlots.retrieve(linePlot.key);
      expect(res.name).toEqual("Line Plot2");
    });
  });
  describe("send", () => {
    test("apply actions without an undo entry", async () => {
      const proj = await client.projects.create({ name: `Line Plot ${id.create()}` });
      const linePlot = await client.linePlots.create({
        project: proj.key,
        name: "Line Plot",
      });
      await client.linePlots.send(
        linePlot.key,
        lineplot.set({ path: ["name"], value: "Sent" }),
      );
      const res = await client.linePlots.retrieve(linePlot.key);
      expect(res.name).toEqual("Sent");
      expect(client.linePlots.hasUndo(linePlot.key)).toBe(false);
    });
  });
  it("should keep the edits that two people make to one title", async () => {
    const proj = await client.projects.create({ name: `Line Plot ${id.create()}` });
    const { key } = await client.linePlots.create({
      project: proj.key,
      name: "Line Plot",
    });
    const other = createTestClient();
    await other.linePlots.retrieve(key);
    const textStyle: text.Ref = { type: "fixed", size: 20, weight: 500 };
    const textColor = color.toRef("#ff0000");
    await Promise.all([
      client.linePlots.dispatch(key, lineplot.setTitleStyle({ textStyle })),
      other.linePlots.dispatch(key, lineplot.setTitleColor({ textColor })),
    ]);
    const { title } = await createTestClient().linePlots.retrieve(key);
    expect(title).toMatchObject({ textStyle, textColor });
  });

  describe("undo after a delete", () => {
    it("should write the last value of a deleted color", async () => {
      const proj = await client.projects.create({ name: `Line Plot ${id.create()}` });
      const named = await client.colors.create({ name: id.create(), light: "#ff0000" });
      const { key } = await client.linePlots.create({
        project: proj.key,
        name: "Line Plot",
        title: { textColor: { type: "named", key: named.key } },
      });
      await client.linePlots.dispatch(
        key,
        lineplot.setTitleColor({ textColor: color.toRef("#0000ff") }),
      );
      await client.colors.delete(named.key);
      expect(await client.linePlots.undo(key)).toBe(true);
      const { title } = await createTestClient().linePlots.retrieve(key);
      expect(title.textColor).toEqual(color.toRef("#ff0000"));
    });

    it("should write the last size and weight of a deleted text style", async () => {
      const proj = await client.projects.create({ name: `Line Plot ${id.create()}` });
      const style = await client.textStyles.create({
        name: id.create(),
        size: 20,
        weight: 500,
      });
      const { key } = await client.linePlots.create({
        project: proj.key,
        name: "Line Plot",
        title: { textStyle: { type: "named", key: style.key } },
      });
      const fixed: text.Ref = { type: "fixed", size: 12, weight: 400 };
      await client.linePlots.dispatch(
        key,
        lineplot.setTitleStyle({ textStyle: fixed }),
      );
      await client.textStyles.dispatch(
        style.key,
        text.set({ path: ["size"], value: 40 }),
      );
      await client.textStyles.delete(style.key);
      expect(await client.linePlots.undo(key)).toBe(true);
      const { title } = await createTestClient().linePlots.retrieve(key);
      expect(title.textStyle).toEqual({ type: "fixed", size: 40, weight: 500 });
    });
  });
  describe("project", () => {
    test("retrieve the lineplots of a project", async () => {
      const proj = await client.projects.create({ name: `Line Plot ${id.create()}` });
      const other = await client.projects.create({ name: `Line Plot ${id.create()}` });
      const v = await client.linePlots.create({ project: proj.key, name: "Line Plot" });
      expect(v.project).toEqual(proj.key);
      const owned = await client.linePlots.retrieve({ projects: [proj.key] });
      expect(owned.map(({ key }) => key)).toEqual([v.key]);
      const unowned = await client.linePlots.retrieve({ projects: [other.key] });
      expect(unowned).toEqual([]);
    });

    test("move to another project", async () => {
      const proj = await client.projects.create({ name: `Line Plot ${id.create()}` });
      const dest = await client.projects.create({ name: `Line Plot ${id.create()}` });
      const v = await client.linePlots.create({ project: proj.key, name: "Line Plot" });
      await client.batch.send(client.linePlots.setProjectRequest(v.key, dest.key));
      const res = await client.linePlots.retrieve([v.key]);
      expect(res[0].project).toEqual(dest.key);
    });

    test("move out of its group into another project", async () => {
      const proj = await client.projects.create({ name: `Line Plot ${id.create()}` });
      const dest = await client.projects.create({ name: `Line Plot ${id.create()}` });
      const g = await client.groups.create({
        parent: project.resourceID(proj.key),
        name: "Line Plot",
      });
      const v = await client.linePlots.create({ project: proj.key, name: "Line Plot" });
      await client.batch.send(client.linePlots.setGroupRequest(v.key, g.key));
      await client.batch.send(client.linePlots.setProjectRequest(v.key, dest.key));
      const [res] = await client.linePlots.retrieve({ projects: [dest.key] });
      expect(res.key).toEqual(v.key);
      expect(res.group).toBeUndefined();
    });

    test("move out of its group into the top of its project", async () => {
      const proj = await client.projects.create({ name: `Line Plot ${id.create()}` });
      const g = await client.groups.create({
        parent: project.resourceID(proj.key),
        name: "Line Plot",
      });
      const v = await client.linePlots.create({ project: proj.key, name: "Line Plot" });
      await client.batch.send(client.linePlots.setGroupRequest(v.key, g.key));
      await client.batch.send(client.linePlots.setProjectRequest(v.key, proj.key));
      const [res] = await client.linePlots.retrieve([v.key]);
      expect(res.project).toEqual(proj.key);
      expect(res.group).toBeUndefined();
    });

    test("move into the project of its group", async () => {
      const proj = await client.projects.create({ name: `Line Plot ${id.create()}` });
      const dest = await client.projects.create({ name: `Line Plot ${id.create()}` });
      const g = await client.groups.create({
        parent: project.resourceID(dest.key),
        name: "Line Plot",
      });
      const v = await client.linePlots.create({ project: proj.key, name: "Line Plot" });
      await client.batch.send(client.linePlots.setGroupRequest(v.key, g.key));
      const [res] = await client.linePlots.retrieve({ projects: [dest.key] });
      expect(res.key).toEqual(v.key);
      expect(res.group).toEqual(g.key);
    });

    test("delete with its project", async () => {
      const proj = await client.projects.create({ name: `Line Plot ${id.create()}` });
      const v = await client.linePlots.create({ project: proj.key, name: "Line Plot" });
      await client.projects.delete(proj.key);
      await expect
        .poll(
          async () => await client.linePlots.retrieve(v.key).catch((e: unknown) => e),
        )
        .toBeInstanceOf(NotFoundError);
    });
  });

  describe("delete", () => {
    test("delete one", async () => {
      const proj = await client.projects.create({
        name: `Line Plot ${id.create()}`,
      });
      const linePlot = await client.linePlots.create({
        project: proj.key,
        name: "Line Plot",
      });
      await client.linePlots.delete(linePlot.key);
      await expect(client.linePlots.retrieve(linePlot.key)).rejects.toThrow(
        NotFoundError,
      );
    });
  });
});

const seedPlot = async (): Promise<lineplot.LinePlot> => {
  const proj = await client.projects.create({ name: `lp-${id.create()}` });
  return await client.linePlots.create({
    project: proj.key,
    name: `plot-${id.create()}`,
  });
};

const cachedName = (key: lineplot.LinePlot["key"]): string | undefined => {
  const cached = client.linePlots.watch(key).getCached();
  return query.isLive(cached) ? cached.name : undefined;
};

describe("store", () => {
  it("reduces a group move from the Core into the cached document", async () => {
    await client.connect();
    const proj = await client.projects.create({ name: `Line Plot ${id.create()}` });
    const plot = await client.linePlots.create({
      project: proj.key,
      name: "Line Plot",
    });
    const g = await client.groups.create({
      parent: project.resourceID(proj.key),
      name: "Line Plot",
    });
    await waitForStreamLive(client.connection);
    await client.batch.send(client.linePlots.setGroupRequest(plot.key, g.key));
    await expect
      .poll(() => expectLive(client.linePlots.watch(plot.key).getCached()).group)
      .toBe(g.key);
  });

  it("caches the project of a group move as soon as the batch resolves", async () => {
    // A client with no change stream gets no echo of the move.
    const unstreamed = createTestClient({ cache: false });
    const proj = await unstreamed.projects.create({ name: `Line Plot ${id.create()}` });
    const dest = await unstreamed.projects.create({ name: `Line Plot ${id.create()}` });
    const g = await unstreamed.groups.create({
      parent: project.resourceID(dest.key),
      name: "Line Plot",
    });
    const plot = await unstreamed.linePlots.create({
      project: proj.key,
      name: "Line Plot",
    });
    await unstreamed.batch.send(unstreamed.linePlots.setGroupRequest(plot.key, g.key));
    const cached = expectLive(unstreamed.linePlots.watch(plot.key).getCached());
    expect(cached.group).toEqual(g.key);
    expect(cached.project).toEqual(dest.key);
  });

  it("tombstones deletes from live delete signals", async () => {
    await client.connect();
    const plot = await seedPlot();
    await waitForStreamLive(client.connection);
    await client.linePlots.delete(plot.key);
    await expect
      .poll(() => query.Deleted.matches(client.linePlots.watch(plot.key).getCached()))
      .toBe(true);
    const cached = expectDeleted(client.linePlots.watch(plot.key).getCached());
    expect(cached.corpse.name).toEqual(plot.name);
  });

  // Regression: a document created by another client must materialize in this
  // client's cache from the create broadcast alone, with no retrieve. A panel
  // tab referencing it can otherwise render before the doc is fetchable.
  it("ingests remotely created documents from create broadcast frames", async () => {
    const remote = createTestClient();
    try {
      await remote.connect();
      await client.connect();
      await waitForStreamLive(remote.connection);
      const plot = await seedPlot();
      await expect
        .poll(() => query.isLive(remote.linePlots.watch(plot.key).getCached()))
        .toBe(true);
      const cached = remote.linePlots.watch(plot.key).getCached();
      if (query.isLive(cached)) expect(cached.name).toEqual(plot.name);
    } finally {
      await remote.close();
    }
  });

  it("keeps a deleted channel and moves to one made again with its name", async () => {
    await client.connect();
    const name = `lineplot_${id.create()}`;
    const createChannel = async () =>
      await client.channels.create({ name, dataType: DataType.FLOAT32, virtual: true });
    const dead = await createChannel();
    const proj = await client.projects.create({ name: `lp-${id.create()}` });
    const plot = await client.linePlots.create({
      project: proj.key,
      name: `plot-${id.create()}`,
      channels: { y1: [dead.key] },
    });
    expect(plot.lines).toHaveLength(1);
    await waitForStreamLive(client.connection);
    await client.channels.delete(dead.key);
    const stored = await client.linePlots.retrieve({ key: plot.key });
    expect(stored.channels.y1).toEqual([dead.key]);
    expect(stored.lines).toEqual(plot.lines);
    const live = await createChannel();
    const cached = () => expectLive(client.linePlots.watch(plot.key).getCached());
    await expect.poll(() => cached().channels.y1).toEqual([live.key]);
    expect(cached().lines.map(({ yChannel }) => yChannel)).toEqual([live.key]);
  });

  it("reduces broadcast dispatch frames into the cached document", async () => {
    await client.connect();
    const plot = await seedPlot();
    const name = `renamed-${id.create()}`;
    await client.linePlots.dispatch(plot.key, [
      lineplot.set({ path: ["name"], value: name }),
    ]);
    await expect.poll(() => cachedName(plot.key)).toBe(name);
  });

  describe("cache", () => {
    it("should report a line plot that another client deletes", async () => {
      const created = await client.linePlots.create({
        project: (await client.projects.create({ name: `Line Plot ${id.create()}` }))
          .key,
        name: "Line Plot",
      });
      const other = createTestClient();
      await other.linePlots.retrieve(created.key);
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.linePlots.onDelete((key) => deleted.push(key));
      await client.linePlots.delete(created.key);
      await expect.poll(() => deleted).toContain(created.key);
      stop();
    });
  });
});
