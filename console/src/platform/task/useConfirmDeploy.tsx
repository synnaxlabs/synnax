// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { arc, Synnax, task } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { errors, strings } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { Channel } from "@/platform/channel";
import { Modals } from "@/platform/modals";

interface Check extends arc.AffectedPrograms {
  /** What the deploy affects when it corrects units. Set when it changes any. */
  corrected?: arc.AffectedPrograms;
  /** Why the check of the programs failed. */
  failure?: string;
}

interface ConfirmProps extends Modals.ContentProps<Check, task.ProvisionOptions> {}

const LAYOUT = { title: "Task.Deploy", icon: <Icon.Task /> };

const FAILED = {
  message: "Deploy without a check?",
  description:
    "Synnax could not find the automations, calculations, and tasks that this deploy changes.",
};

const STOPS = {
  message: "Change the data types of channels?",
  description:
    "These automations and calculations will not start again until you fix them. The ones that run now keep running.",
};

const FIRST_UNITS = {
  message: "Set the units of channels?",
  description: Channel.UNIT_CHOICE_TITLES.new,
};

const wordingOf = (
  programs: arc.AffectedPrograms["programs"],
  failure?: string,
): Pick<Modals.ConfirmLayoutProps, "message" | "description"> => {
  if (failure != null) return FAILED;
  const stops = programs.every(({ changes }) => changes.some(({ refused }) => refused));
  return stops ? STOPS : FIRST_UNITS;
};

/** Asks about programs that a deploy changes, or about a check of them that failed. */
const ConfirmPrograms = ({
  close,
  programs,
  hidden,
  failure,
}: ConfirmProps): ReactElement => (
  <Modals.ConfirmLayout
    {...LAYOUT}
    {...wordingOf(programs, failure)}
    confirm={{ label: "Deploy", variant: "warning" }}
    onConfirm={() => close({})}
    onCancel={() => close()}
  >
    {failure == null ? (
      <Channel.AffectedPrograms programs={programs} hidden={hidden} />
    ) : (
      <Text.Text level="small" color={9}>
        {failure}
      </Text.Text>
    )}
  </Modals.ConfirmLayout>
);

const NAMES_SHOWN = 3;

/** @returns one sentence for each pair of units that channels of moves go between. */
const describeMoves = (moves: arc.UnitMove[]): string =>
  [...Map.groupBy(moves, (move) => JSON.stringify([move.old, move.new])).values()]
    .map((group) => {
      const names = group.slice(0, NAMES_SHOWN).map(({ name }) => name);
      const rest = group.length - names.length;
      if (rest > 0) names.push(`${rest} more`);
      const verb = group.length === 1 ? "goes" : "go";
      const [{ old, new: next }] = group;
      return `${strings.naturalLanguageJoin(names)} ${verb} from ${old} to ${next}.`;
    })
    .join(" ");

/** @returns the text that all of texts are, or fallback when they differ. */
const only = (texts: string[], fallback: string): string =>
  new Set(texts).size === 1 ? texts[0] : fallback;

const describeChoices = (
  moves: arc.UnitMove[],
): Record<Channel.UnitChoice, Record<"label" | "note", string>> => {
  const old = only(
    moves.map((move) => move.old),
    "their old units",
  );
  const next = only(
    moves.map((move) => move.new),
    "the new units",
  );
  const refused = moves.find((move) => Channel.isUnitRefused(move.old, move.new));
  const kept =
    refused == null
      ? "Automations, calculations, and screens keep their numbers."
      : `Synnax cannot convert ${refused.new} to ${refused.old}.`;
  return {
    new: {
      label: `New samples are in ${next}`,
      note: `Stored samples stay in ${old}. ${kept}`,
    },
    all: {
      label:
        moves.length === 1 ? `It was always ${next}` : `They were always in ${next}`,
      note: `This corrects a wrong unit. Stored samples become ${next}, and their numbers stay the same.`,
    },
  };
};

/** Asks which samples of the channels are in the units that a deploy gives them. */
const ConfirmUnits = ({
  close,
  corrected,
  ...changed
}: ConfirmProps): ReactElement => {
  const [picked, setPicked] = useState<Channel.UnitChoice>("new");
  const { unitMoves } = changed;
  const choices = describeChoices(unitMoves);
  const { programs, hidden } = picked === "all" ? (corrected ?? changed) : changed;
  return (
    <Modals.ConfirmLayout
      {...LAYOUT}
      message={
        unitMoves.length === 1
          ? "Change the unit of a channel?"
          : `Change the units of ${unitMoves.length} channels?`
      }
      description={describeMoves(unitMoves)}
      confirm={{ label: "Deploy", variant: "warning" }}
      onConfirm={() => close({ correctUnits: picked === "all" })}
      onCancel={() => close()}
    >
      <Select.Buttons<Channel.UnitChoice>
        value={picked}
        onChange={setPicked}
        aria-label="Samples in the unit"
      >
        <Select.Item<Channel.UnitChoice> itemKey="new">
          {choices.new.label}
        </Select.Item>
        <Select.Item<Channel.UnitChoice> itemKey="all">
          {choices.all.label}
        </Select.Item>
      </Select.Buttons>
      <Text.Text level="small" color={9}>
        {choices[picked].note}
      </Text.Text>
      {(programs.length > 0 || hidden > 0) && (
        <>
          <Text.Text level="small">{Channel.UNIT_CHOICE_TITLES[picked]}</Text.Text>
          <Channel.AffectedPrograms programs={programs} hidden={hidden} />
        </>
      )}
    </Modals.ConfirmLayout>
  );
};

const Confirm = (props: ConfirmProps): ReactElement =>
  props.unitMoves.length > 0 ? (
    <ConfirmUnits {...props} />
  ) : (
    <ConfirmPrograms {...props} />
  );

const usePrompt = Modals.createPrompt<task.ProvisionOptions, Check>(Confirm);

const check = async (client: Synnax, tasks: task.Key[]): Promise<Check> => {
  try {
    const changed = await client.arcs.retrieveAffectedPrograms({ tasks });
    if (changed.unitMoves.length === 0) return changed;
    const corrected = await client.arcs.retrieveAffectedPrograms({
      tasks,
      correctUnits: true,
    });
    return { ...changed, corrected };
  } catch (e) {
    const failure = errors.fromUnknown(e).message;
    return { programs: [], hidden: 0, unitMoves: [], failure };
  }
};

/**
 * @returns a function that checks which channels a deploy of the tasks gives another
 * unit, and which programs it stops from starting again. When there are any, or when
 * the check fails, it asks the user once for all the tasks. It resolves to the options
 * of the deploy, or to null when the user cancels.
 */
export const useConfirmDeploy = (): ((
  client: Synnax,
  tasks: task.Key[],
) => Promise<task.ProvisionOptions | null>) => {
  const prompt = usePrompt();
  return async (client, tasks) => {
    const checked = await check(client, tasks);
    const { programs, hidden, unitMoves, failure } = checked;
    if (programs.length + hidden + unitMoves.length === 0 && failure == null) return {};
    return await prompt(checked);
  };
};
