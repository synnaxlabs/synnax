---
section: breaking
topic: TypeScript client
---

- A client without TLS against a Core with TLS throws `RequiresTLS`. In Node.js, Bun,
  and Deno, this happens only when the client does not trust the certificate of the
  Core. There, the message is "The Core at HOST:PORT uses TLS. Set insecure: false or
  SYNNAX_CLIENT_INSECURE=false. Set caCert or SYNNAX_CLIENT_CA_CERT to the CA
  certificate that signed it." In a browser, the message is "The Core at HOST:PORT uses
  TLS. Connect with TLS." When the browser does not trust the certificate, it is "The
  Core at HOST:PORT uses TLS, but this computer does not trust its certificate. Install
  the Core's CA certificate, then connect with TLS. See
  https://docs.synnaxlabs.com/reference/enterprise/certificates#install-the-certificate."
