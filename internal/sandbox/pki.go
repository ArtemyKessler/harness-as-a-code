package sandbox

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"path"
	"strings"
	"time"
)

// PKI is the sandbox CA used to intercept registry TLS (spec §7.2, Q6).
// CAKey stays in the host state dir; only CACert and Leaves are mounted.
type PKI struct {
	CACert, CAKey []byte
	Leaves        map[string]Leaf // registry host → certificate
}

// Leaf is a server certificate for one registry host (PEM).
type Leaf struct{ Cert, Key []byte }

// NewPKI creates a CA (1 year) and a 90-day leaf per host, valid from now.
func NewPKI(rand io.Reader, now time.Time, project string, hosts []string) (*PKI, error) {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand)
	if err != nil {
		return nil, err
	}
	caTmpl := &x509.Certificate{
		SerialNumber: serial(rand), Subject: pkix.Name{CommonName: "hac sandbox CA " + project},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(1, 0, 0),
		IsCA: true, BasicConstraintsValid: true, MaxPathLen: 0, MaxPathLenZero: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	caDER, err := x509.CreateCertificate(rand, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return nil, err
	}
	ca, _ := x509.ParseCertificate(caDER)
	p := &PKI{CACert: pemBlock("CERTIFICATE", caDER), Leaves: map[string]Leaf{}}
	if p.CAKey, err = keyPEM(caKey); err != nil {
		return nil, err
	}
	for _, h := range hosts {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand)
		if err != nil {
			return nil, err
		}
		tmpl := &x509.Certificate{
			SerialNumber: serial(rand), Subject: pkix.Name{CommonName: h}, DNSNames: []string{h},
			NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(0, 0, 90),
			KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		}
		der, err := x509.CreateCertificate(rand, tmpl, ca, &k.PublicKey, caKey)
		if err != nil {
			return nil, err
		}
		kp, err := keyPEM(k)
		if err != nil {
			return nil, err
		}
		p.Leaves[h] = Leaf{Cert: pemBlock("CERTIFICATE", der), Key: kp}
	}
	return p, nil
}

// Covers reports whether every host has a leaf and nothing expires within 30 days of now.
func (p *PKI) Covers(hosts []string, now time.Time) bool {
	limit := now.AddDate(0, 0, 30)
	if c, err := parseCert(p.CACert); err != nil || c.NotAfter.Before(limit) {
		return false
	}
	for _, h := range hosts {
		l, ok := p.Leaves[h]
		if !ok {
			return false
		}
		if c, err := parseCert(l.Cert); err != nil || c.NotAfter.Before(limit) {
			return false
		}
	}
	return true
}

// Files lays the PKI out for the host state dir: ca.crt, ca.key, leaves/<host>.{crt,key}.
func (p *PKI) Files() map[string][]byte {
	out := map[string][]byte{"ca.crt": p.CACert, "ca.key": p.CAKey}
	for h, l := range p.Leaves {
		out["leaves/"+h+".crt"], out["leaves/"+h+".key"] = l.Cert, l.Key
	}
	return out
}

// LoadPKI reads a PKI written by Files from dir.
func LoadPKI(fsys fs.FS, dir string) (*PKI, error) {
	p := &PKI{Leaves: map[string]Leaf{}}
	var err error
	if p.CACert, err = fs.ReadFile(fsys, path.Join(dir, "ca.crt")); err != nil {
		return nil, err
	}
	if p.CAKey, err = fs.ReadFile(fsys, path.Join(dir, "ca.key")); err != nil {
		return nil, err
	}
	entries, err := fs.ReadDir(fsys, path.Join(dir, "leaves"))
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		h, ok := strings.CutSuffix(e.Name(), ".crt")
		if !ok {
			continue
		}
		var l Leaf
		if l.Cert, err = fs.ReadFile(fsys, path.Join(dir, "leaves", e.Name())); err != nil {
			return nil, err
		}
		if l.Key, err = fs.ReadFile(fsys, path.Join(dir, "leaves", h+".key")); err != nil {
			return nil, err
		}
		p.Leaves[h] = l
	}
	return p, nil
}

func serial(rand io.Reader) *big.Int {
	b := make([]byte, 16)
	_, _ = io.ReadFull(rand, b)
	return new(big.Int).SetBytes(b)
}

func pemBlock(typ string, der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der})
}

func keyPEM(k *ecdsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return nil, err
	}
	return pemBlock("PRIVATE KEY", der), nil
}

func parseCert(b []byte) (*x509.Certificate, error) {
	blk, _ := pem.Decode(b)
	if blk == nil {
		return nil, fmt.Errorf("no PEM certificate")
	}
	return x509.ParseCertificate(blk.Bytes)
}
