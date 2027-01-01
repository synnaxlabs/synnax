// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { text } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { uuid } from "@synnaxlabs/x";
import type { ReactElement, ReactNode } from "react";

import { Access } from "@/access";
import { Item } from "@/item";
import { Synnax } from "@/synnax";
import { Editor } from "@/text/Editor";
import { ColorField, SizeField, WeightField } from "@/text/Fields";
import {
  createFormPath,
  type createFormSchema,
  formPath,
  useCreateForm,
  useResult,
} from "@/text/queries";

interface FieldsProps
  extends
    Pick<Item.ViewProps, "note" | "footer">,
    Pick<Item.NameFieldProps, "onEnter"> {}

const FIELD_PROPS = { showLabel: false, padHelpText: false, size: "small" } as const;

const Fields = ({ onEnter, ...rest }: FieldsProps): ReactElement => (
  <Item.View {...rest}>
    <Item.NameField path={formPath.name} onEnter={onEnter} />
    <Item.Field label="Size">
      <SizeField {...FIELD_PROPS} grow />
    </Item.Field>
    <Item.Field label="Weight">
      <WeightField {...FIELD_PROPS} />
    </Item.Field>
    <Item.Field label="Color">
      <ColorField {...FIELD_PROPS} />
    </Item.Field>
  </Item.View>
);

interface EditViewProps {
  itemKey: text.Key;
}

/** Edits a text style from a view of the picker. Each edit saves at once. */
const EditView = ({ itemKey }: EditViewProps): ReactElement => {
  const uses = useResult({ key: itemKey, includeUses: true }).data?.uses?.length ?? 0;
  return (
    <Editor itemKey={itemKey}>
      <Fields note={uses > 0 ? `Used by ${uses}` : undefined} />
    </Editor>
  );
};

/**
 * The context menu of a style in a picker. Its Edit item opens the editor of the style
 * in place of the list.
 */
export const OptionMenu = ({
  keys: [key],
}: Menu.ContextMenuMenuProps): ReactElement => {
  const { open } = Dialog.useViews();
  return (
    <Menu.Menu gap="small">
      <Menu.Item
        itemKey="edit"
        onClick={() => open("Edit style", <EditView itemKey={key} />)}
      >
        <Icon.Edit />
        Edit
      </Menu.Item>
    </Menu.Menu>
  );
};

/**
 * @returns whether the style with the key opens {@link OptionMenu}: only when the user
 * can update it.
 */
export const useHasOptionMenu = (): ((key: text.Key) => boolean) => {
  const client = Synnax.use();
  return (key) => Access.updateGranted({ client, id: text.resourceID(key) });
};

/** The size and the weight that a new style starts from. */
export type Draft = Pick<text.Style, "size" | "weight">;

interface CreateViewProps {
  draft: Draft;
  onCreate: (key: text.Key) => void;
}

/** Creates a text style from a view of the picker. Nothing exists before Create. */
const CreateView = ({ draft, onCreate }: CreateViewProps): ReactElement => {
  const { back } = Dialog.useViews();
  const { form, save, variant } = useCreateForm({
    query: null,
    initialValues: { handle: "", name: "", ...draft },
    beforeSave: async ({ set }) => {
      set(createFormPath.key, uuid.create());
      return true;
    },
    afterSave: ({ value }) => {
      const { key } = value();
      if (key != null) back(() => onCreate(key));
    },
  });
  const creating = variant === "loading";
  const handleCreate = (): void => {
    if (!creating) save();
  };
  return (
    <Form.Form<typeof createFormSchema> {...form}>
      <Fields
        onEnter={handleCreate}
        footer={
          <Button.Button
            variant="filled"
            size="small"
            status={creating ? "loading" : undefined}
            onClick={handleCreate}
          >
            Create
          </Button.Button>
        }
      />
    </Form.Form>
  );
};

export interface CreateItemProps extends CreateViewProps {
  children: ReactNode;
}

/**
 * Opens a view that creates a text style. It shows nothing to a user who cannot create
 * one.
 */
export const CreateItem = ({
  children,
  ...rest
}: CreateItemProps): ReactElement | null => {
  const { open } = Dialog.useViews();
  if (!Access.useCreateGranted(text.TYPE_RESOURCE_ID)) return null;
  return (
    <Button.CreateListItem
      size="small"
      onClick={(e) => open("New style", <CreateView {...rest} />, e.currentTarget)}
    >
      {children}
    </Button.CreateListItem>
  );
};
