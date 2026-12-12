package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jlrickert/cli-toolkit/clock"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/gateway/mcptest"
	"github.com/jlrickert/toolrack/internal/netguard"
)

// fakeSession is a session to a server that is not there.
type fakeSession struct {
	closed atomic.Bool
	lists  atomic.Int32
	// listing, when not nil, is waited on by each ListTools.
	listing chan struct{}
}

func (f *fakeSession) ListTools(ctx context.Context) ([]*mcp.Tool, error) {
	f.lists.Add(1)
	if f.listing != nil {
		select {
		case <-f.listing:
		case <-ctx.Done():
		}
	}
	// An error, so that nothing goes on to the database, and one that marks
	// nothing: these tests have no database.
	return nil, ErrRelayOffline
}

func (f *fakeSession) CallTool(context.Context, string, json.RawMessage) (*mcp.CallToolResult, error) {
	return nil, errors.New("fake: no tools")
}

func (f *fakeSession) Close() error {
	f.closed.Store(true)
	return nil
}

// cache returns a service with no database, whose sessions come from dial.
func cache(t *testing.T, dial func(ctx context.Context, connectionID int64) (serverSession, error)) (*Service, *clock.TestClock) {
	t.Helper()
	tc := clock.NewTestClock(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	s := New(nil, Options{Clock: tc, ListTimeout: 5 * time.Second})
	s.dial = dial
	s.noticeGap = time.Millisecond
	t.Cleanup(s.Close)
	return s, tc
}

func TestOneSessionIsOpenedHoweverManyAsk(t *testing.T) {
	var dials atomic.Int32
	release := make(chan struct{})
	session := &fakeSession{}
	s, _ := cache(t, func(context.Context, int64) (serverSession, error) {
		dials.Add(1)
		<-release
		return session, nil
	})

	var wg sync.WaitGroup
	got := make([]serverSession, 20)
	for i := range got {
		wg.Go(func() {
			conn, err := s.connect(t.Context(), 7)
			require.NoError(t, err)
			got[i] = conn
		})
	}
	close(release)
	wg.Wait()
	require.EqualValues(t, 1, dials.Load())
	for _, conn := range got {
		require.Same(t, session, conn)
	}
	// And it is kept for the next one.
	conn, err := s.connect(t.Context(), 7)
	require.NoError(t, err)
	require.Same(t, session, conn)
	require.EqualValues(t, 1, dials.Load())
}

func TestAFailedOpeningIsNotKept(t *testing.T) {
	var dials atomic.Int32
	session := &fakeSession{}
	s, _ := cache(t, func(context.Context, int64) (serverSession, error) {
		if dials.Add(1) == 1 {
			return nil, fromUpstream(errors.New("refused"))
		}
		return session, nil
	})
	_, err := s.connect(t.Context(), 7)
	require.True(t, unusable(err))
	conn, err := s.connect(t.Context(), 7)
	require.NoError(t, err)
	require.Same(t, session, conn)
}

// A caller that gives up does not end the opening others are waiting for,
// and what it is told is that the server was slow.
func TestACallerThatGivesUpLeavesTheOpeningRunning(t *testing.T) {
	release := make(chan struct{})
	session := &fakeSession{}
	s, _ := cache(t, func(context.Context, int64) (serverSession, error) {
		<-release
		return session, nil
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := s.connect(ctx, 7)
	require.ErrorIs(t, err, context.Canceled)
	require.True(t, unusable(err))

	close(release)
	conn, err := s.connect(t.Context(), 7)
	require.NoError(t, err)
	require.Same(t, session, conn)
}

// A listing that fails closes the session it used, and not one that
// replaced it meanwhile: a refresh may be using that one.
func TestAFailedListingClosesOnlyItsOwnSession(t *testing.T) {
	first := &fakeSession{listing: make(chan struct{})}
	second := &fakeSession{listing: make(chan struct{})}
	var dials atomic.Int32
	s, _ := cache(t, func(context.Context, int64) (serverSession, error) {
		if dials.Add(1) == 1 {
			return first, nil
		}
		return second, nil
	})
	listed := make(chan error, 1)
	go func() {
		_, err := s.list(t.Context(), 7, false)
		listed <- err
	}()
	require.Eventually(t, func() bool { return first.lists.Load() == 1 }, 5*time.Second, time.Millisecond)

	// A refresh opens a new session while the listing waits on the old one.
	s.drop(7)
	conn, err := s.connect(t.Context(), 7)
	require.NoError(t, err)
	require.Same(t, second, conn)

	close(first.listing)
	require.ErrorIs(t, <-listed, ErrRelayOffline)
	require.Eventually(t, first.closed.Load, 5*time.Second, time.Millisecond)
	require.False(t, second.closed.Load(), "the refresh's session is left open")
	conn, err = s.connect(t.Context(), 7)
	require.NoError(t, err)
	require.Same(t, second, conn, "and is still the session in use")

	// The refresh's own listing fails too, and closes its session.
	close(second.listing)
	_, err = s.list(t.Context(), 7, false)
	require.ErrorIs(t, err, ErrRelayOffline)
	require.Eventually(t, second.closed.Load, 5*time.Second, time.Millisecond)
	require.EqualValues(t, 2, dials.Load())
}

func TestDroppingASessionThatIsStillOpeningClosesIt(t *testing.T) {
	release := make(chan struct{})
	first, second := &fakeSession{}, &fakeSession{}
	var dials atomic.Int32
	s, _ := cache(t, func(context.Context, int64) (serverSession, error) {
		if dials.Add(1) == 1 {
			<-release
			return first, nil
		}
		return second, nil
	})
	waiting := make(chan error, 1)
	go func() {
		_, err := s.connect(t.Context(), 7)
		waiting <- err
	}()
	require.Eventually(t, func() bool { return dials.Load() == 1 }, 5*time.Second, time.Millisecond)

	// The credential is replaced, say, while the old session is opening.
	s.drop(7)
	conn, err := s.connect(t.Context(), 7)
	require.NoError(t, err)
	require.Same(t, second, conn, "a new session, not the one being dropped")

	close(release)
	require.NoError(t, <-waiting)
	require.Eventually(t, first.closed.Load, 5*time.Second, time.Millisecond)
	require.False(t, second.closed.Load())
}

func TestIdleSessionsAreClosed(t *testing.T) {
	sessions := map[int64]*fakeSession{1: {}, 2: {}}
	s, tc := cache(t, func(_ context.Context, id int64) (serverSession, error) { return sessions[id], nil })
	_, err := s.connect(t.Context(), 1)
	require.NoError(t, err)
	tc.Advance(idleClose - time.Minute)
	_, err = s.connect(t.Context(), 2)
	require.NoError(t, err)

	tc.Advance(2 * time.Minute)
	s.closeIdle()
	require.True(t, sessions[1].closed.Load(), "not used for longer than a session is kept")
	require.False(t, sessions[2].closed.Load())
}

func TestCloseEndsSessionsAndWaitsForWhatItStarted(t *testing.T) {
	session := &fakeSession{listing: make(chan struct{})}
	s, _ := cache(t, func(context.Context, int64) (serverSession, error) { return session, nil })
	_, err := s.connect(t.Context(), 7)
	require.NoError(t, err)

	// The server says its tools changed; the listing that follows is the
	// service's own work, and is still running when Close is called.
	s.noticed(7)
	require.Eventually(t, func() bool { return session.lists.Load() == 1 }, 5*time.Second, time.Millisecond)
	s.Close()
	require.True(t, session.closed.Load())

	s.mu.Lock()
	require.Empty(t, s.relisting)
	s.mu.Unlock()
	_, err = s.connect(t.Context(), 7)
	require.ErrorIs(t, err, errClosed)
	s.noticed(7) // nothing starts, and nothing is left behind
	s.mu.Lock()
	require.Empty(t, s.relisting)
	s.mu.Unlock()
}

// A server may say its tools changed as often as it likes. However often,
// one listing runs at a time and at most one more is owed.
func TestChangeNoticesAreCoalesced(t *testing.T) {
	session := &fakeSession{listing: make(chan struct{})}
	s, _ := cache(t, func(context.Context, int64) (serverSession, error) { return session, nil })

	for range 100 {
		s.noticed(7)
	}
	require.Eventually(t, func() bool { return session.lists.Load() == 1 }, 5*time.Second, time.Millisecond)
	for range 100 {
		s.noticed(7)
	}
	close(session.listing) // every listing answers at once from here on
	idle := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.relisting) == 0
	}
	require.Eventually(t, idle, 5*time.Second, time.Millisecond)
	require.EqualValues(t, 2, session.lists.Load(), "the one that was running, and one for all that came meanwhile")

	// Once that is done, the next notice is a new listing.
	s.noticed(7)
	require.Eventually(t, func() bool { return session.lists.Load() == 3 }, 5*time.Second, time.Millisecond)
	require.Eventually(t, idle, 5*time.Second, time.Millisecond)
}

func TestCredentialGoesOnlyToItsServer(t *testing.T) {
	var got http.Header
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.Header.Clone() }))
	t.Cleanup(server.Close)
	endpoint, err := url.Parse(server.URL + "/mcp")
	require.NoError(t, err)

	send := func(c Credential, to string) (*http.Response, error) {
		transport := &upstreamTransport{base: http.DefaultTransport, endpoint: endpoint, credential: c}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, to, strings.NewReader("{}"))
		require.NoError(t, err)
		return transport.RoundTrip(req)
	}
	res, err := send(Credential{Kind: AuthBearer, Value: "t"}, server.URL+"/mcp")
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())
	require.Equal(t, "Bearer t", got.Get("Authorization"))

	res, err = send(Credential{Kind: AuthHeader, Header: "X-Api-Key", Value: "k"}, server.URL+"/elsewhere")
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())
	require.Equal(t, "k", got.Get("X-Api-Key"))
	require.Empty(t, got.Get("Authorization"))

	// Another host, another port, another scheme: no request is made at all.
	got = nil
	for _, other := range []string{"http://mcp.example.com/mcp", "http://127.0.0.1:1/mcp", "https://" + endpoint.Host + "/mcp"} {
		res, err = send(Credential{Kind: AuthBearer, Value: "t"}, other) //nolint:bodyclose // refused
		require.ErrorContains(t, err, "not for this connection's server", other)
		require.Nil(t, res)
	}
	require.Nil(t, got)
}

