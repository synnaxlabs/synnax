// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { TimeSpan } from "@synnaxlabs/x";
import pluralize from "pluralize";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import type { Effect } from "@/platform/retention/data";
import {
  ANY_RANGE,
  createException,
  type Draft,
  type Exception,
  type Fate,
  keeperOf,
  keptBy,
  nameKeep,
} from "@/platform/retention/rule";
import { KeepSelect, RangesSelect } from "@/platform/retention/selects";
import type { Scope } from "@/platform/retention/useScope";
import { SavedData } from "@/platform/saved-data";

const B = "retention-rule";

const nameAge = (keep?: TimeSpan): string => (keep == null ? "Never" : nameKeep(keep));

const nameLonger = (keep?: TimeSpan): string =>
  `Keep ${keep == null ? "forever" : nameKeep(keep)}`;

const describeScope = ({ channels, inside }: Scope): string => {
  const applies = `Applies to ${pluralize("channel", channels.length, true)}.`;
  if (inside.length === 0) return applies;
  if (inside.length === 1) return `${applies} ${inside[0]} has its own rule.`;
  return `${applies} ${inside.length} items inside have their own rules.`;
};

export interface FormProps {
  scope: Scope;
  /** Whether the target follows the rule above, or has no rule when there is none. */
  follows: boolean;
  draft: Draft;
  /** The ranges with data here. */
  ranges: SavedData.LabeledRange[];
  /** What the draft does to the saved data, in order of time. */
  pieces: SavedData.Piece[];
  effect?: Effect;
  colors: ReadonlyMap<Fate, string>;
  /** Whether the user can only look at the rule. */
  preview: boolean;
  onLight: (fate?: Fate) => void;
  onChange: (draft: Draft) => void;
  onFollow: () => void;
  /** Shows the rule above. Absent when that would lose a change. */
  onGoAbove?: () => void;
}

/** Sets how long to keep data, and the exceptions that keep some of it longer. */
export const Form = ({
  scope,
  follows,
  draft,
  ranges,
  pieces,
  effect,
  colors,
  preview,
  onLight,
  onChange,
  onFollow,
  onGoAbove,
}: FormProps): ReactElement => {
  const { own, above } = scope;
  const deletes = draft.keep != null && (!follows || above != null);
  let hint = "No rule applies here. The Core keeps all of this data.";
  if (!follows && above != null)
    hint = `Keeps all of this data. The rule of ${above.name} does not apply here.`;
  else if (!follows || above != null) hint = "Keeps all of this data.";
  else if (own != null)
    hint = "Removes the rule. The Core then keeps all of this data.";
  else if (!preview)
    hint = "Pick a time to see what a rule deletes. Nothing changes until you save.";
  return (
    <Flex.Box y className={CSS.BE(B, "form")}>
      <Text.Text color={9}>{describeScope(scope)}</Text.Text>
      <Flex.Box y gap="small">
        <Text.Text color={10}>Delete data older than</Text.Text>
        <KeepSelect
          aria-label="Delete data older than"
          value={follows ? undefined : draft.keep}
          nameOf={nameAge}
          above={
            above == null
              ? undefined
              : {
                  name: `Same as ${above.name}`,
                  keep: above.rule.keep,
                  selected: follows,
                  onSelect: onFollow,
                }
          }
          preview={preview}
          onChange={(keep) => onChange({ ...draft, keep })}
        />
        {above != null && onGoAbove != null && (
          <Button.Button
            variant="text"
            size="small"
            textColor={9}
            className={CSS.BE(B, "above")}
            onClick={onGoAbove}
          >
            Open the rule of {above.name}
            <Icon.Arrow.Right />
          </Button.Button>
        )}
        {!deletes && (
          <Text.Text level="small" color={9}>
            {hint}
          </Text.Text>
        )}
      </Flex.Box>
      {deletes && (
        <Exceptions
          draft={draft}
          ranges={ranges}
          pieces={pieces}
          effect={effect}
          colors={colors}
          disabled={follows}
          preview={preview}
          onLight={onLight}
          onChange={onChange}
        />
      )}
    </Flex.Box>
  );
};

