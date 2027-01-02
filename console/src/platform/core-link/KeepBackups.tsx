// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DisconnectedError, type link, type status } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Synnax } from "@synnaxlabs/pluto";
import { deep, errors, TimeSpan } from "@synnaxlabs/x";
import pluralize from "pluralize";
import { type ReactElement, useEffect, useState } from "react";
import * as z from "zod";

import {
  allowBackups,
  countSurplus,
  describeRest,
  findKeeper,
  keepBackups,
  retrieveRight,
  type Right,
} from "@/platform/core-link/backup";
import {
  findKnown,
  loginZ,
  withLogin,
  ZERO_LOGINS,
} from "@/platform/core-link/connection";
import { LoginFields, useHasSavedLogin } from "@/platform/core-link/Login";
import { useHereName } from "@/platform/core-link/useHereName";
import { useLinkedClient } from "@/platform/core-link/useLinkedClient";
import { Device } from "@/platform/device";
import { Modals } from "@/platform/modals";
import { Session } from "@/session";

const formZ = z.object({
  /** The days from one backup to the next. */
  interval: z.number(),
  keep: z.number().int().min(1, "Must be at least 1"),
  login: loginZ,
});

const path = deep.path<z.infer<typeof formZ>>();

const SHORTEST = { lower: TimeSpan.hours(1) };
const KEEP_INPUT_PROPS = { bounds: { lower: 1, upper: 10001 } };
const DEFAULT: link.Backups = { interval: TimeSpan.days(1), keep: 7 };

/** How long the dialog holds the save back for the answer of the other Core. */
const PATIENCE = TimeSpan.seconds(2);

interface UseRightReturn {
  /** Null until the other Core says it. */
  right: Right | null;
  /** Why the other Core did not say it. */
  error: Error | null;
  /** Whether the answer takes so long that the save no longer waits for it. */
  isLate: boolean;
  /** Whether the save waits for the answer. */
  isReading: boolean;
}

/**
 * Reads whether this Core may make backups of a linked one. A Core that is away cannot
 * say it, and then the status of the backups tells.
 */
const useRight = ({ key, status }: link.Link): UseRightReturn => {
  const isConnected = status?.details.state === "connected";
  const { client, error: openError } = useLinkedClient(key, isConnected);
  const [right, setRight] = useState<Right | null>(null);
  const [readError, setReadError] = useState<Error | null>(null);
  const [isLate, setIsLate] = useState(false);
  useEffect(() => {
    if (!isConnected) return;
    const timeout = setTimeout(() => setIsLate(true), PATIENCE.milliseconds);
    return () => {
      clearTimeout(timeout);
      setIsLate(false);
    };
  }, [isConnected]);
  useEffect(() => {
    if (client == null) return;
    let isStale = false;
    retrieveRight(client).then(
      (next) => {
        if (isStale) return;
        setRight(next);
        setReadError(null);
      },
      (e: unknown) => {
        if (!isStale) setReadError(errors.fromUnknown(e));
      },
    );
    return () => {
      isStale = true;
    };
  }, [client]);
  const error = right == null ? (readError ?? openError) : null;
  const isPending = isConnected && right == null && error == null;
  return { right, error, isLate: isPending && isLate, isReading: isPending && !isLate };
};

interface KeepBackupsParams {
  link: link.Link;
  /** How many backups of the linked Core this Core has. */
  stored: number;
  /** The other links that keep, or can keep, backups of the same Core. */
  sharers: link.Link[];
}

