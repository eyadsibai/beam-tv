package mqtt

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
)

const unitName = "rimokon-mqtt.service"

func unit(exe string) ([]byte, error) {
	if !filepath.IsAbs(exe) || strings.IndexFunc(exe, unicode.IsControl) >= 0 {
		return nil, errors.New("use an absolute program path without control characters")
	}
	// systemd expands specifiers and variables even inside double quotes.
	quoted := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%", "$", "$$").Replace(exe)
	return []byte(`[Unit]
Description=Rimokon Home Assistant bridge
After=network-online.target

[Service]
Type=simple
ExecStart="` + quoted + `" mqtt
UMask=0077
NoNewPrivileges=yes
Restart=on-failure
RestartSec=30
RestartPreventExitStatus=2
TimeoutStopSec=15

[Install]
WantedBy=default.target
`), nil
}

// Installation is opt in. The owner decides when to enable the unit.
// Do not overwrite an existing or edited unit, even when it has our name.
func Install(configDir, exe string) error {
	if runtime.GOOS != "linux" {
		return errors.New("MQTT service installation needs Linux")
	}
	body, err := unit(exe)
	if err != nil {
		return err
	}
	dir := filepath.Join(configDir, "systemd", "user")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".mqtt-unit-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(body); err == nil {
		err = file.Sync()
	}
	if e := file.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Link(file.Name(), filepath.Join(dir, unitName))
}

func Remove(configDir, exe string) error {
	if runtime.GOOS != "linux" {
		return errors.New("MQTT service removal needs Linux")
	}
	want, err := unit(exe)
	if err != nil {
		return err
	}
	path := filepath.Join(configDir, "systemd", "user", unitName)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(want)) {
		return errors.New("existing user unit is different; left it alone")
	}
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(data, want) {
		return errors.New("existing user unit is different; left it alone")
	}
	return os.Remove(path)
}
