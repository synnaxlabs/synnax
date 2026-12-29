// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/opcua/device/Certificate.css";

import {
  type certificate,
  DisconnectedError,
  rack,
  status,
  type Synnax as Client,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Description } from "@synnaxlabs/lyra/description";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { useAsyncEffect } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Certificate, Rack, Synnax } from "@synnaxlabs/pluto";
import {
  type PropsWithChildren,
  type ReactElement,
  type ReactNode,
  useState,
} from "react";

import {
  type CertificateInfo,
  type CertificatesResponse,
  certificatesResponseZ,
  GET_CERTIFICATE_COMMAND_TYPE,
  REGENERATE_CERTIFICATE_COMMAND_TYPE,
} from "@/feature/opcua/device/scan";
import { executeScanCommand } from "@/feature/opcua/device/scanCommand";
import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";
import { Runtime } from "@/platform/runtime";

const COMMAND_TIMEOUT = TimeSpan.seconds(10);

const PEM_ARMOR = /-----(BEGIN|END) CERTIFICATE-----|\s/g;

const toDER = (pem: string): Uint8Array<ArrayBuffer> =>
  Uint8Array.from(atob(pem.replace(PEM_ARMOR, "")), (c) => c.charCodeAt(0));

const formatThumbprint = (thumbprint: string): string =>
  thumbprint.match(/.{1,2}/g)?.join(":") ?? thumbprint;

const formatExpiry = (notAfter: string): string =>
  new TimeStamp(notAfter).toString("ISODate");

const executeCertificateCommand = async (
  client: Client,
  rack: rack.Key,
  type: string,
): Promise<CertificatesResponse> =>
  await executeScanCommand(client, rack, {
    type,
    args: {},
    schema: certificatesResponseZ,
    timeout: COMMAND_TIMEOUT,
  });

interface DetailProps extends Description.ValueProps {
  label: string;
}

const Detail = ({ label, ...rest }: DetailProps): ReactElement => (
  <Description.Item>
    <Description.Label>{label}</Description.Label>
    <Description.Value {...rest} />
  </Description.Item>
);

interface CopyButtonProps {
  thumbprint: string;
  iconOnly?: boolean;
}

const CopyButton = ({
  thumbprint,
  iconOnly = false,
}: CopyButtonProps): ReactElement => (
  <Button.Copy
    text={thumbprint}
    size="small"
    variant="text"
    textColor={9}
    tooltip={iconOnly ? "Copy thumbprint" : undefined}
  >
    {iconOnly ? null : "Copy thumbprint"}
  </Button.Copy>
);

interface CardProps extends PropsWithChildren {
  actions: ReactNode;
}

/** A certificate on one line, with icon buttons at its end. */
const InlineCard = ({ children, actions }: CardProps): ReactElement => (
  <Flex.Box
    x
    gap="medium"
    align="center"
    justify="between"
    bordered
    borderColor={6}
    rounded="small"
    background={1}
    className={CSS.cls(CSS.B("opc-certificate"), CSS.BM("opc-certificate", "inline"))}
  >
    {children}
    <Flex.Box x gap="small" align="center">
      {actions}
    </Flex.Box>
  </Flex.Box>
);

const Card = ({ children, actions }: CardProps): ReactElement => (
  <Flex.Box
    y
    gap="medium"
    bordered
    borderColor={6}
    rounded="small"
    background={1}
    className={CSS.B("opc-certificate")}
  >
    {children}
    <Flex.Box x gap="small" align="center" justify="end">
      {actions}
    </Flex.Box>
  </Flex.Box>
);

interface ThumbprintDetailProps {
  value: string;
}

const ThumbprintDetail = ({ value }: ThumbprintDetailProps): ReactElement => (
  <Detail label="Thumbprint" className={CSS.BE("opc-certificate", "value")}>
    {formatThumbprint(value)}
  </Detail>
);

const Note = ({ children }: PropsWithChildren): ReactElement => (
  <Text.Text level="small" color={9}>
    {children}
  </Text.Text>
);

type CertificatesState =
  | { rack: rack.Key; variant: "success"; certificates: CertificatesResponse }
  | { rack: rack.Key; variant: "error"; status: status.Status };

const useCertificates = (rack: rack.Key) => {
  const client = Synnax.use();
  const [state, setState] = useState<CertificatesState | null>(null);
  const [loads, setLoads] = useState(0);
  useAsyncEffect(
    async (signal) => {
      if (client == null || rack === 0) return;
      let next: CertificatesState;
      try {
        const certificates = await executeCertificateCommand(
          client,
          rack,
          GET_CERTIFICATE_COMMAND_TYPE,
        );
        next = { rack, variant: "success", certificates };
      } catch (error) {
        next = {
          rack,
          variant: "error",
          status: status.fromException(error, "Failed to load the Driver certificate"),
        };
      }
      if (!signal.aborted) setState(next);
    },
    [client, rack, loads],
  );
  return {
    state: state?.rack === rack ? state : null,
    setState,
    reload: () => setLoads((n) => n + 1),
  };
};

