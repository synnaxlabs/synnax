// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Schematic } from "@synnaxlabs/pluto";
import { deep, id } from "@synnaxlabs/x";

import { isKind, parseDrawing } from "@/feature/schematic/symbol/spec/shapes";

type Spec = schematic.symbol.Spec;
type Look = schematic.symbol.Look;

/** STATE is the key of the state of a new symbol. */
export const STATE = "active";

/** At is one value of one state. */
export interface At {
  state: string;
  value: number;
}

/**
 * @returns the readings of the states at `at`. Every other state reads its default with
 * no source. With no `at`, no state has a source, as on a node with none.
 */
export const readingsAt = (at?: At): Schematic.Node.Custom.Readings =>
  at == null
    ? Schematic.Node.Custom.NO_READINGS
    : new Map([[at.state, { value: at.value }]]);

/**
 * @returns state when it is the key of an enumeration state of states, else the key of
 * the first enumeration state, else STATE.
 */
export const resolveState = (states: Spec["states"], state: string): string => {
  const enumerations = states.filter((s) => s.type === "enumeration");
  if (enumerations.some((s) => s.key === state)) return state;
  return enumerations.at(0)?.key ?? STATE;
};

/** Field is a field of a look that the editor sets. */
export type Field = "fill" | "stroke" | "hidden" | "blink" | "motion";

const FIELDS: Field[] = ["fill", "stroke", "hidden", "blink", "motion"];

/** Target is the key of a part, or undefined for the whole drawing. */
export type Target = string | undefined;

/**
 * edited returns whether spec differs from base. The preview viewport is where the
 * editor last looked, so a zoom or a pan is not an edit.
 */
export const edited = (base: Spec, spec: Spec): boolean =>
  !deep.equal(
    { ...base, previewViewport: undefined },
    { ...spec, previewViewport: undefined },
  );

/** createState returns the state of a new symbol. */
export const createState = (): schematic.symbol.State => ({
  type: "enumeration",
  key: STATE,
  name: "State",
  match: { type: "exact" },
  default: 0,
});

const only = (look: Look, target: Target, at: At): boolean =>
  look.part === target &&
  look.when?.state === at.state &&
  look.when.values.length === 1 &&
  look.when.values[0] === at.value;

// owns is true for a look of target at `at` alone, or at every value when `at` is
// undefined.
const owns = (look: Look, target: Target, at?: At): boolean =>
  at == null ? look.part === target && look.when == null : only(look, target, at);

type States = ReadonlyMap<string, schematic.symbol.State>;

const byKey = (states: Spec["states"]): States =>
  new Map(states.map((s) => [s.key, s]));

// reaches is true for a look that target shows at `at`, as the preview draws it, or at
// every value when `at` is undefined. A look of the whole drawing reaches every part.
const reaches = (look: Look, target: Target, states: States, at?: At): boolean =>
  (look.part == null || look.part === target) &&
  (at == null
    ? look.when == null
    : Schematic.Node.Custom.applies(look, states, readingsAt(at)));

const setsNothing = (look: Look): boolean => FIELDS.every((f) => look[f] == null);

// split copies onto `at` alone each look of target that sets field on `at` and other
// values of its state. An edit at `at` then leaves the other values as they are.
const split = (looks: Look[], target: Target, field: Field, at: At): Look[] =>
  looks.flatMap((l): Look[] => {
    if (l.part !== target || l[field] == null || l.when == null) return [l];
    const { values } = l.when;
    if (l.when.state !== at.state || values.length < 2 || !values.includes(at.value))
      return [l];
    return [
      { ...l, when: { ...l.when, values: values.filter((v) => v !== at.value) } },
      { ...l, key: `look-${id.create()}`, when: { ...l.when, values: [at.value] } },
    ];
  });

// rank orders the looks that the editor adds: a look on a part wins over a look on the
// whole drawing, and a look on one value wins over a look on every value.
const rank = (look: Look): number =>
  (look.part == null ? 0 : 2) + (look.when == null ? 0 : 1);

const slot = (looks: Look[], look: Look): number => {
  const i = looks.findIndex((l) => rank(l) > rank(look));
  return i < 0 ? looks.length : i;
};

const withActive = (states: Spec["states"]): Spec["states"] =>
  states.some((s) => s.key === STATE) ? states : [...states, createState()];

/**
 * @returns the look that gives target its field at `at` after the looks apply in order,
 * or at every value when `at` is undefined. A look on another state counts at the
 * default of that state, and looks of the whole drawing count for a part. A part moves
 * and blinks apart from the drawing, so its own motion or blink wins.
 */
