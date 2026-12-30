package vsphere

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kubev2v/go-nfc/internal/tlspin"
)

const wrongThumbprint = "00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF:00:11:22:33"

// tlsServer answers every request with a 500 and counts them.
func tlsServer(t *testing.T) (srv *httptest.Server, requests *atomic.Int32) {
	t.Helper()
	requests = new(atomic.Int32)
	srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		http.Error(w, "test server", http.StatusInternalServerError)
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv, requests
}

func TestThumbprintChecked(t *testing.T) {
	calls := map[string]func(srv *httptest.Server, thumbprint string, insecure bool) error{
		"login": func(srv *httptest.Server, thumbprint string, insecure bool) error {
			u, err := url.Parse(srv.URL + "/sdk")
			if err != nil {
				return err
			}
			u.User = url.UserPassword("user", "password")
			_, err = connectGovmomi(context.Background(), u, u.Hostname(), ConnectOptions{
				Thumbprint: thumbprint,
				Insecure:   insecure,
			})
			return err
		},
		"ticket": func(srv *httptest.Server, thumbprint string, insecure bool) error {
			_, err := (&Client{}).getNfcTicket(context.Background(), ticketRequest{
				sdkURL:     srv.URL + "/sdk",
				thumbprint: thumbprint,
				insecure:   insecure,
			})
			return err
		},
	}
	for name, call := range calls {
		for _, insecure := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				srv, requests := tlsServer(t)
				err := call(srv, wrongThumbprint, insecure)
				if err == nil || !strings.Contains(err.Error(), "thumbprint does not match") {
					t.Errorf("insecure=%v, wrong thumbprint: %v", insecure, err)
				}
				if n := requests.Load(); n != 0 {
					t.Errorf("insecure=%v, wrong thumbprint: server got %d requests", insecure, n)
				}

				// The test server always fails, so only check that it was reached.
				_ = call(srv, tlspin.SHA1(srv.Certificate()), insecure)
				if requests.Load() == 0 {
					t.Errorf("insecure=%v, correct thumbprint: server got no request", insecure)
				}
			})
		}
		t.Run(name+" without thumbprint", func(t *testing.T) {
			srv, requests := tlsServer(t)
			_ = call(srv, "", true)
			if requests.Load() == 0 {
				t.Error("insecure without a thumbprint: server got no request")
			}
		})
	}
}
