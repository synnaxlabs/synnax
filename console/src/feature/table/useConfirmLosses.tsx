// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { Table } from "@synnaxlabs/pluto";
import { deep, strings } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Modals } from "@/platform/modals";

/** The words that a confirm asks with. */
interface Words {
  title: string;
  message: string;
  description: string;
  /** The label of the button that lets the cells lose their content. */
  confirm: string;
}

interface ConfirmParams {
  losses: Table.Drop.Loss[];
  words: Words;
}

// Cells that lose the same content share a line, so a whole column stays short.
const linesOf = (losses: Table.Drop.Loss[]): string[] =>
  [...Map.groupBy(losses, ({ lost }) => strings.naturalLanguageJoin(lost))].map(
    ([lost, cells]) => {
      if (cells.length > 1) return `${cells.length} cells lose their ${lost}.`;
      const [{ x, y }] = cells;
      return `Cell ${Table.getCellColumn(x)}${y + 1} loses its ${lost}.`;
    },
  );

const Confirm = ({
  close,
  losses,
  words: { title, message, description, confirm },
}: Modals.ContentProps<ConfirmParams, boolean>): ReactElement => (
  <Modals.ConfirmLayout
    title={title}
    icon={<Icon.Table />}
    message={message}
    description={description}
    confirm={{ label: confirm, variant: "warning" }}
    onConfirm={() => close(true)}
    onCancel={() => close(false)}
  >
    <Flex.Box y gap="tiny">
      {linesOf(losses).map((line) => (
        <Text.Text key={line} level="small" color={9}>
          {line}
        </Text.Text>
      ))}
    </Flex.Box>
  </Modals.ConfirmLayout>
);

const usePrompt = Modals.createPrompt<boolean, ConfirmParams>(Confirm);

const useConfirm = (words: Words): Table.Drop.ConfirmLosses => {
  const prompt = usePrompt();
  return async (read) => {
    let losses = read();
    while (losses.length > 0) {
      if ((await prompt({ losses, words })) !== true) return false;
      const now = read();
      if (deep.equal(losses, now)) return true;
      losses = now;
    }
    return true;
  };
};

const CHANGE: Words = {
  title: "Table.Cell.Change",
  message: "Change the cell type?",
  description: "The change removes the content that the new type lacks.",
  confirm: "Change",
};

/** @returns a function that asks before a change of type removes content of cells. */
export const useConfirmChange = (): Table.Drop.ConfirmLosses => useConfirm(CHANGE);

const REPLACE: Words = {
  title: "Table.Cell.Replace",
  message: "Replace cell content?",
  description: "The channels take the place of the content.",
  confirm: "Replace",
};

/** @returns a function that asks before dropped channels replace content of cells. */
export const useConfirmReplace = (): Table.Drop.ConfirmLosses => useConfirm(REPLACE);
