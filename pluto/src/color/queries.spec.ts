// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color, group, NotFoundError, project } from "@synnaxlabs/client";
import { createTestClient, waitForStreamLive } from "@synnaxlabs/client/testutil";
import { Theming } from "@synnaxlabs/lyra/theming";
import { color as xcolor, compare, id, uuid } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import { createElement, type FC, type PropsWithChildren } from "react";
import { beforeAll, describe, expect, it } from "vitest";

import { Color } from "@/color";
import { Flux } from "@/flux";
import { Project } from "@/project";
import { createAsyncSynnaxWrapper, renderHookSuspended } from "@/testutil";

const client = createTestClient();
const remote = createTestClient();

const createNamed = async (): Promise<color.Named> =>
  await remote.colors.create({ name: `color-${id.create()}`, light: "#00FF00" });

const createPalette = async (): Promise<group.Group> =>
  await remote.groups.create({ scope: "color", name: `palette-${id.create()}` });

const createInPalette = async (palette: group.Group): Promise<color.Named> =>
  await remote.colors.create({
    name: `color-${id.create()}`,
    light: "#00FF00",
    group: palette.key,
  });

const renameRemotely = async (key: color.Key, name: string): Promise<void> => {
  await remote.colors.retrieve(key);
  await remote.colors.dispatch(key, color.set({ path: ["name"], value: name }));
};

