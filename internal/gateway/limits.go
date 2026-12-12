package gateway

import "time"

// What one person may add.
const (
	// MaxConnections is how many connections one person may have.
	MaxConnections = 50
	// MaxRelays is how many relays of their machines one person may have
	// connected at once, and MaxRelaysRemembered how many are remembered.
	MaxRelays           = 4
	MaxRelaysRemembered = 16
	// MaxProjectsConnected is how many projects' relays one person may
	// have connected at once, and MaxProjects how many are remembered. One
	// is forgotten before another is taken.
	MaxProjectsConnected = 8
	MaxProjects          = 32
	// MaxRacks is how many racks one namespace may have.
	MaxRacks         = 32
	maxNameLen       = 32
	maxAddressLen    = 2048
	maxCredentialLen = 8192
)

// What an upstream server may send. Anything past these is cut off or left
// out, never stored.
const (
	// MaxResponse bounds one answer from an upstream server.
	MaxResponse = 32 << 20
	// maxToolsListed is how many tools of one listing are kept, and
	// maxListPages how many pages of it are read.
	maxToolsListed = 500
	maxListPages   = 50
	// maxStoredName bounds a tool name that is kept. maxToolName is the
	// longest name MCP allows an agent to be given, connection included.
	maxStoredName  = 256
	maxToolName    = 128
	maxTitle       = 1024
	maxDescription = 64 << 10
	maxSchema      = 256 << 10
)

// MaxArguments bounds the arguments of one call. ErrArguments says the
// same number in words.
const MaxArguments = 1 << 20

// How long things may take.
const (
	// DefaultListTimeout bounds opening a session and listing its tools.
	DefaultListTimeout = 20 * time.Second
	// DefaultCallTimeout bounds one call. It must be shorter than the time
	// the HTTP server allows a request (server.RequestTimeout), so that an
	// agent is told its tool was slow rather than cut off; a test in
	// pkg/daemon holds the two to each other.
	DefaultCallTimeout = 50 * time.Second
	// headerGrace is how much longer than a call the HTTP client waits for
	// an answer to begin, so that the call's own limit is the one that
	// ends it.
	headerGrace = 5 * time.Second
	// connectRetries is how often a dropped stream to a server is reopened.
	connectRetries = 2
	// idleClose is how long an unused session to a server stays open.
	idleClose = 10 * time.Minute
	// noticeGap is the least time between two listings a server asked for
	// by saying its tools changed.
	noticeGap = 5 * time.Second
	// owedTimeout bounds a write made after the caller's own time has run
	// out: the record of a call, the mark on a connection that failed.
	owedTimeout = 10 * time.Second
)

// The service's own housekeeping.
const (
	// sweepEvery is how often idle sessions are closed, and pruneEvery how
	// often old call records are removed.
	sweepEvery   = time.Minute
	pruneEvery   = time.Hour
	pruneTimeout = 30 * time.Second
	// callRetention is how long a call's record is kept.
	callRetention = 30 * 24 * time.Hour
	// countedCalls is the period Counts counts calls over.
	countedCalls = 24 * time.Hour
)

// relayLimits is how many relays of one kind a person may have.
type relayLimits struct{ connected, remembered int }

// limitsOf returns the limits for the relays of projects' directories, or
// for those of machines.
func limitsOf(directory bool) relayLimits {
	if directory {
		return relayLimits{connected: MaxProjectsConnected, remembered: MaxProjects}
	}
	return relayLimits{connected: MaxRelays, remembered: MaxRelaysRemembered}
}
