// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/core/Badge.css";

import { type connection, status as clientStatus, user } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Access, Credential, Synnax, User } from "@synnaxlabs/pluto";
import { location, primitive, TimeSpan, url } from "@synnaxlabs/x";
import type { ReactElement, ReactNode } from "react";

import { Clipboard } from "@/platform/clipboard";
import { Connection } from "@/platform/connection";
import { Core } from "@/platform/core";
import { CSS } from "@/platform/css";
import { License } from "@/platform/license";
import { Version } from "@/platform/version";
import { Session } from "@/session";

interface SummaryProps {
  status: connection.Status;
}

const Summary = ({ status }: SummaryProps): ReactElement => {
  const { variant, name, description } = status;
  return (
    <Flex.Box y gap="tiny">
      <Text.Text status={variant} weight={650}>
        {Connection.label(status)}
      </Text.Text>
      <Text.Text color={9} weight={450}>
        {name}
      </Text.Text>
      {primitive.isNonZero(description) && (
        <Status.Description level="small" color={9}>
          {description}
        </Status.Description>
      )}
    </Flex.Box>
  );
};

interface ItemsProps {
  items?: ReactNode;
}

const Content = ({ items }: ItemsProps): ReactElement => {
  const status = Synnax.useConnectionStatus();
  const { variant, details } = status;
  const activeKey = Session.Core.useSelectSelectedKey();
  const core = Session.Core.useSelectSelected();
  const copy = Clipboard.useCopy();
  const openConnect = Core.useConnectModal();
  const disconnect = Core.useLogOut();
  const { close } = Dialog.useContext();
  const degraded =
    variant === "loading" || variant === "warning" || variant === "error";
  const skewDirection = details.clockSkew.greaterThan(TimeSpan.ZERO)
    ? "ahead of"
    : "behind";
  const address = core == null ? "" : url.formatAddress(core.host, core.port);
  const copyAddress = (): void => copy(address, "Core address", core?.name);
  // a page that a Core serves, and a pinned dev Console, talk to that Core alone
  const selectable =
    activeKey != null &&
    Session.Runtime.CORE_SELECTABLE &&
    Core.detectConnection() == null;
  const editConnection = (): void => {
    if (activeKey == null) return;
    close();
    openConnect({ coreKey: activeKey });
  };
  return (
    <>
      <Flex.Box y gap="small" className={CSS.BE("core-badge", "body")}>
        <Flex.Box x align="center" gap="medium">
          <Text.Text weight={500} color={10} overflow="fade">
            {core?.name ?? "Core"}
          </Text.Text>
          <Text.Text
            status={variant}
            level="small"
            className={CSS.BE("core-badge", "state")}
          >
            {Connection.label(status)}
          </Text.Text>
        </Flex.Box>
        {core != null && (
          <Flex.Box
            x
            align="center"
            gap="small"
            className={CSS.BE("core-badge", "address")}
          >
            <Text.Text level="small" color={9} overflow="fade" onClick={copyAddress}>
              {address}
            </Text.Text>
            <Button.Copy
              variant="text"
              size="tiny"
              text={address}
              tooltip="Copy address"
            />
          </Flex.Box>
        )}
        {degraded && details.error != null && (
          <Text.Text level="small" status={variant === "error" ? "error" : "warning"}>
            {details.error.message}
          </Text.Text>
        )}
        {degraded && <Connection.RetrySchedule details={details} />}
        {details.nodeVersion != null && (
          <>
            <Text.Text level="small" color={9}>
              {`Core ${Version.format(details.nodeVersion)}`}
            </Text.Text>
            <License.Summary />
          </>
        )}
        {details.clockSkewExceeded && (
          <Text.Text level="small" status="warning">
            {`Clock is ${details.clockSkew.abs().toString()} ${skewDirection} the Core`}
          </Text.Text>
        )}
      </Flex.Box>
      {degraded && (
        <Flex.Box x gap="small" className={CSS.BE("core-badge", "actions")}>
          <Connection.Retry variant="filled" size="small" grow justify="center" />
        </Flex.Box>
      )}
      <Menu.Menu>
        <Menu.Divider />
        {items}
        {selectable && (
          <>
            <Menu.Divider />
            <Menu.Item itemKey="edit" onClick={editConnection}>
              <Icon.Edit />
              Edit connection
            </Menu.Item>
            <Menu.Item itemKey="disconnect" onClick={disconnect}>
              <Icon.Disconnect />
              Disconnect
            </Menu.Item>
          </>
        )}
      </Menu.Menu>
    </>
  );
};