export const source = (
  spec: Pick<Spec, "looks" | "states">,
  target: Target,
  field: Field,
  at?: At,
): Look | undefined => {
  const states = byKey(spec.states);
  const sets = (l: Look): boolean => reaches(l, target, states, at) && l[field] != null;
  const own =
    target != null && (field === "motion" || field === "blink")
      ? spec.looks.findLast((l) => l.part === target && sets(l))
      : undefined;
  return own ?? spec.looks.findLast(sets);
};

/** @returns the field that the look from `source` gives target. */
export const effective = <F extends Field>(
  spec: Pick<Spec, "looks" | "states">,
  target: Target,
  field: F,
  at?: At,
): Look[F] | undefined => source(spec, target, field, at)?.[field];

/**
 * @returns spec in which target owns v for field at `at` alone, or at every value when
 * `at` is undefined. A new look on a value of STATE adds the state when spec lacks it.
 * With no v, it takes field off the looks that target owns there, and a look on more
 * values keeps field on the others.
 */
export const setOwn = <F extends Field>(
  spec: Spec,
  target: Target,
  field: F,
  v: Look[F] | undefined,
  at?: At,
): Spec => {
  const looks = at == null ? spec.looks : split(spec.looks, target, field, at);
  // Only the look at keep sets field, so no old motion of another kind keeps running.
  const clear = (ls: Look[], keep = -1): Look[] =>
    ls.flatMap((l, k): Look[] => {
      if (k === keep || l[field] == null || !owns(l, target, at)) return [l];
      const cleared = { ...l, [field]: undefined };
      return setsNothing(cleared) ? [] : [cleared];
    });
  if (v == null) {
    if (!looks.some((l) => owns(l, target, at) && l[field] != null)) return spec;
    return { ...spec, looks: clear(looks) };
  }
  // Pluto gives each part its own motion and blink, and one motion of each kind, so
  // only those looks hide v.
  const kind = field === "motion" ? (v as schematic.symbol.Motion).type : undefined;
  const states = byKey(spec.states);
  const hides = (l: Look): boolean =>
    reaches(l, target, states, at) &&
    l[field] != null &&
    ((field !== "motion" && field !== "blink") || l.part === target) &&
    (kind == null || l.motion?.type === kind);
  const last = looks.findLastIndex(hides);
  const i = looks.findLastIndex((l) => owns(l, target, at));
  if (i >= 0 && last <= i)
    return { ...spec, looks: clear(looks.with(i, { ...looks[i], [field]: v }), i) };
  const look: Look = { key: `look-${id.create()}`, part: target, [field]: v };
  if (at != null) look.when = { type: "equals", state: at.state, values: [at.value] };
  const rest = clear(looks);
  const index = Math.max(slot(rest, look), rest.findLastIndex(hides) + 1);
  return {
    ...spec,
    states: at?.state === STATE ? withActive(spec.states) : spec.states,
    looks: rest.toSpliced(index, 0, look),
  };
};

const CLIP_STYLE = /(^|;)\s*clip-path\s*:\s*(?!none\s*(;|$))[^;\s]/;

const clipped = (el: Element): boolean => {
  const clip = el.getAttribute("clip-path")?.trim() ?? "none";
  return (
    !["", "none"].includes(clip) || CLIP_STYLE.test(el.getAttribute("style") ?? "")
  );
};

/**
 * LevelIssue is why a level motion cannot draw a part. Level clips each outermost shape
 * or group of the part by its own box, so "shapes" is a part of more than one. It also
 * replaces the clip-path of the shape, so "clip" is a shape that has its own.
 */
export type LevelIssue = "shapes" | "clip";

/** @returns each part whose level motion cannot draw, mapped to the reason. */
export const levelIssues = (
  spec: Pick<Spec, "drawing" | "parts" | "looks">,
): Map<string, LevelIssue> => {
  const issues = new Map<string, LevelIssue>();
  const levels = new Set(
    spec.looks.flatMap((l) =>
      // A look on no value never applies, and the editor cannot reach it.
      l.motion?.type === "level" && l.part != null && l.when?.values.length !== 0
        ? [l.part]
        : [],
    ),
  );
  if (levels.size === 0) return issues;
  const root = parseDrawing(spec.drawing.markup);
  for (const p of spec.parts) {
    if (!levels.has(p.key)) continue;
    const matched = [
      ...new Set(p.selectors.flatMap((s) => [...root.querySelectorAll(s)])),
    ];
    // The renderer moves only the outermost elements of a part.
    const shapes = matched.filter(
      (el) => !matched.some((o) => o !== el && o.contains(el)),
    );
    if (shapes.length > 1) issues.set(p.key, "shapes");
    else if (shapes.some(clipped)) issues.set(p.key, "clip");
  }
  return issues;
};