describe("queries", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
    await waitForStreamLive(client.connection);
    await remote.connect();
  });

  describe("usePalettes", () => {
    it("should list each palette's colors in order, then loose colors under No palette", async () => {
      const palette = await createPalette();
      // Key order is the reverse of position order.
      const key = uuid.create().slice(1);
      const second = await remote.colors.create({
        key: `0${key}`,
        name: `color-${id.create()}`,
        light: "#00FF00",
        group: palette.key,
        position: "a1",
      });
      const first = await remote.colors.create({
        key: `f${key}`,
        name: `color-${id.create()}`,
        light: "#00FF00",
        group: palette.key,
        position: "a0",
      });
      const loose = await createNamed();
      const { result } = renderHook(() => Color.usePalettes(), { wrapper });
      await waitFor(() => {
        const found = result.current.find((p) => p.key === palette.key);
        expect(found?.colors.map((c) => c.key)).toEqual([first.key, second.key]);
        const last = result.current.at(-1);
        expect(last?.name).toBe("No palette");
        expect(last?.colors.map((c) => c.key)).toContain(loose.key);
      });
      const names = result.current.slice(0, -1).map((p) => p.name);
      expect(names).toEqual([...names].sort(compare.text));
    });

    it("should leave out the palettes and colors of other projects in a document only", async () => {
      const projects = await remote.projects.create([
        { name: `project-${id.create()}` },
        { name: `project-${id.create()}` },
      ]);
      const [own, other] = await Promise.all(
        projects.map(async ({ key }) => {
          const palette = await remote.groups.create({
            scope: "color",
            name: `palette-${id.create()}`,
            parent: project.resourceID(key),
          });
          const nested = await remote.groups.create({
            scope: "color",
            name: `palette-${id.create()}`,
            parent: group.resourceID(palette.key),
          });
          const inPalette = await createInPalette(nested);
          expect(inPalette.project).toBe(key);
          const loose = await remote.colors.create({
            name: `color-${id.create()}`,
            light: "#00FF00",
            project: key,
          });
          return { key, palettes: [palette.key, nested.key], loose: loose.key };
        }),
      );
      const shared = await createPalette();
      const Document: FC<PropsWithChildren> = ({ children }) =>
        createElement(
          wrapper,
          null,
          createElement(Project.DocumentProvider, { value: own.key }, children),
        );
      const listed = async (
        within: FC<PropsWithChildren>,
        expected: { palettes: group.Key[]; loose: color.Key[] },
      ) => {
        const { result } = renderHook(() => Color.usePalettes(), { wrapper: within });
        const created = [shared.key, ...own.palettes, ...other.palettes];
        await waitFor(() => {
          const palettes = result.current
            .map(({ key }) => key)
            .filter((key) => created.includes(key));
          expect(palettes.sort()).toEqual(expected.palettes.sort());
          const loose = (result.current.at(-1)?.colors ?? [])
            .map(({ key }) => key)
            .filter((key) => key === own.loose || key === other.loose);
          expect(loose.sort()).toEqual(expected.loose.sort());
        });
      };
      await listed(wrapper, {
        palettes: [shared.key, ...own.palettes, ...other.palettes],
        loose: [own.loose, other.loose],
      });
      await listed(Document, {
        palettes: [shared.key, ...own.palettes],
        loose: [own.loose],
      });
    });
  });

  describe("useSeries", () => {
    it("should list only the series colors, in palette order", async () => {
      const loose = await createNamed();
      const series = (
        await remote.colors.retrieve({ groups: [color.SERIES_PALETTE] })
      ).sort(color.compare);
      const { result } = renderHook(
        () => ({ series: Color.useSeries(), all: Color.useResultList({}) }),
        { wrapper },
      );
      await waitFor(() => {
        const { all } = result.current;
        expect(
          all.variant === "success" && all.data.some((c) => c.key === loose.key),
        ).toBe(true);
        expect(result.current.series.map((c) => c.key)).toEqual(
          series.map((c) => c.key),
        );
      });
    });
  });

  describe("useSeriesValues", () => {
    it("should resolve the series colors for the theme, in palette order", async () => {
      const series = (
        await remote.colors.retrieve({ groups: [color.SERIES_PALETTE] })
      ).sort(color.compare);
      const { result } = renderHook(
        () => ({ values: Color.useSeriesValues(), theme: Theming.use() }),
        { wrapper },
      );
      await waitFor(() =>
        expect(result.current.values).toEqual(
          series.map((c) => Theming.resolve(c, result.current.theme)),
        ),
      );
    });
  });

  describe("useResolve", () => {
    it("should resolve a fixed reference to its color", () => {
      const { result } = renderHook(() => Color.useResolve(), { wrapper });
      expect(
        result.current({ type: "fixed", value: xcolor.construct("#FF0000") }),
      ).toEqual(xcolor.construct("#FF0000"));
    });

    it("should resolve a named reference to its color, or undefined if missing", async () => {
      const named = await createNamed();
      const { result } = renderHook(() => Color.useResolve(), { wrapper });
      await waitFor(() =>
        expect(result.current({ type: "named", key: named.key })).toEqual(
          xcolor.construct(named.light),
        ),
      );
      expect(result.current({ type: "named", key: uuid.create() })).toBeUndefined();
    });
  });

  describe("useValues", () => {
    it("should give undefined for an absent reference and a missing named color", async () => {
      const named = await createNamed();
      const { result } = renderHook(
        () =>
          Color.useValues([
            undefined,
            { type: "named", key: uuid.create() },
            { type: "named", key: named.key },
          ]),
        { wrapper },
      );
      await waitFor(() =>
        expect(result.current[2]).toEqual(xcolor.construct(named.light)),
      );
      expect(result.current.slice(0, 2)).toEqual([undefined, undefined]);
    });

    it("should not render again when the colors load and no reference is named", async () => {
      const client = createTestClient();
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const refs: color.Ref[] = [{ type: "fixed", value: xcolor.construct("#FF0000") }];
      let renders = 0;
      const { result } = renderHook(
        () => {
          renders++;
          return Color.useValues(refs);
        },
        { wrapper },
      );
      const before = renders;
      const list = renderHook(() => Color.useResultList({}), { wrapper });
      await waitFor(() => expect(list.result.current.variant).toBe("success"));
      expect(renders).toBe(before);
      expect(result.current).toEqual([xcolor.construct("#FF0000")]);
    });

    it("should give the value of a named color that replaces a fixed one", async () => {
      const named = await createNamed();
      const { result, rerender } = renderHook(
        (ref: color.Ref) => Color.useValues([ref]),
        {
          wrapper,
          initialProps: { type: "fixed", value: xcolor.construct("#FF0000") },
        },
      );
      expect(result.current).toEqual([xcolor.construct("#FF0000")]);
      rerender({ type: "named", key: named.key });
      await waitFor(() =>
        expect(result.current).toEqual([xcolor.construct(named.light)]),
      );
    });

    it("should give the values in the order of the references, with repeated keys", async () => {
      const [a, b] = await Promise.all([
        remote.colors.create({ name: `color-${id.create()}`, light: "#112233" }),
        remote.colors.create({ name: `color-${id.create()}`, light: "#445566" }),
      ]);
      const refs: color.Ref[] = [
        { type: "named", key: b.key },
        { type: "fixed", value: xcolor.construct("#FF0000") },
        { type: "named", key: a.key },
        { type: "named", key: b.key },
      ];
      const { result } = renderHook(() => Color.useValues(refs), { wrapper });
      await waitFor(() =>
        expect(result.current).toEqual([
          xcolor.construct("#445566"),
          xcolor.construct("#FF0000"),
          xcolor.construct("#112233"),
          xcolor.construct("#445566"),
        ]),
      );
    });
  });

  describe("useResultAmong", () => {
    it("should give only the named colors among its keys", async () => {
      const [a, b] = await Promise.all([createNamed(), createNamed(), createNamed()]);
      const { result } = renderHook(
        () => Color.useResultAmong({ keys: [a.key, b.key] }),
        { wrapper },
      );
      await waitFor(() =>
        expect(result.current.data?.map((c) => c.key).sort()).toEqual(
          [a.key, b.key].sort(),
        ),
      );
    });

    it("should not render again for a change to a color outside its keys", async () => {
      const [inside, outside] = await Promise.all([createNamed(), createNamed()]);
      let renders = 0;
      const { result } = renderHook(
        () => {
          renders++;
          return Color.useResultAmong({ keys: [inside.key] });
        },
        { wrapper },
      );
      await waitFor(() =>
        expect(result.current.data?.map((c) => c.key)).toEqual([inside.key]),
      );
      const before = renders;
      const renamed = `Inside ${id.create()}`;
      await act(
        async () => await renameRemotely(outside.key, `Outside ${id.create()}`),
      );
      await act(async () => await renameRemotely(inside.key, renamed));
      await waitFor(() => expect(result.current.data?.[0]?.name).toBe(renamed));
      expect(renders).toBe(before + 1);
    });
  });

  describe("useRetrieve", () => {
    it("should show a rename from another client", async () => {
      const named = await createNamed();
      const { result } = await renderHookSuspended(
        () => Color.useRetrieve({ key: named.key }),
        { wrapper },
      );
      expect(result.current).toEqual(named);
      const renamed = `Anomaly ${id.create()}`;
      await act(async () => await renameRemotely(named.key, renamed));
      await waitFor(() => expect(result.current.name).toBe(renamed));
    });
  });

  describe("useRetrieveMultiple", () => {
    it("should show a rename from another client", async () => {
      const [a, b] = await Promise.all([createNamed(), createNamed()]);
      const { result } = await renderHookSuspended(
        () => Color.useRetrieveMultiple({ keys: [a.key, b.key] }),
        { wrapper },
      );
      expect(result.current).toEqual([a, b]);
      const renamed = `Anomaly ${id.create()}`;
      await act(async () => await renameRemotely(a.key, renamed));
      await waitFor(() =>
        expect(result.current.map((n) => n.name)).toEqual([renamed, b.name]),
      );
    });
  });

  describe("list", () => {
    it("should show a rename from another client", async () => {
      const named = await createNamed();
      const { result } = renderHook(
        () =>
          Flux.useList((c) => c.colors, {
            name: "colors",
            query: { where: { key: { in: [named.key] } } },
          }),
        { wrapper },
      );
      act(() => result.current.more());
      await waitFor(() => expect(result.current.data).toEqual([named.key]));
      const renamed = `Anomaly ${id.create()}`;
      await act(async () => await renameRemotely(named.key, renamed));
      await waitFor(() =>
        expect(result.current.getItem(named.key)?.name).toBe(renamed),
      );
    });
  });

  describe("useCreate", () => {
    const order = async (palette: group.Group): Promise<color.Named[]> =>
      (
        await createTestClient().colors.retrieve({ where: { groups: [palette.key] } })
      ).sort(color.compare);

    const append = async (
      palette: group.Group,
      position?: string,
    ): Promise<color.Key> => {
      const { result } = renderHook(Color.useCreate, { wrapper });
      const key = uuid.create();
      await act(async () => {
        await result.current.updateAsync({
          key,
          name: `created-${id.create()}`,
          light: "#FF0000",
          group: palette.key,
          position,
        });
      });
      expect(result.current.variant).toEqual("success");
      return key;
    };

    it("should create a named color in no palette", async () => {
      const { result } = renderHook(Color.useCreate, { wrapper });
      const name = `created-${id.create()}`;
      await act(async () => {
        await result.current.updateAsync({ name, light: "#FF0000" });
      });
      expect(result.current.variant).toEqual("success");
      expect((await createTestClient().colors.retrieve(name)).name).toBe(name);
    });

    it.each([
      ["with a position", "a0"],
      ["with no position", undefined],
    ])("should number a taken name %s", async (_, position) => {
      const { name } = await createNamed();
      const { result } = renderHook(Color.useCreate, { wrapper });
      await act(async () => {
        await result.current.updateAsync({ name, light: "#FF0000", position });
      });
      expect(result.current.variant).toEqual("success");
      const numbered = `${name} (1)`;
      expect((await createTestClient().colors.retrieve(numbered)).name).toBe(numbered);
    });

    it("should keep a given position", async () => {
      const palette = await createPalette();
      const key = await append(palette, "a0");
      expect((await createTestClient().colors.retrieve(key)).position).toBe("a0");
    });

    it("should create a named color after the last one of its palette", async () => {
      const palette = await createPalette();
      const last = await remote.colors.create({
        name: `color-${id.create()}`,
        light: "#00FF00",
        group: palette.key,
        position: "a5",
      });
      const key = await append(palette);
      const stored = await order(palette);
      expect(stored.map((c) => c.key)).toEqual([last.key, key]);
      expect(stored[0].position).toBe("a5");
    });

    it("should write no position to the colors that have none", async () => {
      const palette = await createPalette();
      await Promise.all([createInPalette(palette), createInPalette(palette)]);
      const before = (await order(palette)).map((c) => c.key);
      const key = await append(palette);
      const stored = await order(palette);
      expect(stored.map((c) => c.key)).toEqual([key, ...before]);
      expect(stored.filter((c) => c.position == null)).toHaveLength(2);
    });
  });

  describe("useRename", () => {
    it("should rename a named color", async () => {
      const named = await createNamed();
      const { result } = renderHook(Color.useRename, { wrapper });
      const renamed = `Anomaly ${id.create()}`;
      await act(async () => {
        await result.current.updateAsync({ key: named.key, name: renamed });
      });
      expect(result.current.variant).toEqual("success");
      const stored = await createTestClient().colors.retrieve(named.key);
      expect(stored.name).toBe(renamed);
    });

    it("should fail for an empty name", async () => {
      const named = await createNamed();
      const { result } = renderHook(Color.useRename, { wrapper });
      await act(async () => {
        expect(await result.current.updateAsync({ key: named.key, name: "" })).toBe(
          false,
        );
      });
      expect(result.current.variant).toEqual("error");
    });
  });

  describe("useDelete", () => {
    it("should delete a named color", async () => {
      const named = await createNamed();
      const { result } = renderHook(Color.useDelete, { wrapper });
      await act(async () => {
        await result.current.updateAsync(named.key);
      });
      expect(result.current.variant).toEqual("success");
      await expect(createTestClient().colors.retrieve(named.key)).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("useCreateForm", () => {
    it("should create a named color at its place in a palette", async () => {
      const palette = await createPalette();
      const { result } = renderHook(
        () =>
          Color.useCreateForm({
            query: null,
            initialValues: {
              handle: "",
              name: "",
              light: xcolor.construct("#FF0000"),
              group: palette.key,
              position: "a0",
            },
          }),
        { wrapper },
      );
      const name = `created-${id.create()}`;
      act(() => {
        result.current.form.set(Color.createFormPath.name, name);
        result.current.save();
      });
      await waitFor(() => expect(result.current.form.value().key).toBeDefined());
      const stored = await createTestClient().colors.retrieve(name);
      expect(stored.group).toBe(palette.key);
      expect(stored.position).toBe("a0");
    });

    it("should create a named color without the spaces at the ends of its name", async () => {
      const { result } = renderHook(() => Color.useCreateForm({ query: null }), {
        wrapper,
      });
      const name = `created-${id.create()}`;
      act(() => {
        result.current.form.set(Color.createFormPath.name, ` ${name} `);
        result.current.save();
      });
      await waitFor(() => expect(result.current.form.value().key).toBeDefined());
      expect((await createTestClient().colors.retrieve(name)).name).toBe(name);
    });
  });

  describe("useForm", () => {
    it("should send an edit to the dark value", async () => {
      const named = await createNamed();
      const { result } = await renderHookSuspended(
        () => Color.useForm({ query: { key: named.key } }),
        { wrapper },
      );
      act(() =>
        result.current.form.set(Color.formPath.dark, xcolor.construct("#0000FF")),
      );
      await act(async () => expect(await result.current.flush()).toBe(true));
      const stored = await createTestClient().colors.retrieve(named.key);
      expect(stored.dark).toEqual(xcolor.construct("#0000FF"));
    });
  });

  describe("useMove", () => {
    it("should move named colors to new places in their palette", async () => {
      const [a, b] = await Promise.all([createNamed(), createNamed()]);
      const { result } = renderHook(Color.useMove, { wrapper });
      await act(async () => {
        await result.current.updateAsync([
          { key: a.key, position: "a5" },
          { key: b.key, position: "a4" },
        ]);
      });
      expect(result.current.variant).toEqual("success");
      const reader = createTestClient();
      expect((await reader.colors.retrieve(a.key)).position).toBe("a5");
      expect((await reader.colors.retrieve(b.key)).position).toBe("a4");
    });
  });

  describe("useDeletePalette", () => {
    it("should delete a palette and its named colors", async () => {
      const palette = await createPalette();
      const [a, b] = await Promise.all([
        createInPalette(palette),
        createInPalette(palette),
      ]);
      const { result } = renderHook(Color.useDeletePalette, { wrapper });
      await act(async () => {
        await result.current.updateAsync({
          palette: palette.key,
          colors: [a.key, b.key],
        });
      });
      expect(result.current.variant).toEqual("success");
      const reader = createTestClient();
      await expect(reader.groups.retrieve({ key: palette.key })).rejects.toThrow(
        NotFoundError,
      );
      await expect(reader.colors.retrieve(a.key)).rejects.toThrow(NotFoundError);
      await expect(reader.colors.retrieve(b.key)).rejects.toThrow(NotFoundError);
    });

    it("should delete an empty palette", async () => {
      const palette = await createPalette();
      const { result } = renderHook(Color.useDeletePalette, { wrapper });
      await act(async () => {
        await result.current.updateAsync({ palette: palette.key, colors: [] });
      });
      expect(result.current.variant).toEqual("success");
      await expect(
        createTestClient().groups.retrieve({ key: palette.key }),
      ).rejects.toThrow(NotFoundError);
    });
  });
});
