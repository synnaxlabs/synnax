// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/schematic/symbol/edit/Edit.css";

import { schematic } from "@synnaxlabs/client";
import { Badge } from "@synnaxlabs/lyra/badge";
import { Button } from "@synnaxlabs/lyra/button";
import { context } from "@synnaxlabs/lyra/context";
import { Divider } from "@synnaxlabs/lyra/divider";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Enumeration, Schematic } from "@synnaxlabs/pluto";
import { type bounds, type color, TimeSpan } from "@synnaxlabs/x";
import pluralize from "pluralize";
import { Fragment, type PropsWithChildren, type ReactElement } from "react";

import { ClickFields } from "@/feature/schematic/symbol/edit/ClickFields";
import { Paint } from "@/feature/schematic/symbol/edit/Paint";
import { Pane } from "@/feature/schematic/symbol/edit/pane";
import { PartMenu } from "@/feature/schematic/symbol/edit/PartMenu";
import { type Scope, scopeAt } from "@/feature/schematic/symbol/edit/scope";
import type { Actions } from "@/feature/schematic/symbol/edit/Selection";
import {
  useEntryColor,
  useValues,
  type Values,
} from "@/feature/schematic/symbol/edit/useValues";
import { Spec } from "@/feature/schematic/symbol/spec";
import { FLAGS } from "@/flags";
import { CSS } from "@/platform/css";

const path = Schematic.Symbol.formPath;
type Look = schematic.symbol.Look;

interface InspectorContextValue {
  part: Spec.Target;
  scope: Scope;
  values: Values;
  onScopeChange: (scope: Scope) => void;
}

const [InspectorContext, useInspectorContext] = context.create<InspectorContextValue>({
  displayName: "Symbol.Edit.InspectorContext",
  providerName: "Symbol.Edit.Inspector",
});

// ownsAt is true for a look of target on every value when at is undefined, or on at.
const ownsAt = (look: Look, target: Spec.Target, at?: Spec.At): boolean =>
  look.part === target &&
  (at == null
    ? look.when == null
    : look.when?.state === at.state && look.when.values.includes(at.value));

// Source is what gives a target a field that it does not set in the scope.
type Source =
  | { type: "drawing" }
  | { type: "all" }
  | { type: "state"; state: schematic.symbol.State };

const NOUNS: Record<Spec.Field, string> = {
  fill: "paint",
  stroke: "paint",
  hidden: "visibility",
  blink: "blink",
  motion: "motion",
};

// sourceOf returns what gives target the look from, which target does not own.
const sourceOf = (
  from: Look,
  target: Spec.Target,
  states: schematic.symbol.State[],
): Source => {
  if (from.part == null && target != null) return { type: "drawing" };
  if (from.when == null) return { type: "all" };
  const key = from.when.state;
  const state = states.find((s) => s.key === key);
  if (state == null) throw new Error(`look ${from.key} is on missing state ${key}`);
  return { type: "state", state };
};

// lockReason says why the target cannot clear a field that source gives it.
const lockReason = (source: Source, field: Spec.Field): string => {
  const noun = NOUNS[field];
  switch (source.type) {
    case "drawing":
      return `The whole drawing has this ${noun}.`;
    case "all":
      return `All states set this ${noun}. Change it there.`;
    case "state":
      return `${source.state.name} sets this ${noun}.`;
  }
};

interface FieldScope<F extends Spec.Field = Spec.Field> extends InspectorContextValue {
  field: F;
  label: string;
  at?: Spec.At;
  looks: Look[];
  states: schematic.symbol.State[];
  /** value is what the target draws in the scope. */
  value: Look[F] | undefined;
  /** own is what the target sets in the scope itself. */
  own: Look[F] | undefined;
  /** inherited is what the target draws in the scope without its own look. */
  inherited: Look[F] | undefined;
  /** lock says why the target cannot clear the field it inherits, if it cannot. */
  lock?: string;
  /** variedIn holds the values that change the field, in a scope of every value. */
  variedIn: number[];
  onChange: (value: Look[F] | undefined) => void;
}

const [FieldContext, useFieldContext] = context.create<FieldScope>({
  displayName: "Symbol.Edit.FieldContext",
  providerName: "Symbol.Edit.Row",
});

