// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! The check of a Core's certificate against the certificates that the operating system
//! trusts and the CA certificates that a person adds.

#[cfg(not(target_os = "macos"))]
pub use rustls_platform_verifier::Verifier;

#[cfg(target_os = "macos")]
pub use macos::Verifier;

#[cfg(target_os = "macos")]
mod macos {
    use std::sync::Arc;

    use openssl::pkey::KeyType;
    use openssl::x509::{X509, X509Ref};
    use rustls::client::WebPkiServerVerifier;
    use rustls::client::danger::{HandshakeSignatureValid, ServerCertVerified, ServerCertVerifier};
    use rustls::crypto::CryptoProvider;
    use rustls::pki_types::{CertificateDer, ServerName, UnixTime};
    use rustls::{DigitallySignedStruct, Error, RootCertStore, SignatureScheme};

    /// The check of the operating system. macOS refuses ML-DSA, so a certificate is also
    /// valid when it passes the full check against the extra roots, and could not pass it
    /// without ML-DSA.
    #[derive(Debug)]
    pub struct Verifier {
        system: rustls_platform_verifier::Verifier,
        /// None when there are no extra roots.
        extra: Option<Extra>,
    }

    /// Checks that trust the extra roots alone.
    #[derive(Debug)]
    struct Extra {
        full: Arc<WebPkiServerVerifier>,
        /// The same check without the ML-DSA algorithms.
        classical: Arc<WebPkiServerVerifier>,
    }

    impl Verifier {
        /// Returns a verifier that trusts the certificates that macOS trusts, and roots.
        pub fn new_with_extra_roots(
            roots: Vec<CertificateDer<'static>>,
            provider: Arc<CryptoProvider>,
        ) -> Result<Self, Error> {
            let (store, warning) = readable(&roots);
            if let Some(warning) = warning {
                eprintln!("{warning}");
            }
            let extra = if store.is_empty() {
                None
            } else {
                let store = Arc::new(store);
                let check = |provider: Arc<CryptoProvider>| {
                    WebPkiServerVerifier::builder_with_provider(store.clone(), provider)
                        .build()
                        .map_err(|e| Error::General(e.to_string()))
                };
                Some(Extra {
                    full: check(provider.clone())?,
                    // It has no ML-DSA.
                    classical: check(Arc::new(rustls_openssl::default_provider()))?,
                })
            };
            let system = rustls_platform_verifier::Verifier::new_with_extra_roots(roots, provider)?;
            Ok(Self { system, extra })
        }
    }

