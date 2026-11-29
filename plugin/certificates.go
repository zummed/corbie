package plugin

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net"
)

// Trust gives how a call checks a certificate, from its trust: option: the
// certificates the script gives are trusted in place of the computer's, at
// every place the call goes. With no such option the computer's are.
func (j *Job) Trust(opt Options) (*tls.Config, error) {
	if !opt.Has("trust") {
		return &tls.Config{}, nil
	}
	pem, _, err := j.Contents(opt["trust"])
	if err != nil {
		return nil, err
	}
	pool, err := Certificates(pem)
	return &tls.Config{RootCAs: pool}, err
}

// Certificate gives the certificate the other side of an encrypted
// connection showed, as a script reads it, or nothing for a plain one.
func Certificate(conn net.Conn) any {
	secure, ok := conn.(*tls.Conn)
	if !ok || len(secure.ConnectionState().PeerCertificates) == 0 {
		return nil
	}
	leaf := secure.ConnectionState().PeerCertificates[0]
	names := []any{}
	for _, name := range leaf.DNSNames {
		names = append(names, name)
	}
	return map[string]any{
		"subject": leaf.Subject.String(), "issuer": leaf.Issuer.String(), "names": names,
		"not_before": float64(leaf.NotBefore.UnixMilli()), "not_after": float64(leaf.NotAfter.UnixMilli()),
	}
}

// Certificates reads the certificates a script gives to be trusted in
// place of the machine's own, as PEM text. Only those are then trusted.
// One that cannot be read is refused, not passed over: a call that went
// ahead trusting fewer certificates than were written would hide the
// mistake.
func Certificates(text []byte) (*x509.CertPool, error) {
	pool := x509.NewCertPool()
	read := 0
	for {
		block, rest := pem.Decode(text)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			return nil, Errorf(BadInput, "trust: holds a %s, which is not a certificate", block.Type)
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, Errorf(BadInput, "trust: certificate %d cannot be read: %v", read+1, err)
		}
		pool.AddCert(cert)
		read++
		text = rest
	}
	// What is left is text around the certificates, unless it starts one
	// that was not well enough written to be taken apart.
	if bytes.Contains(text, []byte("-----BEGIN")) {
		return nil, Errorf(BadInput, "trust: what follows certificate %d cannot be read as a certificate", read)
	}
	if read == 0 {
		return nil, Errorf(BadInput, "trust: holds no certificate")
	}
	return pool, nil
}
