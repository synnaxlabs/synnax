// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, group } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Select } from "@synnaxlabs/lyra/select";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Channel, Group, Telem } from "@synnaxlabs/pluto";
import { uuid } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { Analytics } from "@/platform/analytics";
import { DescriptionField } from "@/platform/channel/DescriptionField";
import { Modals } from "@/platform/modals";

const path = Channel.formPath;

const INDEX_QUERY: Channel.ListQuery = { where: { isIndex: { eq: true } } };

const FOLDER_QUERY: group.RetrieveMultipleParams = {
  where: { scope: { eq: "channel" } },
};

type Kind = "data" | "index" | "virtual";

/** Selects no folder. As the zero key, it names no group for the select to read. */
const NONE = "";

export interface CreateParams {
  /** The folder that the new channel sits in. Absent, it sits at the top. */
  group?: group.Key;
}

interface FolderSelectProps {
  value: group.Key | undefined;
  onChange: (next: group.Key | undefined) => void;
}

/** Selects the folder of the channel. A folder that it creates sits at the top. */
const FolderSelect = ({ value, onChange }: FolderSelectProps): ReactElement => {
  const canCreate = Access.useCreateGranted(group.TYPE_RESOURCE_ID);
  const promptName = Modals.useRename();
  const { updateAsync: create } = Group.useCreate();
  const createFolder = async (name: string): Promise<void> => {
    const key = uuid.create();
    if (await create({ key, name, scope: "channel" })) onChange(key);
  };
  const handleCreate = (name: string): void => {
    if (name !== "") {
      void createFolder(name);
      return;
    }
    void promptName({
      title: "Folder.Create",
      action: "Create",
      icon: <Icon.Group />,
    }).then(async (next) => {
      if (next != null) await createFolder(next);
    });
  };
  return (
    <Group.SelectSingle
      resourceName="folder"
      value={value ?? NONE}
      onChange={(next: group.Key | null) =>
        onChange(next == null || next === NONE ? undefined : next)
      }
      query={FOLDER_QUERY}
      allowNone
      full="x"
      footer={
        <>
          <Menu.Divider />
          {canCreate && (
            <Select.CreateItem<group.Key, group.Group>
              resourceName="folder"
              onCreate={handleCreate}
            />
          )}
          <Select.Item<group.Key> itemKey={NONE} textValue="No folder">
            <Icon.None />
            No folder
          </Select.Item>
        </>
      }
    />
  );
};

const Create = ({ close, group }: Modals.ContentProps<CreateParams, void>) => {
  const [createMore, setCreateMore] = useState(false);
  const { capture } = Analytics.use();
  const { form, variant, save } = Channel.useForm({
    query: null,
    initialValues: { ...Channel.ZERO_FORM_VALUES, group },
    afterSave: ({ reset, get }) => {
      capture("channel_created", { calculated: false });
      // The next channel goes into the same folder.
      if (createMore)
        reset({ ...Channel.ZERO_FORM_VALUES, group: get(path.group).value });
      else close();
    },
  });
  Modals.useBusy(variant === "loading");
  const isIndex = Form.useFieldValue(path.isIndex, { ctx: form });
  const isVirtual = Form.useFieldValue(path.virtual, { ctx: form });
  const kind: Kind = isIndex ? "index" : isVirtual ? "virtual" : "data";

  const handleKindChange = (next: Kind) => {
    form.set(path.isIndex, next === "index");
    form.set(path.virtual, next === "virtual");
    if (next !== "data") form.set(path.index, 0);
    if (next === "index") form.set(path.dataType, DataType.TIMESTAMP.toString());
    else if (isIndex) form.set(path.dataType, Channel.ZERO_FORM_VALUES.dataType);
  };
  return (
    <Modal.Frame>
      <Modal.Header icon={<Icon.Channel />}>Channel.Create</Modal.Header>
      <Modal.Body>
        <Form.Form<typeof Channel.formSchema> {...form}>
          <Form.Field path={path.name} showLabel={false} padHelpText={false}>
            {(p) => (
              <Input.Text
                autoFocus
                level="h2"
                variant="text"
                placeholder="Channel name"
                aria-label="Channel name"
                {...p}
              />
            )}
          </Form.Field>
          <Flex.Box x gap="large">
            <Input.Item label="Kind">
              {/* Tab reaches each kind and Enter picks it, so the row takes no keys of
                  its own, and the keys of an open picker stay with the picker. */}
              <Select.Buttons<Kind>
                value={kind}
                onChange={handleKindChange}
                keysActive={false}
              >
                <Select.Item itemKey="data">
                  <Icon.Channel />
                  Data
                </Select.Item>
                <Select.Item itemKey="index">
                  <Icon.Time />
                  Index
                </Select.Item>
                <Select.Item itemKey="virtual">
                  <Icon.Virtual />
                  Virtual
                </Select.Item>
              </Select.Buttons>
            </Input.Item>
            <Form.Field path={path.dataType} label="Data type" grow>
              {(p) => <Telem.SelectDataType {...p} disabled={isIndex} full="x" />}
            </Form.Field>
          </Flex.Box>
          <Form.Field path={path.group} label="Folder">
            {({ value, onChange }) => (
              <FolderSelect value={value} onChange={onChange} />
            )}
          </Form.Field>
          <Form.Field path={path.index} label="Index" visible={kind === "data"}>
            {({ value, onChange }) => (
              <Channel.SelectSingle
                value={value}
                onChange={onChange}
                query={INDEX_QUERY}
                allowNone={false}
              />
            )}
          </Form.Field>
          <DescriptionField />
        </Form.Form>
      </Modal.Body>
      <Modal.Footer>
        <Nav.Bar.End align="center" gap="large">
          <Flex.Box x align="center" gap="small">
            <Input.Switch value={createMore} onChange={setCreateMore} />
            <Text.Text color={9}>Create more</Text.Text>
          </Flex.Box>
          <Button.Button
            status={variant}
            variant="filled"
            onClick={() => save()}
            command={Shortcut.SUBMIT_COMMAND}
            shortcut
          >
            Create
          </Button.Button>
        </Nav.Bar.End>
      </Modal.Footer>
    </Modal.Frame>
  );
};

export const useCreateModal = Modals.create(Create);
