// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Command nethttp serves a Freighter unary echo route through net/http: HTTP/1.1 and
// h2c
// on one address, and HTTP/2 over TLS on another. It writes the PEM certificate of the
// TLS address to the file that -cert names, then prints "ready".
package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"flag"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/synnaxlabs/freighter"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/x/errors"
)

type message struct {
	ID      int    `json:"id"      msgpack:"id"`
	Message string `json:"message" msgpack:"message"`
}

func main() {
	addr := flag.String("addr", "127.0.0.1:9090", "address for HTTP/1.1 and h2c")
	tlsAddr := flag.String("tls-addr", "127.0.0.1:9443", "address for HTTP/2 over TLS")
	certFile := flag.String("cert", "cert.pem", "file to write the certificate to")
	flag.Parse()
	ctx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	defer stop()
	router, err := fhttp.NewRouter(
		ctx,
		fhttp.RouterConfig{Errors: errors.NewCodec(freighter.ErrorProvider())},
	)
	if err != nil {
		log.Fatal(err)
	}
	router.NewUnaryServer[message, message]("/echo").BindHandler(
		func(_ context.Context, m message) (message, error) { return m, nil },
	)
	cert, err := selfSigned(*certFile)
	if err != nil {
		log.Fatal(err)
	}
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)
	plain := &http.Server{
		Addr:              *addr,
		Handler:           router,
		Protocols:         &protocols,
		ReadHeaderTimeout: 5 * time.Second,
	}
	secure := &http.Server{
		Addr:              *tlsAddr,
		Handler:           router,
		TLSConfig:         &tls.Config{Certificates: []tls.Certificate{cert}},
		ReadHeaderTimeout: 5 * time.Second,
	}
	plainLis, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	secureLis, err := net.Listen("tcp", *tlsAddr)
	if err != nil {
		log.Fatal(err)
	}
	go func() { serve(plain.Serve(plainLis)) }()
	go func() { serve(secure.ServeTLS(secureLis, "", "")) }()
	fmt.Println("ready")
	<-ctx.Done()
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := errors.Combine(
		plain.Shutdown(shutdown),
		secure.Shutdown(shutdown),
	); err != nil {
		log.Fatal(err)
	}
	router.Stop()
}

func serve(err error) {
	if !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

// selfSigned makes a certificate for 127.0.0.1 and writes its PEM to file.
func selfSigned(file string) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(file, certPEM, 0o600); err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}