// freeName returns prefix N with the lowest N from first that taken lacks.
const freeName = (prefix: string, taken: string[], first = 1): string => {
  let n = first;
  while (taken.includes(`${prefix} ${n}`)) n++;
  return `${prefix} ${n}`;
};

/** @returns the name "Part N" with the lowest N that no part in parts has. */
export const nextPartName = (parts: schematic.symbol.Part[]): string =>
  freeName(
    "Part",
    parts.map((p) => p.name),
  );

/** @returns spec without part and the looks and clicks on it. */
export const removePart = (spec: Spec, part: string): Spec => ({
  ...spec,
  parts: spec.parts.filter((p) => p.key !== part),
  looks: spec.looks.filter((l) => l.part !== part),
  interactions: spec.interactions.filter((i) => i.part !== part),
});

/** Removed holds the keys of what an edit takes with the item, for its confirm. */
export interface Removed {
  /** looks go, or lose a fill, stroke, or motion. */
  looks: string[];
  commands: string[];
  interactions: string[];
}

/**
 * @returns spec with a new enumeration state, State N with the lowest free N from 2,
 * and the key of the state. No state removed earlier had the key, so no node binding
 * carries over to it.
 */
export const addState = (spec: Spec): [Spec, string] => {
  const name = freeName(
    "State",
    spec.states.map((s) => s.name),
    2,
  );
  const key = `state-${id.create()}`;
  return [{ ...spec, states: [...spec.states, { ...createState(), key, name }] }, key];
};

/**
 * @returns spec with a new command, Command N with the lowest free N, that sends 0, and
 * the key of the command. No command removed earlier had the key, so no node binding
 * carries over to it.
 */
export const addCommand = (spec: Spec): [Spec, string] => {
  const name = freeName(
    "Command",
    spec.commands.map((c) => c.name),
  );
  const key = `command-${id.create()}`;
  const command: schematic.symbol.Command = {
    key,
    name,
    value: { type: "fixed", value: 0 },
  };
  return [{ ...spec, commands: [...spec.commands, command] }, key];
};

// withoutCommands returns spec without commands and the clicks that send them, and the
// keys of those clicks.
const withoutCommands = (spec: Spec, commands: string[]): [Spec, string[]] => {
  const gone = spec.interactions
    .filter((i) =>
      (i.type === "fire" ? [i.command] : i.commands).some((c) => commands.includes(c)),
    )
    .map((i) => i.key);
  return [
    {
      ...spec,
      commands: spec.commands.filter((c) => !commands.includes(c.key)),
      interactions: spec.interactions.filter((i) => !gone.includes(i.key)),
    },
    gone,
  ];
};

/** @returns spec without command and the clicks that send it, and what goes with it. */
export const removeCommand = (spec: Spec, command: string): [Spec, Removed] => {
  const [next, interactions] = withoutCommands(spec, [command]);
  return [next, { looks: [], commands: [], interactions }];
};

const readOf = (v: Look["fill"] | Look["motion"]): string | undefined =>
  v != null && "state" in v ? v.state : undefined;

const READERS = ["fill", "stroke", "motion"] as const;

// withoutStates returns looks without the uses of each state that gone picks, and the
// keys of the looks that change. A look on such a state goes. A fill, stroke, or motion
// that reads one goes from its look, and the look goes when it then sets nothing.
const withoutStates = (
  looks: Look[],
  gone: (state: string) => boolean,
): [Look[], string[]] => {
  const changed: string[] = [];
  const kept = looks.flatMap((l): Look[] => {
    const on = l.when != null && gone(l.when.state);
    const read = READERS.filter((f) => {
      const state = readOf(l[f]);
      return state != null && gone(state);
    });
    if (!on && read.length === 0) return [l];
    changed.push(l.key);
    if (on) return [];
    const next = { ...l };
    for (const f of read) next[f] = undefined;
    return setsNothing(next) ? [] : [next];
  });
  return [kept, changed];
};

/**
 * @returns spec without state and its uses, and what goes with it. A look on the state
 * goes. A fill, stroke, or motion that reads it goes from its look, and the look goes
 * when it then sets nothing. The commands on the state go, with their clicks.
 */