const useFieldScope = (field: Spec.Field, label: string): FieldScope => {
  const inspector = useInspectorContext("Row");
  const looks = Form.useFieldValue(path.data.looks);
  const states = Form.useFieldValue(path.data.states);
  const { get, set } = Form.useContext();
  const { part, scope } = inspector;
  const at = scopeAt(scope);
  const mine = looks.filter((l) => ownsAt(l, part, at));
  const from = Spec.source(
    { looks: looks.filter((l) => !ownsAt(l, part, at)), states },
    part,
    field,
    at,
  );
  const own = Spec.effective({ looks: mine, states }, part, field, at);
  const variedIn =
    at != null
      ? []
      : [
          ...new Set(
            looks.flatMap((l) =>
              l.part === part && l.when?.state === scope.state && l[field] != null
                ? l.when.values
                : [],
            ),
          ),
        ].sort((a, b) => a - b);
  return {
    ...inspector,
    field,
    label,
    at,
    looks,
    states,
    value: Spec.effective({ looks, states }, part, field, at),
    own,
    inherited: from?.[field],
    lock:
      from != null && own == null
        ? lockReason(sourceOf(from, part, states), field)
        : undefined,
    variedIn,
    onChange: (v) =>
      set(path.data, Spec.setOwn(get(path.data).value, part, field, v, at)),
  };
};

interface RowProps extends PropsWithChildren {
  field: Spec.Field;
  label: string;
}

// Row shows the control of one field in the scope, marks a field that the scope
// changes, and lists the values that change it.
const Row = ({ field, label, children }: RowProps): ReactElement => {
  const fieldScope = useFieldScope(field, label);
  const { at, own, variedIn, values, scope, onScopeChange, onChange } = fieldScope;
  const name = (v: number): string =>
    values.list.find((l) => l.value === v)?.name ?? String(v);
  const overridden = at != null && own != null;
  return (
    <FieldContext value={fieldScope}>
      <Input.Item label={label} className={CSS.BE("symbol-inspector", "field")}>
        <Flex.Box y gap="small">
          <Flex.Box x align="center" gap="small">
            {children}
            {overridden && (
              <Button.Button
                variant="text"
                size="small"
                textColor={9}
                onClick={() => onChange(undefined)}
                aria-label={`Reset ${label}`}
                tooltip="Reset"
              >
                <Icon.Reset />
              </Button.Button>
            )}
          </Flex.Box>
          {variedIn.length > 0 && (
            <Flex.Box x wrap align="center" gap="small">
              <Text.Text level="small" color={9}>
                Changes in
              </Text.Text>
              {variedIn.map((v) => (
                <Button.Button
                  key={v}
                  size="tiny"
                  variant="outlined"
                  onClick={() => onScopeChange({ state: scope.state, value: v })}
                  tooltip={`Edit ${name(v)}`}
                >
                  <Enumeration.Colors
                    entries={values.entries.filter((e) => e.value === v)}
                  />
                  {name(v)}
                </Button.Button>
              ))}
            </Flex.Box>
          )}
        </Flex.Box>
      </Input.Item>
    </FieldContext>
  );
};

interface PaintControlProps {
  drawingColor?: color.Crude;
}

const PaintControl = ({ drawingColor }: PaintControlProps): ReactElement => {
  const { value, lock, onChange, label, at, values } = useFieldContext(
    "PaintControl",
  ) as FieldScope<"fill" | "stroke">;
  // An entry paint stores its own state, which can differ from the state shown.
  const entryColor = useEntryColor(
    value?.type === "entry"
      ? values.states.find((s) => s.key === value.state)
      : undefined,
    at == null ? new Map() : Spec.stateValues(at),
  );
  return (
    <Paint
      aria-label={label}
      value={value}
      lock={lock}
      onChange={onChange}
      entryState={values.entryState}
      drawingColor={drawingColor}
      entryColor={entryColor}
    />
  );
};

const VisibleControl = (): ReactElement => {
  const { value, inherited, part, at, scope, values, looks, states, onChange, label } =
    useFieldContext("VisibleControl") as FieldScope<"hidden">;
  // Showing stores false when an inherited look hides the target here, or when the
  // drawing hides a part shown in all states in any state.
  const drawingHides =
    inherited === true ||
    (part != null &&
      at == null &&
      values.list.some(
        (v) =>
          Spec.effective({ looks, states }, undefined, "hidden", {
            state: scope.state,
            value: v.value,
          }) === true,
      ));
  return (
    <Input.Checkbox
      aria-label={label}
      value={value !== true}
      onChange={(shown) => onChange(shown ? (drawingHides ? false : undefined) : true)}
    />
  );
};

