// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { deep, type patch, zod } from "@synnaxlabs/x";
import type { Draft } from "immer";
import * as z from "zod";

import { actions } from "@/actions";
import type { channel } from "@/channel";
import { group } from "@/group";
import {
  type Action,
  addChannel,
  addRange,
  createReduceAll,
  type HandlerResult,
  type Handlers,
  removeChannel,
  removeRange,
  removeRule,
  setAxisBounds,
  setAxisLabel,
  setAxisLabelColor,
  setAxisLabelDirection,
  setAxisLabelStyle,
  setAxisTickSpacing,
  setAxisUnits,
  setChannels,
  setLegendHidden,
  setLegendPosition,
  setLine,
  setLineAggregation,
  setLineColor,
  setLineDetail,
  setLineLabel,
  setLineStrokeWidth,
  setRangeColor,
  setRangeT0,
  setRule,
  setRuleAxis,
  setRuleColor,
  setRuleLabel,
  setRuleLineDash,
  setRuleLineWidth,
  setRulePosition,
  setRuleUnits,
  setTitleColor,
  setTitleStyle,
  setTitleVisible,
  setXChannel,
} from "@/lineplot/actions.gen";
import { reconcileLines } from "@/lineplot/line";
import type { LinePlot, XAxisKind, YAxisKey } from "@/lineplot/types.gen";
import { project } from "@/project";
import type { ranger } from "@/ranger";

// The fields that path actions edit, as the Core's document holds them. The Core
// sends a cleared group or project as null.
const documentZ = z.object({
  name: z.string(),
  handle: z.string(),
  group: zod.nullToUndefined(group.keyZ),
  project: zod.nullToUndefined(project.keyZ),
});

const applyPath = (state: Draft<LinePlot>, action: patch.Action): HandlerResult =>
  actions.applyField(state, action, documentZ);

// Handlers report the narrowest resource each action touches as its target,
// type-prefixed to keep the key spaces (numeric channels, "y1" axes, uuid lines/rules,
// axis orders) from colliding within a plot's undo state. Plot-level config (title,
// legend) targets the plot key itself, and a path action targets its path. Everything
// else targets the specific channel/range/axis/line/rule/order so concurrent edits to
// distinct resources neither coalesce nor invalidate each other's undoables.

// orderTarget names the channel order of a y-axis. The undo of setChannels writes the
// whole list, so setChannels targets the order. An edit that adds or removes one
// channel only touches it, which keeps the undo of that edit per channel.
const orderTarget = (axis: YAxisKey): string => `order:${axis}`;

// AnyRef is a range reference or a draft of one.
type AnyRef = ranger.Ref | Draft<ranger.Ref>;

// plainRef returns a snapshot of a drafted reference. Immer does not draft the T0
// TimeStamp, but its types say it does, so the snapshot needs the cast.
const plainRef = (r: Draft<ranger.Ref>): ranger.Ref =>
  actions.snapshotDraft(r) as ranger.Ref;

// rangeTarget names a range reference in undo targets: a saved range by its key, and a
// window by its value, because windows carry no key.
const rangeTarget = (range: AnyRef): string =>
  range.variant === "key"
    ? `range:${range.key}`
    : `range:${JSON.stringify(range.window)}`;

// sameRange reports whether a and b refer to the same saved range or the same window,
// ignoring the T0 and color of each.
const sameRange = (a: AnyRef, b: AnyRef): boolean => {
  if (a.variant === "key") return b.variant === "key" && a.key === b.key;
  return b.variant === "window" && deep.equal(a.window, b.window);
};

/**
 * @returns whether a relative x axis draws the range: a saved range and a fixed window
 * have a zero, and a rolling window has none.
 */
export const hasZero = (ref: ranger.Ref | Draft<ranger.Ref>): boolean =>
  ref.variant === "key" || ref.window.variant === "static";

const ABSOLUTE_TIME: XAxisKind = { type: "time", mode: "absolute" };