const KeepBackups = ({
  link: target,
  stored,
  sharers,
  close,
}: Modals.ContentProps<KeepBackupsParams, void>): ReactElement => {
  const { key, name, route, backups } = target;
  const here = Synnax.use();
  const hereName = useHereName();
  const { right, error: rightError, isLate, isReading } = useRight(target);
  const cores = Session.Core.useSelectMany();
  const known = route.type === "dial" ? findKnown(cores, route) : undefined;
  const isSaved = useHasSavedLogin(known);
  const confirm = Modals.useConfirm();
  const { interval, keep: lastKeep } = backups ?? DEFAULT;
  const form = Form.use<typeof formZ>({
    schema: formZ,
    values: { interval: interval.days, keep: lastKeep, login: ZERO_LOGINS.saved },
  });
  const keep = Form.useFieldValue(path.keep, { ctx: form });
  const [variant, setVariant] = useState<status.Variant>("success");
  const [message, setMessage] = useState<string>();
  const isBusy = variant === "loading";
  Modals.useBusy(isBusy);
  // Only a Core with an address takes a login, and only some roles have a larger one.
  const canLogIn = route.type === "dial" && right?.larger != null;
  const isMissing = right != null && !right.isGranted;
  const askOwner = `Ask an Owner of ${name} to give the user ${right?.user.name} there ${right?.larger == null ? "a role that may create backups" : `the role ${right.larger}`}.`;
  const submit = async (save: () => Promise<void>): Promise<void> => {
    if (isBusy) return;
    setVariant("loading");
    setMessage(undefined);
    try {
      await save();
      close();
    } catch (e) {
      setVariant("error");
      setMessage(errors.fromUnknown(e).message);
    }
  };
  const handleSave = async (): Promise<void> => {
    if (isReading || !form.validate()) return;
    const { login, ...value } = form.value();
    const next = { interval: TimeSpan.days(value.interval), keep: value.keep };
    await submit(async () => {
      if (here == null) throw new DisconnectedError();
      if (!isMissing || !canLogIn || login.type === "api_key") {
        await keepBackups({ here, key, backups: next });
        return;
      }
      const { address, transport } = route;
      await withLogin(
        { here, address, transport, login, known, otherwise: askOwner },
        async (there) =>
          await allowBackups({
            here,
            there,
            name,
            cluster: target.status?.details.cluster,
            holder: right.user.key,
            key,
            backups: next,
          }),
      );
    });
  };
  const handleStop = async (): Promise<void> => {
    const kept =
      stored === 0 || findKeeper(sharers) != null
        ? ""
        : ` It keeps the ${pluralize("backup", stored, true)} that it has.`;
    const user =
      right?.isGranted === true
        ? ` The user ${right.user.name} on ${name} can still make backups, until an Owner of ${name} changes its role.`
        : "";
    const isSure = await confirm({
      title: "Backups.Stop",
      icon: <Icon.Core />,
      message: `Stop the backups of ${name}?`,
      description: `${describeRest({ hereName, name, stored, sharers })}${kept}${user}`,
      confirm: { label: "Stop backups", variant: "error" },
    });
    if (isSure === true)
      await submit(async () => await keepBackups({ here, key, backups: null }));
  };
  const surplus = countSurplus(stored, [
    { ...target, backups: { interval, keep } },
    ...sharers,
  ]);
  return (
    <Device.ConnectFrame>
      <Modal.Header icon={<Icon.Core />}>{`Back up ${name}`}</Modal.Header>
      <Modal.Body gap="large" justify="start">
        <Form.Form<typeof formZ> {...form}>
          <Form.Sections>
            <Form.Section title="Backups">
              <Form.TimeSpanField
                path={path.interval}
                label="Make a backup every"
                unit={TimeSpan.DAY}
                bounds={SHORTEST}
                padHelpText={false}
              />
              <Form.NumericField
                path={path.keep}
                label="Keep the last"
                inputProps={KEEP_INPUT_PROPS}
                padHelpText={false}
              />
              <Form.Aligned>
                <Text.Text level="small" color={9}>
                  {surplus > 0
                    ? `Save deletes the ${surplus === 1 ? "oldest backup" : `${surplus} oldest backups`}.`
                    : backups == null &&
                      stored === 0 &&
                      `${hereName} makes the first one at once.`}
                </Text.Text>
              </Form.Aligned>
            </Form.Section>
            {isMissing && (
              <Form.Section title={`Login on ${name}`}>
                {canLogIn && <LoginFields isSaved={isSaved} />}
                <Form.Aligned>
                  <Text.Text level="small" color={9}>
                    {canLogIn
                      ? `${hereName} may not make backups of ${name} yet. An Owner of ${name} can give the user ${right.user.name} there the role ${right.larger}. This login is used once and not stored.`
                      : `${hereName} may not make backups of ${name} yet. ${askOwner}`}
                  </Text.Text>
                </Form.Aligned>
              </Form.Section>
            )}
          </Form.Sections>
        </Form.Form>
        <Text.Text level="small" color={9}>
          {`A backup holds every record of ${name}, with password hashes and encrypted secrets, but no telemetry. Keep a copy of the secrets.key file of ${name} too. Without it, a restore clears the password of every user and the value of every stored secret.`}
        </Text.Text>
      </Modal.Body>
      <Modal.Footer>
        <Nav.Bar.Start gap="small">
          {backups != null && (
            <Button.Button
              variant="text"
              status="error"
              disabled={isBusy}
              onClick={() => void handleStop()}
            >
              Stop backups
            </Button.Button>
          )}
          {variant === "success" && isLate && (
            <Status.Summary variant="warning" center={false}>
              {`No answer from ${name} yet`}
              <Status.Description el="span">
                You can save without it.
              </Status.Description>
            </Status.Summary>
          )}
          {variant === "success" && rightError != null && (
            <Status.Summary variant="warning" center={false}>
              {`${name} does not say whether ${hereName} may make backups of it`}
              <Status.Description el="span">{rightError.message}</Status.Description>
            </Status.Summary>
          )}
          {variant !== "success" && (
            <Status.Summary variant={variant} center={false}>
              {message != null && (
                <Status.Description el="span">{message}</Status.Description>
              )}
            </Status.Summary>
          )}
        </Nav.Bar.Start>
        <Nav.Bar.End x align="center">
          <Button.Button
            variant="outlined"
            disabled={isBusy}
            onClick={() => close()}
            shortcut={Shortcut.CANCEL_COMMAND}
          >
            Cancel
          </Button.Button>
          <Button.Button
            variant="filled"
            status={isBusy || isReading ? "loading" : undefined}
            onClick={() => void handleSave()}
            command={Shortcut.SUBMIT_COMMAND}
            shortcut
          >
            {backups == null ? "Keep backups" : "Save"}
          </Button.Button>
        </Nav.Bar.End>
      </Modal.Footer>
    </Device.ConnectFrame>
  );
};

/**
 * Opens the dialog that sets how this Core keeps backups of a linked one, or stops
 * them. It asks for a login there only while this Core may not make them.
 */
export const useKeepBackupsModal = Modals.create(KeepBackups);
