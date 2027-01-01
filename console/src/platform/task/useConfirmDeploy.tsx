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
import { Text } from "@synnaxlabs/lyra/text";
import { errors } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Channel } from "@/platform/channel";
import { Modals } from "@/platform/modals";

interface Check extends arc.AffectedPrograms {
  /** Why the check of the programs failed. */
  failure?: string;
}

const Confirm = ({
  close,
  programs,
  hidden,
  failure,
}: Modals.ContentProps<Check, true>): ReactElement => (
  <Modals.ConfirmLayout
    title="Task.Deploy"
    icon={<Icon.Task />}
    message={
      failure == null ? "Change the data types of channels?" : "Deploy without a check?"
    }
    description={
      failure == null
        ? "These automations and calculations will not start again until you fix them. The ones that run now keep running."
        : "Synnax could not find the automations and calculations that will not start again after this deploy. The ones that run now keep running."
    }
    confirm={{ label: "Deploy", variant: "warning" }}
    onConfirm={() => close(true)}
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

const usePrompt = Modals.createPrompt<true, Check>(Confirm);

const check = async (client: Synnax, tasks: task.Key[]): Promise<Check> => {
  try {
    return await client.arcs.retrieveAffectedPrograms({ tasks });
  } catch (e) {
    return { programs: [], hidden: 0, failure: errors.fromUnknown(e).message };
  }
};

/**
 * @returns a function that checks which programs a deploy of the tasks stops from
 * starting again. When there are any, or when the check fails, it asks the user once
 * for all the tasks. It resolves to false when the user cancels.
 */
export const useConfirmDeploy = (): ((
  client: Synnax,
  tasks: task.Key[],
) => Promise<boolean>) => {
  const prompt = usePrompt();
  return async (client, tasks) => {
    const checked = await check(client, tasks);
    const { programs, hidden, failure } = checked;
    if (programs.length === 0 && hidden === 0 && failure == null) return true;
    return (await prompt(checked)) ?? false;
  };
};
