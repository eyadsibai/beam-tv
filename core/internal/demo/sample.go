//go:build linux || darwin

package demo

import (
	_ "embed"
	"errors"
	"os"
	"path/filepath"
)

//go:embed sample.mp4
var sample []byte

func (p *profile) writeSample() error {
	if !p.ownsMedia() {
		return errors.New("demo media directory was replaced")
	}
	return os.WriteFile(filepath.Join(p.mediaDir(), "sample.mp4"), sample, 0600)
}
