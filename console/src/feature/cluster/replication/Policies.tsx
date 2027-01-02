// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/cluster/replication/Policies.css";

import { replication } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { stopPropagation } from "@synnaxlabs/lyra/util";
import { Access } from "@synnaxlabs/pluto";
import { location, primitive } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { CoresProvider, useCores } from "@/feature/cluster/replication/Cores";
import { detailText } from "@/feature/cluster/replication/Detail";
import {
  createLines,
  isBroken,
  type Line,
  missingTexts,
  stateText,
} from "@/feature/cluster/replication/lines";
import { usePolicyDialog } from "@/feature/cluster/replication/PolicyDialog";
import { Collection } from "@/platform/collection";
import { ContextMenu } from "@/platform/context-menu";
import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";

const B = "cluster-replication";

const COLUMNS: List.Column[] = [
  { name: "Channels", width: "minmax(30rem, 1fr)" },
  { name: "From", width: "22rem" },
  { name: "To", width: "18rem" },
  { name: "Detail", width: "20rem" },
  { name: "Status", width: "30rem", field: true },
  Collection.MENU_COLUMN,
];

const POPOVER_LOCATION = {
  targetCorner: location.BOTTOM_RIGHT,
  dialogCorner: location.TOP_RIGHT,
};

const parseDetails = (details: unknown): replication.policy.Details | undefined =>
  replication.policy.detailsZ.safeParse(details).data;

const StateButton = (props: Button.ButtonProps): ReactElement => {
  const { triggerRef } = Dialog.useContext();
  return (
    <Button.Button
      ref={triggerRef}
      variant="text"
      textColor={9}
      className={CSS.BE(B, "more")}
      onDoubleClick={stopPropagation}
      {...props}
    />
  );
};

interface StateProps {
  line: Line;
  anchor: HTMLElement | null;
}

/** The state of a policy. It opens what each Core says, when there is more to say. */
const State = ({ line, anchor }: StateProps): ReactElement => {
  const { frame, trigger, dialog } = Dialog.useHoverOpen();
  const { senders } = line;
  const text = stateText(line);
  const level = senders.some(isBroken) ? "error" : undefined;
  if (senders.length === 0 || (senders.length === 1 && senders[0].description == null))
    return (
      <Text.Text
        color={9}
        status={level}
        overflow="fade"
        className={CSS.BE(B, "state")}
      >
        {text}
      </Text.Text>
    );
  return (
    <Dialog.Frame anchor={anchor} {...frame} location={POPOVER_LOCATION}>
      <StateButton {...trigger}>
        <Text.Text color={9} status={level} overflow="fade">
          {text}
        </Text.Text>
      </StateButton>
      <Dialog.Dialog
        aria-label="Status of each Core"
        background={1}
        rounded="medium"
        className={CSS.BE(B, "states")}
        {...dialog}
        onClick={stopPropagation}
      >
        {senders.map(({ cluster, name, level, message, description }) => (
          <Flex.Box key={cluster} y gap="tiny">
            <Flex.Box x justify="between" gap="large">
              <Text.Text overflow="fade">{name}</Text.Text>
              <Text.Text
                color={9}
                status={isBroken({ level }) ? "error" : undefined}
                className={CSS.BE(B, "message")}
              >
                {message}
              </Text.Text>
            </Flex.Box>
            {primitive.isNonZero(description) && (
              <Status.Description level="small" color={9}>
                {description}
              </Status.Description>
            )}
          </Flex.Box>
        ))}
      </Dialog.Dialog>
    </Dialog.Frame>
  );
};

interface ItemProps extends List.ItemProps<string> {
  onEdit: (line: Line) => void;
}

