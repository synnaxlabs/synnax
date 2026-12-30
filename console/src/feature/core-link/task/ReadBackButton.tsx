// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.
import type { link } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Text } from "@synnaxlabs/lyra/text";
import { TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { StartInput } from "@/feature/core-link/task/StartInput";
import { Modals } from "@/platform/modals";
import { Task } from "@/platform/task";

interface ReadBackParams {
  /** The name of the Core that holds the copies. */
  there: string;
}

const WEEK = TimeSpan.days(7);

const ReadBack = ({
  there,
  close,
}: Modals.ContentProps<ReadBackParams, TimeStamp>): ReactElement => {
  const [from, setFrom] = useState(TimeStamp.ZERO);
  return (
    <Modal.Frame>
      <Modal.Header icon={<Icon.Download />}>Read samples back</Modal.Header>
      <Modal.Body>
        <Flex.Box y gap="large">
          <Text.Text>
            {`Brings back the samples that ${there} has and this Core does not, newest first. This includes samples that were deleted here, if ${there} still has them. Cleanup rules still apply.`}
          </Text.Text>
          <Text.Text>
            {`Where ${there} got only some of the samples, only those come back. You cannot add the full data for that time afterwards.`}
          </Text.Text>
          <Input.Item label="From">
            <StartInput value={from} onChange={setFrom} ago={WEEK} />
          </Input.Item>
        </Flex.Box>
      </Modal.Body>
      <Modal.Footer>
        <Nav.Bar.End x align="center">
          <Button.Button
            variant="outlined"
            onClick={() => close()}
            shortcut={Shortcut.CANCEL_COMMAND}
          >
            Cancel
          </Button.Button>
          <Button.Button
            variant="filled"
            onClick={() => close(from)}
            command={Shortcut.SUBMIT_COMMAND}
            shortcut
          >
            Read back
          </Button.Button>
        </Nav.Bar.End>
      </Modal.Footer>
    </Modal.Frame>
  );
};

const useModal = Modals.createPrompt<TimeStamp, ReadBackParams>(ReadBack);

const COMMAND = "read_back";
const TIMEOUT = TimeSpan.seconds(10);

/** Props for {@link ReadBackButton}. */
export interface ReadBackButtonProps extends ReadBackParams {
  /** The samples that the task reads back now, or none. */
  asked?: TimeRange;
}

/**
 * Brings back the samples that this Core lost and the other Core still has, or stops
 * that. Absent while the task is stopped, which reads nothing, and for a person who
 * cannot edit the task.
 */
export const ReadBackButton = ({
  there,
  asked,
}: ReadBackButtonProps): ReactElement | null => {
  const prompt = useModal();
  const command = Task.useCommand(COMMAND, "Failed to read samples back", TIMEOUT);
  const send = ({ timeRange }: link.copy.ReadBackArgs): void => command({ timeRange });
  const isPreview = Task.useIsPreview();
  if (!Task.useIsRunning() || isPreview) return null;
  if (asked != null)
    return (
      <Button.Button variant="outlined" onClick={() => send({})}>
        <Icon.Close />
        Stop reading back
      </Button.Button>
    );
  const handleClick = async (): Promise<void> => {
    const from = await prompt({ there });
    if (from != null) send({ timeRange: new TimeRange(from, TimeStamp.MAX) });
  };
  return (
    <Button.Button variant="outlined" onClick={() => void handleClick()}>
      <Icon.Download />
      Read samples back
    </Button.Button>
  );
};