const isRelative = (kind: XAxisKind): boolean =>
  kind.type === "time" && kind.mode === "relative";

// setX sets the x1 channel and kind and returns the inverse. A change of either returns
// the x1 bounds to auto: bounds for one channel or kind mean nothing for another. A time
// axis has no unit.
const setX = (
  state: Draft<LinePlot>,
  channel: channel.Key | undefined,
  kind: XAxisKind,
): Action[] => {
  const axis = state.axes.x1;
  const inverse: Action[] = [
    setXChannel({ channel: state.channels.x1, kind: actions.snapshotDraft(axis.kind) }),
  ];
  if (state.channels.x1 !== channel || !deep.equal(axis.kind, kind)) {
    inverse.push(
      setAxisBounds({
        key: "x1",
        bounds: actions.snapshotDraft(axis.bounds),
        manualBounds: actions.snapshotDraft(axis.manualBounds),
      }),
      setAxisUnits({ key: "x1", units: axis.units }),
    );
    delete axis.bounds;
    axis.manualBounds = { lower: false, upper: false };
    if (kind.type === "time") axis.units = "";
  }
  if (channel == null) delete state.channels.x1;
  else state.channels.x1 = channel;
  axis.kind = kind;
  return inverse;
};

// absoluteWithoutZero sets a relative x axis to absolute time when no range of the plot
// has a zero, as a relative axis would draw nothing.
const absoluteWithoutZero = (state: Draft<LinePlot>): HandlerResult => {
  if (state.ranges.some(hasZero) || !isRelative(state.axes.x1.kind))
    return actions.NO_OP_RESULT;
  return {
    inverse: setX(state, state.channels.x1, ABSOLUTE_TIME),
    targets: ["axis:x1"],
  };
};

// sameSettings reports whether a and b, which refer to the same range or window, have
// the same T0 and color.
const sameSettings = (a: ranger.Ref, b: ranger.Ref): boolean =>
  deep.equal(a.color, b.color) &&
  deep.equal(a.variant === "key" ? a.t0 : null, b.variant === "key" ? b.t0 : null);

// keepSettings returns next with the T0 and color of prev in each field next leaves
// unset. prev and next refer to the same range or window.
const keepSettings = (prev: ranger.Ref, next: ranger.Ref): ranger.Ref => {
  const kept = { ...next, color: next.color ?? prev.color };
  if (kept.variant === "key" && prev.variant === "key") kept.t0 ??= prev.t0;
  return kept;
};