const BLINK: schematic.symbol.Blink = { period: TimeSpan.SECOND.nanoseconds };

const BlinkControl = (): ReactElement => {
  const { value, lock, onChange, label } = useFieldContext(
    "BlinkControl",
  ) as FieldScope<"blink">;
  return (
    <Input.Checkbox
      aria-label={label}
      value={value != null}
      onChange={(on) => onChange(on ? BLINK : undefined)}
      disabled={lock != null}
      tooltip={lock}
    />
  );
};

type Loop = Extract<schematic.symbol.MotionType, "spin" | "flow">;

interface MotionGroup {
  name: string;
  kinds: { kind: schematic.symbol.MotionType; name: string }[];
}

// MOTIONS groups the kinds by how they move. The picker offers only the loops, since a
// motion that follows a value needs a number state.
const MOTIONS: MotionGroup[] = [
  {
    name: "Follow a value",
    kinds: [
      { kind: "level", name: "Fill" },
      { kind: "rotate", name: "Rotation" },
      { kind: "move", name: "Position" },
    ],
  },
  {
    name: "Loop",
    kinds: [
      { kind: "spin", name: "Spin" },
      { kind: "flow", name: "Flow" },
    ],
  },
];

const isLoop = (kind: schematic.symbol.MotionType): kind is Loop =>
  kind === "spin" || kind === "flow";

const FOLLOWS = "Only a client can set a motion that follows a value.";

const MotionControl = (): ReactElement => {
  const { value, lock, onChange, label } = useFieldContext(
    "MotionControl",
  ) as FieldScope<"motion">;
  const moving = value?.type === "spin" || value?.type === "flow" ? value : undefined;
  const groups = MOTIONS.map(({ name, kinds }) => ({
    name,
    offered: kinds.filter((k) => isLoop(k.kind) || k.kind === value?.type),
  })).filter(({ offered }) => offered.length > 0);
  const handleKindChange = (kind: schematic.symbol.MotionType | "none") => {
    if (kind === "none") return onChange(undefined);
    if (!isLoop(kind)) throw new Error(`the motion picker cannot set ${kind}`);
    onChange(
      moving == null
        ? schematic.symbol.motionZ.parse({ type: kind })
        : { ...moving, type: kind },
    );
  };
  return (
    <Flex.Box y gap="small" grow>
      <Select.Buttons<schematic.symbol.MotionType | "none">
        aria-label={label}
        value={value?.type ?? "none"}
        onChange={handleKindChange}
      >
        <Select.Item itemKey="none" disabled={lock != null} tooltip={lock}>
          None
        </Select.Item>
        {groups.map(({ name, offered }) => (
          <Fragment key={name}>
            {groups.length > 1 && <Divider.Divider y />}
            {offered.map((k) => (
              <Select.Item
                key={k.kind}
                itemKey={k.kind}
                disabled={lock != null || !isLoop(k.kind)}
                tooltip={!isLoop(k.kind) ? FOLLOWS : lock}
              >
                {k.name}
              </Select.Item>
            ))}
          </Fragment>
        ))}
      </Select.Buttons>
      {moving != null && (
        <Input.Numeric
          aria-label={`${label} rate`}
          value={moving.rate}
          onChange={(rate) => onChange({ ...moving, rate })}
          disabled={lock != null}
          showDragHandle={false}
          endContent="/s"
        />
      )}
    </Flex.Box>
  );
};

const LEVEL_ISSUES: Record<
  Spec.LevelIssue,
  Pick<Status.SummaryProps, "message" | "description">
> = {
  shapes: {
    message: "Fill motion needs one shape or group",
    description:
      "Fill motion fills each shape or group in this part by its own box. Use Select parent group to make the group around the shapes the part. If the shapes sit in no group, group them in the drawing, or remove the motion from the part to save.",
  },
  clip: {
    message: "Fill motion replaces a clip-path",
    description:
      "A shape in this part has its own clip-path, which fill motion would replace. Remove the clip-path from the drawing or the motion from the part to save.",
  },
};

