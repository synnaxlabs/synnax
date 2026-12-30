// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { arc, channel, task } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Arc, type Flux, Synnax, Task } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Modals } from "@/platform/modals";

/** An automation to deploy again. */
export interface RedeployTarget {
  arc: arc.Key;
  task: task.Key;
  /** Whether the automation has changes other than the units of its channels. */
  drifted: boolean;
  /** Whether it ignores the unit of a channel, and the user can change that. */
  ignoresUnits: boolean;
}

interface ConfirmParams {
  effects: channel.UnitEffect[];
  /** Whether a redeploy that keeps the numbers changes something. */
  canKeep: boolean;
}

/** What to do with the units that an automation ignores. */
type Choice = "use" | "keep";

const lineOf = ({ line, message }: channel.UnitChange): string =>
  line === 0 ? message : `Line ${line}: ${message}`;

const Effect = ({ name, changes }: channel.UnitEffect): ReactElement => (
  <Flex.Box y gap="tiny">
    <Text.Text weight={500}>{name}</Text.Text>
    {changes.map((change) => {
      const line = lineOf(change);
      return (
        <Text.Text
          key={line}
          level="small"
          color={9}
          status={change.refused ? "error" : undefined}
        >
          {line}
        </Text.Text>
      );
    })}
  </Flex.Box>
);

const Confirm = ({
  close,
  effects,
  canKeep,
}: Modals.ContentProps<ConfirmParams, Choice>): ReactElement => {
  const refused = effects.some(({ changes }) => changes.some((c) => c.refused));
  return (
    <Modals.ConfirmLayout
      title="Arc.Redeploy"
      icon={<Icon.Arc />}
      message="Use the units of the channels?"
      description={
        refused
          ? "The channels got units after this was written. Fix these lines to use them."
          : "The channels got units after this was written. These numbers change."
      }
      confirm={{ label: "Redeploy", variant: "warning", disabled: refused }}
      alternative={
        canKeep
          ? { label: "Redeploy, keep numbers", onClick: () => close("keep") }
          : undefined
      }
      onConfirm={() => close("use")}
      onCancel={() => close()}
    >
      <Flex.Box y gap="medium">
        {effects.map((effect) => (
          <Effect key={effect.record.key} {...effect} />
        ))}
      </Flex.Box>
    </Modals.ConfirmLayout>
  );
};

const usePrompt = Modals.createPrompt<Choice, ConfirmParams>(Confirm);

/**
 * @param params - The hooks of the start commands that it sends.
 * @returns a function that deploys running automations again. When one ignores the unit
 * of a channel, it first asks whether to use the units, with the numbers that change.
 */
export const useRedeploy = (
  params?: Flux.UseDirectUpdateParams<Task.CommandParams>,
): ((targets: RedeployTarget[]) => void) => {
  const client = Synnax.use();
  const { update: command } = Task.useCommand(params);
  const { updateAsync: updateTask } = Arc.useUpdateTask();
  const prompt = usePrompt();
  const handleError = Status.useErrorHandler();
  return (targets) =>
    handleError(async () => {
      const start = (started: RedeployTarget[]) =>
        command(started.map(({ task }) => ({ task, type: "start" })));
      const ignoring = targets.filter((t) => t.ignoresUnits);
      if (ignoring.length === 0 || client == null) return start(targets);
      const changes = await Promise.all(
        ignoring.map(
          async (t) => await client.arcs.retrieveUnitChanges({ arc: t.arc }),
        ),
      );
      const drifted = targets.filter((t) => t.drifted);
      const choice = await prompt({
        effects: changes.flatMap(({ effects }) => effects),
        canKeep: drifted.length > 0,
      });
      if (choice == null) return;
      if (choice === "keep") return start(drifted);
      const updated = await Promise.all(
        ignoring.map(async (t) => await updateTask({ key: t.arc, useUnits: true })),
      );
      if (updated.every(Boolean)) start(targets);
    }, "Failed to redeploy");
};
