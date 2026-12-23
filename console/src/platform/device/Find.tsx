// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/device/Find.css";

import { DisconnectedError, type rack, task, TimeSpan } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Header } from "@synnaxlabs/lyra/header";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Pane } from "@synnaxlabs/lyra/pane";
import { Status } from "@synnaxlabs/lyra/status";
import { Steps } from "@synnaxlabs/lyra/steps";
import { Text } from "@synnaxlabs/lyra/text";
import { Rack as PRack, Status as PStatus, Synnax, Task } from "@synnaxlabs/pluto";
import { compare, strings } from "@synnaxlabs/x";
import { type ReactElement, type ReactNode, startTransition, useState } from "react";

import { CSS } from "@/platform/css";
import { ConnectFrame } from "@/platform/device/ConnectFrame";
import type { Found, Hardware } from "@/platform/device/integration";
import { Modals } from "@/platform/modals";
import { Rack } from "@/platform/rack";
import type { Session } from "@/session";

/** The command that makes a scan task scan for devices now. */
export const SCAN_COMMAND = "scan";
const SCAN_TIMEOUT = TimeSpan.seconds(15);

const scanDisabledZ = task.scanConfigZ.pick({ disabled: true });

const isScanDisabled = (scanner: task.Task): boolean =>
  scanDisabledZ.safeParse(scanner.config).data?.disabled === true;

const DRIVER_CHECK = "The Synnax Driver runs on the computer the hardware connects to.";

const QUIET = new Set<Status.Variant>(["loading", "disabled"]);

interface StateProps {
  variant: Status.Variant;
  message: ReactNode;
  description?: string;
  action?: ReactNode;
}

const State = ({ variant, message, description, action }: StateProps): ReactElement => (
  <Pane.Item>
    <Flex.Box y gap="tiny" grow>
      <Text.Text level="small" color={QUIET.has(variant) ? 9 : 10}>
        <Status.Indicator variant={variant} />
        {message}
      </Text.Text>
      {description != null && description.length > 0 && (
        <Status.Description level="small" color={9}>
          {description}
        </Status.Description>
      )}
    </Flex.Box>
    {action}
  </Pane.Item>
);

interface ScannerStateProps extends Pick<Hardware, "ScanAction"> {
  rack: rack.Rack;
  scanner: task.Task | undefined;
  name: string;
}

const ScannerState = ({
  rack: r,
  scanner,
  name,
  ScanAction,
}: ScannerStateProps): ReactElement | null => {
  const client = Synnax.use();
  const handleError = Status.useErrorHandler();
  if (!Rack.isReady(r))
    return (
      <State
        variant="warning"
        message={r.status?.message ?? "Driver not running"}
        description={r.status?.description}
      />
    );
  if (scanner == null)
    return (
      <State
        variant="warning"
        message={`This Driver does not scan for ${name} hardware`}
      />
    );
  if (isScanDisabled(scanner))
    return (
      <State
        variant="disabled"
        message="Scanning is off on this Driver"
        action={
          <Button.Button
            size="small"
            variant="outlined"
            onClick={() =>
              handleError(async () => {
                if (client == null) throw new DisconnectedError();
                const set = task.set({ path: ["config", "disabled"], value: false });
                await client.tasks.dispatch(scanner.key, set);
              }, "Failed to turn on scanning")
            }
          >
            Turn on
          </Button.Button>
        }
      />
    );
  const scanStatus = scanner.status;
  if (scanStatus?.variant === "error" || scanStatus?.variant === "warning")
    return (
      <State
        variant={scanStatus.variant}
        message={scanStatus.message}
        description={scanStatus.description}
        action={ScanAction != null && <ScanAction scanner={scanner} />}
      />
    );
  return null;
};

const byConfigured = (a: Found, b: Found): number =>
  Number(a.configured) - Number(b.configured);

// A slot is a bus position, so the devices list in the order of the bus.
const bySlot = compare.by((d: Found) => d.location, compare.natural);

const isScanning = (r: rack.Rack, scanner: task.Task | undefined): boolean =>
  Rack.isReady(r) &&
  scanner != null &&
  !isScanDisabled(scanner) &&
  scanner.status?.variant !== "error";

const connectedText = (count: number, name: string): string => {
  if (count === 0) return `No ${name} devices connected.`;
  return `${strings.count(count, `${name} device`)} connected.`;
};

interface ScanResultProps {
  devices: Found[];
  name: string;
}

/** Says how many of the devices are connected after a scan. */
const ScanResult = ({ devices, name }: ScanResultProps): ReactElement => {
  const count = devices.filter((d) => d.connected).length;
  return (
    <State
      variant={count > 0 ? "success" : "warning"}
      message="Scan complete"
      description={connectedText(count, name)}
    />
  );
};

interface DeviceItemProps extends Pick<Hardware, "modelNames"> {
  device: Found;
  onConfigure: (key: string) => void;
}

