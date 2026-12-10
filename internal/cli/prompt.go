package cli

// This file is what `login` shows a person at a terminal: the offer to open
// their browser, and the one line that is redrawn while it waits.

import (
	"bufio"
	"fmt"
	"io"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/jlrickert/cli-toolkit/toolkit"
	"github.com/spf13/cobra"

	"github.com/jlrickert/toolrack/internal/api"
)

// interactive reports whether a person is at the terminal to answer.
func (a *app) interactive(cmd *cobra.Command) bool {
	if a.opts.Interactive != nil {
		return a.opts.Interactive()
	}
	in, ok := cmd.InOrStdin().(*os.File)
	errOut, ok2 := cmd.ErrOrStderr().(*os.File)
	return ok && ok2 && toolkit.IsInteractiveTerminal(in) && toolkit.IsInteractiveTerminal(errOut)
}

// prompt shows a person at a terminal the code and the address, offers to
// open the address for them, and starts the line that shows the wait.
func (a *app) prompt(cmd *cobra.Command, server string, start api.DeviceAuthorization) *waitLine {
	errOut := cmd.ErrOrStderr()
	// The address never carries the code: the person types it into the
	// page, so it reaches no log and no browser's history.
	address := start.VerificationURI
	wait := newWaitLine(errOut, time.Now().Add(deviceLifetime(start)))
	enter := fmt.Sprintf("Then enter this code there:\n\n  %s\n\n", start.UserCode)
	// The address is the server's word. One the CLI will not open is still
	// shown, for the person to judge.
	if checkBrowserURL(server, address) != nil {
		_, _ = fmt.Fprintf(errOut, "Open this address in your browser:\n\n  %s\n\n%s", address, enter)
		go wait.run()
		return wait
	}
	host := address
	if u, err := url.Parse(address); err == nil {
		host = u.Host
	}
	_, _ = fmt.Fprintf(errOut, "Press Enter to open %s in your browser, or open this address yourself:\n\n  %s\n\n%s", host, address, enter)
	open := a.opts.OpenBrowser
	if open == nil {
		open = openBrowser
	}
	in := cmd.InOrStdin()
	// Reading a line cannot be interrupted, so this ends with the process
	// when the sign-in is approved without Enter.
	go func() {
		if _, err := bufio.NewReader(in).ReadString('\n'); err != nil {
			return
		}
		if wait.stopped() {
			return
		}
		if err := open(address); err != nil {
			wait.say("No browser could be opened. Open the address yourself.")
			return
		}
		wait.say("Opened your browser.")
	}()
	go wait.run()
	return wait
}

// waitLine is the one line `login` redraws at a terminal while it waits.
type waitLine struct {
	mu       sync.Mutex
	w        io.Writer
	deadline time.Time
	frame    int
	done     bool
	quit     chan struct{}
}

func newWaitLine(w io.Writer, deadline time.Time) *waitLine {
	return &waitLine{w: w, deadline: deadline, quit: make(chan struct{})}
}

var waitFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// clearLine returns the cursor to the start of the line and erases it.
const clearLine = "\r\x1b[2K"

// run redraws the line until stop.
func (l *waitLine) run() {
	l.mu.Lock()
	l.draw()
	l.mu.Unlock()
	tick := time.NewTicker(120 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-l.quit:
			return
		case <-tick.C:
			l.mu.Lock()
			l.frame++
			l.draw()
			l.mu.Unlock()
		}
	}
}

// draw writes the line. The caller holds the lock.
func (l *waitLine) draw() {
	if l.done {
		return
	}
	left := time.Until(l.deadline).Truncate(time.Second)
	if left < 0 {
		left = 0
	}
	_, _ = fmt.Fprintf(l.w, "%s%s Waiting for approval (%s left)", clearLine, waitFrames[l.frame%len(waitFrames)], left)
}

// say writes a line above the waiting line.
func (l *waitLine) say(message string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.done {
		return
	}
	_, _ = fmt.Fprintf(l.w, "%s%s\n", clearLine, message)
	l.draw()
}

// stop erases the line for good. It may be called more than once.
func (l *waitLine) stop() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.done {
		return
	}
	l.done = true
	close(l.quit)
	_, _ = fmt.Fprint(l.w, clearLine)
}

func (l *waitLine) stopped() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.done
}

// fallbackDeviceLifetime is how long the CLI waits when a server's answer
// names no lifetime. The server's answer is the real value.
const fallbackDeviceLifetime = 10 * time.Minute

// deviceLifetime is how long the server keeps a sign-in open for approval.
func deviceLifetime(start api.DeviceAuthorization) time.Duration {
	if start.ExpiresIn <= 0 {
		return fallbackDeviceLifetime
	}
	return time.Duration(start.ExpiresIn) * time.Second
}
