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
import type { ReactElement } from "react";

import { Channel } from "@/platform/channel";
import { Modals } from "@/platform/modals";

const Confirm = ({
  close,
  programs,
  hidden,
}: Modals.ContentProps<arc.AffectedPrograms, true>): ReactElement => (
  <Modals.ConfirmLayout
    title="Task.Deploy"
    icon={<Icon.Task />}
    message="Change the data types of channels?"
    description="These automations and calculations will not start again until you fix them. The ones that run now keep running."
    confirm={{ label: "Deploy", variant: "warning" }}
    onConfirm={() => close(true)}
    onCancel={() => close()}
  >
    <Channel.AffectedPrograms programs={programs} hidden={hidden} />
  </Modals.ConfirmLayout>
);

const usePrompt = Modals.createPrompt<true, arc.AffectedPrograms>(Confirm);

/**
 * @returns a function that checks which programs a deploy of the tasks stops from
 * starting again. When there are any, it asks the user once for all the tasks. It
 * resolves to false when the user cancels.
 */
export const useConfirmDeploy = (): ((
  client: Synnax,
  tasks: task.Key[],
) => Promise<boolean>) => {
  const prompt = usePrompt();
  return async (client, tasks) => {
    const affected = await client.arcs.retrieveAffectedPrograms({ tasks });
    if (affected.programs.length === 0 && affected.hidden === 0) return true;
    return (await prompt(affected)) ?? false;
  };
};