const SCALE_BOUNDS: bounds.Bounds = { lower: 5, upper: 1000 };

// SizeFields edit the size of a new node, and whether its strokes scale with it.
const SizeFields = (): ReactElement => (
  <>
    <Form.Field<number> path={path.data.scale} label="Scale" padHelpText={false}>
      {({ value, onChange }) => (
        <Input.Numeric
          aria-label="Scale"
          value={Math.round(value * 100)}
          onChange={(v) => onChange(v / 100)}
          bounds={SCALE_BOUNDS}
          dragScale={0.5}
          endContent="%"
          tooltip="The scale of a new node"
        />
      )}
    </Form.Field>
    <Form.CheckboxField
      path={path.data.strokeScaled}
      label="Scale stroke"
      padHelpText={false}
      inputProps={{ tooltip: "Strokes grow and shrink with the node" }}
    />
  </>
);

// countShapes returns how many shapes in markup the selectors reach. A group counts as
// each shape inside it.
const countShapes = (markup: string, selectors: string[]): number => {
  const drawing = new DOMParser().parseFromString(
    markup,
    "image/svg+xml",
  ).documentElement;
  return new Set(Schematic.Node.Region.graphics(drawing, selectors)).size;
};

export interface InspectorProps {
  part: Spec.Target;
  scope: Scope;
  onScopeChange: (scope: Scope) => void;
  actions: Actions;
  onAddCommand: () => void;
}

/** Inspector edits the looks and click of one part, or of the whole drawing. */
export const Inspector = ({
  part: key,
  scope,
  onScopeChange,
  actions,
  onAddCommand,
}: InspectorProps): ReactElement => {
  const parts = Form.useFieldValue(path.data.parts);
  const drawing = Form.useFieldValue(path.data.drawing);
  const looks = Form.useFieldValue(path.data.looks);
  const values = useValues(scope.state);
  const part = parts.find((p) => p.key === key);
  const picked = values.list.find((v) => v.value === scope.value);
  const drawn =
    part == null
      ? undefined
      : Schematic.Node.Region.paint(drawing.markup, part.selectors);
  const issue =
    FLAGS.symbolMotion && part != null
      ? Spec.levelIssues({ drawing, parts, looks }).get(part.key)
      : undefined;
  const shapes =
    part == null
      ? "Every shape"
      : pluralize("shape", countShapes(drawing.markup, part.selectors), true);
  return (
    <InspectorContext value={{ part: part?.key, scope, values, onScopeChange }}>
      <Pane.Pane>
        {part == null ? (
          <Pane.NameHeader
            path={path.name}
            placeholder="Symbol name"
            detail={`Whole drawing · ${shapes}`}
          />
        ) : (
          <Pane.NameHeader
            path={path.data.parts[part.key].name}
            placeholder="Part name"
            detail={shapes}
            actions={<PartMenu part={part.key} actions={actions} />}
          />
        )}
        <Pane.Body>
          <Form.Section
            title="Look"
            actions={
              picked != null && (
                <Badge.Badge>
                  <Flex.Box el="span" x align="center" gap="small">
                    <Enumeration.Colors
                      entries={values.entries.filter((e) => e.value === picked.value)}
                    />
                    {picked.name}
                  </Flex.Box>
                </Badge.Badge>
              )
            }
          >
            <Row field="fill" label="Fill">
              <PaintControl drawingColor={drawn?.fill} />
            </Row>
            <Row field="stroke" label="Stroke">
              <PaintControl drawingColor={drawn?.stroke} />
            </Row>
            <Row field="hidden" label="Visible">
              <VisibleControl />
            </Row>
            {FLAGS.symbolMotion && (
              <>
                <Row field="blink" label="Blink">
                  <BlinkControl />
                </Row>
                <Row field="motion" label="Motion">
                  <MotionControl />
                </Row>
                {issue != null && (
                  <Status.Summary
                    level="small"
                    variant="error"
                    {...LEVEL_ISSUES[issue]}
                  />
                )}
              </>
            )}
          </Form.Section>
          <Form.Section title="Click">
            <ClickFields part={part?.key} onAddCommand={onAddCommand} />
          </Form.Section>
          {part == null && (
            <Form.Section title="Node">
              <SizeFields />
            </Form.Section>
          )}
        </Pane.Body>
      </Pane.Pane>
    </InspectorContext>
  );
};