interface ExceptionsProps extends Pick<
  FormProps,
  | "draft"
  | "ranges"
  | "pieces"
  | "effect"
  | "colors"
  | "preview"
  | "onLight"
  | "onChange"
> {
  disabled: boolean;
}

const Exceptions = ({
  draft,
  ranges,
  pieces,
  effect,
  colors,
  disabled,
  preview,
  onLight,
  onChange,
}: ExceptionsProps): ReactElement => {
  const { exceptions } = draft;
  const editable = !disabled && !preview;
  const change = (next: Exception[]): void => onChange({ ...draft, exceptions: next });
  const taken = new Set(exceptions.map((e) => e.ranges));
  // The longest time wins, so nothing can add to any range for good.
  const isFull = exceptions.some((e) => e.ranges === ANY_RANGE && e.keep == null);
  const handleAdd = (): void => {
    const free = [ANY_RANGE, ...ranges.flatMap((r) => r.labels)];
    const next = free.find((key) => !taken.has(key));
    change([
      ...exceptions,
      createException({ ranges: next, keep: TimeSpan.days(365) }),
    ]);
  };
  return (
    <Flex.Box y gap="small">
      <Text.Text color={10}>Except data in</Text.Text>
      {exceptions.map((exception) => {
        const { id, ranges: picked, keep } = exception;
        const update = (patch: Partial<Exception>): void =>
          change(exceptions.map((e) => (e.id === id ? { ...e, ...patch } : e)));
        return (
          <div
            key={id}
            onPointerEnter={() => onLight(id)}
            onPointerLeave={() => onLight(undefined)}
          >
            <Flex.Box x align="center" gap="small">
              <RangesSelect
                value={picked}
                taken={new Set([...taken].filter((key) => key !== picked))}
                disabled={disabled}
                preview={preview}
                onChange={(next) => update({ ranges: next })}
              />
              <KeepSelect
                aria-label="Time to keep"
                value={keep}
                nameOf={nameLonger}
                disabled={disabled}
                preview={preview}
                onChange={(next) => update({ keep: next })}
              />
              {editable && (
                <Button.Button
                  variant="text"
                  size="small"
                  textColor={9}
                  tooltip="Remove exception"
                  aria-label="Remove exception"
                  onClick={() => change(exceptions.filter((e) => e.id !== id))}
                >
                  <Icon.Close />
                </Button.Button>
              )}
            </Flex.Box>
            <Text.Text level="small" color={9} className={CSS.BE(B, "effect")}>
              <SavedData.Swatch color={colors.get(id)}>
                {problemOf(exception, draft, ranges) ??
                  describeKept(exception, pieces, ranges, effect)}
              </SavedData.Swatch>
            </Text.Text>
          </div>
        );
      })}
      {!editable && exceptions.length === 0 && (
        <Text.Text color={9}>No exceptions</Text.Text>
      )}
      {editable && !isFull && (
        <Button.Button variant="text" onClick={handleAdd} className={CSS.BE(B, "add")}>
          <Icon.Add />
          Add exception
        </Button.Button>
      )}
    </Flex.Box>
  );
};

/** Says why an exception does nothing. */
const problemOf = (
  { id, ranges: picked, keep }: Exception,
  draft: Draft,
  ranges: SavedData.LabeledRange[],
): string | undefined => {
  if (picked == null) return "Pick a label. Ranges with it keep their data longer.";
  if (keep != null && draft.keep != null && !keep.greaterThan(draft.keep))
    return "Changes nothing. All data stays this long.";
  if (ranges.length === 0) return undefined;
  if (picked !== ANY_RANGE && !ranges.some((r) => r.labels.includes(picked)))
    return "No range with this label has data here yet.";
  if (!ranges.some((range) => keeperOf(draft, range)?.id === id))
    return "Changes nothing. Another exception keeps these ranges longer.";
  return undefined;
};

const describeKept = (
  exception: Exception,
  pieces: SavedData.Piece[],
  ranges: SavedData.LabeledRange[],
  effect?: Effect,
): string => {
  if (effect == null) return "";
  const size = effect.sizes.get(exception.id);
  if (size == null) return "Keeps nothing now";
  const { length } = keptBy(exception, ranges, pieces);
  return `Keeps ${size.toString("semantic")} in ${pluralize("range", length, true)}`;
};
