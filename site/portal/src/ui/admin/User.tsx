// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Tag } from "@synnaxlabs/lyra/tag";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import type { Activity } from "@/page";
import { personURL } from "@/server/analytics";
import type { schema } from "@/server/db";
import { type Account, roleName } from "@/server/directory";
import type { Machine } from "@/server/license/desktop";
import { channels, desktopCap } from "@/server/license/limits";
import { statusOf } from "@/server/license/status";
import { isActive, MONTH } from "@/server/usage";
import type { Detail, Membership } from "@/server/user";
import { ActiveTag } from "@/ui/admin/ActiveTag";
import { ActivityTable } from "@/ui/admin/ActivityTable";
import { ChannelsDialog } from "@/ui/admin/ChannelsDialog";
import { navigate, post, reload as reloadPage } from "@/ui/api";
import { Fact, Facts } from "@/ui/Facts";
import { type Clock, machineName } from "@/ui/format";
import { Licenses } from "@/ui/licenses";
import { Modal } from "@/ui/modal";
import { Empty, Page, Section } from "@/ui/Page";
import { Row, Table } from "@/ui/Table";
import { useAction } from "@/ui/useAction";
import { useClock } from "@/ui/useClock";

export interface UserProps extends Detail {
  /** activity is the audit log of the user's machines, or null with no machines. */
  activity: Activity | null;
  now: Date;
  /** Loads the page again after an edit. The page's own reload by default. */
  reload?: () => void;
}

const MACHINE_COLUMNS = "minmax(0, 2fr) 14rem 16rem 16rem 3rem";
const TEAM_COLUMNS = "minmax(0, 2fr) 14rem 3rem";

const moment = (t: Date | null, clock: Clock): string =>
  t == null ? "Never" : clock.dateTime(t);

const describeCap = (personal: schema.Organization | null): string => {
  const cap = channels(
    desktopCap({ desktopChannels: personal?.desktopChannels ?? null }),
  );
  return personal?.desktopChannels == null ? `${cap} (default)` : cap;
};

/** User is one account's staff page: its Desktop use, machines, teams, and activity. */
export const User = ({
  account,
  usage,
  personal,
  machines,
  teams,
  activity,
  now,
  reload = reloadPage,
}: UserProps): ReactElement => {
  const clock = useClock();
  return (
    <Page
      title={account.name}
      parent={{ label: "Users", href: "/admin/users" }}
      subtitle={
        <Flex.Box x align="center" gap="small">
          {account.email}
          {isActive(usage, "day", now) && <ActiveTag />}
          {personal?.bannedAt != null && (
            <Tag.Tag icon={<Status.Indicator variant="error" />} size="small">
              Banned
            </Tag.Tag>
          )}
        </Flex.Box>
      }
      actions={
        <>
          <Button.Button
            variant="outlined"
            href={personURL(account.userID)}
            target="_blank"
            rel="noreferrer"
          >
            <Icon.OpenExternal />
            Open in PostHog
          </Button.Button>
          {personal != null && (
            <ChannelsDialog account={account} personal={personal} reload={reload} />
          )}
          {personal != null &&
            (personal.bannedAt == null ? (
              <BanDialog account={account} reload={reload} />
            ) : (
              <UnbanButton account={account} reload={reload} />
            ))}
          <DeleteDialog account={account} />
        </>
      }
    >
      <Facts>
        <Fact label="Last Desktop login" value={moment(usage.lastLogin, clock)} />
        <Fact label="Last active" value={moment(usage.lastActive, clock)} />
        <Fact label="Active days" value={`${usage.days} of the last ${MONTH}`} />
        <Fact label="Desktop channels" value={describeCap(personal)} />
        <Fact label="Joined" value={clock.date(account.joinedAt)} />
        <Fact label="User ID" value={account.userID} code />
      </Facts>
      <Section title="Machines">
        <Machines machines={machines} now={now} clock={clock} />
      </Section>
      <Section title="Teams">
        <Teams teams={teams} />
      </Section>
      {activity != null && (
        <Section title="Activity">
          <ActivityTable {...activity} />
        </Section>
      )}
    </Page>
  );
};

