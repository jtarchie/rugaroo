//go:build rugaroo_prelude

package prelude

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// rbTLSSettings is what an OpenSSL::SSL::SSLContext holds when a socket takes it.
type rbTLSSettings struct {
	caFile, caPath            string
	certs                     []tls.Certificate
	min, max                  uint16
	verify, checkHost, system bool
}

// rbTLSContext is those settings with their files read. A nil roots is the system's certificates.
type rbTLSContext struct {
	rbTLSSettings
	roots *x509.CertPool
}

// load reads the CA files; a verifying context with neither files nor the system's certificates trusts nobody, as MRI's.
func (t rbTLSSettings) load() *rbTLSContext {
	if t.system {
		t.caFile, t.caPath = os.Getenv("SSL_CERT_FILE"), os.Getenv("SSL_CERT_DIR") // as OpenSSL; Go reads them on Linux only
	}
	c := &rbTLSContext{rbTLSSettings: t}
	if t.system && t.caFile == "" && t.caPath == "" {
		return c
	}
	c.roots = x509.NewCertPool()
	if t.caFile != "" {
		b, err := os.ReadFile(t.caFile)
		if err != nil && !t.system { // a missing SSL_CERT_FILE is no error, only no certificates
			panic(rbSSLError("SSL_CTX_load_verify_file: BIO lib"))
		}
		if !c.roots.AppendCertsFromPEM(b) && !t.system {
			panic(rbSSLError("SSL_CTX_load_verify_file: no certificate or crl found"))
		}
	}
	if t.caPath != "" {
		files, _ := filepath.Glob(filepath.Join(t.caPath, "*"))
		for _, f := range files {
			if b, err := os.ReadFile(f); err == nil {
				c.roots.AppendCertsFromPEM(b)
			}
		}
	}
	return c
}

func rbSSLError(msg string) any { return NewOpenSSL_SSL_SSLError(Ref(String(msg))) }

// check verifies the server's certificate, and its name when the program gave one. crypto/tls's own check cannot do the
// first without the second, which is what MRI does for a socket with no hostname.
func (c *rbTLSContext) check(cs tls.ConnectionState, host string) error {
	opts := x509.VerifyOptions{Roots: c.roots, Intermediates: x509.NewCertPool()}
	if c.checkHost {
		opts.DNSName = host
	}
	for _, cert := range cs.PeerCertificates[1:] {
		opts.Intermediates.AddCert(cert)
	}
	if _, err := cs.PeerCertificates[0].Verify(opts); err != nil {
		return rbTLSBadCert{err}
	}
	return nil
}

// rbTLSBadCert is a certificate check that failed.
type rbTLSBadCert struct{ error }

func (e rbTLSBadCert) Unwrap() error { return e.error }

// rbTLSConn is a TLS session as a socket handle's connection; its waits obey the timeout of the socket under it.
type rbTLSConn struct {
	*tls.Conn
	under *BasicSocket_Handle__
}

// rbTLSStart is SSLSocket#connect and #accept: the handshake over h's connection.
func rbTLSStart(h *BasicSocket_Handle__, c *rbTLSContext, host string, server bool) *BasicSocket_Handle__ {
	h.readable()
	conf := &tls.Config{Certificates: c.certs, MinVersion: max(c.min, tls.VersionTLS12), MaxVersion: c.max}
	call := "SSL_connect"
	var s *tls.Conn
	if server {
		call = "SSL_accept"
		s = tls.Server(h.c, conf)
	} else {
		conf.ServerName = host
		conf.InsecureSkipVerify = true //nolint:gosec // check, below, does the verifying the program asked for
		if c.verify {
			conf.VerifyConnection = func(cs tls.ConnectionState) error { return c.check(cs, host) }
		}
		s = tls.Client(h.c, conf)
	}
	ctx := context.Background()
	if t := h.tmo.Load(); t > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(t))
		defer cancel()
	}
	if err := s.HandshakeContext(ctx); err != nil {
		if ctx.Err() != nil {
			panic(rbTLSTimeout("readable"))
		}
		panic(rbTLSErr(err, call+" returned=1 errno=0 peeraddr="+h.c.RemoteAddr().String()+" state=error: "))
	}
	return rbSockNew("tls", &rbTLSConn{Conn: s, under: h})
}