const DeviceItem = ({
  device: d,
  modelNames,
  onConfigure,
}: DeviceItemProps): ReactElement => {
  const { location } = d;
  return (
    <Pane.Item>
      <Flex.Box y gap="tiny" grow>
        <Text.Text level="p" weight={500} color={11}>
          {d.name}
        </Text.Text>
        <Text.Text level="small" color={9}>
          {modelNames?.[d.model] ?? d.model}
          {location.length > 0 && (
            <span className={CSS.BE("device-find", "location")}>{location}</span>
          )}
        </Text.Text>
      </Flex.Box>
      {d.configured ? (
        <Text.Text
          level="small"
          color={9}
          className={CSS.BE("device-find", "configured")}
        >
          <Icon.Check />
          Configured
        </Text.Text>
      ) : (
        <Button.Button size="small" variant="filled" onClick={() => onConfigure(d.key)}>
          Configure
        </Button.Button>
      )}
      <PStatus.Indicator status={d.status} tooltipLocation="left" />
    </Pane.Item>
  );
};

interface RackCardProps {
  hardware: Hardware;
  rack: rack.Rack;
  scanner: task.Task | undefined;
  devices: Found[];
  /** Whether a Scan now of this rack finished. */
  scanned: boolean;
  onConfigure: (key: string) => void;
}

const RackCard = ({
  hardware: { name, modelNames, ScanAction },
  rack: r,
  scanner,
  devices,
  scanned,
  onConfigure,
}: RackCardProps): ReactElement => {
  const unknown = Synnax.useUnknownStatus(r.status);
  return (
    <Pane.Pane>
      <Pane.Header level="p">
        <Header.Title weight={500} color={11}>
          <Icon.Rack />
          {r.name}
        </Header.Title>
        <Header.Actions>
          {devices.length > 0 && (
            <Text.Text level="small" color={9}>
              {strings.count(devices.length, "device")}
            </Text.Text>
          )}
          <PRack.StatusIndicator status={r.status} />
        </Header.Actions>
      </Pane.Header>
      {unknown != null ? (
        <State {...unknown} />
      ) : (
        <ScannerState rack={r} scanner={scanner} name={name} ScanAction={ScanAction} />
      )}
      {unknown == null && scanned && <ScanResult devices={devices} name={name} />}
      {devices.map((d) => (
        <DeviceItem
          key={d.key}
          device={d}
          modelNames={modelNames}
          onConfigure={onConfigure}
        />
      ))}
      {unknown == null && devices.length === 0 && isScanning(r, scanner) && (
        <State variant="loading" message={`Looking for ${name} hardware`} />
      )}
    </Pane.Pane>
  );
};

interface EmptyArgs {
  name: string;
  /** The rack that the view lists, when it lists only one. */
  scope: rack.Rack | undefined;
  /** Whether some Driver runs. */
  running: boolean;
  unreachable: boolean;
}

/** Says why no Driver in the view looks for the hardware. */
const emptyReason = ({
  name,
  scope,
  running,
  unreachable,
}: EmptyArgs): Required<Rack.BlockedReason> => {
  const off = `${name} is off when the Driver configuration disables it, or when the Driver's computer cannot run it. See the checks below.`;
  if (scope != null)
    return {
      message: `${scope.name} does not have ${name} enabled`,
      description: off,
    };
  // Whether a Driver runs is unknown, but the integrations of each rack still hold.
  if (unreachable)
    return { message: `No Driver has ${name} enabled`, description: off };
  if (running)
    return {
      message: `Your Driver is running, but ${name} is off`,
      description: off,
    };
  return {
    message: "No Driver is running",
    description: "Start the Synnax Driver on the computer the hardware connects to.",
  };
};

interface ChecksProps {
  checks: string[];
  open: boolean;
}

const Checks = ({ checks, open }: ChecksProps): ReactElement => (
  <Pane.Disclosure open={open}>
    <Pane.Summary>
      <Icon.QuestionMark />
      Not seeing your hardware?
    </Pane.Summary>
    <Pane.Item>
      <Steps.List level="small" className={CSS.BE("device-find", "steps")}>
        {[DRIVER_CHECK, ...checks].map((check) => (
          <Steps.Item key={check}>{check}</Steps.Item>
        ))}
      </Steps.List>
    </Pane.Item>
  </Pane.Disclosure>
);

export interface FindProps {
  hardware: Hardware;
  /** Lists only this rack. */
  rack?: rack.Key;
  /** Returns to the view that opened this one. Adds a "Back" action. */
  onBack?: () => void;
  /** Runs when the user picks a found device to configure. */
  onConfigure: (deviceKey: string) => void;
}

interface ViewProps extends FindProps {
  /** The devices of the integration, or undefined until they load. */
  devices: Found[] | undefined;
}