const Machines = ({
  machines,
  now,
  clock,
}: {
  machines: Machine[];
  now: Date;
  clock: Clock;
}): ReactElement =>
  machines.length === 0 ? (
    <Empty icon={<Icon.Computer />} message="No machines logged in" />
  ) : (
    <Table
      columns={MACHINE_COLUMNS}
      head={["Machine", "Status", "First seen", "Last renewal", ""]}
    >
      {machines.map(({ activation: a, license: lic }) => (
        <Row key={a.key} columns={MACHINE_COLUMNS} href={`/licenses/${lic.key}`}>
          <Text.Text level="p" overflow="fade">
            {machineName(a)}
          </Text.Text>
          <Flex.Box>
            <Licenses.StatusTag status={statusOf(lic, now)} />
          </Flex.Box>
          <Text.Text level="p" color={9}>
            {clock.date(a.firstSeen)}
          </Text.Text>
          <Text.Text level="p" color={9}>
            {clock.dateTime(a.lastSeen)}
          </Text.Text>
        </Row>
      ))}
    </Table>
  );

const Teams = ({ teams }: { teams: Membership[] }): ReactElement =>
  teams.length === 0 ? (
    <Empty icon={<Icon.Role />} message="No teams" />
  ) : (
    <Table columns={TEAM_COLUMNS} head={["Name", "Role", ""]}>
      {teams.map(({ organization: org, role }) => (
        <Row
          key={org.key}
          columns={TEAM_COLUMNS}
          href={`/admin/organizations/${org.key}`}
        >
          <Text.Text level="p" weight={500} overflow="fade">
            {org.name}
          </Text.Text>
          <Text.Text level="p" color={9}>
            {roleName(role)}
          </Text.Text>
        </Row>
      ))}
    </Table>
  );

interface BanProps {
  account: Account;
  reload: () => void;
}

const BanDialog = ({ account, reload }: BanProps): ReactElement => (
  <Modal.Frame
    name={`${account.name}.Ban`}
    icon={<Icon.Disable />}
    trigger={
      <Dialog.Trigger
        variant="outlined"
        status="error"
        className="portal-error"
        hideCaret
      >
        <Icon.Disable />
        Ban
      </Dialog.Trigger>
    }
  >
    <Modal.Confirm
      question={`Ban "${account.name}"?`}
      confirm="Ban"
      onConfirm={async () => {
        await post(`/api/users/${account.userID}/ban`);
        reload();
      }}
    >
      They cannot log in to Synnax Desktop, and their machines log out at their next
      renewal. Nothing tells them: the login fails as an outage does. A machine that
      stays offline keeps its license key until it expires. Unban lets them log in
      again.
    </Modal.Confirm>
  </Modal.Frame>
);

const UnbanButton = ({ account, reload }: BanProps): ReactElement => {
  const unban = useAction(async () => {
    await post(`/api/users/${account.userID}/unban`);
    reload();
  });
  return (
    <>
      {unban.error != null && (
        <Status.Summary
          variant="error"
          className="portal-error"
          level="small"
          message={unban.error}
        />
      )}
      <Button.Button
        variant="outlined"
        onClick={unban.run}
        status={unban.loading ? "loading" : undefined}
        tooltip="Let them log in to Synnax Desktop again"
      >
        <Icon.Undo />
        Unban
      </Button.Button>
    </>
  );
};

const DeleteDialog = ({ account }: { account: Account }): ReactElement => (
  <Modal.Frame
    name={`${account.name}.Delete`}
    icon={<Icon.Delete />}
    trigger={
      <Dialog.Trigger
        variant="outlined"
        status="error"
        className="portal-error"
        hideCaret
      >
        <Icon.Delete />
        Delete
      </Dialog.Trigger>
    }
  >
    <Modal.Confirm
      question={`Delete "${account.name}"?`}
      confirm="Delete"
      delay={1500}
      onConfirm={async () => {
        await post(`/api/users/${account.userID}/delete`);
        navigate("/admin/users");
      }}
    >
      This deletes the account from Clerk, so they cannot log in and they leave their
      teams. It also deletes their Desktop licenses, their machines, their activity, the
      invitations sent to them, and the referral link they used. You cannot undo it.
      Their machines log out at their next renewal, and a machine that stays offline
      keeps its license key until it expires. PostHog keeps their Desktop events and
      replays.
    </Modal.Confirm>
  </Modal.Frame>
);
