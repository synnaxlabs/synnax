// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/retention/Rule.css";

import {
  type channel,
  DisconnectedError,
  type ranger,
  resource,
  retention,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { useClock, useNow } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Theming } from "@synnaxlabs/lyra/theming";
import { Color, Label, Synnax } from "@synnaxlabs/pluto";
import { color, type Size, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";
import { useRights } from "@/platform/retention/access";
import { type Effect, loadEffect, useSource } from "@/platform/retention/data";
import { Form } from "@/platform/retention/Form";
import { nameStart, Outcome } from "@/platform/retention/Outcome";
import {
  ANY_RANGE,
  DEFAULT_DRAFT,
  type Draft,
  draftOf,
  type Fate,
  hash,
  nameKeep,
  split,
  timesOf,
} from "@/platform/retention/rule";
import { Timeline } from "@/platform/retention/Timeline";
import type { Target } from "@/platform/retention/tree";
import { type Scope, useScope } from "@/platform/retention/useScope";
import { SavedData } from "@/platform/saved-data";

/** The rule in the editor. */
interface Edited {
  /** Whether the target has no rule of its own. It then follows the one above. */
  follows: boolean;
  /** Takes no part while the target follows a rule above it. */
  draft: Draft;
}

const NO_RULE: Draft = { exceptions: [] };
const NO_DATA: Effect = { sizes: new Map(), losses: [] };

const startOf = (scope?: Scope): Edited =>
  scope?.own == null
    ? { follows: true, draft: DEFAULT_DRAFT }
    : { follows: false, draft: draftOf(scope.own) };

/** What the Core says of the next pass of a rule. */
interface Plan {
  starts: TimeStamp;
  /** The size that the pass deletes. Absent when it is not only of these channels. */
  size?: Size;
}

const loadPlan = async (
  client: Client,
  { id }: Target,
  { own, above }: Scope,
  { follows, draft }: Edited,
  now: TimeStamp,
): Promise<Plan> => {
  if (!follows)
    return await client.retentionRules.preview({ target: id, ...timesOf(draft) });
  // The Core waits a day before it deletes from channels that are new to a rule.
  if (own != null || above == null) return { starts: now.add(TimeSpan.DAY) };
  const { target = null, keep, keepLonger } = above.rule;
  const { starts } = await client.retentionRules.preview({ target, keep, keepLonger });
  return { starts };
};

const save = async (
  client: Client,
  { id }: Target,
  own: retention.Rule | undefined,
  { follows, draft }: Edited,
): Promise<void> => {
  if (follows) {
    if (own != null) await client.retentionRules.delete(own.key);
    return;
  }
  const { keep, keepLonger } = timesOf(draft);
  if (own == null) {
    await client.retentionRules.create({ target: id, keep, keepLonger });
    return;
  }
  await client.retentionRules.dispatch(own.key, [
    retention.set({ path: ["keepLonger"], value: keepLonger }),
    keep == null
      ? retention.remove({ key: "keep" })
      : retention.set({ path: ["keep"], value: Number(keep.valueOf()) }),
  ]);
};

interface Look {
  colors: ReadonlyMap<Fate, string>;
  nameOf: (fate: Fate) => string;
}

/** Colors and names what the rule does to a stretch of data. */
const useLook = ({ keep, exceptions }: Draft): Look => {
  const { primary, secondary, error, gray } = Theming.use().colors;
  const resolve = Color.useResolve();
  const keys = exceptions.flatMap(({ ranges }) =>
    ranges == null || ranges === ANY_RANGE ? [] : [ranges],
  );
  const found = Label.useResultMultiple({ keys }).data ?? [];
  const labels = new Map(found.map((label) => [label.key, label]));
  const colors = new Map<Fate, string>([
    ["goes", color.hex(error.z)],
    ["newer", color.hex(primary.z)],
  ]);
  const names = new Map<Fate, string>([
    ["goes", "Will be deleted"],
    ["newer", keep == null ? "Kept" : `Newer than ${nameKeep(keep)}`],
  ]);
  exceptions.forEach(({ id, ranges, keep }) => {
    const time = keep == null ? "forever" : `for ${nameKeep(keep)}`;
    if (ranges === ANY_RANGE) {
      colors.set(id, color.hex(secondary.z));
      names.set(id, `Any range, kept ${time}`);
      return;
    }
    const label = ranges == null ? undefined : labels.get(ranges);
    colors.set(id, color.hex(resolve(label?.color) ?? gray.l8));
    names.set(id, `${label?.name ?? "No label"}, kept ${time}`);
  });
  return { colors, nameOf: (fate) => names.get(fate) ?? "" };
};

const nameAction = (own: retention.Rule | undefined, follows: boolean): string => {
  if (own == null) return "Create rule";
  return follows ? "Remove rule" : "Save";
};

const describeSaved = (
  keep: TimeSpan | undefined,
  starts: TimeStamp | undefined,
  now: TimeStamp,
): string => {
  if (keep == null) return "Keeps all of this data.";
  if (starts != null) return `Starts to delete ${nameStart(starts, now)}.`;
  return `Deletes data older than ${nameKeep(keep)}.`;
};

// Each of these is a hook of its own. In the dialog below, the compiler would keep none
// of their results, so each hover of a range would work them out for every range again.
const useAround = (
  channels: channel.Key[] | undefined,
  ranges: SavedData.LabeledRange[],
): string => `${channels?.join()} ${SavedData.hashRanges(ranges)}`;

interface Pieces {
  /** The time to show. Absent with no data. */
  all?: TimeRange;
  pieces: SavedData.Piece[];
}

/** Splits the saved data by what the rule does to it when it deletes. */
const usePieces = (
  draft: Draft,
  deletesAt: TimeStamp,
  stored: TimeRange | undefined,
  ranges: SavedData.LabeledRange[],
): Pieces => {
  if (stored == null) return { pieces: [] };
  // The data gets older until the rule deletes, so the time to show goes on to then.
  const all = new TimeRange(stored.start, TimeStamp.max(stored.end, deletesAt));
  const at = Number(deletesAt.valueOf());
  return { all, pieces: split(draft, at, SavedData.viewOf(all), ranges) };
};

const NO_RANGES: SavedData.LabeledRange[] = [];

interface EditorProps {
  target: Target;
  close: () => void;
  /** Shows the rule of another target in place of this one. */
  onGo: (target: Target) => void;
}

const Editor = ({ target, close, onGo }: EditorProps): ReactElement => {
  const client = Synnax.use();
  const clock = useClock();
  const addStatus = Status.useAdder();
  const handleError = Status.useErrorHandler();
  const [opened] = useState(() => clock());
  const [planned, setPlanned] = useState(opened);
  const [edited, setEdited] = useState<Edited>();
  const [lit, setLit] = useState<Fate>();
  const [hovered, setHovered] = useState<ranger.Key>();

  const { scope, error: scopeError } = useScope(target);
  const { own, above } = scope ?? {};
  const { canSet, canRemove } = useRights(target, own);
  const canEdit = canSet || canRemove;
  const current = edited ?? startOf(scope);
  const { follows } = current;
  const draft = follows && above != null ? draftOf(above.rule) : current.draft;
  const applied = follows && above == null ? NO_RULE : draft;
  const { colors, nameOf } = useLook(applied);

  const { source, version, error, retry } = useSource(scope?.channels);
  const { stored, ranges = NO_RANGES } = source ?? {};
  // What a rule deletes changes with the channels and with the ranges around it.
  const around = useAround(scope?.channels, ranges);
  const plan = SavedData.useLoaded(
    client == null || scope == null || !canEdit || applied.keep == null
      ? null
      : `${follows} ${own?.key} ${above?.rule.key} ${hash(draft)} ${around} ${planned.valueOf()}`,
    async () => await loadPlan(client!, target, scope!, current, planned),
    { version },
  );
  const { starts: next } = plan.value ?? {};
  const now = useNow((now) => {
    const midnight = Telem.Text.nextMidnight(now);
    return next?.after(now) === true ? TimeStamp.min(next, midnight) : midnight;
  });
  const starts = next?.after(now) === true ? next : undefined;
  // A rule that is not saved starts a day after its save, so its plan loads again once
  // its start passes. A saved rule keeps its start, which is then before the new plan.
  if (starts == null && next?.after(planned) === true) setPlanned(now);
  // The Core gives a new rule a day from each preview. The timeline must not follow
  // that, or each change of the rule would move it. It stays when the start passes.
  const deletesAt =
    next?.after(opened) === true
      ? TimeStamp.min(next, opened.add(TimeSpan.DAY))
      : opened;
  const at = Number(deletesAt.valueOf());

  const { all, pieces } = usePieces(applied, deletesAt, stored, ranges);
  const result = SavedData.useLoaded(
    client == null || pieces.length === 0
      ? null
      : [around, ...pieces.map((p) => `${p.start} ${p.kind}`)].join(),
    async () => await loadEffect(client!, scope!.channels, pieces, ranges),
  );
  const effect = source != null && stored == null ? NO_DATA : result.value;

  const handleFollow = (): void => setEdited({ follows: true, draft });
  const change = (next: Draft): void => {
    // With no rule above, a rule that never deletes is the same as no rule.
    if (next.keep == null && above == null) handleFollow();
    else setEdited({ follows: false, draft: next });
  };
  const handleKeep = (fate: Fate, keep?: TimeSpan): void => {
    if (fate === "newer") change({ ...draft, keep });
    else
      change({
        ...draft,
        exceptions: draft.exceptions.map((e) => (e.id === fate ? { ...e, keep } : e)),
      });
  };

  const changed = follows
    ? own != null
    : own == null || hash(draftOf(own)) !== hash(draft);
  const isPicked =
    draft.keep == null || draft.exceptions.every((e) => e.ranges != null);
  const canSave = follows ? canRemove : canSet;
  const isKnown = applied.keep == null || (plan.current && plan.error == null);
  const handleSave = (): void => {
    const { name } = target;
    close();
    handleError(
      async () => {
        if (client == null) throw new DisconnectedError();
        await save(client, target, own, current);
        if (follows)
          addStatus({ variant: "success", name, message: "Removed retention rule" });
        else
          addStatus({
            variant: "success",
            name,
            message: "Saved retention rule",
            description: describeSaved(draft.keep, starts, clock()),
          });
      },
      {
        message: `Failed to ${follows ? "remove" : "save"} retention rule`,
        name,
      },
    );
  };

  return (
    <SavedData.Frame className={CSS.B("retention-rule")}>
      <Modal.Header icon={<Icon.Time />}>
        {[target.name, "Retention rule"]}
      </Modal.Header>
      <SavedData.Cards
        side={
          scope != null && (
            <Form
              scope={scope}
              follows={follows}
              draft={draft}
              ranges={ranges}
              pieces={pieces}
              effect={effect}
              colors={colors}
              preview={!canEdit}
              onLight={setLit}
              onChange={change}
              onFollow={handleFollow}
              onGoAbove={
                above == null || !follows || changed
                  ? undefined
                  : () => onGo({ id: above.rule.target ?? null, name: above.name })
              }
            />
          )
        }
        timeline={
          <>
            {scopeError != null && (
              <SavedData.Blank>
                <SavedData.Failure
                  message="Failed to read the retention rules"
                  error={scopeError}
                />
              </SavedData.Blank>
            )}
            {scopeError == null && error != null && (
              <SavedData.Blank>
                <SavedData.Failure error={error} retry={retry} />
              </SavedData.Blank>
            )}
            {source != null && stored == null && (
              <SavedData.Blank>These channels have no saved data yet</SavedData.Blank>
            )}
            {scope != null && all != null && (
              <Timeline
                channels={scope.channels}
                all={all}
                at={at}
                draft={applied}
                pieces={pieces}
                ranges={ranges}
                colors={colors}
                nameOf={nameOf}
                lit={lit}
                onLight={setLit}
                hovered={hovered}
                onHover={setHovered}
                // With no rule above, a drag to forever and back goes on.
                onKeep={canEdit && (!follows || above == null) ? handleKeep : undefined}
              />
            )}
          </>
        }
        outcome={
          <Outcome
            effect={effect}
            keep={applied.keep}
            first={plan.value?.size}
            starts={starts}
            now={now}
            failure={
              plan.error == null
                ? result
                : { ...plan, message: "Failed to preview the rule" }
            }
            hovered={hovered}
            onHover={setHovered}
          />
        }
      />
      <Modal.Footer>
        <Nav.Bar.End x gap="medium">
          <Button.Button variant="outlined" onClick={() => close()}>
            {canEdit ? "Cancel" : "Close"}
          </Button.Button>
          {canEdit && (
            <Button.Button
              variant="filled"
              disabled={scope == null || !changed || !canSave || !isPicked || !isKnown}
              tooltip={
                changed && !canSave
                  ? `Your role cannot ${follows ? "remove" : "change"} this rule`
                  : undefined
              }
              onClick={handleSave}
              command={Shortcut.SUBMIT_COMMAND}
              shortcut
            >
              {nameAction(own, follows)}
            </Button.Button>
          )}
        </Nav.Bar.End>
      </Modal.Footer>
    </SavedData.Frame>
  );
};

const RetentionRule = ({
  close,
  ...opened
}: Modals.ContentProps<Target, void>): ReactElement => {
  const [target, setTarget] = useState<Target>(opened);
  const key = target.id == null ? "" : resource.idToString(target.id);
  return <Editor key={key} target={target} close={close} onGo={setTarget} />;
};

/** Opens the retention rule of a channel, a folder, a project, or every channel. */
export const useRuleModal = Modals.create<Target>(RetentionRule);