export const removeState = (spec: Spec, state: string): [Spec, Removed] => {
  const [looks, changed] = withoutStates(spec.looks, (s) => s === state);
  const commands = spec.commands.filter((c) => c.state === state).map((c) => c.key);
  const [next, interactions] = withoutCommands(
    { ...spec, states: spec.states.filter((s) => s.key !== state), looks },
    commands,
  );
  return [next, { looks: changed, commands, interactions }];
};

// matched returns value after the match of state, as the Core compares toggle values.
const matched = (state: schematic.symbol.State | undefined, value: number): number =>
  state == null ? value : Schematic.Node.Custom.matched(state, value);

/**
 * @returns the commands that a toggle can pick between with command: fixed commands on
 * its state with another value after the state's match.
 */
export const nextPartners = (
  spec: Pick<Spec, "states" | "commands">,
  command: string,
): schematic.symbol.Command[] => {
  const c = spec.commands.find((o) => o.key === command);
  if (c?.state == null || c.value.type !== "fixed") return [];
  const state = spec.states.find((s) => s.key === c.state);
  const value = matched(state, c.value.value);
  return spec.commands.filter(
    (o) =>
      o.state === c.state &&
      o.value.type === "fixed" &&
      matched(state, o.value.value) !== value,
  );
};

/** Holding is a part that holds a shape, and the selector of the part that matches. */
export interface Holding {
  part: schematic.symbol.Part;
  selector: string;
}

/**
 * @returns the part that holds shape: through the shape itself, a span of the text, or
 * the nearest group around it. Shape can sit in the drawing that the editor renders.
 */
export const holding = (
  parts: schematic.symbol.Part[],
  shape: Element,
): Holding | undefined => {
  const around: Element[] = [];
  for (let el = shape.parentElement; el != null; el = el.parentElement) around.push(el);
  // The spans of a text are part of its shape, but the shapes of a group are not.
  const spans = shape.tagName === "text" ? [...shape.querySelectorAll("*")] : [];
  for (const el of [shape, ...spans, ...around])
    for (const part of parts) {
      const selector = part.selectors.find((s) => el.matches(s));
      if (selector != null) return { part, selector };
    }
  return undefined;
};

const holdingOf = (
  root: Element,
  parts: schematic.symbol.Part[],
  selector: string,
): Holding | undefined => {
  const shape = root.querySelector(selector);
  return shape == null ? undefined : holding(parts, shape);
};

/**
 * @returns how a part holds the shape of each selector, as {@link holding} finds it, or
 * undefined for a shape that no part holds. It reads the drawing once.
 */
export const holdings = (
  spec: Pick<Spec, "drawing" | "parts">,
  selectors: string[],
): (Holding | undefined)[] => {
  const root = parseDrawing(spec.drawing.markup);
  return selectors.map((s) => holdingOf(root, spec.parts, s));
};

/** @returns the part that holds the shape of selector, as {@link holding} finds it. */
export const owner = (
  spec: Pick<Spec, "drawing" | "parts">,
  selector: string,
): schematic.symbol.Part | undefined => holdings(spec, [selector])[0]?.part;

/** Members are parts and shapes that an edit takes as one. */
export interface Members {
  /** parts are the keys of whole parts. */
  parts: string[];
  /** shapes are the selectors of shapes, each as its part holds it. */
  shapes: string[];
}

/**
 * @returns spec in which part takes the shapes of members. Each other part of members
 * gives part all its shapes, then goes with its looks and clicks. A shape in a group of
 * another part leaves the other shapes of the group in that part.
 */
export const moveInto = (
  spec: Spec,
  part: string,
  { parts, shapes }: Members,
): Spec => {
  const from = spec.parts.filter((p) => p.key !== part && parts.includes(p.key));
  // A part never holds a shape inside another part's shape, so selectors join as is.
  const joined = from.flatMap((p) => p.selectors);
  const merged = spec.parts.map((p) =>
    p.key === part
      ? { ...p, selectors: [...p.selectors, ...joined] }
      : from.includes(p)
        ? { ...p, selectors: [] }
        : p,
  );
  const root = parseDrawing(spec.drawing.markup);
  const moved = shapes.reduce(
    (next, s) =>
      holdingOf(root, next, s)?.part.key === part
        ? next
        : toggleSelector(root, next, part, s),
    merged,
  );
  return from.reduce((next, p) => removePart(next, p.key), { ...spec, parts: moved });
};

