// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/channel/EditModal.css";

import { channel, status } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Channel, Telem } from "@synnaxlabs/pluto";
import { useState } from "react";

import { DescriptionInput } from "@/platform/channel/DescriptionField";
import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";

export interface EditModalParams {
  /** The channel that the modal edits, as it is when the modal opens. */
  payload: channel.Payload;
}

/** @returns why the data type of the channel cannot change, or null when it can. */
const dataTypeLock = (payload: channel.Payload): string | null => {
  if (payload.isIndex) return "An index channel always holds timestamps.";
  if (channel.isCalculationReadable(payload))
    return "The calculation sets the data type.";
  return null;
};

/** @returns what the user must know about a change of the data type of the channel. */
const retypeNote = ({ dataType, virtual }: channel.Payload): string => {
  const running = "A running task writes the new type after its next deploy.";
  if (virtual) return running;
  return `Stored samples stay ${Telem.resolveDataTypeName(dataType)}. ${running}`;
};

const Edit = ({ payload, close }: Modals.ContentProps<EditModalParams, void>) => {
  const { key, name } = payload;
  const initialDescription = payload.description ?? "";
  const initialDataType = payload.dataType.toString();
  const [description, setDescription] = useState(initialDescription);
  const [dataType, setDataType] = useState(initialDataType);
  const [error, setError] = useState<string | undefined>(undefined);
  const {
    update,
    variant,
    status: stat,
  } = Channel.useEdit({ afterSuccess: () => close() });
  Modals.useBusy(variant === "loading");
  const lock = dataTypeLock(payload);
  const retyped = dataType !== initialDataType;
  const handleSave = () => {
    const parsed = Channel.descriptionZ.safeParse(description);
    if (!parsed.success) {
      setError(parsed.error.issues[0]?.message);
      return;
    }
    const described = parsed.data !== initialDescription;
    if (!described && !retyped) {
      close();
      return;
    }
    update({
      key,
      description: described ? parsed.data : undefined,
      dataType: retyped ? dataType : undefined,
    });
  };
  return (
    <Modal.Frame className={CSS.BE("channel", "edit-modal")}>
      <Modal.Header icon={<Icon.Channel />}>{`${name}.Edit`}</Modal.Header>
      <Modal.Body>
        <Input.Item
          label="Description"
          helpText={error}
          status={error != null ? "error" : "success"}
          padHelpText
        >
          <DescriptionInput
            autoFocus
            value={description}
            onChange={(next) => {
              setDescription(next);
              setError(undefined);
            }}
          />
        </Input.Item>
        <Input.Item
          label="Data type"
          helpText={lock ?? (retyped ? retypeNote(payload) : undefined)}
          padHelpText
        >
          <Telem.SelectDataType
            value={dataType}
            onChange={setDataType}
            disabled={lock != null}
            full="x"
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

/** Opens a modal that edits the data type and the description of one channel. */
export const useEditModal = Modals.create<EditModalParams>(Edit);
