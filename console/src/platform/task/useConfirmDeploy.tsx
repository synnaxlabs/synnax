// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type arc, resource, type Synnax, task } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { errors, strings } from "@synnaxlabs/x";
import { type ComponentProps, type ReactElement, useState } from "react";

import { Channel } from "@/platform/channel";
import { Modals } from "@/platform/modals";

interface Check extends arc.AffectedPrograms {
  /** What the deploy affects when it corrects units. Set when it changes any. */
  corrected?: arc.AffectedPrograms;
  /** Why the check of the programs failed. */
  failure?: string;
}

type Takes = arc.AffectedPrograms["takes"];

interface ConfirmProps extends Modals.ContentProps<Check, task.ProvisionOptions> {}

const LAYOUT = { title: "Task.Deploy", icon: <Icon.Task /> };

const FAILED = {
  message: "Deploy without a check?",
  description:
    "Synnax could not find the automations, calculations, and tasks that this deploy changes.",
};

const FIRST_UNITS = {
  message: "Set the units of channels?",
  description: Channel.UNIT_CHOICE_TITLES.new,
};

type Programs = arc.AffectedPrograms["programs"];

const isStopped = ({ changes }: Programs[number]): boolean =>
  changes.some(({ refused }) => refused);

const NAMES_SHOWN = 3;

/** @returns the names as a part of a sentence, with a count of those past the third. */
const join = (names: readonly string[]): string => {
  const shown = names.slice(0, NAMES_SHOWN);
  const rest = names.length - shown.length;
  return strings.naturalLanguageJoin(rest > 0 ? [...shown, `${rest} more`] : shown);
};

const describeTake = ({
  channels,
  running,
  emptied,
  refusal,
}: Takes[number]): string => {
  if (refusal !== "") return strings.startSentence(refusal);
  const lost = `Loses ${join(channels)}`;
  if (!running) return emptied ? `${lost}, and has no channels left` : lost;
  return emptied
    ? `${lost} and stops, because it has no channels left`
    : `${lost} and restarts`;
};

/** @returns what each task that loses channels loses, as items of a list of records. */
const toPrograms = (takes: Takes): Programs =>
  [...Map.groupBy(takes, ({ from }) => from)].map(([from, lost]) => ({
    record: task.resourceID(from),
    name: lost[0].name,
    changes: lost.map((take) => ({
      line: 0,
      message: describeTake(take),
      refused: false,
      blocking: take.refusal !== "",
    })),
  }));

/**
 * @returns the programs without what blocks the deploy because of a task that loses its
 * channels, such as one that runs and writes a channel that gets a new unit.
 */
const releaseTaken = ({ programs, takes }: arc.AffectedPrograms): Programs =>
  programs.flatMap((program) => {
    const isTaken = takes.some(({ from }) =>
      resource.idsEqual(task.resourceID(from), program.record),
    );
    if (!isTaken) return [program];
    const changes = program.changes.filter(({ blocking }) => !blocking);
    return changes.length === 0 ? [] : [{ ...program, changes }];
  });

const isRefused = (takes: Takes): boolean =>
  takes.some(({ refusal }) => refusal !== "");

/** @returns the question for a deploy that only takes channels. */
const askToTake = (
  takes: Takes,
): Pick<Modals.ConfirmParams, "message" | "description"> => {
  const channels = [...new Set(takes.flatMap((take) => take.channels))];
  const tasks = new Set(takes.map(({ from }) => from));
  const what = channels.length === 1 ? channels[0] : `${channels.length} channels`;
  const whom = tasks.size === 1 ? takes[0].name : "other tasks";
  if (isRefused(takes))
    return {
      message: `Cannot take ${what} from ${whom}`,
      description: "An entry leaves the other task whole, with each of its channels.",
    };
  return {
    message: `Take ${what} from ${whom}?`,
    description:
      channels.length === 1
        ? "Only one running task can write the channel. It keeps its name and its data."
        : "Only one running task can write a channel. The channels keep their names and their data.",
  };
};

