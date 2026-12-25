// Package agents manages the single-file skill shipped in the executable.
package agents

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

//go:generate cp ../../../skills/rimokon/SKILL.md rimokon.skill
//go:embed rimokon.skill
var skill []byte

const marker = ".rimokon-installed"

func stamp(data []byte) []byte {
	return fmt.Appendf(nil, "rimokon skill sha256 %x\n", sha256.Sum256(data))
}

type copyInfo struct {
	state string
	hash  string
}

func inspect(path string) copyInfo {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return copyInfo{state: "not installed"}
	}
	if err != nil {
		return copyInfo{state: err.Error()}
	}
	if !info.IsDir() || info.Mode().Perm()&0222 == 0 {
		return copyInfo{state: "linked, read-only or not a folder"}
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return copyInfo{state: err.Error()}
	}
	if len(entries) != 2 {
		return copyInfo{state: "unmanaged or contains extra files"}
	}
	for _, entry := range entries {
		fi, err := entry.Info()
		if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0222 == 0 || fi.Size() > 1<<20 || (entry.Name() != marker && entry.Name() != "SKILL.md") {
			return copyInfo{state: "linked, read-only or unmanaged file"}
		}
	}
	data, err := os.ReadFile(filepath.Join(path, "SKILL.md"))
	if err != nil {
		return copyInfo{state: err.Error()}
	}
	saved, err := os.ReadFile(filepath.Join(path, marker))
	if err != nil {
		return copyInfo{state: err.Error()}
	}
	if !bytes.Equal(saved, stamp(data)) {
		return copyInfo{state: "modified or unmanaged"}
	}
	state := "out of date"
	if bytes.Equal(data, skill) {
		state = "current"
	}
	return copyInfo{state: state, hash: string(saved)}
}

// change takes the snapshot that status reported. Check again after staging,
// before moving anything. Keep the marker and instructions together throughout.
func change(path string, before copyInfo, action string) (string, error) {
	if before.state == "not installed" && action == "remove" {
		return before.state, nil
	}
	if before.state != "not installed" && before.hash == "" {
		return "", fmt.Errorf("%s; left in place", before.state)
	}
	if before.state == "current" && action == "install" {
		return "already current", nil
	}
	stage, err := os.MkdirTemp(filepath.Dir(path), ".rimokon-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(stage) // empty after success or a successful rollback
	next := filepath.Join(stage, "new")
	if action == "install" {
		if err := os.Mkdir(next, 0700); err != nil {
			return "", err
		}
		defer os.RemoveAll(next)
		if err := os.WriteFile(filepath.Join(next, "SKILL.md"), skill, 0600); err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(next, marker), stamp(skill), 0600); err != nil {
			return "", err
		}
	}
	if inspect(path) != before {
		return "", errors.New("the skill changed during the operation; try again")
	}
	old := filepath.Join(stage, "old")
	if before.hash != "" {
		if err := os.Rename(path, old); err != nil {
			return "", err
		}
	}
	if action == "install" {
		if err := os.Rename(next, path); err != nil {
			if before.hash != "" {
				if restore := os.Rename(old, path); restore != nil {
					return "", fmt.Errorf("%w; could not restore %s: %v", err, old, restore)
				}
			}
			return "", err
		}
		if before.hash == "" {
			return "installed", nil
		}
	}
	if err := os.RemoveAll(old); err != nil {
		return "", err
	}
	if action == "remove" {
		return "removed", nil
	}
	return "updated", nil
}

// SHA-256 of skills/beam/SKILL.md from each pre-rename release that shipped it.
// Only a known copy gets a migration note. The old folder is never managed.
var oldSkill = map[string]bool{
	"d0e7fed68c7f2b34bc6abee9011a31e3a697285b440e5ac7bb044d27671515f3": true, // v0.6.0, v0.6.1
	"495cfa530a21460e9c03a4ed3fa9abc1a2223d181337090f1665389da8ac6d00": true, // v0.7.0
	"dce99dcd579e674c03783f5ab61a413803336edd7d7d1091ffea9f1058086ee8": true, // v0.8.0
	"b991a0411b61f6567047e7d0e035d06902ba36c6183026240062e557f8801219": true, // v0.9.0, v0.10.0
	"c118ff252e107e1f98de991710167b9a00a77abd5d684137d672e83d567f37bc": true, // v0.10.1
	"42097d5460b769a6a1da0ac08beb330389f581ac6bd6a9924a84efec90de8a9c": true, // v0.11.0
	"354b05b89424bb801faf3a868e3882639663d3b21d2cec2590dd17fe58248a8a": true, // v0.12.0
}

func oldBeam(path string) bool {
	file := filepath.Join(filepath.Dir(path), "beam", "SKILL.md")
	st, err := os.Lstat(file)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 1<<20 {
		return false
	}
	data, err := os.ReadFile(file)
	return err == nil && oldSkill[fmt.Sprintf("%x", sha256.Sum256(data))]
}
