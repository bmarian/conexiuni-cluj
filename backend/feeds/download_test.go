package feeds

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type issued struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func issue(t *testing.T, template *x509.Certificate, parent *issued) *issued {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template.SerialNumber = big.NewInt(time.Now().UnixNano())
	template.NotBefore = time.Now().Add(-time.Hour)
	template.NotAfter = time.Now().Add(time.Hour)
	parentCert, parentKey := template, key
	if parent != nil {
		parentCert, parentKey = parent.cert, parent.key
	}
	der, err := x509.CreateCertificate(rand.Reader, template, parentCert, &key.PublicKey, parentKey)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &issued{cert, key}
}

// A server that sends only its own certificate, whose issuer is published elsewhere.
func leafOnlyServer(t *testing.T, dnsName string) (url string, roots *x509.CertPool) {
	ca := func(name string) *x509.Certificate {
		return &x509.Certificate{Subject: pkix.Name{CommonName: name}, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	}
	root := issue(t, ca("root"), nil)
	intermediate := issue(t, ca("intermediate"), root)
	issuers := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(intermediate.cert.Raw)
	}))
	t.Cleanup(issuers.Close)
	leaf := issue(t, &x509.Certificate{
		Subject:               pkix.Name{CommonName: dnsName},
		DNSNames:              []string{dnsName},
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IssuingCertificateURL: []string{issuers.URL + "/intermediate.cer"},
	}, intermediate)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("timetable"))
	}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{leaf.cert.Raw}, PrivateKey: leaf.key}}}
	server.StartTLS()
	t.Cleanup(server.Close)
	roots = x509.NewCertPool()
	roots.AddCert(root.cert)
	return strings.Replace(server.URL, "127.0.0.1", "localhost", 1), roots
}

func TestFetchesMissingIssuer(t *testing.T) {
	url, roots := leafOnlyServer(t, "localhost")
	data, err := fetch(&http.Client{Transport: issuerFetching(roots)}, url)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "timetable" {
		t.Fatalf("got %q", data)
	}
}

func TestStillChecksHostname(t *testing.T) {
	url, roots := leafOnlyServer(t, "elsewhere.test")
	if _, err := fetch(&http.Client{Transport: issuerFetching(roots)}, url); err == nil {
		t.Fatal("accepted a certificate for another host")
	}
}

func TestStillChecksRoot(t *testing.T) {
	url, _ := leafOnlyServer(t, "localhost")
	if _, err := fetch(&http.Client{Transport: issuerFetching(x509.NewCertPool())}, url); err == nil {
		t.Fatal("accepted an untrusted root")
	}
}

func TestStopsFetchingIssuersAfterAFew(t *testing.T) {
	stranger := issue(t, &x509.Certificate{Subject: pkix.Name{CommonName: "stranger"}, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}, nil)
	var asked atomic.Int32
	issuers := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		w.Write(stranger.cert.Raw)
	}))
	t.Cleanup(issuers.Close)
	var urls []string
	for i := range 3 * maxIssuerFetches {
		urls = append(urls, fmt.Sprintf("%s/%d.cer", issuers.URL, i))
	}
	root := issue(t, &x509.Certificate{Subject: pkix.Name{CommonName: "root"}, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}, nil)
	leaf := issue(t, &x509.Certificate{Subject: pkix.Name{CommonName: "localhost"}, DNSNames: []string{"localhost"}, IssuingCertificateURL: urls}, root)
	if err := verify(tls.ConnectionState{ServerName: "localhost", PeerCertificates: []*x509.Certificate{leaf.cert}}, x509.NewCertPool()); err == nil {
		t.Fatal("verified a chain to no trusted root")
	}
	if n := int(asked.Load()); n > maxIssuerFetches {
		t.Fatalf("fetched %d issuers, want at most %d", n, maxIssuerFetches)
	}
}

func TestRefusesAnOversizedAnswer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(make([]byte, 100))
	}))
	t.Cleanup(server.Close)
	if _, err := fetchAtMost(http.DefaultClient, server.URL, 99); err == nil {
		t.Fatal("took 100 bytes with a cap of 99")
	}
	if data, err := fetchAtMost(http.DefaultClient, server.URL, 100); err != nil || len(data) != 100 {
		t.Fatalf("a 100-byte cap: %d bytes, %v", len(data), err)
	}
}

func TestSaysWhoAsksAndWhatCameBack(t *testing.T) {
	var agent string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		agent = r.UserAgent()
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(server.Close)
	_, err := Download(server.URL)
	if agent != userAgent {
		t.Errorf("User-Agent %q, want %q", agent, userAgent)
	}
	var status *StatusError
	if !errors.As(err, &status) || status.Code != http.StatusNotFound {
		t.Fatalf("got %v, want a 404 StatusError", err)
	}
}

func TestAPartIsAskedAgainAfterADroppedConnection(t *testing.T) {
	var asked atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if asked.Add(1) == 1 {
			conn, _, _ := w.(http.Hijacker).Hijack()
			conn.Close()
			return
		}
		w.Header().Set("Content-Range", "bytes 2-4/10")
		w.WriteHeader(http.StatusPartialContent)
		w.Write([]byte(r.Header.Get("Range")))
	}))
	t.Cleanup(server.Close)
	if data, err := DownloadPart(server.URL, 2, 3); err != nil || string(data) != "bytes=2-4" || asked.Load() != 2 {
		t.Fatalf("got %q, %v after %d requests", data, err, asked.Load())
	}
}

func TestAMissingPartIsNotAskedAgain(t *testing.T) {
	var asked atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(server.Close)
	if _, err := DownloadPart(server.URL, 0, 1); err == nil || asked.Load() != 1 {
		t.Fatalf("%v after %d requests", err, asked.Load())
	}
}