const useDownloadCertificate = () => {
  const download = Runtime.useDownload();
  const handleError = Status.useErrorHandler();
  return (certificate: CertificateInfo, name: string) =>
    handleError(
      async () =>
        await download({
          open: async () => Runtime.toStream(toDER(certificate.pem)),
          name,
          extension: "der",
        }),
      "Failed to download the Driver certificate",
    );
};

interface DriverCertificateCardProps {
  certificate: CertificateInfo;
  /** The name of the downloaded file, without its extension. */
  filename: string;
}

const DriverCertificateCard = ({
  certificate,
  filename,
}: DriverCertificateCardProps): ReactElement => {
  const downloadCertificate = useDownloadCertificate();
  return (
    <Card
      actions={
        <>
          <CopyButton thumbprint={certificate.thumbprint} />
          <Button.Button
            size="small"
            variant="text"
            textColor={9}
            tooltip="Download as DER"
            onClick={() => downloadCertificate(certificate, filename)}
          >
            <Icon.Download />
            Download
          </Button.Button>
        </>
      }
    >
      <Description.List level="small">
        <ThumbprintDetail value={certificate.thumbprint} />
        <Detail label="Expires">{formatExpiry(certificate.notAfter)}</Detail>
      </Description.List>
    </Card>
  );
};

const REGENERATE_FAILED = "Failed to regenerate the Driver certificate";

interface DriverCertificateModalParams {
  rackKey: rack.Key;
}

const DriverCertificateModal = ({
  rackKey,
}: Modals.ContentProps<DriverCertificateModalParams, void>): ReactElement => {
  const client = Synnax.use();
  const canRegenerate = Access.useUpdateGranted(rack.resourceID(rackKey));
  const confirm = Modals.useConfirm();
  const handleError = Status.useErrorHandler();
  const [regenerating, setRegenerating] = useState(false);
  Rack.useEnsure({ key: rackKey });
  const rackName = Rack.useName({ key: rackKey });
  const { state, setState } = useCertificates(rackKey);
  const certificates = state?.variant === "success" ? state.certificates : null;
  const current = certificates?.current;
  const renewal = certificates?.next;
  const handleRegenerate = () =>
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      const confirmed = await confirm({
        message: "Regenerate Driver certificate",
        description:
          "Each server must trust the new certificate before the Driver can connect to it again.",
        confirm: { label: "Regenerate" },
      });
      if (confirmed !== true) return;
      setRegenerating(true);
      try {
        const next = await executeCertificateCommand(
          client,
          rackKey,
          REGENERATE_CERTIFICATE_COMMAND_TYPE,
        );
        setState({ rack: rackKey, variant: "success", certificates: next });
      } catch (e) {
        handleError(e, REGENERATE_FAILED);
      }
      setRegenerating(false);
    }, REGENERATE_FAILED);
  let body: ReactElement;
  if (state == null) body = <Note>Loading the Driver certificate</Note>;
  else if (state.variant === "error") body = <Status.Summary status={state.status} />;
  else
    body = (
      <>
        <Text.Text color={9}>
          The Driver presents this certificate to each OPC UA server that it connects to
          with security.
        </Text.Text>
        <DriverCertificateCard
          certificate={state.certificates.current}
          filename="driver"
        />
        {renewal != null && (
          <Flex.Box y gap="medium">
            <Text.Text level="h5" weight={500} color={11}>
              Renewal
            </Text.Text>
            <Text.Text color={9}>
              The Driver uses this certificate when every server trusts it. Add it to
              each server that does not accept it automatically.
            </Text.Text>
            <DriverCertificateCard certificate={renewal} filename="driver-renewal" />
          </Flex.Box>
        )}
      </>
    );

  return (
    <Modal.Frame className={CSS.B("opc-driver-certificate")}>
      <Modal.Header icon={<Icon.Logo.OPCUA />}>
        {[rackName ?? "Driver", "OPC UA Driver certificate"]}
      </Modal.Header>
      <Modal.Body gap="large">{body}</Modal.Body>
      <Modal.Footer>
        <Nav.Bar.End gap="small">
          {canRegenerate && (
            <Button.Button
              variant="outlined"
              disabled={current == null}
              status={regenerating ? "loading" : undefined}
              onClick={handleRegenerate}
            >
              <Icon.Refresh />
              Regenerate
            </Button.Button>
          )}
        </Nav.Bar.End>
      </Modal.Footer>
    </Modal.Frame>
  );
};

/**
 * Opens the certificate that the Driver on a rack presents to OPC UA servers, with
 * actions to download it and to regenerate it.
 */
export const useDriverCertificateModal = Modals.createPrompt<
  void,
  DriverCertificateModalParams
