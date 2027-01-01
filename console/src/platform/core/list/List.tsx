// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/core/list/List.css";

import { connection } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Header } from "@synnaxlabs/lyra/header";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { Input } from "@synnaxlabs/lyra/input";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { url } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { Clipboard } from "@/platform/clipboard";
import { ContextMenu } from "@/platform/context-menu";
import { Item, nameID } from "@/platform/core/list/Item";
import { ProxyFailure } from "@/platform/core/list/ProxyFailure";
import { useConnectModal } from "@/platform/core/useConnectModal";
import { CSS } from "@/platform/css";
import { Empty } from "@/platform/empty";
import { Link } from "@/platform/link";
import { Modals } from "@/platform/modals";
import { Trust } from "@/platform/trust";
import { Session } from "@/session";

export interface ListProps
  extends Input.Control<string | undefined>, Omit<Flex.BoxProps, "onChange"> {}

export const List = ({ value, onChange, ...rest }: ListProps): ReactElement => {
  const menuProps = Menu.useContextMenu();
  const dispatch = Session.useDispatch();
  const cores = Session.Core.useSelectMany();
  const [testing, setTesting] = useState<string | null>(null);
  const addStatus = Status.useAdder();
  const handleLink = Link.useCopyToClipboard();
  const copy = Clipboard.useCopy();
  const openConnect = useConnectModal();
  const keys = Session.Core.useSelectOrder();

  const confirm = Modals.useConfirm();
  const handleRemove = async (key: string): Promise<void> => {
    const confirmed = await confirm({
      message: `Are you sure you want to remove ${cores.find((c) => c.key === key)?.name}?`,
      description:
        "This Console forgets the address of the Core, and you must log in again if you add it back. The Core keeps its data.",
      confirm: { variant: "error", label: "Remove" },
      title: "Core.Remove",
      icon: <Icon.Core />,
    });
    if (confirmed !== true) return;
    if (key === value) onChange(keys.find((k) => k !== key));
    dispatch(Session.Core.remove(key));
  };

  const handleRename = (key: string): void => Text.edit(nameID(key));

  const handleCopyAddress = (key: string): void => {
    const core = cores.find((c) => c.key === key);
    if (core == null) return;
    copy(url.formatAddress(core.host, core.port), "Core address", core.name);
  };

  const handleRetest = async (key: string): Promise<void> => {
    const core = cores.find((c) => c.key === key);
    if (core == null) return;
    setTesting(key);
    let status: connection.Status =
      Session.Core.proxyStatusOf(core) ??
      (await connection.check({
        ...Session.Core.reachParamsOf(core),
        name: core.name,
      }));
    if (status.variant === "error" && status.details.reason === "unreachable")
      status = Trust.statusOf(core, await Trust.retrieve(core)) ?? status;
    setTesting(null);
    if (status.variant === "success")
      addStatus({ variant: "success", name: core.name, message: "Connected to Core" });
    else
      addStatus({
        variant: "error",
        name: core.name,
        message: status.message,
        description: status.description,
      });
  };

  const handleEdit = (key: string): void => {
    openConnect({ coreKey: key });
  };

  const contextMenu = ({ keys: [key] }: Menu.ContextMenuMenuProps): ReactElement => {
    if (key == null)
      return (
        <ContextMenu.Menu>
          <ContextMenu.ReloadConsoleItem />
        </ContextMenu.Menu>
      );

    return (
      <ContextMenu.Menu>
        <ContextMenu.RenameItem onClick={() => handleRename(key)} />
        <Menu.Item itemKey="edit" onClick={() => handleEdit(key)}>
          <Icon.Edit />
          Edit
        </Menu.Item>
        <Menu.Divider />
        <Menu.Item itemKey="retest" onClick={() => void handleRetest(key)}>
          <Icon.Refresh />
          Refresh connection
        </Menu.Item>
        <Menu.Divider />
        <Menu.Item itemKey="copyAddress" onClick={() => handleCopyAddress(key)}>
          <Icon.Copy />
          Copy address
        </Menu.Item>
        <Link.CopyContextMenuItem
          onClick={() => {
            const core = cores.find((c) => c.key === key);
            if (core == null) return;
            handleLink({ core, name: core.name });
          }}
        />
        <Menu.Divider />
        <Menu.Item itemKey="remove" onClick={() => void handleRemove(key)}>
          <Icon.Delete />
          Remove
        </Menu.Item>
        <Menu.Divider />
        <ContextMenu.ReloadConsoleItem />
      </ContextMenu.Menu>
    );
  };

  return (
    <Select.Frame data={keys} value={value} onChange={onChange} itemHeight={54}>
      <Flex.Box y bordered grow empty {...rest}>
        <Menu.ContextMenu menu={contextMenu} {...menuProps} />
        <Header.Header gap="small" x>
          <Header.Title level="h4" color={11}>
            <Icon.Core />
            Cores
          </Header.Title>
        </Header.Header>
        <Flex.Box
          empty
          onContextMenu={menuProps.open}
          grow
          className={CSS.cls(CSS.BE("shell", "items"), CSS.BE("core-list", "items"))}
        >
          {keys.length === 0 ? (
            <Empty.Action
              message="No Cores"
              action="Add Core"
              onClick={() => openConnect()}
            />
          ) : (
            keys.map((key, i) => (
              <Item key={key} index={i} itemKey={key} loading={testing === key} />
            ))
          )}
        </Flex.Box>
        <ProxyFailure />
        <Button.CreateListItem size="large" onClick={() => openConnect()}>
          Add a Core
        </Button.CreateListItem>
      </Flex.Box>
    </Select.Frame>
  );
};