const View = ({
  hardware,
  rack: rackKey,
  devices,
  onBack,
  onConfigure,
}: ViewProps): ReactElement => {
  const { key, name, title, icon, scanType, checks, location } = hardware;
  const allRacks = PRack.useResultMultiple({}).data;
  const scope = allRacks?.find((r) => r.key === rackKey);
  const running = allRacks?.some(Rack.isReady) === true;
  const unreachable = Synnax.useUnreachable();
  const empty = emptyReason({ name, scope, running, unreachable });
  const racks = allRacks?.filter(
    (r) => r.integrations.includes(key) && (rackKey == null || r.key === rackKey),
  );
  const scanners = Task.useResultMultiple({ where: { type: { eq: scanType } } }).data;
  const found = (devices ?? [])
    .filter((d) => racks?.some((r) => r.key === d.rack) === true)
    .toSorted(location.shape === "slot" ? bySlot : byConfigured);
  const handleError = Status.useErrorHandler();
  const [scanning, setScanning] = useState(false);
  const [scanned, setScanned] = useState<rack.Key[]>([]);
  const targets = (scanners ?? []).filter(
    (s) =>
      !isScanDisabled(s) &&
      racks?.some((r) => r.key === s.rack && Rack.isReady(r)) === true,
  );
  const scan = async () => {
    setScanning(true);
    setScanned([]);
    try {
      const replies = await Promise.all(
        targets.map((s) =>
          s.executeCommandSync({ type: SCAN_COMMAND, timeout: SCAN_TIMEOUT }),
        ),
      );
      // The scanner state shows a scan that failed.
      setScanned(
        targets.filter((_, i) => replies[i].variant === "success").map((s) => s.rack),
      );
    } catch (e) {
      handleError(e, `Failed to scan for ${name} hardware`);
    }
    setScanning(false);
  };
  return (
    <ConnectFrame className={CSS.B("device-find")}>
      <Modal.Header icon={icon}>{["Device", "Connect", title]}</Modal.Header>
      <Modal.Body gap="large" justify="start">
        {racks?.length === 0 && (
          <Pane.Pane>
            <Flex.Box
              y
              align="center"
              gap="small"
              className={CSS.BE("device-find", "empty")}
            >
              <Icon.Tile>{icon}</Icon.Tile>
              <Text.Text level="p" weight={500} color={11}>
                {empty.message}
              </Text.Text>
              <Text.Text level="small" color={9}>
                {empty.description}
              </Text.Text>
            </Flex.Box>
          </Pane.Pane>
        )}
        {racks?.map((r) => (
          <RackCard
            key={r.key}
            hardware={hardware}
            rack={r}
            scanner={scanners?.find((s) => s.rack === r.key)}
            devices={found.filter((d) => d.rack === r.key)}
            scanned={scanned.includes(r.key)}
            onConfigure={onConfigure}
          />
        ))}
        <Checks checks={checks} open={found.length === 0} />
      </Modal.Body>
      <Modal.Footer>
        {onBack != null && (
          <Nav.Bar.Start>
            <Button.Button variant="text" onClick={onBack}>
              <Icon.Arrow.Left />
              Back
            </Button.Button>
          </Nav.Bar.Start>
        )}
        <Nav.Bar.End>
          <Button.Button
            variant="outlined"
            onClick={() => void scan()}
            status={scanning ? "loading" : undefined}
            disabled={targets.length === 0}
          >
            <Icon.Refresh />
            Scan now
          </Button.Button>
        </Nav.Bar.End>
      </Modal.Footer>
    </ConnectFrame>
  );
};

/**
 * Lists what each Driver with the integration found, with the state of its scanner, an
 * action to scan now, and what to check when the hardware is missing.
 */
export const Find = (props: FindProps): ReactElement => {
  const { ListFound, name } = props.hardware;
  if (ListFound == null) throw new Error(`${name} hardware has no ListFound`);
  return <ListFound>{(devices) => <View {...props} devices={devices} />}</ListFound>;
};

export interface FindModalParams extends Pick<FindProps, "hardware" | "rack"> {}

const FindModal = ({
  hardware,
  rack,
  close,
}: Session.Modals.ContentProps<FindModalParams, string>): ReactElement => {
  const [configuring, setConfiguring] = useState<string | null>(null);
  if (configuring == null)
    return (
      <Find
        hardware={hardware}
        rack={rack}
        // A form that suspends would hide the list and so close its native dialog.
        onConfigure={(key) => startTransition(() => setConfiguring(key))}
      />
    );
  const { Configure } = hardware;
  return (
    <Configure
      deviceKey={configuring}
      onBack={() => setConfiguring(null)}
      close={() => close(configuring)}
    />
  );
};

/**
 * Opens {@link Find} in a modal. Resolves with the device the user configures, or null
 * when the user closes the modal first.
 */
export const useFindModal = Modals.createPrompt<string, FindModalParams>(FindModal);
