package cli

import (
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"runtime"
	"strings"
)

// This file is the only place the CLI opens a browser. It starts another
// program, which toolkit.Runtime does not cover, so a test replaces it
// through Options.OpenBrowser.

// checkBrowserURL reports why the CLI will not open raw in a browser, or
// nil when it may. The address comes from a server's answer, so it is not
// trusted: only an http or https address on the origin of the server being
// signed in to is opened. Anything else is printed for the person to judge.
func checkBrowserURL(server, raw string) error {
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return errors.New("the address has a control character")
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("the address cannot be read")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("the address is not http or https")
	}
	if u.Host == "" || u.User != nil {
		return errors.New("the address has no host, or names a user")
	}
	base, err := url.Parse(server)
	if err != nil || !strings.EqualFold(base.Scheme, u.Scheme) || !strings.EqualFold(base.Host, u.Host) {
		return fmt.Errorf("the address is not on %s", server)
	}
	return nil
}

// openBrowser asks the operating system to open address in the person's
// browser. The address is one argument to a fixed program, never a shell's
// input. The caller has checked it with checkBrowserURL.
func openBrowser(address string) error {
	var name string
	var args []string
	switch runtime.GOOS {
	case "darwin":
		name, args = "open", []string{address}
	case "windows":
		name, args = "rundll32", []string{"url.dll,FileProtocolHandler", address}
	default:
		name, args = "xdg-open", []string{address}
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return err
	}
	cmd := exec.Command(path, args...) //nolint:gosec,noctx // a fixed program; the address is checked and is one argument
	if err := cmd.Start(); err != nil {
		return err
	}
	// The opener outlives the sign-in on some systems; it is only reaped.
	go func() { _ = cmd.Wait() }()
	return nil
}
