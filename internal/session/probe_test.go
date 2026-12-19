package session

import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestProbeCoreClassification(t *testing.T) {
	// A reachable HTTP service is never an outage.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	if got := NewWithIssuer(t.TempDir(), srv.URL).ProbeCore(t.Context()); got != Reachable {
		t.Fatalf("reachable HTTP = %q, want reachable", got)
	}

	// A TLS trust failure is a reachable rejection, not a disconnection.
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer tlsSrv.Close()
	if got := NewWithIssuer(t.TempDir(), tlsSrv.URL).ProbeCore(t.Context()); got != Reachable {
		t.Fatalf("TLS trust failure = %q, want reachable", got)
	}

	// A refused connection is a confirmed inability to connect.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	listener.Close()
	if got := NewWithIssuer(t.TempDir(), "http://"+addr).ProbeCore(t.Context()); got != Unreachable {
		t.Fatalf("refused port = %q, want unreachable", got)
	}

	// DNS failure counts as unreachable.
	if got := NewWithIssuer(t.TempDir(), "http://samuel.invalid.test").ProbeCore(t.Context()); got != Unreachable {
		t.Fatalf("DNS failure = %q, want unreachable", got)
	}
}