    /// Returns the roots that webpki can read, and a warning when it cannot read each one.
    /// macOS can still trust the others.
    pub(super) fn readable(roots: &[CertificateDer<'static>]) -> (RootCertStore, Option<String>) {
        let mut store = RootCertStore::empty();
        let (_, skipped) = store.add_parsable_certificates(roots.iter().cloned());
        let warning = (skipped > 0).then(|| {
            format!(
                "tls proxy: cannot read {skipped} of {} extra CA certificates, so a \
                 certificate that uses ML-DSA from such a CA is not trusted",
                roots.len()
            )
        });
        (store, warning)
    }

    /// Returns true when the certificate has an ML-DSA key or an ML-DSA signature.
    fn uses_ml_dsa(certificate: &CertificateDer<'_>) -> bool {
        let Ok(certificate) = X509::from_der(certificate) else {
            return false;
        };
        let signature = certificate.signature_algorithm().object().nid();
        signature
            .long_name()
            .is_ok_and(|name| name.starts_with("ML-DSA-"))
            || has_ml_dsa_key(&certificate)
    }

    fn has_ml_dsa_key(certificate: &X509Ref) -> bool {
        certificate.public_key().is_ok_and(|key| {
            [KeyType::ML_DSA_44, KeyType::ML_DSA_65, KeyType::ML_DSA_87]
                .into_iter()
                .any(|kind| key.is_a(kind))
        })
    }

    impl ServerCertVerifier for Verifier {
        fn verify_server_cert(
            &self,
            end_entity: &CertificateDer<'_>,
            intermediates: &[CertificateDer<'_>],
            server_name: &ServerName<'_>,
            ocsp_response: &[u8],
            now: UnixTime,
        ) -> Result<ServerCertVerified, Error> {
            let check = |verifier: &dyn ServerCertVerifier| {
                verifier.verify_server_cert(
                    end_entity,
                    intermediates,
                    server_name,
                    ocsp_response,
                    now,
                )
            };
            let sent_ml_dsa = || {
                std::iter::once(end_entity)
                    .chain(intermediates)
                    .any(uses_ml_dsa)
            };
            let Some(extra) = self.extra.as_ref().filter(|_| sent_ml_dsa()) else {
                return check(&self.system);
            };
            match check(extra.full.as_ref()) {
                // What the Core sent does not show that ML-DSA is on the path: anyone can
                // sign the public key of a CA with ML-DSA. The two checks try the same
                // paths, so when only the full one passes, its path needs ML-DSA.
                Ok(verified)
                    if X509::from_der(end_entity).is_ok_and(|leaf| has_ml_dsa_key(&leaf))
                        || check(extra.classical.as_ref()).is_err() =>
                {
                    Ok(verified)
                }
                Ok(_) => check(&self.system),
                // macOS gives the same error for each ML-DSA certificate, so this one says
                // more.
                Err(e) => check(&self.system).map_err(|_| e),
            }
        }

        fn verify_tls12_signature(
            &self,
            message: &[u8],
            cert: &CertificateDer<'_>,
            dss: &DigitallySignedStruct,
        ) -> Result<HandshakeSignatureValid, Error> {
            self.system.verify_tls12_signature(message, cert, dss)
        }

        fn verify_tls13_signature(
            &self,
            message: &[u8],
            cert: &CertificateDer<'_>,
            dss: &DigitallySignedStruct,
        ) -> Result<HandshakeSignatureValid, Error> {
            self.system.verify_tls13_signature(message, cert, dss)
        }

        fn supported_verify_schemes(&self) -> Vec<SignatureScheme> {
            self.system.supported_verify_schemes()
        }
    }
}

#[cfg(test)]
mod tests {
    use std::io;
    use std::net::Ipv4Addr;
    use std::sync::Arc;

    use openssl::x509::X509;
    #[cfg(target_os = "macos")]
    use rcgen::{BasicConstraints, CertificateParams, CustomExtension, IsCa, KeyPair};
    use rcgen::{ExtendedKeyUsagePurpose, PKCS_ECDSA_P384_SHA384, PKCS_ML_DSA_87};
    use rustls::crypto::{CryptoProvider, aws_lc_rs};
    use rustls::{CertificateError, ClientConfig, Error, ServerConfig};
    use tokio::net::{TcpListener, TcpStream};
    use tokio_rustls::{TlsAcceptor, TlsConnector};

    use crate::certificate::testutil::{Authority, Identity};
    use crate::crypto::{cnsa2_provider, default_provider};
    use crate::tls_proxy;
    #[cfg(target_os = "macos")]
    use crate::{trust::Verifier, trust::macos::readable};

    const HOST: &str = "127.0.0.1";

    /// macOS limits the life of a certificate that is valid from July 2019 or later.
    const FIRST_YEAR: i32 = 2019;

    /// Connects to a Core with the identity, with the CNSA 2.0 TLS of the proxy and the
    /// CA in the file that `SYNNAX_CLIENT_CA_CERT` names.
    async fn connect(ca: Option<&Authority>, identity: Identity) -> io::Result<()> {
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join("ca.crt");
        if let Some(ca) = ca {
            let pem = X509::from_der(&ca.certificate).unwrap().to_pem().unwrap();
            std::fs::write(&path, pem).unwrap();
        }
        let config = tls_proxy::config(ca.map(|_| path.as_os_str())).unwrap();
        connect_with(config, identity).await
    }

    /// Connects to a Core with the identity, which takes ML-KEM-1024 only.
    async fn connect_with(
        config: ClientConfig,
        Identity { chain, key }: Identity,
    ) -> io::Result<()> {
        let provider = CryptoProvider {
            kx_groups: vec![aws_lc_rs::kx_group::MLKEM1024],
            ..aws_lc_rs::default_provider()
        };
        let server = ServerConfig::builder_with_provider(Arc::new(provider))
            .with_protocol_versions(&[&rustls::version::TLS13])
            .unwrap()
            .with_no_client_auth()
            .with_single_cert(chain, key)
            .unwrap();
        let acceptor = TlsAcceptor::from(Arc::new(server));
        let listener = TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).await.unwrap();
        let addr = listener.local_addr().unwrap();
        tokio::spawn(async move {
            let (tcp, _) = listener.accept().await.unwrap();
            let _ = acceptor.accept(tcp).await;
        });
        let tcp = TcpStream::connect(addr).await.unwrap();
        TlsConnector::from(Arc::new(config))
            .connect(HOST.try_into().unwrap(), tcp)
            .await
            .map(|_| ())
    }

    /// Returns why the connection refused the certificate.
    async fn refusal(ca: Option<&Authority>, identity: Identity) -> CertificateError {
        let err = connect(ca, identity).await.unwrap_err();
        match err.get_ref().and_then(|e| e.downcast_ref()) {
            Some(Error::InvalidCertificate(reason)) => reason.clone(),
            _ => panic!("{err}"),
        }
    }

    #[tokio::test]
    async fn trusts_an_ml_dsa_87_certificate_of_the_extra_ca() {
        let ca = Authority::with(&PKCS_ML_DSA_87);
        connect(Some(&ca), ca.sign()).await.unwrap();
    }

    #[tokio::test]
    async fn trusts_certificates_of_an_extra_ca_with_another_algorithm() {
        for (ca, host) in [
            (&PKCS_ML_DSA_87, &PKCS_ECDSA_P384_SHA384),
            (&PKCS_ECDSA_P384_SHA384, &PKCS_ML_DSA_87),
        ] {
            let ca = Authority::with(ca).with_host_keys(host);
            let identity = ca.sign_for(&[HOST], FIRST_YEAR, 2120);
            connect(Some(&ca), identity).await.unwrap();
        }
    }

    #[tokio::test]
    async fn trusts_a_p384_certificate_under_an_ml_dsa_87_root() {
        let ca = Authority::with(&PKCS_ML_DSA_87);
        let intermediate = ca.intermediate(&PKCS_ECDSA_P384_SHA384);
        let mut identity = intermediate.sign_for(&[HOST], FIRST_YEAR, 2120);
        connect(Some(&ca), identity).await.unwrap();
        // A Core does not have to send the root.
        identity = intermediate.sign_for(&[HOST], FIRST_YEAR, 2120);
        identity.chain.pop();
        connect(Some(&ca), identity).await.unwrap();
    }

    /// Only macOS limits the life of a certificate.
    #[cfg(target_os = "macos")]
    #[tokio::test]
    async fn keeps_the_macos_check_when_an_ml_dsa_certificate_signs_nothing() {
        let ca = Authority::with(&PKCS_ECDSA_P384_SHA384);
        let mut identity = ca.sign();
        refusal(Some(&ca), identity).await;
        identity = ca.sign();
        let other = Authority::with(&PKCS_ML_DSA_87);
        identity.chain.insert(1, other.certificate.clone());
        refusal(Some(&ca), identity).await;
    }

    #[cfg(target_os = "macos")]
    #[tokio::test]
    async fn keeps_the_macos_check_when_an_ml_dsa_key_signs_the_key_of_the_extra_ca() {
        let ca = Authority::with(&PKCS_ECDSA_P384_SHA384);
        let other = Authority::with(&PKCS_ML_DSA_87);
        let mut identity = ca.sign();
        identity.chain.insert(1, other.cross_sign(&ca));
        refusal(Some(&ca), identity).await;
        identity = ca.sign_for(&[HOST], FIRST_YEAR, 2120);
        identity.chain.insert(1, other.cross_sign(&ca));
        connect(Some(&ca), identity).await.unwrap();
    }

    /// Other systems refuse such a file, as before.
    #[cfg(target_os = "macos")]
    #[test]
    fn takes_an_extra_ca_that_only_macos_can_read() {
        let key = KeyPair::generate_for(&PKCS_ECDSA_P384_SHA384).unwrap();
        let mut params = CertificateParams::default();
        params.is_ca = IsCa::Ca(BasicConstraints::Unconstrained);
        // The CRL distribution points must be a sequence, not a null.
        params.custom_extensions = vec![CustomExtension::from_oid_content(
            &[2, 5, 29, 31],
            vec![5, 0],
        )];
        let root = params.self_signed(&key).unwrap().der().clone();
        let ca = Authority::with(&PKCS_ML_DSA_87);
        let (store, warning) = readable(&[root.clone(), ca.certificate.clone()]);
        assert_eq!(store.len(), 1);
        assert!(warning.unwrap().contains("cannot read 1 of 2 extra CA"));
        assert_eq!(readable(std::slice::from_ref(&ca.certificate)).1, None);
        Verifier::new_with_extra_roots(vec![root], Arc::new(cnsa2_provider())).unwrap();
    }

    #[tokio::test]
    async fn trusts_a_p384_certificate_of_the_extra_ca() {
        let ca = Authority::with(&PKCS_ECDSA_P384_SHA384);
        let identity = ca.sign_for(&[HOST], FIRST_YEAR, 2120);
        connect(Some(&ca), identity).await.unwrap();
    }

    #[tokio::test]
    async fn trusts_the_same_extra_ca_in_the_default_mode() {
        let ca = Authority::with(&PKCS_ML_DSA_87);
        let other = Authority::with(&PKCS_ML_DSA_87);
        let config = || {
            let mut provider = default_provider();
            provider.kx_groups = cnsa2_provider().kx_groups;
            tls_proxy::config_trusting(vec![ca.certificate.clone()], provider).unwrap()
        };
        connect_with(config(), ca.sign()).await.unwrap();
        connect_with(config(), other.sign()).await.unwrap_err();
    }

    #[tokio::test]
    async fn trusts_a_replaced_ca_that_the_extra_ca_signed() {
        for (old, new) in [
            (&PKCS_ECDSA_P384_SHA384, &PKCS_ML_DSA_87),
            (&PKCS_ML_DSA_87, &PKCS_ECDSA_P384_SHA384),
            (&PKCS_ML_DSA_87, &PKCS_ML_DSA_87),
        ] {
            let (old, new) = (Authority::with(old), Authority::with(new));
            let identity = || {
                let mut identity = new.sign_for(&[HOST], FIRST_YEAR, 2120);
                identity.chain.insert(1, old.certificate.clone());
                identity
            };
            refusal(Some(&old), identity()).await;
            let mut crossed = identity();
            crossed.chain.insert(1, old.cross_sign(&new));
            connect(Some(&old), crossed).await.unwrap();
            connect(Some(&new), identity()).await.unwrap();
        }
    }

    #[tokio::test]
    async fn refuses_an_ml_dsa_87_certificate_of_another_ca() {
        let (ca, other) = (
            Authority::with(&PKCS_ML_DSA_87),
            Authority::with(&PKCS_ML_DSA_87),
        );
        refusal(Some(&ca), other.sign()).await;
        refusal(None, other.sign()).await;
    }

    #[tokio::test]
    async fn refuses_a_p384_certificate_of_another_ca() {
        let ca = Authority::with(&PKCS_ML_DSA_87);
        let other = Authority::with(&PKCS_ECDSA_P384_SHA384);
        let identity = other.sign_for(&[HOST], FIRST_YEAR, 2120);
        refusal(Some(&ca), identity).await;
    }

    #[tokio::test]
    async fn refuses_an_ml_dsa_87_certificate_for_another_host() {
        let ca = Authority::with(&PKCS_ML_DSA_87);
        let reason = refusal(Some(&ca), ca.sign_for(&["10.0.0.5"], 2020, 2120)).await;
        assert!(
            matches!(
                reason,
                CertificateError::NotValidForName | CertificateError::NotValidForNameContext { .. }
            ),
            "{reason:?}"
        );
    }

    #[tokio::test]
    async fn refuses_an_expired_ml_dsa_87_certificate() {
        let ca = Authority::with(&PKCS_ML_DSA_87);
        let reason = refusal(Some(&ca), ca.sign_for(&[HOST], 2020, 2021)).await;
        assert!(
            matches!(
                reason,
                CertificateError::Expired | CertificateError::ExpiredContext { .. }
            ),
            "{reason:?}"
        );
    }

    #[tokio::test]
    async fn refuses_an_ml_dsa_87_certificate_that_is_not_for_a_server() {
        let ca = Authority::with(&PKCS_ML_DSA_87);
        let identity = ca.sign_with(&[HOST], 2020, 2120, ExtendedKeyUsagePurpose::ClientAuth);
        refusal(Some(&ca), identity).await;
    }
}
