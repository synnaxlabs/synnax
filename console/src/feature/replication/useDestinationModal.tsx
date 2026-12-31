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
import { Modal } from "@synnaxlabs/lyra/modal";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import {
  change,
  DEFAULT_DESTINATION,
  type Destination,
  pairOf,
  useStore,
} from "@/feature/replication/store";
import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";

export interface DestinationParams {
  from: string;
  to: string;
}

const Content = ({
  from,
  to,
}: Modals.ContentProps<DestinationParams, void>): ReactElement => {
  const { destinations } = useStore();
  const pair = pairOf(from, to);
  const value = destinations[pair] ?? DEFAULT_DESTINATION;
  const set = (next: Partial<Destination>): void =>
    change({
      destinations: { ...destinations, [pair]: { ...value, ...next } },
    });
  return (
    <Modal.Frame className={CSS.B("replication-destination")}>
      <Modal.Header icon={<Icon.Sync />}>{`From ${from} to ${to}`}</Modal.Header>
      <Modal.Body>
        <Flex.Box y gap="huge" className={CSS.BE("replication", "form")}>
          <Text.Text color={9}>
            Applies to every policy from {from} to {to}.
          </Text.Text>
          <Flex.Box y gap="small">
            <Text.Text color={10}>Copy data from</Text.Text>
            <Select.Simple<Destination["start"]>
              resourceName="time"
              searchHidden
              allowNone={false}
              variant="floating"
              value={value.start}
              onChange={(start: Destination["start"]) => set({ start })}
            >
              <Select.Item itemKey="all">The start of all data</Select.Item>
              <Select.Item itemKey="year">A year ago</Select.Item>
              <Select.Item itemKey="now">Now on</Select.Item>
            </Select.Simple>
          </Flex.Box>
          <Flex.Box y gap="small">
            <Text.Text color={10}>When a person deletes data on {from}</Text.Text>
            <Select.Simple<string>
              resourceName="answer"
              searchHidden
              allowNone={false}
              variant="floating"
              value={value.keepDeleted ? "keep" : "delete"}
              onChange={(v: string) => set({ keepDeleted: v === "keep" })}
            >
              <Select.Item itemKey="delete">Delete the copy on {to} too</Select.Item>
              <Select.Item itemKey="keep">Keep the copy on {to}</Select.Item>
            </Select.Simple>
          </Flex.Box>
        </Flex.Box>
      </Modal.Body>
    </Modal.Frame>
  );
};

/** Opens what holds for all that one Core sends to another. */
export const useDestinationModal = Modals.create<DestinationParams>(Content);
