// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package kafka

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/stringer"
	"github.com/synnaxlabs/x/validate"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"
)

// defaultPort is the port of a seed broker whose address names none.
const defaultPort = "9092"

// testConnection tests a connection to the cluster of conn one stage at a time: dial,
// TLS, SASL, metadata, and each broker that the cluster advertises. It returns a
// driver.Failure for the first stage that fails.
func testConnection(ctx context.Context, conn probeConnection) error {
	tcp, addr, err := dialSeed(ctx, conn)
	if err != nil {
		return err
	}
	if conn.tls != nil {
		err = handshake(ctx, tcp, addr, conn)
	}
	if cErr := tcp.Close(); cErr != nil && !errors.Is(cErr, net.ErrClosed) {
		return cErr
	}
	if err != nil {
		return err
	}
	return testCluster(ctx, conn)
}

// dialSeed opens a TCP connection to the first seed broker of conn that answers, and
// returns its address.
func dialSeed(ctx context.Context, conn probeConnection) (net.Conn, string, error) {
	var dialer net.Dialer
	brokers := conn.brokers
	errs := make([]error, len(brokers))
	for i, addr := range brokers {
		addr = withPort(addr)
		dialCtx, cancel := context.WithTimeout(ctx, conn.stageTimeout)
		tcp, err := dialer.DialContext(dialCtx, "tcp", addr)
		cancel()
		if err == nil {
			return tcp, addr, nil
		}
		errs[i] = err
	}
	return nil, "", unreachable(brokers, errs)
}

// reachCluster dials every seed broker of conn at once and returns conn with only the
// first that takes a TCP connection, so that each client of the result starts from a
// broker that answers. It fails as dialSeed does when no seed broker answers.
func reachCluster(ctx context.Context, conn probeConnection) (probeConnection, error) {
	brokers := conn.brokers
	ctx, cancel := context.WithTimeout(ctx, conn.stageTimeout)
	defer cancel()
	var dialer net.Dialer
	errs := make([]error, len(brokers))
	done := make(chan int, len(brokers))
	for i, addr := range brokers {
		go func() {
			tcp, err := dialer.DialContext(ctx, "tcp", withPort(addr))
			if err == nil {
				err = tcp.Close()
			}
			errs[i] = err
			done <- i
		}()
	}
	for range brokers {
		if i := <-done; errs[i] == nil {
			conn.brokers = []string{withPort(brokers[i])}
			return conn, nil
		}
	}
	return probeConnection{}, unreachable(brokers, errs)
}

// unreachable returns the failure for seed brokers that each failed to connect with the
// error at the same index of errs.
func unreachable(brokers []string, errs []error) error {
	failures := make([]string, len(brokers))
	for i, addr := range brokers {
		failures[i] = fmt.Sprintf("Could not reach %s: %s.", withPort(addr), errs[i])
	}
	return driver.Failure{
		Message: "Failed to reach broker",
		Description: strings.Join(failures, " ") + " Check the address and port of " +
			"each broker, and that the network of the Core can reach them.",
	}
}

// withPort returns addr with defaultPort when it names no port, as the Kafka client
// reads a seed broker address.
func withPort(addr string) string {
	if _, _, err := net.SplitHostPort(addr); err == nil {
		return addr
	}
	return net.JoinHostPort(strings.Trim(addr, "[]"), defaultPort)
}

// handshake runs the TLS handshake of conn on tcp, the connection to addr.
func handshake(
	ctx context.Context,
	tcp net.Conn,
	addr string,
	conn probeConnection,
) error {
	ctx, cancel := context.WithTimeout(ctx, conn.stageTimeout)
	defer cancel()
	return driver.Handshake(ctx, tcp, addr, conn.tls)
}

// testCluster authenticates, reads the cluster metadata, and reaches each broker that
// the metadata advertises.
func testCluster(ctx context.Context, conn probeConnection) error {
	var auth authHook
	cl, err := conn.open(
		kgo.DialTimeout(conn.stageTimeout),
		kgo.RequestRetries(1),
		kgo.WithHooks(&auth),
	)
	if err != nil {
		return settingsFailure(err)
	}
	defer cl.Close()
	mdCtx, cancel := context.WithTimeout(ctx, conn.stageTimeout)
	md, err := kadm.NewClient(cl).BrokerMetadata(mdCtx)
	cancel()
	if err == nil {
		return testBrokers(ctx, cl, md.Brokers, conn.stageTimeout)
	}
	return clusterFailure(conn, &auth, err)
}

