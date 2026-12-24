// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { group } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Select } from "@synnaxlabs/lyra/select";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Text } from "@synnaxlabs/lyra/text";
import { Channel } from "@synnaxlabs/pluto";
import { DataType } from "@synnaxlabs/x";
import { useState } from "react";

import { Analytics } from "@/platform/analytics";
import { DescriptionField } from "@/platform/channel/DescriptionField";
import { FolderSelect } from "@/platform/channel/FolderSelect";
import { SelectDataType } from "@/platform/channel/SelectDataType";
import { Modals } from "@/platform/modals";

const path = Channel.formPath;

type Kind = "data" | "virtual";

export interface CreateParams {
  /** The folder that the new channel sits in. Absent, it sits at the top. */
  group?: group.Key;
}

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
  const isVirtual = Form.useFieldValue(path.virtual, { ctx: form });
  const handleKindChange = (kind: Kind) => {
    const virtual = kind === "virtual";
    // A data channel cannot hold video, so the data type goes back to the default.
    if (!virtual && DataType.VIDEO.equals(form.get(path.dataType).value))
      form.set(path.dataType, Channel.ZERO_FORM_VALUES.dataType);
    form.set(path.virtual, virtual);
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
                value={isVirtual ? "virtual" : "data"}
                onChange={handleKindChange}
                keysActive={false}
              >
                <Select.Item itemKey="data">
                  <Icon.Channel />
                  Data
                </Select.Item>
                <Select.Item itemKey="virtual">
                  <Icon.Virtual />
                  Virtual
                </Select.Item>
              </Select.Buttons>
            </Input.Item>
            <Form.Field path={path.dataType} label="Data type" grow>
              {(p) => <SelectDataType {...p} virtual={isVirtual} />}
            </Form.Field>
          </Flex.Box>
          <Form.Field path={path.group} label="Folder">
            {({ value, onChange }) => (
              <FolderSelect value={value} onChange={onChange} />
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
