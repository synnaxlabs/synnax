// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/channel/EditModal.css";

import { channel, impact, PathError, status } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Channel, Telem } from "@synnaxlabs/pluto";
import { DataType } from "@synnaxlabs/x";
import { useRef, useState } from "react";

import { DescriptionInput } from "@/platform/channel/DescriptionField";
import { CSS } from "@/platform/css";
import { Impact } from "@/platform/impact";
import { Modals } from "@/platform/modals";

export interface EditModalParams {
  /** The channel that the modal edits, as it is when the modal opens. */
  payload: channel.Payload;
}

/** @returns why the data type of the channel cannot change, or null when it can. */
const dataTypeLock = (payload: channel.Payload): string | null => {
  if (payload.isIndex) return "An index channel always holds timestamps.";
  if (payload.calculated) return "The calculation sets the data type.";
  return null;
};

/** @returns what the user must know about a change of the data type of the channel. */
const retypeNote = ({ virtual }: channel.Payload): string => {
  const running = "A running task writes the new type after its next deploy.";
  return virtual ? running : `Stored samples keep their data type. ${running}`;
};

type Field = "name" | "description" | "dataType";

const FIELDS: Record<string, Field> = {
  name: "name",
  description: "description",
  data_type: "dataType",
};

const FIELD_LABELS: Record<Field, string> = {
  name: "Name",
  description: "Description",
  dataType: "Data type",
};

/**
 * @returns the field that shows a value that the Core refused, with the text that the
 * form of a new channel shows there, or null when error names no field.
 */
const refusedField = (error: unknown): [Field, string] | null => {
  if (!PathError.matchExact(error)) return null;
  // The path of a rename starts with the place of the channel in the request.
  const field = FIELDS[error.path.at(-1) ?? ""];
  return field == null
    ? null
    : [field, `${FIELD_LABELS[field]} ${error.error.message}`];
};

const Edit = ({ payload, close }: Modals.ContentProps<EditModalParams, void>) => {
  const { key } = payload;
  const initialDescription = payload.description ?? "";
  const initialDataType = payload.dataType.toString();
  const [name, setName] = useState(payload.name);
  const [description, setDescription] = useState(initialDescription);
  const [dataType, setDataType] = useState(initialDataType);
  const [errors, setErrors] = useState<Partial<Record<Field, string>>>({});
  const nameRef = useRef<HTMLInputElement>(null);
  const planRename = Impact.useDialog();
  const handleError = Status.useErrorHandler();
  const {
    update,
    variant,
    status: stat,
  } = Channel.useEdit({ afterSuccess: () => close() });
  Modals.useBusy(variant === "loading");
  const lock = dataTypeLock(payload);
  const retyped = dataType !== initialDataType;
  const clearError = (field: Field) =>
    setErrors((prev) => ({ ...prev, [field]: undefined }));
  const handleSave = () => {
    const parsedName = channel.nameZ.safeParse(name);
    const parsed = Channel.descriptionZ.safeParse(description);
    if (!parsedName.success || !parsed.success) {
      setErrors({
        name: parsedName.error?.issues[0]?.message,
        description: parsed.error?.issues[0]?.message,
      });
      if (!parsedName.success) nameRef.current?.focus();
      return;
    }
    const edits = {
      description: parsed.data !== initialDescription ? parsed.data : undefined,
      dataType: retyped ? new DataType(dataType) : undefined,
    };
    if (name !== payload.name) {
      handleError(async () => {
        let nameRefused = false;
        const applied = await planRename({
          change: impact.renameChannel(key, name, edits),
          names: [payload.name],
          onRefused: (error) => {
            const refused = refusedField(error);
            if (refused == null) return false;
            const [field, message] = refused;
            setErrors({ [field]: message });
            nameRefused = field === "name";
            return true;
          },
        });
        if (applied != null) close();
        // The plan dialog keeps focus off this one until it closes.
        else if (nameRefused) nameRef.current?.focus();
      }, `Failed to update ${payload.name}`);
      return;
    }
    if (edits.description == null && edits.dataType == null) {
      close();
      return;
    }
    update({ key, ...edits, dataType: edits.dataType?.toString() });
  };
  return (
    <Modal.Frame className={CSS.BE("channel", "edit-modal")}>
      <Modal.Header icon={<Icon.Channel />}>{`${payload.name}.Edit`}</Modal.Header>
      <Modal.Body>
        <Input.Item
          helpText={errors.name}
          status={errors.name != null ? "error" : "success"}
        >
          <Input.Text
            ref={nameRef}
            autoFocus
            level="h2"
            variant="text"
            placeholder="Channel name"
            aria-label="Channel name"
            value={name}
            onChange={(next) => {
              setName(next);
              clearError("name");
            }}
          />
        </Input.Item>
        <Input.Item
          label="Description"
          helpText={errors.description}
          status={errors.description != null ? "error" : "success"}
          padHelpText
        >
          <DescriptionInput
            value={description}
            onChange={(next) => {
              setDescription(next);
              clearError("description");
            }}
          />
        </Input.Item>
        <Input.Item
          label="Data type"
          helpText={
            errors.dataType ?? lock ?? (retyped ? retypeNote(payload) : undefined)
          }
          status={errors.dataType != null ? "error" : undefined}
          padHelpText
        >
          <Telem.SelectDataType
            value={dataType}
            onChange={(next: string) => {
              setDataType(next);
              clearError("dataType");
            }}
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

/** Opens a modal that edits the name, description, and data type of a channel. */
export const useEditModal = Modals.create<EditModalParams>(Edit);
