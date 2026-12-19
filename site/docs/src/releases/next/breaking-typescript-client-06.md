---
section: breaking
topic: TypeScript client
---

- A client with TLS that does not trust the certificate of the Core throws
  `UntrustedCertificate`. In Node.js, Bun, and Deno, the message is "The certificate of
  the Core at HOST:PORT is not trusted. Set caCert or SYNNAX_CLIENT_CA_CERT to the CA
  certificate that signed it." In a browser, it is "This computer does not trust the
  certificate of the Core at HOST:PORT. Install the Core's CA certificate. See
  https://docs.synnaxlabs.com/reference/enterprise/certificates#install-the-certificate."