const CoreButton = ({ items }: ItemsProps): ReactElement => {
  const status = Synnax.useConnectionStatus();
  // A project of any Core can be open, so the window says whose it is.
  const named = Session.Linked.useOption() === "projects";
  const name = Session.Linked.nameOf(Session.Linked.useKey());
  return (
    <Dialog.Frame maxHeight={480}>
      <Tooltip.Dialog location={location.BOTTOM_LEFT}>
        <Summary status={status} />
        {/* Button disables itself on "loading" and "disabled", and the badge must
            stay clickable while disconnected. */}
        <Dialog.Trigger
          aria-label="Core menu"
          className={CSS.cls(
            CSS.BE("core-badge", "status"),
            named && CSS.BEM("core-badge", "status", "named"),
          )}
          hideCaret
          variant="outlined"
          size="medium"
          status={clientStatus.removeVariants(status.variant, ["loading", "disabled"])}
        >
          <Connection.Indicator />
          {named && (
            <Text.Text level="small" color={10}>
              {name}
            </Text.Text>
          )}
        </Dialog.Trigger>
      </Tooltip.Dialog>
      <Menu.Dialog className={CSS.BE("core-badge", "menu")}>
        <Content items={items} />
      </Menu.Dialog>
    </Dialog.Frame>
  );
};

interface AccountHeaderProps {
  current: user.User;
}

const AccountHeader = ({ current }: AccountHeaderProps): ReactElement => {
  const { data: role } = Access.Role.useResultForUser({ user: current.key });
  // A user who logs in only through a provider has no password, so no username.
  const { data: passwords } = Credential.Password.useResult({
    subject: user.resourceID(current.key),
  });
  const username = passwords?.[0]?.username ?? "";
  return (
    <Flex.Box x align="center" gap="medium" className={CSS.BE("core-badge", "body")}>
      <User.Avatar user={current} size="large" />
      <Flex.Box y gap="tiny" className={CSS.BE("core-badge", "person")}>
        <Text.Text weight={500} color={11} overflow="fade">
          {current.name}
        </Text.Text>
        <Text.Text level="small" color={9} overflow="fade">
          {/* One span, so the gap between flex items does not widen the separator. */}
          <span>
            {username}
            {username !== "" && role != null && " \u00b7 "}
            {role != null && (
              <span className={CSS.BE("core-badge", "role")}>{role.name}</span>
            )}
          </span>
        </Text.Text>
      </Flex.Box>
    </Flex.Box>
  );
};

const AccountButton = ({ items }: ItemsProps): ReactElement => {
  const { data: current } = User.useResult({});
  const logOut = Core.useLogOut();
  return (
    <Dialog.Frame>
      <Dialog.Trigger
        aria-label="Account menu"
        tooltip={current?.name}
        tooltipLocation="bottom"
        hideCaret
        variant="outlined"
        size="medium"
        className={CSS.BE("core-badge", "account")}
      >
        {current == null ? (
          <Icon.User />
        ) : (
          <User.Avatar user={current} className={CSS.BE("core-badge", "avatar")} />
        )}
      </Dialog.Trigger>
      <Menu.Dialog className={CSS.BE("core-badge", "menu")}>
        {current != null && <AccountHeader current={current} />}
        <Menu.Menu>
          <Menu.Divider />
          {items}
          <Menu.Divider />
          <Menu.Item itemKey="logout" onClick={logOut}>
            <Icon.Logout />
            Log out
          </Menu.Item>
        </Menu.Menu>
      </Menu.Dialog>
    </Dialog.Frame>
  );
};

export interface BadgeProps {
  /** Menu items that lead to the user's own settings. */
  accountItems?: ReactNode;
  /** Menu items that lead to the settings of the Core. */
  coreItems?: ReactNode;
}

/**
 * The logged-in user, then the connection status, joined in one box. Each half opens
 * its own menu.
 */
export const Badge = ({ accountItems, coreItems }: BadgeProps): ReactElement => (
  <Flex.Box x pack rounded="small" className={CSS.B("core-badge")}>
    <AccountButton items={accountItems} />
    <CoreButton items={coreItems} />
  </Flex.Box>
);