// settingsFailure returns the failure for err, the reason that the cluster settings
// cannot open a client.
func settingsFailure(err error) error {
	// The text can start with a field path, which keeps its case.
	reason := errors.MessageWithout(err, validate.ErrValidation)
	reason = strings.TrimSuffix(reason, ".")
	return driver.Failure{
		Message:     "Invalid cluster settings",
		Description: reason + ". Edit the cluster settings.",
	}
}

// clusterFailure returns the failure for err, the error of a metadata request that a
// client with the hook auth sent to the cluster of conn.
func clusterFailure(conn probeConnection, auth *authHook, err error) error {
	if conn.sasl != nil &&
		(saslFailure(err) || auth.dropped.Load()) {
		return driver.Failure{
			Message: "Authentication failed",
			Description: fmt.Sprintf(
				"%s Check the username, the password, and the SASL mechanism.",
				stringer.Sentence(err.Error()),
			),
		}
	}
	return metadataFailure(err, conn.stageTimeout)
}

// authHook records whether a broker closed a connection while it authenticated the
// client, which some brokers do in place of an error response.
type authHook struct{ dropped atomic.Bool }

var _ kgo.HookBrokerE2E = (*authHook)(nil)

// OnBrokerE2E implements kgo.HookBrokerE2E.
func (h *authHook) OnBrokerE2E(_ kgo.BrokerMetadata, key int16, e2e kgo.BrokerE2E) {
	if key == kmsg.SASLAuthenticate.Int16() && e2e.WriteErr == nil &&
		e2e.ReadErr != nil {
		h.dropped.Store(true)
	}
}

func saslFailure(err error) bool {
	return errors.Is(err, kerr.SaslAuthenticationFailed) ||
		errors.Is(err, kerr.UnsupportedSaslMechanism) ||
		errors.Is(err, kerr.IllegalSaslState)
}

func metadataFailure(err error, timeout time.Duration) error {
	const hint = "Check that the TLS and SASL settings match the listener of the broker."
	switch {
	case errors.Is(err, kerr.ClusterAuthorizationFailed),
		errors.Is(err, kerr.TopicAuthorizationFailed):
		return driver.Failure{
			Message: "Not authorized to read metadata",
			Description: fmt.Sprintf(
				"%s Grant the user the Describe operation on the cluster.",
				stringer.Sentence(err.Error()),
			),
		}
	case errors.Is(err, context.DeadlineExceeded):
		return driver.Failure{
			Message: "Broker did not answer",
			Description: fmt.Sprintf(
				"The broker did not answer within %s. %s", timeout, hint,
			),
		}
	default:
		return driver.Failure{
			Message:     "Failed to read cluster metadata",
			Description: stringer.Sentence(err.Error()) + " " + hint,
		}
	}
}

// testBrokers reaches each broker of brokers through cl, which dials the address that
// the cluster advertises for it. It returns a driver.Failure for the broker with the
// lowest node ID that it cannot reach.
func testBrokers(
	ctx context.Context,
	cl *kgo.Client,
	brokers kadm.BrokerDetails,
	timeout time.Duration,
) error {
	brokers = slices.Clone(brokers)
	slices.SortFunc(brokers, func(a, b kadm.BrokerDetail) int {
		return int(a.NodeID - b.NodeID)
	})
	failures := make([]error, len(brokers))
	var wg sync.WaitGroup
	for i, b := range brokers {
		wg.Go(func() {
			addr := net.JoinHostPort(b.Host, strconv.Itoa(int(b.Port)))
			ctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			req := kmsg.NewPtrApiVersionsRequest()
			if _, err := cl.Broker(int(b.NodeID)).Request(ctx, req); err != nil {
				failures[i] = driver.Failure{
					Message: "Failed to reach broker",
					Description: fmt.Sprintf(
						"The cluster advertises broker %d at %s, which the Core cannot "+
							"reach: %s. Set the advertised listeners of the broker to an "+
							"address that the Core can reach.",
						b.NodeID,
						addr,
						err,
					),
				}
			}
		})
	}
	wg.Wait()
	for _, err := range failures {
		if err != nil {
			return err
		}
	}
	return nil
}
