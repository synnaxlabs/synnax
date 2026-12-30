// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import type { Table } from "@synnaxlabs/pluto";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Losses } from "@/feature/table/useConfirmLosses";
import { Modals } from "@/platform/modals";

type Choice = NonNullable<Awaited<ReturnType<Table.ChooseList>>>;

interface ChooseParams extends Pick<Table.NameList, "count"> {
  /** The content that cells lose when the names go in as channels. */
  losses: Table.Loss[];
}

const Choose = ({
  close,
  count,
  losses,
}: Modals.ContentProps<ChooseParams, Choice>): ReactElement => (
  <Modals.ConfirmLayout
    title="Table.Paste"
    icon={<Icon.Table />}
    message={`Paste ${count} channels?`}
    description="Each line names a channel. Paste them as cells with live values, or keep the names as text."
    alternative={{ label: "Text", onClick: () => close("text") }}
    confirm={{
      label: "Channels",
      variant: losses.length > 0 ? "warning" : "success",
    }}
    onConfirm={() => close("channels")}
    onCancel={() => close()}
  >
    {losses.length > 0 && <Losses losses={losses} />}
  </Modals.ConfirmLayout>
);

const usePrompt = Modals.createPrompt<Choice, ChooseParams>(Choose);

/** @returns a function that asks how a pasted list of channel names goes in a table. */
export const useChooseList = (): Table.ChooseList => {
  const prompt = usePrompt();
  return async ({ count, read }) => {
    let losses: Table.Loss[];
    let now = read();
    let choice: Awaited<ReturnType<typeof prompt>>;
    // Another person can edit the table while the question is open.
    do {
      losses = now;
      choice = await prompt({ count, losses });
      now = read();
    } while (choice === "channels" && !deep.equal(losses, now));
    return choice;
  };
};
