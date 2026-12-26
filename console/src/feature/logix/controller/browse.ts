// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { logix, type Synnax, TimeSpan } from "@synnaxlabs/client";
import { strings } from "@synnaxlabs/x";
import * as z from "zod";

import { executeScanCommand, type ScanTarget } from "@/feature/logix/controller/scan";
import type { Device } from "@/platform/device";

// The Driver of a rack handles one command at a time, and a browse can take 9 seconds.
// This leaves room for another browse ahead of this one.
const BROWSE_COMMAND = { type: "browse", timeout: TimeSpan.seconds(20) };

const itemZ = z.object({
  name: z.string(),
  type: z.string(),
  dataType: logix.readChannelZ.shape.dataType.or(z.literal("")),
  dims: z.number().array(),
  structure: z.number().optional(),
});

interface Item extends z.infer<typeof itemZ> {}

const listingZ = z.object({ items: itemZ.array(), truncated: z.boolean() });

interface Listing extends z.infer<typeof listingZ> {}

/** A tag, an element of an array, a member of a structure, or a program. */
export interface TagNode extends Device.BrowserNode, Omit<Item, "name"> {
  /** What a task channel reads or writes, such as "Program:Main.Tank.Level". */
  key: string;
  /** The key without its program. */
  name: string;
}

const PROGRAM_PREFIX = "Program:";

const PROGRAM_TYPE = "Program";

const STRUCTURE_TYPE = "Structure";

const STRING_TYPE = "STRING";

const createProgram = (key: string): TagNode => ({
  key,
  name: key.slice(PROGRAM_PREFIX.length),
  type: PROGRAM_TYPE,
  dataType: "",
  dims: [],
});

const createTag = (key: string, name: string, item: Omit<Item, "name">): TagNode => ({
  key,
  name,
  type: item.type,
  dataType: item.dataType,
  dims: item.dims,
  structure: item.structure,
  leaf: item.dims.length === 0 && item.structure == null,
});

export const isProgram = ({ type }: TagNode): boolean => type === PROGRAM_TYPE;

/** @returns whether a task channel can hold the node as it is. */
export const isReadable = ({ leaf = false, dataType }: TagNode): boolean =>
  leaf && dataType !== "";

/** @returns whether tags that a task channel can hold are under the node. */
export const isContainer = (node: TagNode): boolean =>
  isProgram(node) ||
  (node.structure != null && node.type !== STRING_TYPE) ||
  (node.dims.length > 0 && node.dataType !== "");

/** @returns the type of the node as Rockwell's tools write it, such as "DINT[10]". */
export const formatType = ({ type, dims }: TagNode): string =>
  `${type === "" ? STRUCTURE_TYPE : type}${dims.length === 0 ? "" : `[${dims.join(",")}]`}`;

const MAX_ELEMENTS = 10_000;

/** @returns the first elements of an array, with the last index as the fastest. */
const listElements = (array: TagNode): Device.BrowseResult<TagNode> => {
  const count = array.dims.reduce((product, size) => product * size, 1);
  const nodes = Array.from({ length: Math.min(count, MAX_ELEMENTS) }, (_, position) => {
    let rest = position;
    const index = array.dims.toReversed().map((size) => {
      const i = rest % size;
      rest = Math.floor(rest / size);
      return i;
    });
    const suffix = `[${index.toReversed().join(",")}]`;
    return createTag(array.key + suffix, array.name + suffix, { ...array, dims: [] });
  });
  return { nodes, truncatedAt: count > nodes.length ? nodes.length : undefined };
};

/** Lists what is in a structure, or all tags without one. */
type List = (structure?: number) => Promise<Listing>;

const createList =
  (client: Synnax, target: ScanTarget): List =>
  async (structure) =>
    listingZ.parse(
      await executeScanCommand(client, target, {
        ...BROWSE_COMMAND,
        args: structure == null ? {} : { structure },
      }),
    );

const listTags = async (list: List): Promise<Device.BrowseResult<TagNode>> => {
  const { items, truncated } = await list();
  const tags: TagNode[] = [];
  const programs = new Map<string, TagNode[]>();
  items.forEach((item) => {
    if (!item.name.startsWith(PROGRAM_PREFIX)) {
      tags.push(createTag(item.name, item.name, item));
      return;
    }
    const dot = item.name.indexOf(".");
    const program = item.name.slice(0, dot);
    const tag = createTag(item.name, item.name.slice(dot + 1), item);
    const held = programs.get(program);
    if (held == null) programs.set(program, [tag]);
    else held.push(tag);
  });
  return {
    nodes: [...tags, ...Array.from(programs.keys(), createProgram)],
    children: programs,
    truncatedAt: truncated ? items.length : undefined,
  };
};

const listChildren = async (
  list: List,
  node: TagNode,
): Promise<Device.BrowseResult<TagNode>> => {
  if (isProgram(node)) {
    const { children, truncatedAt } = await listTags(list);
    return { nodes: children?.get(node.key) ?? [], truncatedAt };
  }
  if (node.dims.length > 0) return listElements(node);
  const { items, truncated } = await list(node.structure);
  return {
    nodes: items.map((item) =>
      createTag(`${node.key}.${item.name}`, `${node.name}.${item.name}`, item),
    ),
    truncatedAt: truncated ? items.length : undefined,
  };
};

/** @returns what is under the node, or the tags and programs without one. */
export const browse = async (
  client: Synnax,
  target: ScanTarget,
  node?: TagNode,
): Promise<Device.BrowseResult<TagNode>> => {
  const list = createList(client, target);
  return node == null ? await listTags(list) : await listChildren(list, node);
};

const MAX_FOUND = 1000;

const LIMIT_NOTE = `The search stops at ${MAX_FOUND.toLocaleString()} tags. Drag smaller parts to add the rest.`;

const CUT_NOTE =
  "A list stopped at a limit, so some tags can be missing. To use a missing tag, add a channel and type the tag.";

/** @returns the tags under the nodes that a task channel can hold. */
export const findTags = async (
  client: Synnax,
  target: ScanTarget,
  nodes: TagNode[],
): Promise<Device.SearchResult<TagNode>> => {
  const list = createList(client, target);
  // Each element of an array of structures has the same members.
  const listings = new Map<number | undefined, Promise<Listing>>();
  const listOnce: List = (structure) => {
    const held = listings.get(structure);
    if (held != null) return held;
    const listing = list(structure);
    listings.set(structure, listing);
    return listing;
  };
  const found: TagNode[] = [];
  const unread: TagNode[] = [];
  let full = false;
  let cut = false;
  const visit = async (node: TagNode): Promise<void> => {
    if (isReadable(node)) {
      if (found.length === MAX_FOUND) full = true;
      else found.push(node);
      return;
    }
    if (!isContainer(node)) {
      unread.push(node);
      return;
    }
    const children = await listChildren(listOnce, node);
    if (children.truncatedAt != null) cut = true;
    for (const child of children.nodes) {
      await visit(child);
      if (full) return;
    }
  };
  for (const node of nodes) {
    await visit(node);
    if (full) break;
  }
  const notes: string[] = [];
  if (full) notes.push(LIMIT_NOTE);
  else if (cut) notes.push(CUT_NOTE);
  if (unread.length > 0)
    notes.push(
      `Synnax does not read ${strings.count(unread.length, "tag")} of other types, such as ${unread[0].name} (${formatType(unread[0])}).`,
    );
  return { found, missing: notes.length === 0 ? undefined : notes.join(" ") };
};
