// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/channel/DescriptionModal.css";

import { type channel, status } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Channel } from "@synnaxlabs/pluto";
import { useState } from "react";

import { DescriptionInput } from "@/platform/channel/DescriptionField";
import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";

export interface DescriptionModalParams {
  /** The channel whose description the modal edits. */
  channelKey: channel.Key;
  /** The name of the channel, for the header. */
  name: string;
  /** The description when the modal opens. */
  initialValue: string;
}

const Description = ({
  channelKey,
  name,
  initialValue,
  close,
}: Modals.ContentProps<DescriptionModalParams, void>) => {
  const [value, setValue] = useState(initialValue);
  const [error, setError] = useState<string | undefined>(undefined);
  const {
    update,
    variant,
    status: stat,
  } = Channel.useSetDescription({ afterSuccess: () => close() });
  Modals.useBusy(variant === "loading");
  const handleSave = () => {
    const description = value.trim();
    const parsed = Channel.descriptionZ.safeParse(description);
    if (!parsed.success) {
      setError(parsed.error.issues[0]?.message);
      return;
    }
    if (description === initialValue) {
      close();
      return;
    }
    update({ key: channelKey, description });
  };
  return (
    <Modal.Frame className={CSS.BE("channel", "description-modal")}>
      <Modal.Header icon={<Icon.Channel />}>{`${name}.Edit description`}</Modal.Header>
      <Modal.Body>
        <Input.Item
          label="Description"
          helpText={error}
          status={error != null ? "error" : "success"}
          padHelpText
        >
          <DescriptionInput
            autoFocus
            value={value}
            onChange={(next) => {
              setValue(next);
              setError(undefined);
            }}
          />
        </Input.Item>
      </Modal.Body>
      <Modal.Footer>
        <Nav.Bar.Start>
          {variant === "error" && <Status.Summary status={stat} center={false} />}
        </Nav.Bar.Start>
        <Nav.Bar.End align="center" gap="large">
          <Button.Button variant="outlined" onClick={() => close()}>
            Cancel
          </Button.Button>
          <Button.Button
            status={status.keepVariants(variant, "loading")}
            variant="filled"
            onClick={handleSave}
            command={Shortcut.SUBMIT_COMMAND}
            shortcut
          >
            Save
          </Button.Button>
        </Nav.Bar.End>
      </Modal.Footer>
    </Modal.Frame>
  );
};

/** Opens a modal that edits the description of one channel. */
export const useDescriptionModal = Modals.create<DescriptionModalParams>(Description);