/**
 * @returns spec in which no part holds the shapes of selectors. A shape in a group of a
 * part leaves the other shapes of the group in the part.
 */
export const release = (spec: Spec, selectors: string[]): Spec => {
  const root = parseDrawing(spec.drawing.markup);
  const parts = selectors.reduce((next, s) => {
    const held = holdingOf(root, next, s);
    return held == null ? next : toggleSelector(root, next, held.part.key, s);
  }, spec.parts);
  return { ...spec, parts };
};

/**
 * @returns spec in which each of parts has copies of looks, and none of its own. The
 * copies drop the uses of each state that spec lacks, as {@link removeState} does.
 */
export const pasteLooks = (spec: Spec, looks: Look[], parts: string[]): Spec => {
  const states = new Set(spec.states.map((s) => s.key));
  const [valid] = withoutStates(looks, (s) => !states.has(s));
  return {
    ...spec,
    looks: [
      ...spec.looks.filter((l) => l.part == null || !parts.includes(l.part)),
      ...parts.flatMap((part) =>
        valid.map((l) => ({ ...l, key: `look-${id.create()}`, part })),
      ),
    ],
  };
};

// holds returns whether every shape of inner sits inside a shape of outer.
const holds = (root: Element, outer: string, inner: string): boolean => {
  const groups = [...root.querySelectorAll(outer)];
  const shapes = [...root.querySelectorAll(inner)];
  return (
    shapes.length > 0 &&
    shapes.every((s) => groups.some((g) => g !== s && g.contains(s)))
  );
};

/**
 * @returns the nearest group around every shape of selectors, in a copy of the drawing
 * that never mounts. Null when no group holds them all.
 */
export const parentGroup = (
  spec: Pick<Spec, "drawing">,
  selectors: string[],
): Element | null => {
  const root = parseDrawing(spec.drawing.markup);
  const shapes = [...new Set(selectors.flatMap((s) => [...root.querySelectorAll(s)]))];
  for (
    let el: Element | null | undefined = shapes[0]?.parentElement;
    el != null && el !== root;
    el = el.parentElement
  ) {
    const group = el;
    if (
      group.localName === "g" &&
      shapes.every((s) => s !== group && group.contains(s))
    )
      return group;
  }
  return null;
};

// expose returns parts in which the part that holds the shape of selector through a
// group around it holds the shape itself. Each group from the one that the part holds
// down to the parent of the shape gives way to its children, so the other shapes stay
// in the part. A group paints each shape inside it, so a child that is no shape or
// group gives way to the shapes inside it.
const expose = (
  root: Element,
  parts: schematic.symbol.Part[],
  selector: string,
): schematic.symbol.Part[] => {
  const shape = root.querySelector(selector);
  const held = shape == null ? undefined : holding(parts, shape);
  const group = held == null ? null : shape?.parentElement?.closest(held.selector);
  if (shape == null || held == null || group == null) return parts;
  const children = (el: Element): string[] =>
    [...el.children].flatMap((c) => {
      if (c === shape) return [selector];
      if (c.contains(shape)) return children(c);
      const shapes = isKind(c.localName) ? [c] : Schematic.Node.Region.allGraphics(c);
      return shapes.map((s) => Schematic.Node.Region.nameOf(s));
    });
  const exposed = children(group);
  return parts.map((p) =>
    p.key === held.part.key
      ? {
          ...p,
          selectors: p.selectors.flatMap((s) => (s === held.selector ? exposed : [s])),
        }
      : p,
  );
};

// toggleSelector returns parts in which part selects selector, or drops it when it
// already did. Every part drops the shapes inside it, and the other parts drop it. A
// shape in a group of a part first comes out of the group, as expose takes it.
const toggleSelector = (
  root: Element,
  current: schematic.symbol.Part[],
  part: string,
  selector: string,
): schematic.symbol.Part[] => {
  const parts = expose(root, current, selector);
  const target = parts.find((p) => p.key === part);
  if (target == null) return current;
  const covered = (s: string): boolean => s === selector || holds(root, selector, s);
  const rest = parts.map((p) => ({
    ...p,
    selectors: p.selectors.filter((s) => !covered(s)),
  }));
  // The spans of a text are part of its shape, so a part that holds one holds the text.
  const text = root.querySelector(selector)?.tagName === "text";
  if (text ? target.selectors.some(covered) : target.selectors.includes(selector))
    return rest;
  return rest.map((p) =>
    p.key === part ? { ...p, selectors: [...p.selectors, selector] } : p,
  );
};