func (t *rbTLSConn) Read(b []byte) (int, error) {
	if d := t.under.tmo.Load(); d > 0 {
		_ = t.SetReadDeadline(time.Now().Add(time.Duration(d)))
	}
	n, err := t.Conn.Read(b)
	if n > 0 || err == nil || errors.Is(err, io.EOF) {
		return n, err //nolint:wrapcheck // io.EOF must stay io.EOF
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		panic(rbTLSTimeout("readable"))
	}
	panic(rbTLSErr(err, "SSL_read: "))
}

func (t *rbTLSConn) Write(b []byte) (int, error) {
	if d := t.under.tmo.Load(); d > 0 {
		_ = t.SetWriteDeadline(time.Now().Add(time.Duration(d)))
	}
	n, err := t.Conn.Write(b)
	if err == nil {
		return n, nil
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		panic(rbTLSTimeout("writable"))
	}
	panic(rbTLSErr(err, "SSL_write: "))
}

// Close says goodbye to the peer, waiting a second at most, and leaves the socket under the session open.
func (t *rbTLSConn) Close() error {
	_ = t.SetWriteDeadline(time.Now().Add(time.Second))
	err := t.CloseWrite()
	_ = t.under.c.SetWriteDeadline(time.Time{})
	return err //nolint:wrapcheck // the handle drops it
}

func rbTLSVersion(h *BasicSocket_Handle__) string {
	switch h.c.(*rbTLSConn).ConnectionState().Version {
	case tls.VersionTLS10:
		return "TLSv1"
	case tls.VersionTLS11:
		return "TLSv1.1"
	case tls.VersionTLS12:
		return "TLSv1.2"
	}
	return "TLSv1.3"
}

func rbTLSTimeout(what string) any {
	return NewIO_TimeoutError(Ref(String("Timed out while waiting to become " + what + "!")))
}

// rbTLSErr is a failed session as MRI raises it: the socket's own errors as any socket's, the rest SSLError.
func rbTLSErr(err error, label string) any {
	var errno syscall.Errno
	if errors.Is(err, net.ErrClosed) || errors.As(err, &errno) {
		return rbSockErr(err, "", "")
	}
	return rbSSLError(label + rbTLSWhy(err))
}

// rbTLSWhy is OpenSSL's text for the failures a program is likely to meet, Go's for the rest.
func rbTLSWhy(err error) string {
	var host x509.HostnameError
	var auth x509.UnknownAuthorityError
	var bad x509.CertificateInvalidError
	var cert rbTLSBadCert
	var rec tls.RecordHeaderError
	switch {
	case errors.As(err, &host):
		return "certificate verify failed (hostname mismatch)"
	case errors.As(err, &auth):
		return "certificate verify failed (unable to get local issuer certificate)"
	case errors.As(err, &bad) && bad.Reason == x509.Expired:
		return "certificate verify failed (certificate has expired)"
	case errors.As(err, &cert):
		return "certificate verify failed (" + cert.Error() + ")"
	case errors.As(err, &rec):
		return "wrong version number"
	case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
		return "unexpected eof while reading"
	}
	return err.Error()
}

// rbX509Parse is OpenSSL::X509::Certificate.new: PEM, else DER.
func rbX509Parse(s string) *x509.Certificate {
	b := []byte(s)
	if p, _ := pem.Decode(b); p != nil {
		b = p.Bytes
	}
	c, err := x509.ParseCertificate(b)
	if err != nil {
		panic(NewOpenSSL_X509_CertificateError(Ref(String("PEM_read_bio_X509: no start line (Expecting: CERTIFICATE)"))))
	}
	return c
}
