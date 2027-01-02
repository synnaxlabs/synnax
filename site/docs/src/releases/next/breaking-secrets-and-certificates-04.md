---
section: breaking
topic: Secrets and certificates
---

- To change where or how a connection sends a secret, a user needs read access to that
  secret. This covers the address, URL, Driver, login, and TLS settings of Git remotes,
  Sift environments, Kafka clusters, MQTT brokers, RTSP cameras, and HTTP, WebSocket,
  and OPC UA servers. It also covers a new PEM for a certificate that one of them uses.
  A certificate that holds a private key needs the same access as a secret. Before,
  access to change the connection or the certificate was enough. The built-in roles work
  as before. If you made a role that can change these but not read secrets, add read
  access to the secrets that its users need. See
  [Roles](/reference/enterprise/users#roles).