const handlers: Handlers = {
  create: (state, payload) => {
    Object.assign(state, payload.linePlot);
    return { inverse: [], targets: [payload.linePlot.key] };
  },

  setTitleVisible: (state, payload) => {
    const oldVisible = state.title.visible;
    state.title.visible = payload.visible;
    return {
      inverse: [setTitleVisible({ visible: oldVisible })],
      targets: [state.key],
    };
  },

  setTitleStyle: (state, payload) => {
    const oldStyle = actions.snapshotDraft(state.title.textStyle);
    state.title.textStyle = payload.textStyle;
    return {
      inverse: [setTitleStyle({ textStyle: oldStyle })],
      targets: [state.key],
    };
  },

  setTitleColor: (state, payload) => {
    const oldColor = actions.snapshotDraft(state.title.textColor);
    state.title.textColor = payload.textColor;
    return {
      inverse: [setTitleColor({ textColor: oldColor })],
      targets: [state.key],
    };
  },

  setLegendHidden: (state, payload) => {
    const oldHidden = state.legend.hidden;
    state.legend.hidden = payload.hidden;
    return {
      inverse: [setLegendHidden({ hidden: oldHidden })],
      targets: [state.key],
    };
  },

  setLegendPosition: (state, payload) => {
    const oldPosition = actions.snapshotDraft(state.legend.position);
    state.legend.position = payload.position;
    return {
      inverse: [setLegendPosition({ position: oldPosition })],
      targets: [state.key],
    };
  },

  // addChannel appends the y-channel and reconciles the line set, which adds one
  // line for the channel, plotted against the x1 channel. removeChannel is its
  // inverse and removes that line.
  addChannel: (state, payload) => {
    const axis = payload.axisKey;
    const slice = state.channels[axis];
    if (slice.includes(payload.channel)) return actions.NO_OP_RESULT;
    slice.push(payload.channel);
    state.lines = reconcileLines(state.key, state.channels, state.lines).lines;
    return {
      inverse: [removeChannel({ axisKey: axis, channel: payload.channel })],
      targets: [`channel:${payload.channel}`],
      touches: [orderTarget(axis)],
    };
  },

  // removeChannel drops each copy of the y-channel and reconciles the line set; every
  // line it produced is dropped. Dropped lines are restored verbatim on undo so user
  // styling survives a remove/add cycle.
  removeChannel: (state, payload) => {
    const axis = payload.axisKey;
    const slice = state.channels[axis];
    if (!slice.includes(payload.channel)) return actions.NO_OP_RESULT;
    state.channels[axis] = slice.filter((c) => c !== payload.channel);
    const { lines, dropped } = reconcileLines(state.key, state.channels, state.lines);
    state.lines = lines;
    return {
      inverse: [
        addChannel({ axisKey: axis, channel: payload.channel }),
        ...dropped.map((l) => setLine({ line: actions.snapshotDraft(l) })),
      ],
      targets: [`channel:${payload.channel}`],
      touches: [orderTarget(axis)],
    };
  },

  // setChannels replaces a y-axis's whole channel set in one edit, reconciling the line
  // set once. It is the bulk form of addChannel/removeChannel for the multi-select
  // toolbar: channels new to the set add lines, channels dropped from it tear theirs
  // down. Dropped lines are restored verbatim on undo so styling survives. An edit
  // targets the channels that changed and the axis order, because its undo writes the
  // whole list.
  setChannels: (state, payload) => {
    const axis = payload.axisKey;
    const current = state.channels[axis];
    const nextSet = new Set(payload.channels);
    const currentSet = new Set(current);
    const removed = current.filter((channel) => !nextSet.has(channel));
    const added = payload.channels.filter((channel) => !currentSet.has(channel));
    const oldChannels = actions.snapshotDraft(current);
    if (deep.equal(oldChannels, payload.channels)) return actions.NO_OP_RESULT;
    // A new order or a dropped duplicate changes no membership, so the channels at
    // each position that differs and the order are the targets.
    const sameMembers = added.length === 0 && removed.length === 0;
    const changed = sameMembers
      ? Array.from(
          { length: Math.max(current.length, payload.channels.length) },
          (_, i) => [payload.channels[i], current[i]],
        )
          .filter(([a, b]) => a !== b)
          .flat()
          .filter((c): c is channel.Key => c != null)
      : [...removed, ...added];
    state.channels[axis] = [...payload.channels];
    const { lines, dropped } = reconcileLines(state.key, state.channels, state.lines);
    state.lines = lines;
    return {
      inverse: [
        setChannels({ axisKey: axis, channels: oldChannels }),
        ...dropped.map((l) => setLine({ line: actions.snapshotDraft(l) })),
      ],
      targets: [
        ...[...new Set(changed)].map((channel) => `channel:${channel}`),
        orderTarget(axis),
      ],
    };
  },

  // setXChannel sets the x1 channel and kind. Reconciliation rekeys every line. A
  // change of channel or kind returns the x1 bounds to auto. Undo restores the
  // previous channel, kind, bounds, and unit.
  setXChannel: (state, payload) => {
    if (
      state.channels.x1 === payload.channel &&
      deep.equal(state.axes.x1.kind, payload.kind)
    )
      return actions.NO_OP_RESULT;
    const inverse = setX(state, payload.channel, payload.kind);
    const { lines, dropped } = reconcileLines(state.key, state.channels, state.lines);
    state.lines = lines;
    return {
      inverse: [
        ...inverse,
        ...dropped.map((l) => setLine({ line: actions.snapshotDraft(l) })),
      ],
      targets: ["axis:x1"],
    };
  },

  // addRange appends the range reference. removeRange is its inverse. Lines style
  // channels, so they are unaffected.
  addRange: (state, payload) => {
    const { range } = payload;
    if (state.ranges.some((r) => sameRange(r, range))) return actions.NO_OP_RESULT;
    state.ranges.push(range);
    return { inverse: [removeRange({ range })], targets: [rangeTarget(range)] };
  },

  // removeRange drops the reference to the same range or window as the payload's.
  // addRange, with the removed T0 and color, is its inverse. Relative x axes return to
  // absolute time when no range left has a zero.
  removeRange: (state, payload) => {
    const idx = state.ranges.findIndex((r) => sameRange(r, payload.range));
    if (idx === -1) return actions.NO_OP_RESULT;
    const range = plainRef(state.ranges[idx]);
    state.ranges.splice(idx, 1);
    const absolute = absoluteWithoutZero(state);
    return {
      inverse: [addRange({ range }), ...absolute.inverse],
      targets: [rangeTarget(range), ...absolute.targets],
    };
  },

  // setRanges replaces the whole set of range references in one edit, such as when
  // the user edits a window. It drops each reference to a range or window that an
  // earlier one names. A reference to a range or window the plot already shows keeps
  // its T0 and color unless the new reference sets them. The inverse and the targets
  // cover only the references that changed, a new T0 or color included, so undo leaves
  // another user's later edits in place. Undo appends a restored reference at the end
  // of the set. Relative x axes return to absolute time when no range left has a zero.
  setRanges: (state, payload) => {
    const prev = state.ranges.map(plainRef);
    const next = payload.ranges
      .filter((n, i) => payload.ranges.findIndex((o) => sameRange(o, n)) === i)
      .map((n) => {
        const p = prev.find((r) => sameRange(r, n));
        return p == null ? n : keepSettings(p, n);
      });
    const kept = (r: ranger.Ref, refs: ranger.Ref[]): boolean =>
      refs.some((o) => sameRange(o, r) && sameSettings(o, r));
    const removed = prev.filter((p) => !kept(p, next));
    const added = next.filter((n) => !kept(n, prev));
    if (removed.length === 0 && added.length === 0) return actions.NO_OP_RESULT;
    state.ranges = next;
    const absolute = absoluteWithoutZero(state);
    // Undo removes the added references before it restores the removed ones. When no
    // reference left between the two has a zero, that sends each relative x axis to
    // absolute time, so undo then restores the axis.
    const x1 = state.axes.x1;
    const restore =
      prev.some((p) => hasZero(p) && !removed.includes(p)) || !isRelative(x1.kind)
        ? []
        : [
            setXChannel({
              channel: state.channels.x1,
              kind: actions.snapshotDraft(x1.kind),
            }),
            setAxisBounds({
              key: "x1",
              bounds: actions.snapshotDraft(x1.bounds),
              manualBounds: actions.snapshotDraft(x1.manualBounds),
            }),
          ];
    return {
      inverse: [
        ...added.map((range) => removeRange({ range })),
        ...removed.map((range) => addRange({ range })),
        ...absolute.inverse,
        ...restore,
      ],
      targets: [
        ...new Set([
          ...[...removed, ...added].map(rangeTarget),
          ...absolute.targets,
          ...(restore.length > 0 ? ["axis:x1"] : []),
        ]),
      ],
    };
  },

  setRangeT0: (state, payload) => {
    const ref = state.ranges.find(
      (r): r is Draft<ranger.KeyRef> => r.variant === "key" && r.key === payload.range,
    );
    if (ref == null) return actions.NO_OP_RESULT;
    const prev = plainRef(ref);
    if (prev.variant !== "key" || deep.equal(prev.t0, payload.t0))
      return actions.NO_OP_RESULT;
    ref.t0 = payload.t0;
    return {
      inverse: [setRangeT0({ range: payload.range, t0: prev.t0 })],
      targets: [rangeTarget(ref)],
    };
  },

  setRangeColor: (state, payload) => {
    const ref = state.ranges.find((r) => sameRange(r, payload.range));
    if (ref == null) return actions.NO_OP_RESULT;
    const prev = ref.color == null ? undefined : actions.snapshotDraft(ref.color);
    ref.color = payload.color;
    return {
      inverse:
        prev == null ? [] : [setRangeColor({ range: payload.range, color: prev })],
      targets: [rangeTarget(payload.range)],
    };
  },

  setAxisLabel: (state, payload) => {
    const axis = state.axes[payload.key];
    const inverse = [setAxisLabel({ key: payload.key, label: axis.label })];
    axis.label = payload.label;
    return { inverse, targets: [`axis:${payload.key}`] };
  },

  setAxisUnits: (state, payload) => {
    const axis = state.axes[payload.key];
    const inverse = [setAxisUnits({ key: payload.key, units: axis.units })];
    axis.units = payload.units;
    return { inverse, targets: [`axis:${payload.key}`] };
  },

  setAxisLabelDirection: (state, payload) => {
    const axis = state.axes[payload.key];
    const inverse = [
      setAxisLabelDirection({ key: payload.key, labelDirection: axis.labelDirection }),
    ];
    axis.labelDirection = payload.labelDirection;
    return { inverse, targets: [`axis:${payload.key}`] };
  },

  setAxisLabelStyle: (state, payload) => {
    const axis = state.axes[payload.key];
    const oldStyle = actions.snapshotDraft(axis.labelStyle);
    axis.labelStyle = payload.labelStyle;
    return {
      inverse: [setAxisLabelStyle({ key: payload.key, labelStyle: oldStyle })],
      targets: [`axis:${payload.key}`],
    };
  },

  setAxisLabelColor: (state, payload) => {
    const axis = state.axes[payload.key];
    const oldColor = actions.snapshotDraft(axis.labelColor);
    axis.labelColor = payload.labelColor;
    return {
      inverse: [setAxisLabelColor({ key: payload.key, labelColor: oldColor })],
      targets: [`axis:${payload.key}`],
    };
  },

  setAxisBounds: (state, payload) => {
    const axis = state.axes[payload.key];
    const inverse = [
      setAxisBounds({
        key: payload.key,
        bounds: actions.snapshotDraft(axis.bounds),
        manualBounds: actions.snapshotDraft(axis.manualBounds),
      }),
    ];
    axis.bounds = payload.bounds;
    axis.manualBounds = payload.manualBounds;
    return { inverse, targets: [`axis:${payload.key}`] };
  },

  setAxisTickSpacing: (state, payload) => {
    const axis = state.axes[payload.key];
    const inverse = [
      setAxisTickSpacing({ key: payload.key, tickSpacing: axis.tickSpacing }),
    ];
    axis.tickSpacing = payload.tickSpacing;
    return { inverse, targets: [`axis:${payload.key}`] };
  },

  setLineLabel: (state, payload) => {
    const line = state.lines.find((l) => l.key === payload.key);
    if (line == null) return actions.NO_OP_RESULT;
    const inverse = [setLineLabel({ key: payload.key, label: line.label })];
    line.label = payload.label;
    return { inverse, targets: [`line:${payload.key}`] };
  },

  setLineColor: (state, payload) => {
    const line = state.lines.find((l) => l.key === payload.key);
    if (line == null) return actions.NO_OP_RESULT;
    const inverse = [
      setLineColor({
        key: payload.key,
        color: line.color === undefined ? undefined : actions.snapshotDraft(line.color),
      }),
    ];
    line.color = payload.color;
    return { inverse, targets: [`line:${payload.key}`] };
  },

  setLineStrokeWidth: (state, payload) => {
    const line = state.lines.find((l) => l.key === payload.key);
    if (line == null) return actions.NO_OP_RESULT;
    const inverse = [
      setLineStrokeWidth({ key: payload.key, strokeWidth: line.strokeWidth }),
    ];
    line.strokeWidth = payload.strokeWidth;
    return { inverse, targets: [`line:${payload.key}`] };
  },

  setLineAggregation: (state, payload) => {
    const line = state.lines.find((l) => l.key === payload.key);
    if (line == null) return actions.NO_OP_RESULT;
    const inverse = [
      setLineAggregation({ key: payload.key, aggregation: line.aggregation }),
    ];
    line.aggregation = payload.aggregation;
    return { inverse, targets: [`line:${payload.key}`] };
  },

  setLineDetail: (state, payload) => {
    const line = state.lines.find((l) => l.key === payload.key);
    if (line == null) return actions.NO_OP_RESULT;
    const inverse = [setLineDetail({ key: payload.key, detail: line.detail })];
    line.detail = payload.detail;
    return { inverse, targets: [`line:${payload.key}`] };
  },

  // setLine replaces a line's full configuration in place, or inserts it when its
  // key is new. The fine-grained setLine* actions cover per-field toolbar edits;
  // this full-object form restores a line dropped by reconciliation, so a fresh
  // insert is not independently undoable (it only re-materializes a dropped line).
  setLine: (state, payload) => {
    const idx = state.lines.findIndex((l) => l.key === payload.line.key);
    if (idx === -1) {
      state.lines.push(payload.line);
      return { inverse: [], targets: [] };
    }
    const oldLine = actions.snapshotDraft(state.lines[idx]);
    state.lines[idx] = payload.line;
    return {
      inverse: [setLine({ line: oldLine })],
      targets: [`line:${payload.line.key}`],
    };
  },

  setRule: (state, payload) => {
    const idx = state.rules.findIndex((r) => r.key === payload.rule.key);
    if (idx === -1) {
      state.rules.push(payload.rule);
      return {
        inverse: [removeRule({ key: payload.rule.key })],
        targets: [`rule:${payload.rule.key}`],
      };
    }
    const oldRule = actions.snapshotDraft(state.rules[idx]);
    state.rules[idx] = payload.rule;
    return {
      inverse: [setRule({ rule: oldRule })],
      targets: [`rule:${payload.rule.key}`],
    };
  },

  removeRule: (state, payload) => {
    const idx = state.rules.findIndex((r) => r.key === payload.key);
    if (idx === -1) return actions.NO_OP_RESULT;
    const oldRule = actions.snapshotDraft(state.rules[idx]);
    state.rules.splice(idx, 1);
    return { inverse: [setRule({ rule: oldRule })], targets: [`rule:${payload.key}`] };
  },

  setRuleLabel: (state, payload) => {
    const rule = state.rules.find((r) => r.key === payload.key);
    if (rule == null) return actions.NO_OP_RESULT;
    const inverse = [setRuleLabel({ key: payload.key, label: rule.label })];
    rule.label = payload.label;
    return { inverse, targets: [`rule:${payload.key}`] };
  },

  setRuleColor: (state, payload) => {
    const rule = state.rules.find((r) => r.key === payload.key);
    if (rule == null) return actions.NO_OP_RESULT;
    const inverse = [
      setRuleColor({
        key: payload.key,
        color: rule.color === undefined ? undefined : actions.snapshotDraft(rule.color),
      }),
    ];
    rule.color = payload.color;
    return { inverse, targets: [`rule:${payload.key}`] };
  },

  setRuleAxis: (state, payload) => {
    const rule = state.rules.find((r) => r.key === payload.key);
    if (rule == null) return actions.NO_OP_RESULT;
    const inverse = [setRuleAxis({ key: payload.key, axis: rule.axis })];
    rule.axis = payload.axis;
    return { inverse, targets: [`rule:${payload.key}`] };
  },

  setRuleLineWidth: (state, payload) => {
    const rule = state.rules.find((r) => r.key === payload.key);
    if (rule == null) return actions.NO_OP_RESULT;
    const inverse = [setRuleLineWidth({ key: payload.key, lineWidth: rule.lineWidth })];
    rule.lineWidth = payload.lineWidth;
    return { inverse, targets: [`rule:${payload.key}`] };
  },

  setRuleLineDash: (state, payload) => {
    const rule = state.rules.find((r) => r.key === payload.key);
    if (rule == null) return actions.NO_OP_RESULT;
    const inverse = [setRuleLineDash({ key: payload.key, lineDash: rule.lineDash })];
    rule.lineDash = payload.lineDash;
    return { inverse, targets: [`rule:${payload.key}`] };
  },

  setRuleUnits: (state, payload) => {
    const rule = state.rules.find((r) => r.key === payload.key);
    if (rule == null) return actions.NO_OP_RESULT;
    const inverse = [setRuleUnits({ key: payload.key, units: rule.units })];
    rule.units = payload.units;
    return { inverse, targets: [`rule:${payload.key}`] };
  },

  setRulePosition: (state, payload) => {
    const rule = state.rules.find((r) => r.key === payload.key);
    if (rule == null) return actions.NO_OP_RESULT;
    const inverse = [setRulePosition({ key: payload.key, position: rule.position })];
    rule.position = payload.position;
    return { inverse, targets: [`rule:${payload.key}`] };
  },
  ...actions.createPathHandlers(applyPath),
};