func TestAnAnswerPastTheLimitIsAnError(t *testing.T) {
	read := func(body string, limit int64) (string, error) {
		b, err := io.ReadAll(&limitedBody{ReadCloser: io.NopCloser(strings.NewReader(body)), left: limit})
		return string(b), err
	}
	got, err := read("12345", 10)
	require.NoError(t, err)
	require.Equal(t, "12345", got)
	got, err = read("1234567890", 10)
	require.NoError(t, err, "exactly the limit is within it")
	require.Equal(t, "1234567890", got)
	_, err = read("12345678901", 10)
	require.ErrorIs(t, err, errTooLarge)
}

// A server that offers more tools than one listing keeps is cut off, over a
// real session.
func TestAListingIsCutOffAtTheLimit(t *testing.T) {
	upstream := mcptest.New(t)
	for i := range maxToolsListed + 20 {
		upstream.SetTool("extra-"+strings.Repeat("0", 3-len(itoa(i)))+itoa(i), "One of many.")
	}
	s := New(nil, Options{Guard: netguard.Guard{Allow: loopbackOnly}})
	t.Cleanup(s.Close)
	conn, err := s.dialRemote(t.Context(), dialTarget{id: 1, address: upstream.URL})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	tools, err := conn.ListTools(t.Context())
	require.NoError(t, err)
	require.Len(t, tools, maxToolsListed)
}
