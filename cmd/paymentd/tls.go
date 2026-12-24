package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"
)

// tlsReloadEvery is the least time between two looks at the certificate files. They are read when a connection asks, not
// on a timer.
const tlsReloadEvery = time.Second

// serverTLS is the listeners' TLS configuration, or nil when none is configured. Callers are asked for a
// certificate and one that is offered is verified against the private CA; whether a call needs one is the
// authenticator's decision, so a probe with none can still reach /healthz and /readyz.
//
// The files are read again as connections arrive, so a rotated certificate or CA is used with no restart. It is an
// error for them to be unusable at start; later, the last usable ones stay in use and a warning says why.
func serverTLS(s settings, log *slog.Logger) (*tls.Config, error) {
	if s.TLSCertFile == "" {
		return nil, nil
	}
	files := &tlsFiles{cert: s.TLSCertFile, key: s.TLSKeyFile, log: log, looked: time.Now()}
	if s.Auth == authMTLS {
		files.ca = s.TLSClientCAFile
	}
	if _, err := files.load(); err != nil {
		return nil, err
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, GetConfigForClient: files.current}, nil
}

// tlsFiles is what the certificate files held when they were last usable.
type tlsFiles struct {
	cert, key, ca string // ca is empty when callers are not verified
	log           *slog.Logger

	mu     sync.Mutex
	looked time.Time
	held   [3][]byte
	config *tls.Config
}

// current is the configuration of one new connection.
func (f *tlsFiles) current(*tls.ClientHelloInfo) (*tls.Config, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if time.Since(f.looked) >= tlsReloadEvery {
		f.looked = time.Now()
		switch changed, err := f.load(); {
		case err != nil: // half of a rotation, or a bad one: what worked goes on working
			f.log.Warn("the TLS files could not be reloaded; the ones in use stay in use", "error", err.Error())
		case changed:
			f.log.Info("the TLS files were reloaded")
		}
	}
	return f.config, nil
}

// load reads the files and, if they differ from what is held, makes a configuration of them.
func (f *tlsFiles) load() (changed bool, err error) {
	var now [3][]byte
	if now[0], err = os.ReadFile(f.cert); err == nil {
		now[1], err = os.ReadFile(f.key)
	}
	if err != nil {
		return false, fmt.Errorf("PAYMENT_TLS_CERT_FILE / PAYMENT_TLS_KEY_FILE: %w", err)
	}
	if f.ca != "" {
		if now[2], err = os.ReadFile(f.ca); err != nil {
			return false, fmt.Errorf("PAYMENT_TLS_CLIENT_CA_FILE: %w", err)
		}
	}
	if f.config != nil && bytes.Equal(now[0], f.held[0]) && bytes.Equal(now[1], f.held[1]) && bytes.Equal(now[2], f.held[2]) {
		return false, nil
	}
	pair, err := tls.X509KeyPair(now[0], now[1])
	if err != nil {
		return false, fmt.Errorf("PAYMENT_TLS_CERT_FILE / PAYMENT_TLS_KEY_FILE: %w", err)
	}
	// NextProtos is what the HTTP and gRPC servers would have added to the configuration this one stands in for.
	cfg := &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1"}}
	if f.ca != "" {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(now[2]) {
			return false, errors.New("PAYMENT_TLS_CLIENT_CA_FILE holds no PEM certificate")
		}
		cfg.ClientCAs, cfg.ClientAuth = pool, tls.VerifyClientCertIfGiven
	}
	f.held, f.config = now, cfg
	return true, nil
}
