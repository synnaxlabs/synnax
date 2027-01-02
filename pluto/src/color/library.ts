// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color, type group, type project } from "@synnaxlabs/client";
import type { Color } from "@synnaxlabs/lyra/color";
import { Theming } from "@synnaxlabs/lyra/theming";
import { type color as xcolor, compare, unique } from "@synnaxlabs/x";

import { color as aetherColor } from "@/color/aether";
import { useResultAmong, useResultList, useResultSeries } from "@/color/queries";
import { Group } from "@/group";
import { Project } from "@/project";

/** The key of the palette that holds the named colors in no palette. */
export const NO_PALETTE = "";

// One object for every caller, because the client parses each new query object once.
const ALL = {};

const useAll = (): color.Named[] => {
  const list = useResultList(ALL);
  return list.variant === "success" ? list.data : [];
};

/** Returns the project that holds the palette, at the top of its chain of groups. */
const projectOf = (
  { key, parent }: group.Group,
  groups: ReadonlyMap<group.Key, group.Group>,
): project.Key | undefined => {
  const passed = new Set([key]);
  let above = parent;
  while (above?.type === "group" && !passed.has(above.key)) {
    passed.add(above.key);
    above = groups.get(above.key)?.parent;
  }
  return above?.type === "project" ? above.key : undefined;
};

/**
 * Returns the named colors as the palettes of a color picker: the palettes by name,
 * then the colors in no palette under "No palette". Each palette lists its colors in
 * palette order. In a document, it leaves out the palettes and colors of other
 * projects.
 */
export const usePalettes = (): Color.Palette[] => {
  const all = useAll();
  const usable = Project.useDocumentFilter();
  const groups = Group.useResultList({
    where: { scope: { eq: color.TYPE_RESOURCE_ID.type } },
  });
  if (groups.variant !== "success") return [];
  const members = Map.groupBy(
    all.filter(usable).sort(color.compare),
    (c): group.Key => c.group ?? NO_PALETTE,
  );
  const byKey = new Map(groups.data.map((g) => [g.key, g]));
  const palettes = groups.data
    .filter((g) => usable({ project: projectOf(g, byKey) }))
    .sort(compare.by((g) => g.name))
    .map(({ key, name }) => ({ key, name, colors: members.get(key) ?? [] }));
  const loose = members.get(NO_PALETTE);
  if (loose != null)
    palettes.push({ key: NO_PALETTE, name: "No palette", colors: loose });
  return palettes;
};

/**
 * Returns the series colors in palette order. The caller re-renders only when one of
 * them changes.
 */
export const useSeries = (): color.Named[] => useResultSeries(ALL).data ?? [];

/** Returns the series colors in palette order, resolved for the theme. */
export const useSeriesValues = (): xcolor.Color[] => {
  const t = Theming.use();
  return useSeries().map((c) => Theming.resolve(c, t));
};

/**
 * Returns a function that resolves a color reference to its value for the theme. The
 * function returns undefined for an absent reference or a named color that is not
 * loaded.
 */
export const useResolve = (): ((ref?: color.Ref) => xcolor.Color | undefined) => {
  const t = Theming.use();
  const named = new Map(useAll().map((c) => [c.key, c]));
  return (ref) => (ref == null ? undefined : aetherColor.resolve(ref, named, t));
};

/**
 * Returns the value of each color reference for the theme, in order: undefined for an
 * absent reference or a named color that is not loaded. The caller re-renders only when
 * one of the named colors among the references changes.
 */
export const useValues = (
  refs: (color.Ref | undefined)[],
): (xcolor.Color | undefined)[] => {
  const t = Theming.use();
  const keys = unique
    .unique(refs.flatMap((ref) => (ref?.type === "named" ? [ref.key] : [])))
    .sort();
  // With no named color, a query would render the caller again when the list loads.
  const { data } = useResultAmong(keys.length === 0 ? null : { keys });
  const named = new Map((data ?? []).map((c) => [c.key, c]));
  return refs.map((ref) =>
    ref == null ? undefined : aetherColor.resolve(ref, named, t),
  );
};