>(DriverCertificateModal);

export interface DriverCertificateProps {
  rack: rack.Key;
}

/**
 * Shows the thumbprint of the certificate the Driver on the rack presents to servers,
 * with actions to copy it, download it, and open the Driver certificate.
 */
export const DriverCertificate = ({ rack }: DriverCertificateProps): ReactElement => {
  const { state, reload } = useCertificates(rack);
  const downloadCertificate = useDownloadCertificate();
  const openModal = useDriverCertificateModal();
  if (rack === 0)
    return <Note>Select where to connect from to show its certificate.</Note>;
  if (state == null) return <Note>Loading the Driver certificate</Note>;
  if (state.variant === "error") return <Status.Summary status={state.status} />;
  const { current } = state.certificates;
  const handleManage = () => {
    void openModal({ rackKey: rack }).then(reload);
  };
  return (
    <InlineCard
      actions={
        <>
          <CopyButton thumbprint={current.thumbprint} iconOnly />
          <Button.Button
            size="small"
            variant="text"
            textColor={9}
            tooltip="Download as DER"
            onClick={() => downloadCertificate(current, "driver")}
          >
            <Icon.Download />
          </Button.Button>
          <Button.Button
            size="small"
            variant="text"
            textColor={9}
            tooltip="Manage"
            onClick={handleManage}
          >
            <Icon.Settings />
          </Button.Button>
        </>
      }
    >
      <Description.List level="small">
        <ThumbprintDetail value={current.thumbprint} />
      </Description.List>
    </InlineCard>
  );
};

export interface PinnedThumbprintProps {
  /** The key of the server certificate that the device trusts. */
  certificate: certificate.Key;
  /** Whether to ask the user to confirm a certificate that the Driver trusted. */
  unconfirmed: boolean;
  /** Confirms the certificate and saves the server. */
  onTrust: () => void;
}

/**
 * Shows the thumbprint of the server certificate that the device trusts, to compare
 * with the one on the server. Warns about a certificate that the Driver trusted
 * automatically, with a button to confirm it. Shows nothing until the certificate
 * loads.
 */
export const PinnedThumbprint = ({
  certificate: key,
  unconfirmed,
  onTrust,
}: PinnedThumbprintProps): ReactElement | null => {
  const result = Certificate.useResult(key === "" ? null : { key });
  const thumbprint = result.data?.details?.sha1.toUpperCase();
  if (thumbprint == null) return null;
  return (
    <Form.Aligned gap={2}>
      <InlineCard actions={<CopyButton thumbprint={thumbprint} iconOnly />}>
        <Description.List level="small">
          <ThumbprintDetail value={thumbprint} />
        </Description.List>
      </InlineCard>
      {unconfirmed && (
        <Flex.Box x align="center" justify="between" gap="medium">
          <Input.HelpText variant="warning">
            Trusted automatically. Compare this thumbprint with the server's.
          </Input.HelpText>
          <Button.Button size="small" variant="filled" onClick={onTrust}>
            Trust and connect
          </Button.Button>
        </Flex.Box>
      )}
    </Form.Aligned>
  );
};

export interface ServerCertificateProps {
  /** Whether the device trusts a server certificate. */
  trusted: boolean;
  /** The certificate the server presented on a failed connect. */
  offer: CertificateInfo | null;
  onTrust: (offer: CertificateInfo) => void;
}

const NO_CERTIFICATE_NOTE = "No certificate yet. Connect to get one from the server.";

const OFFER_NOTE =
  "The server sent this certificate. Compare its thumbprint with the certificate on the server, then trust it.";

const CHANGED_NOTE =
  "The server sent a different certificate. Compare its thumbprint with the certificate on the server, then trust it.";

/**
 * Says how the device trusts a server certificate, and offers one the server sent. It
 * lines up with the controls of the form section that holds it.
 */
export const ServerCertificate = ({
  trusted,
  offer,
  onTrust,
}: ServerCertificateProps): ReactElement | null => {
  let note: string | null = trusted ? null : NO_CERTIFICATE_NOTE;
  if (offer != null) note = trusted ? CHANGED_NOTE : OFFER_NOTE;
  if (note == null) return null;
  return (
    <Form.Aligned gap={2}>
      <Text.Text level="small" color={9} className={CSS.BE("opc-certificate", "line")}>
        {note}
      </Text.Text>
      {offer != null && (
        <Card
          actions={
            <Button.Button size="small" variant="filled" onClick={() => onTrust(offer)}>
              Trust and connect
            </Button.Button>
          }
        >
          <Description.List level="small">
            <Detail label="Subject">{offer.subject}</Detail>
            <ThumbprintDetail value={offer.thumbprint} />
            <Detail label="Expires">{formatExpiry(offer.notAfter)}</Detail>
          </Description.List>
        </Card>
      )}
    </Form.Aligned>
  );
};
