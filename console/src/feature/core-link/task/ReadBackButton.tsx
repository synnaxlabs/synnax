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
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { StartInput } from "@/feature/core-link/task/StartInput";
import { Modals } from "@/platform/modals";
import { Task } from "@/platform/task";

interface ReadBackParams {
  /** The name of the Core that holds the copies. */
  there: string;
  /** Whether that Core holds only some of the samples of a channel. */
  thinned: boolean;
}

const ReadBack = ({
  there,
  thinned,
  close,
}: Modals.ContentProps<ReadBackParams, TimeStamp>): ReactElement => {
  const [from, setFrom] = useState(TimeStamp.ZERO);
  return (
    <Modal.Frame>
      <Modal.Header icon={<Icon.Download />}>Read samples back</Modal.Header>
      <Modal.Body>
        <Flex.Box y gap="large">
          <Text.Text>
            {`Brings back the samples that ${there} has and this Core does not, newest first. Samples that were deleted here come back too. Cleanup rules still apply.`}
          </Text.Text>
          {thinned && (
            <Status.Summary
              variant="warning"
              message={`${there} has only some of the samples of some channels`}
              description="Once they are back, you cannot add the full data for that time. If you have the full data somewhere else, bring it back first."
              center={false}
            />
          )}
          <Input.Item label="From">
            <StartInput value={from} onChange={setFrom} />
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
 * that. Absent while the task is stopped, which reads nothing.
 */
export const ReadBackButton = ({
  there,
  thinned,
  asked,
}: ReadBackButtonProps): ReactElement | null => {
  const prompt = useModal();
  const command = Task.useCommand(COMMAND, "Failed to read samples back", TIMEOUT);
  const send = ({ timeRange }: link.copy.ReadBackArgs): void => command({ timeRange });
  if (!Task.useIsRunning()) return null;
  if (asked != null)
    return (
      <Button.Button variant="outlined" onClick={() => send({})}>
        <Icon.Close />
        Stop reading back
      </Button.Button>
    );
  const handleClick = async (): Promise<void> => {
    const from = await prompt({ there, thinned });
    if (from != null) send({ timeRange: new TimeRange(from, TimeStamp.MAX) });
  };
  return (
    <Button.Button variant="outlined" onClick={() => void handleClick()}>
      <Icon.Download />
      Read samples back
    </Button.Button>
  );
};