const Item = ({ onEdit, ...props }: ItemProps): ReactElement | null => {
  const line = List.useItem<string, Line>(props.itemKey);
  const [element, setElement] = useState<HTMLElement | null>(null);
  const itemClass = Collection.useItemClass(props.itemKey);
  if (line == null) return null;
  const { title, beside, from, to, policy, isOfChannels } = line;
  return (
    <Select.Item<string>
      {...props}
      ref={setElement}
      checkable
      align="center"
      aria-label={`${title} to ${to.name}`}
      onActivate={() => onEdit(line)}
      className={itemClass}
    >
      <List.Cells>
        <List.Cell>
          <Flex.Box x align="center" gap="small" className={CSS.BE(B, "name")}>
            <span className={CSS.BE(B, "icon")}>
              {isOfChannels ? <Icon.Channel /> : <Icon.Group />}
            </span>
            <Text.Text overflow="fade">{title}</Text.Text>
            {beside !== "" && (
              <Text.Text level="small" color={9} overflow="fade">
                {beside}
              </Text.Text>
            )}
          </Flex.Box>
        </List.Cell>
        <List.Cell>
          <Text.Text overflow="fade">{from}</Text.Text>
        </List.Cell>
        <List.Cell>
          <Text.Text overflow="fade">{to.name}</Text.Text>
        </List.Cell>
        <List.Cell>
          <Text.Text overflow="fade">{detailText(policy.samples)}</Text.Text>
        </List.Cell>
        <List.Cell>
          <State line={line} anchor={element} />
        </List.Cell>
        <List.Cell>
          <Collection.MenuButton name={title} />
        </List.Cell>
      </List.Cells>
    </Select.Item>
  );
};

interface PoliciesMenuProps extends Menu.ContextMenuMenuProps {
  lines: readonly Line[];
  onEdit: (line: Line) => void;
}

const PoliciesMenu = ({ keys, lines, onEdit }: PoliciesMenuProps): ReactElement => {
  const cores = useCores();
  const chosen = lines.filter(({ key }) => keys.includes(key));
  const canDelete = Access.useDeleteGranted(replication.policy.TYPE_RESOURCE_ID);
  const handleError = Status.useErrorHandler();
  const confirm = Modals.useConfirmDelete({
    type: "Policy",
    icon: <Icon.Sync />,
    description: "The samples that are already copied stay.",
  });
  const handleDelete = (): void =>
    handleError(
      async () => {
        const isSure = await confirm(
          chosen.map(({ title, to }) => ({
            name: `the policy that copies ${title} to ${to.name}`,
          })),
        );
        if (!isSure) return;
        const byCore = Map.groupBy(chosen, ({ to }) => to.cluster);
        await Promise.all(
          [...byCore].map(async ([cluster, lines]) => {
            const core = cores.find((c) => c.cluster === cluster && c.client != null);
            if (core?.client == null)
              throw new Error(`${lines[0].to.name} is not connected`);
            await core.client.replication.policies.delete(
              lines.map(({ policy }) => policy.key),
            );
          }),
        );
      },
      `Failed to delete ${chosen.length === 1 ? "policy" : "policies"}`,
    );
  return (
    <ContextMenu.Menu>
      {chosen.length === 1 && (
        <Menu.Item itemKey="edit" onClick={() => onEdit(chosen[0])}>
          <Icon.Edit />
          Edit policy
        </Menu.Item>
      )}
      <Menu.Divider />
      {chosen.length > 0 && canDelete && (
        <ContextMenu.DeleteItem onClick={handleDelete} />
      )}
      <Menu.Divider />
      <ContextMenu.ReloadConsoleItem />
    </ContextMenu.Menu>
  );
};

const textsOf = ({
  title,
  names,
  beside,
  from,
  to,
}: Line): readonly [string, ...string[]] => [title, ...names, beside, from, to.name];

const PoliciesTable = (): ReactElement => {
  const cores = useCores();
  const lines = createLines({ cores, parse: parseDetails });
  const list = List.useStaticData<string, Line>({ data: lines, texts: textsOf });
  const canCreate = Access.useCreateGranted(replication.policy.TYPE_RESOURCE_ID);
  const openDialog = usePolicyDialog();
  const handleEdit = ({ policy, to }: Line): void =>
    openDialog({ policy, to: to.cluster });
  const missing = missingTexts(cores);
  const [here, ...linked] = cores;
  return (
    <Flex.Box y gap="medium">
      <Collection.Table<string, Line>
        list={{ ...list, answered: here.reading != null || here.reason != null }}
        columns={COLUMNS}
        noun="policies"
        menu={(props) => <PoliciesMenu {...props} lines={lines} onEdit={handleEdit} />}
        createLabel={canCreate && linked.length > 0 ? "Create policy" : undefined}
        onCreate={() => openDialog({})}
      >
        {({ key, ...p }) => <Item key={key} {...p} onEdit={handleEdit} />}
      </Collection.Table>
      {missing.map((text) => (
        <Text.Text key={text} level="small" color={9}>
          {text}
        </Text.Text>
      ))}
    </Flex.Box>
  );
};

/** Lists the policies that say what each Core keeps a copy of. */
export const Policies = (): ReactElement => (
  <CoresProvider>
    <PoliciesTable />
  </CoresProvider>
);
