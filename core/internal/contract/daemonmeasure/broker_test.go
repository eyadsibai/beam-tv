//go:build linux

package daemonmeasure

// Experimental service: this file is part of a measurement package only. Its
// fixed protocol handles a TV status sample, mute/unmute and UP.
import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/lg"
)

const brokerName = "daemon-measure-broker"
const brokerSocket = "measure.sock"

func measurementNetwork() bool {
	if os.Getenv("BEAM_NO_DISCOVERY") != "1" {
		return false
	}
	interfaces, err := net.Interfaces()
	if err != nil || len(interfaces) == 0 {
		return false
	}
	for _, nic := range interfaces {
		if nic.Flags&net.FlagLoopback == 0 {
			return false
		}
	}
	return true
}

// The contract harness starts this program inside its sealed fixture home. Do
// not accept a command argument, URL or arbitrary device reference on its socket.
func runBroker(args []string) int {
	host := os.Getenv("MEASURE_TV")
	ip := net.ParseIP(host)
	if len(args) != 0 || ip == nil || !ip.IsLoopback() || !measurementNetwork() {
		fmt.Fprintln(os.Stderr, "measurement broker requires a sealed loopback fixture")
		return 1
	}
	runtime := os.Getenv("XDG_RUNTIME_DIR")
	if runtime == "" || runtime != filepath.Join(os.Getenv("HOME"), "run") {
		fmt.Fprintln(os.Stderr, "measurement broker requires a scratch runtime")
		return 1
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	driver := lg.New(device.Config{Kind: "lg", Name: "room", Host: host})
	session, err := driver.Connect(ctx, device.PairNever)
	if err != nil {
		fmt.Fprintln(os.Stderr, "measurement broker could not connect to fixture")
		return 1
	}
	defer session.Close()
	path := filepath.Join(runtime, brokerSocket)
	listener, err := net.Listen("unix", path)
	if err != nil {
		return 1
	}
	defer listener.Close()
	if err := os.Chmod(path, 0600); err != nil {
		return 1
	}
	go func() { <-ctx.Done(); listener.Close() }()
	var status device.Status
	var refreshed time.Time
	for {
		c, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return 0
			}
			return 1
		}
		_ = c.SetDeadline(time.Now().Add(15 * time.Second))
		func() {
			defer c.Close()
			request, err := bufio.NewReader(io.LimitReader(c, 32)).ReadString('\n')
			if err != nil {
				return
			}
			encoder := json.NewEncoder(c)
			var result any
			switch request {
			case "status\n":
				if time.Since(refreshed) >= snapshotTTL {
					status, err = session.Status(ctx)
					if err != nil {
						break
					}
					refreshed = time.Now()
				}
				result = status
			case "mute\n", "unmute\n":
				err = session.Mute(ctx, request == "mute\n")
				refreshed = time.Time{}
				result = true
			case "key\n":
				err = session.Key(ctx, device.Key("UP"))
				result = true
			default:
				err = fmt.Errorf("unsupported measurement request")
			}
			if err != nil {
				_ = encoder.Encode(map[string]string{"error": "measurement operation failed"})
			} else {
				_ = encoder.Encode(result)
			}
		}()
	}
}

func brokerRequest(path, request string) (json.RawMessage, error) {
	c, err := net.DialTimeout("unix", path, 3*time.Second)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(15 * time.Second))
	if _, err := io.WriteString(c, request+"\n"); err != nil {
		return nil, err
	}
	line, err := bufio.NewReader(io.LimitReader(c, 64*1024)).ReadBytes('\n')
	if err != nil {
		return nil, err
	}
	if !json.Valid(line) || strings.Contains(string(line), "\"error\"") {
		return nil, fmt.Errorf("measurement broker request failed")
	}
	return line, nil
}