export const reduceAll = createReduceAll(handlers);

export const createOf = (action: Action) =>
  action.type === "create" ? action.create.linePlot : undefined;

// Drag streams (axis bounds, rule position, line style, legend) coalesce into one undo
// entry within the coalesce window. Single-target actions key by their axis/line/rule
// so gestures on different targets don't merge; dragging axis x1 then axis y1 is two
// undo steps. Edits to distinct fields of the same target (e.g. an x1 label then its
// bounds) deliberately share a key, matching the previous single-setAxis coalescing.
export const kindOf = (actions: Action[]): string => {
  if (actions.length === 0) return "default";
  if (actions.length > 1) return "transaction";
  const a = actions[0];
  switch (a.type) {
    case "set_axis_label":
      return `axis:${a.setAxisLabel.key}`;
    case "set_axis_label_direction":
      return `axis:${a.setAxisLabelDirection.key}`;
    case "set_axis_label_style":
      return `axis:${a.setAxisLabelStyle.key}`;
    case "set_axis_label_color":
      return `axis:${a.setAxisLabelColor.key}`;
    case "set_axis_bounds":
      return `axis:${a.setAxisBounds.key}`;
    case "set_axis_units":
      return `axis:${a.setAxisUnits.key}`;
    case "set_axis_tick_spacing":
      return `axis:${a.setAxisTickSpacing.key}`;
    case "set_range_color":
      return rangeTarget(a.setRangeColor.range);
    case "set_range_t0":
      return `range:${a.setRangeT0.range}`;
    case "set_line_label":
      return `line:${a.setLineLabel.key}`;
    case "set_line_color":
      return `line:${a.setLineColor.key}`;
    case "set_line_stroke_width":
      return `line:${a.setLineStrokeWidth.key}`;
    case "set_line_aggregation":
      return `line:${a.setLineAggregation.key}`;
    case "set_line_detail":
      return `line:${a.setLineDetail.key}`;
    case "set_line":
      return `line:${a.setLine.line.key}`;
    case "set_rule":
      return `rule:${a.setRule.rule.key}`;
    case "set_rule_label":
      return `rule:${a.setRuleLabel.key}`;
    case "set_rule_color":
      return `rule:${a.setRuleColor.key}`;
    case "set_rule_axis":
      return `rule:${a.setRuleAxis.key}`;
    case "set_rule_line_width":
      return `rule:${a.setRuleLineWidth.key}`;
    case "set_rule_line_dash":
      return `rule:${a.setRuleLineDash.key}`;
    case "set_rule_units":
      return `rule:${a.setRuleUnits.key}`;
    case "set_rule_position":
      return `rule:${a.setRulePosition.key}`;
    default:
      return a.type;
  }
};