const BLOCKED = {
  message: "Cannot deploy with these units",
  description: "Synnax refuses this deploy because of what is in red.",
};

/** @returns a note on the programs that will not start again, or null when all will. */
const describeStops = (programs: Programs): string | null => {
  if (!programs.some(isStopped)) return null;
  const which = programs.every(isStopped)
    ? "These automations and calculations"
    : "Some of these";
  return `${which} will not start again until you fix them. The ones that run now keep running.`;
};

const wordingOf = ({
  programs,
  hidden,
  failure,
  takes,
}: Check): Pick<Modals.ConfirmParams, "message" | "description"> => {
  if (failure != null) return FAILED;
  if (programs.length + hidden === 0) return askToTake(takes);
  if (Channel.isBlocked(programs)) return BLOCKED;
  const stops = describeStops(programs);
  // A hidden program can be one that will not start again.
  if (stops == null && hidden === 0) return FIRST_UNITS;
  return {
    message:
      stops != null && programs.every(isStopped)
        ? "Change the data types of channels?"
        : "Change channels that others use?",
    description: stops ?? Channel.UNIT_CHOICE_TITLES.new,
  };
};

/** @returns the options of a deploy that takes the channels. */
const toOptions = (takes: Takes): task.ProvisionOptions =>
  takes.length === 0 ? {} : { takeFrom: [...new Set(takes.map(({ from }) => from))] };

/**
 * @returns the button that deploys and takes no channel. There is none while another
 * task that writes one runs, because the deployed task then cannot start.
 */
const keepInBoth = (
  takes: Takes,
  onClick: () => void,
): ComponentProps<typeof Modals.ConfirmLayout>["alternative"] =>
  takes.length === 0 || takes.some(({ running }) => running)
    ? undefined
    : { label: "Keep in both", onClick };

/** What a deploy takes, below what else it changes. */
const TakeSection = ({ takes }: { takes: Takes }): ReactElement | null =>
  takes.length === 0 ? null : (
    <>
      <Text.Text level="small">{askToTake(takes).message}</Text.Text>
      <Channel.AffectedPrograms programs={toPrograms(takes)} />
    </>
  );

const Changes = ({ programs, hidden, takes, failure }: Check): ReactElement => {
  if (failure != null)
    return (
      <Text.Text level="small" color={9}>
        {failure}
      </Text.Text>
    );
  // The title asks about the channels when the deploy changes nothing else.
  if (programs.length + hidden === 0)
    return <Channel.AffectedPrograms programs={toPrograms(takes)} />;
  return (
    <>
      <Channel.AffectedPrograms programs={programs} hidden={hidden} />
      <TakeSection takes={takes} />
    </>
  );
};

/**
 * Asks about programs that a deploy changes, about channels that it takes, or about a
 * check of them that failed.
 */
const ConfirmPrograms = ({ close, ...check }: ConfirmProps): ReactElement => (
  <Modals.ConfirmLayout
    {...LAYOUT}
    {...wordingOf(check)}
    confirm={{
      label: "Deploy",
      variant: "warning",
      disabled: Channel.isBlocked(check.programs) || isRefused(check.takes),
    }}
    alternative={keepInBoth(check.takes, () => close({}))}
    onConfirm={() => close(toOptions(check.takes))}
    onCancel={() => close()}
  >
    <Changes {...check} />
  </Modals.ConfirmLayout>
);

