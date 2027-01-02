// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { theme } from "@synnaxlabs/lyra/theme";
import type { color, xy } from "@synnaxlabs/x";
import type { FC, ReactElement } from "react";

import type { Places } from "@/schematic/node/common/places";
import type { Properties } from "@/vis/properties";

export interface FormProps extends Properties.SelectionProps {
  schematicKey?: string;
  nodeKey?: string;
  accessories?: ReactElement;
  /** places is the section that places the items around the symbol. */
  places?: ReactElement;
  /** arrange is the section that turns the parts of a group. */
  arrange?: ReactElement;
  /** pinned is whether a lock holds the element in place. */
  pinned?: boolean;
  /** partCount is how many parts of a group a layout places. */
  partCount?: number;
  /** Changes a symbol node to the built-in symbol with the name. */
  onBuiltinChange?: (name: string) => void;
}

export type NodeProps<Config extends object = object> = {
  nodeKey: string;
  selected: boolean;
  /** name is the name of the node, which its label draws unless it has its own text. */
  name: string;
  onNameChange: (name: string) => void;
  onConfigChange: (data: Partial<Config>) => void;
  config: Config;
  position?: xy.XY;
  draggable?: boolean;
};

export type PreviewProps<P extends object = object> = P & {
  scale?: number;
};

export type Node<Config extends object = object> = FC<NodeProps<Config>>;

/**
 * Resolves the color a symbol paints while one of its colors is absent, from the theme
 * and the series colors in palette order.
 */
export type ColorFallback = (theme: theme.Theme, series: color.Color[]) => color.Color;

/** A color field that element forms edit with a per-variant fallback. */
export type ColorKey = "barColor" | "fillColor" | "strokeColor" | "textColor";

/** Maps a color field to the color the element paints while the field is absent. */
export type ColorFallbacks = Partial<Record<ColorKey, ColorFallback>>;

/**
 * Spec describes how to render and edit one node variant. The default parameters give
 * the erased view that holds a spec of any variant.
 */
export interface Spec<
  Variant extends string = schematic.NodeConfigType,
  Config extends object = schematic.NodeConfig,
> {
  key: Variant;
  name: string;
  /** Other words that a search finds the symbol by, such as the names it had before. */
  searchTerms?: string;
  /** The name that a new node takes. Defaults to name. Empty for a part that draws no
   * label, which its own text or its kind tells better. */
  defaultName?: string;
  /** The text written into the symbol's value field on creation, if it has one. */
  value?: string;
  Form: FC<FormProps>;
  Node: Node<Config>;
  Preview: FC<PreviewProps<Config>>;
  zIndex: number;
  needsPosition?: boolean;
  /** Overrides the default fallback of each color field it lists. */
  colorFallbacks?: ColorFallbacks;
  /** routing is how lines treat the symbol. Defaults to "around". */
  routing?: Routing;
  /** inside lists the items that the node can hold inside its drawing, as a box holds
   * its label. Defaults to none. */
  inside?: Places.Inside;
}

/**
 * Routing is how lines treat a symbol. Lines route "around" its body and meet it at
 * their handles, meet at its "center" from any side like a junction, or pass
 * "through" it like a group frame. A line part routes as "around", and its lines run on
 * "under" it from each handle to its center.
 */
export type Routing = "around" | "center" | "through" | "under";
