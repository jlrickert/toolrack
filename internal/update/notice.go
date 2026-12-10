package update

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"time"

	"github.com/jlrickert/cli-toolkit/toolkit"

	"github.com/jlrickert/toolrack/internal/boot"
)

// EnvNoCheck turns the update notice off when set to anything.
const EnvNoCheck = "TOOLRACK_NO_UPDATE_CHECK"

const (
	// checkInterval is how often the notice looks for a new release.
	checkInterval = 24 * time.Hour
	// checkTimeout bounds that look, so a slow network costs a command
	// little.
	checkTimeout = 2 * time.Second
)

// NoticeEnabled reports whether a command may look for a newer release and
// mention it. terminal says whether the notice would be read by a person.
func NoticeEnabled(rt *toolkit.Runtime, current string, terminal bool) bool {
	return terminal && Released(current) && rt.Get(EnvNoCheck) == "" && rt.Get("CI") == ""
}

// Notice is the line shown when a newer release exists, or "" when latest is
// not newer than current. brew says the CLI was installed with Homebrew.
func Notice(current, latest string, brew bool) string {
	if !Newer(latest, current) {
		return ""
	}
	how := "toolrack update"
	if brew {
		how = BrewUpgrade
	}
	return fmt.Sprintf("toolrack %s is available (this is %s). Update with `%s`. Set %s=1 to hide this.", latest, current, how, EnvNoCheck)
}

// checkState is what the notice remembers between commands.
type checkState struct {
	CheckedAt time.Time `json:"checked_at"`
	Latest    string    `json:"latest"`
}

// Checker finds the newest release for the notice, asking the release server
// at most once per checkInterval and remembering the answer in the user's
// cache directory.
type Checker struct {
	RT     *toolkit.Runtime
	Source *Source
}

// Latest returns the newest release's version, or "" when it is not known.
// It never returns an error: the notice is a courtesy, and a failure to
// produce one must not disturb the command that just ran.
func (c *Checker) Latest(ctx context.Context) string {
	path, err := c.statePath()
	if err != nil {
		return ""
	}
	var state checkState
	if data, err := c.RT.ReadFile(path); err == nil {
		// An unreadable state file is the same as none.
		_ = json.Unmarshal(data, &state)
	}
	now := c.RT.Clock().Now()
	if age := now.Sub(state.CheckedAt); age >= 0 && age < checkInterval {
		return state.Latest
	}

	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	if rel, err := c.Source.Latest(ctx); err == nil {
		state.Latest = rel.Version
	}
	// A failed look is remembered too, so an offline machine does not wait
	// on the network after every command.
	state.CheckedAt = now
	if data, err := json.Marshal(state); err == nil {
		if err := c.RT.Mkdir(filepath.Dir(path), 0o700, true); err == nil {
			_ = c.RT.AtomicWriteFile(path, data, 0o600)
		}
	}
	return state.Latest
}

func (c *Checker) statePath() (string, error) {
	cache, err := toolkit.UserCachePath(c.RT.Env())
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, boot.VendorDir, "toolrack", "update-check.json"), nil
}
