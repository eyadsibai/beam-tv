//go:build linux || darwin

package eureka

import (
	"bufio"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/cast"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

func TestEurekaRequiresAnExplicitEmptyHost(t *testing.T) {
	host := contract.Loopback(t, cast.CastPort, cast.HTTPPort, cast.HTTPSPort)
	s, err := cast.Start(cast.Options{Host: host})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.Set(map[string]any{"eureka_403": true}); err != nil {
		t.Fatal(err)
	}
	for _, port := range []int{cast.HTTPPort, cast.HTTPSPort} {
		for _, tc := range []struct {
			name, header string
			want         int
		}{
			{"absent", "", 403},
			{"empty", "Host:\r\n", 200},
			{"nonempty", "Host: 127.0.0.1\r\n", 403},
		} {
			t.Run(fmt.Sprintf("%d/%s", port, tc.name), func(t *testing.T) {
				d := &net.Dialer{Timeout: 5 * time.Second}
				addr := net.JoinHostPort(host, strconv.Itoa(port))
				var c net.Conn
				var err error
				if port == cast.HTTPSPort {
					c, err = tls.DialWithDialer(d, "tcp", addr, &tls.Config{InsecureSkipVerify: true})
				} else {
					c, err = d.Dial("tcp", addr)
				}
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				c.SetDeadline(time.Now().Add(5 * time.Second))
				if _, err := fmt.Fprintf(c, "GET /setup/eureka_info HTTP/1.0\r\n%s\r\n", tc.header); err != nil {
					t.Fatal(err)
				}
				r, err := http.ReadResponse(bufio.NewReader(c), nil)
				if err != nil {
					t.Fatal(err)
				}
				defer r.Body.Close()
				if r.StatusCode != tc.want {
					t.Errorf("got %d, want %d", r.StatusCode, tc.want)
				}
			})
		}
	}
}
