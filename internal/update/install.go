package update

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/jlrickert/cli-toolkit/toolkit"
)

// BrewUpgrade is the command that updates a Homebrew install.
const BrewUpgrade = "brew upgrade toolrack"

// Homebrew reports whether an executable was installed by Homebrew. Pass the
// path with symbolic links resolved: Homebrew keeps the real files in its
// Cellar and links them into the bin directory.
func Homebrew(resolved string) bool {
	return strings.Contains(filepath.ToSlash(resolved), "/Cellar/")
}

// Install replaces the toolrack executable at exe with the one in files, and
// a toolrackd next to it when files has one and one is already installed
// there. It returns the paths it replaced. Each file is written beside its
// target and renamed over it, so a failure leaves the old binaries in place.
func Install(rt *toolkit.Runtime, exe string, files map[string][]byte) ([]string, error) {
	if len(files["toolrack"]) == 0 {
		return nil, errors.New("the release holds no toolrack binary")
	}
	dir := filepath.Dir(exe)

	type step struct {
		target, temp string
		data         []byte
		mode         fs.FileMode
	}
	plan := []step{{target: exe, data: files["toolrack"]}}
	if data := files["toolrackd"]; len(data) > 0 {
		daemon := filepath.Join(dir, "toolrackd")
		if info, err := rt.Stat(daemon, true); err == nil && info.Mode().IsRegular() {
			plan = append(plan, step{target: daemon, data: data})
		}
	}

	cleanup := func() {
		for _, s := range plan {
			if s.temp != "" {
				_ = rt.Remove(s.temp, false)
			}
		}
	}
	// Write everything before replacing anything.
	for i := range plan {
		s := &plan[i]
		s.mode = 0o755
		if info, err := rt.Stat(s.target, true); err == nil {
			s.mode = info.Mode().Perm()
		}
		s.temp = filepath.Join(dir, "."+filepath.Base(s.target)+".update")
		if err := rt.WriteFile(s.temp, s.data, s.mode); err != nil {
			cleanup()
			return nil, fmt.Errorf("cannot write to %s: %w. Run the update as a user who can write there, or reinstall toolrack", dir, err)
		}
		if err := rt.Chmod(s.temp, s.mode); err != nil {
			cleanup()
			return nil, fmt.Errorf("prepare %s: %w", s.target, err)
		}
	}
	var replaced []string
	for i := range plan {
		s := &plan[i]
		if err := rt.Rename(s.temp, s.target); err != nil {
			cleanup()
			return replaced, fmt.Errorf("replace %s: %w", s.target, err)
		}
		s.temp = ""
		replaced = append(replaced, s.target)
	}
	return replaced, nil
}