/** @returns one sentence for each pair of units that channels of moves go between. */
const describeMoves = (moves: arc.UnitMove[]): string =>
  [...Map.groupBy(moves, (move) => JSON.stringify([move.old, move.new])).values()]
    .map((group) => {
      const verb = group.length === 1 ? "goes" : "go";
      const [{ old, new: next }] = group;
      return `${join(group.map(({ name }) => name))} ${verb} from ${old} to ${next}.`;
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
  return {
    new: {
      label: `New samples are in ${next}`,
      note: `Stored samples stay in ${old}. ${Channel.describeNumbers(moves)}`,
    },
    all: {
      label:
        moves.length === 1 ? `It was always ${next}` : `They were always in ${next}`,
      note: `This corrects a wrong unit. Stored samples become ${next}, and their numbers stay the same.`,
    },
  };
};

/** Asks which samples of the channels are in the units that a deploy gives them. */
const ConfirmUnits = ({ close, corrected, ...changed }: ConfirmProps): ReactElement => {
  const [picked, setPicked] = useState<Channel.UnitChoice>("new");
  const { unitMoves, takes } = changed;
  const choices = describeChoices(unitMoves);
  const { programs, hidden } = picked === "all" ? (corrected ?? changed) : changed;
  const correctUnits = picked === "all";
  const blocked = Channel.isBlocked(programs);
  const stops = blocked ? BLOCKED.description : describeStops(programs);
  return (
    <Modals.ConfirmLayout
      {...LAYOUT}
      message={
        unitMoves.length === 1
          ? "Change the unit of a channel?"
          : `Change the units of ${unitMoves.length} channels?`
      }
      description={describeMoves(unitMoves)}
      confirm={{
        label: "Deploy",
        variant: "warning",
        disabled: blocked || isRefused(takes),
      }}
      alternative={keepInBoth(takes, () => close({ correctUnits }))}
      onConfirm={() => close({ correctUnits, ...toOptions(takes) })}
      onCancel={() => close()}
    >
      <Select.Buttons<Channel.UnitChoice>
        value={picked}
        onChange={setPicked}
        aria-label="Samples in the unit"
      >
        <Select.Item<Channel.UnitChoice> itemKey="new">{choices.new.label}</Select.Item>
        <Select.Item<Channel.UnitChoice> itemKey="all">{choices.all.label}</Select.Item>
      </Select.Buttons>
      <Text.Text level="small" color={9}>
        {choices[picked].note}
      </Text.Text>
      {(programs.length > 0 || hidden > 0) && (
        <>
          <Text.Text level="small">{Channel.UNIT_CHOICE_TITLES[picked]}</Text.Text>
          <Channel.AffectedPrograms programs={programs} hidden={hidden} />
          {stops != null && (
            <Text.Text level="small" color={9}>
              {stops}
            </Text.Text>
          )}
        </>
      )}
      <TakeSection takes={takes} />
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

/** What a deploy that asks the user can do. */
export interface ConfirmDeployOptions {
  /** Offers to take channels from the other tasks that write them. */
  takes?: boolean;
}

const check = async (
  client: Synnax,
  tasks: task.Key[],
  offersTakes: boolean,
): Promise<Check> => {
  const retrieve = async (correctUnits: boolean): Promise<arc.AffectedPrograms> => {
    const res = await client.arcs.retrieveAffectedPrograms({ tasks, correctUnits });
    if (!offersTakes) return { ...res, takes: [] };
    return { ...res, programs: releaseTaken(res) };
  };
  try {
    const changed = await retrieve(false);
    if (changed.unitMoves.length === 0) return changed;
    return { ...changed, corrected: await retrieve(true) };
  } catch (e) {
    const failure = errors.fromUnknown(e).message;
    return { programs: [], hidden: 0, unitMoves: [], takes: [], failure };
  }
};

/**
 * @returns a function that checks which channels a deploy of the tasks gives another
 * unit, which programs it stops from starting again, and, with the option takes, which
 * channels it can take from other tasks. When there are any, or when the check fails,
 * it asks the user once for all the tasks. It resolves to the options of the deploy, or
 * to null when the user cancels.
 */
export const useConfirmDeploy = (): ((
  client: Synnax,
  tasks: task.Key[],
  options?: ConfirmDeployOptions,
) => Promise<task.ProvisionOptions | null>) => {
  const prompt = usePrompt();
  return async (client, tasks, { takes: offersTakes = false } = {}) => {
    const checked = await check(client, tasks, offersTakes);
    const { programs, hidden, unitMoves, takes, failure } = checked;
    const count = programs.length + hidden + unitMoves.length + takes.length;
    if (count === 0 && failure == null) return {};
    return await prompt(checked);
  };
};
