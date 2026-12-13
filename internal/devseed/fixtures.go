package devseed

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// FixturePassword is what every made-up person of a fixture signs in with.
// It is a throwaway value for a development database and nothing else.
const FixturePassword = "toolrack-dev-fixture" //nolint:gosec // a public development value, not a credential

// CalendarToken is the bearer token the fixture server's calendar wants. It
// is a throwaway value, so that one fixture connection has a credential.
const CalendarToken = "toolrack-dev-calendar" //nolint:gosec // a public development value, not a credential

// Solo is the fixture of one person, the one the stack seeds for: their
// relay's servers and the rack "dev". Every other fixture has it too.
const Solo = "solo"

// Fixture is something to try beside Default's rack: made-up people, what
// they have, and what they share. "" names the person seeding, whoever
// TOOLRACK_DEV_USER names.
type Fixture struct {
	Name string
	// People are the made-up people, by username.
	People []string
	// Sharing lets every person make shared namespaces; Publishing lets
	// every person publish a connection.
	Sharing, Publishing bool
	// Own are connections people add to their own namespace, by person.
	Own map[string][]Custom
	// Shared are shared namespaces.
	Shared []Shared
	// Publish are connections their owners publish.
	Publish []Publication
	// Add are published connections people add.
	Add []Addition
}

// Custom is a connection to one of the fixture server's made-up servers,
// named as it is, and how its namespace's default rack includes it.
type Custom struct {
	// Set is the made-up server: notes, tickets, calendar or files. The
	// connection is named after it.
	Set string
	// Start is the starting mode in the rack: "direct" or "draft".
	Start string
	// Tools are the tools given a mode of their own, by name.
	Tools map[string]Tool
}

// Shared is a shared namespace, owned by the person seeding.
type Shared struct {
	Name string
	// Members are who is in it beside its owner, with their role:
	// "administrator" or "member".
	Members map[string]string
	// Groups are its groups, with who is in each.
	Groups map[string][]string
	// Connections are its connections, included in its default rack.
	Connections []Custom
	// Racks are its racks besides the default one, which every member is
	// given.
	Racks []SharedRack
}

// SharedRack is a rack of a shared namespace: the connections it includes,
// and who it is given to.
type SharedRack struct {
	Name     string
	Includes map[string]string
	// Groups and Members are given it, by name.
	Groups, Members []string
}

// Publication is a connection its owner publishes.
type Publication struct {
	Publisher, Connection, Description string
}

// Addition is a published connection a person adds to a namespace they run,
// and how its default rack includes it.
type Addition struct {
	// Who adds it, and Into which namespace: their own when empty.
	Who, Into string
	// Published is the connection, as @PUBLISHER/NAME, and Name its name
	// where it is added.
	Published, Name string
	Start           string
}

// Fixtures names every fixture.
func Fixtures() []string {
	names := make([]string, 0, len(fixtures))
	for name := range fixtures {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Named returns a fixture by its name.
func Named(name string) (Fixture, error) {
	build, ok := fixtures[name]
	if !ok {
		return Fixture{}, fmt.Errorf("there is no fixture %q; the fixtures are %s", name, strings.Join(Fixtures(), ", "))
	}
	f := build()
	f.Name = name
	return f, nil
}

// Choose returns the fixture to seed: the one named, or else the one path
// remembers, or else Solo. It remembers its answer at path, so the next
// seeding that names none seeds the same one.
func Choose(named, path string) (Fixture, error) {
	name := strings.TrimSpace(named)
	if name == "" {
		had, err := os.ReadFile(path) //nolint:gosec // the path is the operator's own setting
		switch {
		case err == nil:
			name = strings.TrimSpace(string(had))
		case !errors.Is(err, fs.ErrNotExist):
			return Fixture{}, err
		}
	}
	if name == "" {
		name = Solo
	}
	f, err := Named(name)
	if err != nil {
		return Fixture{}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return Fixture{}, err
	}
	return f, os.WriteFile(path, []byte(name+"\n"), 0o600) //nolint:gosec // the path is the operator's own setting
}

var fixtures = map[string]func() Fixture{
	Solo:     func() Fixture { return Fixture{} },
	"team":   team,
	"public": public,
	"full":   full,
}

// team is a shared namespace with members, a group and policies, and each
// of its people with a connection of their own.
func team() Fixture {
	return Fixture{
		People:  []string{"pat", "sam", "lee"},
		Sharing: true,
		Own: map[string][]Custom{
			"pat": {{Set: "calendar", Start: "direct", Tools: map[string]Tool{"cancel_event": {Mode: "draft"}}}},
			"sam": {{Set: "notes", Start: "direct", Tools: map[string]Tool{"delete_note": {Mode: "off"}}}},
			"lee": {{Set: "tickets", Start: "draft", Tools: map[string]Tool{"list_tickets": {Mode: "direct"}}}},
		},
		Shared: []Shared{{
			Name:    "team",
			Members: map[string]string{"pat": "administrator", "sam": "member", "lee": "member"},
			Groups:  map[string][]string{"reviewers": {"sam", "lee"}},
			Connections: []Custom{
				{Set: "files", Start: "direct", Tools: map[string]Tool{"delete_file": {Mode: "off"}, "write_file": {Mode: "draft"}}},
				{Set: "tickets", Start: "draft", Tools: map[string]Tool{"list_tickets": {Mode: "direct"}}},
			},
			Racks: []SharedRack{
				{Name: "review", Includes: map[string]string{"tickets": "direct", "files": "draft"}, Groups: []string{"reviewers"}},
				{Name: "ops", Includes: map[string]string{"files": "direct"}, Members: []string{"lee"}},
			},
		}},
	}
}

// public is connections three people published, added by others.
func public() Fixture {
	return Fixture{
		People:     []string{"pat", "sam", "kim"},
		Publishing: true,
		Own: map[string][]Custom{
			"pat": {{Set: "calendar", Start: "direct", Tools: map[string]Tool{"cancel_event": {Mode: "draft"}}}},
			"kim": {{Set: "files", Start: "direct", Tools: map[string]Tool{"delete_file": {Mode: "off"}}}},
		},
		Publish: []Publication{
			{Publisher: "pat", Connection: "calendar", Description: "Pat's team calendar. Read what is planned, or put a meeting in it."},
			{Publisher: "kim", Connection: "files", Description: "Kim's shared reports folder. Every tool, deleting included, acts on Kim's files."},
			{Publisher: "", Connection: "tickets", Description: "The tickets of the development relay, on its owner's machine."},
		},
		Add: []Addition{
			{Who: "sam", Published: "@pat/calendar", Name: "pats-calendar", Start: "draft"},
			{Who: "", Published: "@kim/files", Name: "kims-files", Start: "draft"},
		},
	}
}

// full is team and public together, and the shared namespace adds a
// published connection too.
func full() Fixture {
	f, p := team(), public()
	for _, name := range p.People {
		if !slices.Contains(f.People, name) {
			f.People = append(f.People, name)
		}
	}
	f.Publishing = true
	for who, own := range p.Own {
		for _, c := range own {
			if !slices.ContainsFunc(f.Own[who], func(have Custom) bool { return have.Set == c.Set }) {
				f.Own[who] = append(f.Own[who], c)
			}
		}
	}
	f.Publish = p.Publish
	f.Add = append(p.Add, Addition{Who: "", Into: "team", Published: "@kim/files", Name: "kims-files", Start: "draft"})
	return f
}
