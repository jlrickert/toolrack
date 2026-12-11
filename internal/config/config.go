// Package config loads toolrackd's configuration from the environment.
//
// Every setting is a TOOLRACK_* environment variable. Secrets are read from
// *_FILE paths first, and the variable is removed from the process environment
// after it is read.
package config

import (
	"fmt"
	"log/slog"
	"net/netip"
	"net/url"
	"slices"
	"strings"

	"github.com/jlrickert/cli-toolkit/toolkit"
)

// DefaultListen is the address toolrackd binds when none is configured. It is
// loopback: toolrackd speaks plain HTTP and expects a reverse proxy to
// terminate TLS.
const DefaultListen = "127.0.0.1:8080"

// Names of the database connection settings. Each also has a _FILE form.
const (
	EnvDatabaseURL        = "TOOLRACK_DATABASE_URL"
	EnvMigrateDatabaseURL = "TOOLRACK_MIGRATE_DATABASE_URL"
)

// Names of the settings for accounts.
const (
	// EnvBaseURL is the address people reach toolrack at.
	EnvBaseURL = "TOOLRACK_BASE_URL"
	// EnvTrustedProxies lists the reverse proxies whose X-Forwarded-For
	// header is believed: addresses or CIDR ranges, separated by commas.
	EnvTrustedProxies = "TOOLRACK_TRUSTED_PROXIES"
	// EnvBootstrapUser and EnvBootstrapPassword create the first
	// administrator when no user exists. The password also has a _FILE form.
	EnvBootstrapUser     = "TOOLRACK_BOOTSTRAP_ADMIN_USER"
	EnvBootstrapPassword = "TOOLRACK_BOOTSTRAP_ADMIN_PASSWORD" //nolint:gosec // a variable's name, not a credential
	// EnvDevGallery serves the web interface's component gallery when it is
	// "1". It is for people working on the interface.
	EnvDevGallery = "TOOLRACK_DEV_GALLERY"
)

// Names of the settings for connections to MCP servers.
const (
	// EnvSecretKey is the key credentials for those servers are sealed
	// with: 32 random bytes in base64. It also has a _FILE form. Without it
	// no credential can be stored.
	EnvSecretKey = "TOOLRACK_SECRET_KEY" //nolint:gosec // a variable's name, not a credential
	// EnvSecretKeyOld is the key that was replaced, kept until
	// `toolrackd secrets rotate` has run. It also has a _FILE form.
	EnvSecretKeyOld = "TOOLRACK_SECRET_KEY_OLD" //nolint:gosec // a variable's name, not a credential
	// EnvUpstreamAllow lists private addresses a connection may reach:
	// addresses or CIDR ranges, separated by commas.
	EnvUpstreamAllow = "TOOLRACK_UPSTREAM_ALLOW"
)

// EnvConnectorPrefix begins the settings that name a connector service, the
// program behind a hosted connection. A connector called my-service has
// TOOLRACK_CONNECTOR_MY_SERVICE_URL, the service's address, and
// TOOLRACK_CONNECTOR_MY_SERVICE_SECRET, which toolrackd presents to it. The
// secret also has a _FILE form.
const EnvConnectorPrefix = "TOOLRACK_CONNECTOR_"

// Connector names one connector service.
type Connector struct {
	// Name is the connector's name, from the variables' own: lower case,
	// with a hyphen for each underscore.
	Name string
	// URL is the service's address, as it was written.
	URL    string
	Secret Secret
}

// Names of the settings for sign-in through an OpenID Connect provider. It
// is on when the issuer and the client id are both set.
const (
	EnvOIDCIssuer       = "TOOLRACK_OIDC_ISSUER"
	EnvOIDCClientID     = "TOOLRACK_OIDC_CLIENT_ID"
	EnvOIDCClientSecret = "TOOLRACK_OIDC_CLIENT_SECRET" //nolint:gosec // a variable's name, not a credential
	EnvOIDCLabel        = "TOOLRACK_OIDC_LABEL"
	EnvOIDCRolesClaim   = "TOOLRACK_OIDC_ROLES_CLAIM"
	EnvOIDCAdminRole    = "TOOLRACK_OIDC_ADMIN_ROLE"
	EnvOIDCRequiredRole = "TOOLRACK_OIDC_REQUIRED_ROLE"
)

// DefaultOIDCLabel is the text of the sign-in page's provider button.
const DefaultOIDCLabel = "Single sign-on"

// OIDC is the configuration of sign-in through a provider.
type OIDC struct {
	// Issuer is the provider's issuer URL. ClientID identifies toolrack to
	// it, and ClientSecret is empty for a public client.
	Issuer, ClientID string
	ClientSecret     Secret
	// Label is the text of the button on the sign-in page.
	Label string
	// RolesClaim names the ID token claim listing a person's roles.
	RolesClaim string
	// AdminRole makes its holders administrators; RequiredRole is needed to
	// sign in at all. Empty turns each off.
	AdminRole, RequiredRole string
}

// Enabled reports whether sign-in through a provider is configured.
func (o OIDC) Enabled() bool { return o.Issuer != "" }

// Config is toolrackd's runtime configuration.
type Config struct {
	// Listen is the host:port the HTTP server binds.
	Listen string
	// DatabaseURL is the PostgreSQL connection toolrackd serves from. It is
	// empty when unset; `serve` requires it.
	DatabaseURL Secret
	// MigrateDatabaseURL is the PostgreSQL connection `migrate` uses, for a
	// role that owns the schema. It falls back to DatabaseURL when unset.
	MigrateDatabaseURL Secret
	// BaseURL is the public address, such as https://mcp.example.com. Empty
	// means toolrack is reached over plain http at its listen address.
	BaseURL string
	// TrustedProxies are the reverse proxies in front of toolrackd. Only a
	// connection from one of them may say, in X-Forwarded-For, which client
	// it is forwarding for.
	TrustedProxies []netip.Prefix
	// BootstrapUser and BootstrapPassword describe the first administrator.
	// `serve` uses them only while no user exists.
	BootstrapUser     string
	BootstrapPassword Secret
	// OIDC is sign-in through a provider, when configured.
	OIDC OIDC
	// DevGallery serves the web interface's component gallery.
	DevGallery bool
	// Keys seal the credentials of connections.
	Keys Keys
	// UpstreamAllow lists the private addresses a connection may reach.
	// Every other private, loopback, or link-local address is refused.
	UpstreamAllow []netip.Prefix
	// Connectors are the connector services, by name.
	Connectors []Connector
}

// Load reads the configuration from rt's environment. Secret variables are
// removed from the environment once read.
func Load(rt *toolkit.Runtime) (*Config, error) {
	database, err := LoadDatabase(rt)
	if err != nil {
		return nil, err
	}
	bootstrapPassword, err := loadSecret(rt, EnvBootstrapPassword)
	if err != nil {
		return nil, err
	}
	baseURL := strings.TrimRight(strings.TrimSpace(rt.Get(EnvBaseURL)), "/")
	if baseURL != "" {
		u, err := url.Parse(baseURL)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.Path != "" || u.RawQuery != "" {
			return nil, fmt.Errorf("config: %s must be an http or https address without a path, such as https://mcp.example.com", EnvBaseURL)
		}
	}
	proxies, err := parseAddresses(EnvTrustedProxies, rt.Get(EnvTrustedProxies))
	if err != nil {
		return nil, err
	}
	keys, err := LoadKeys(rt)
	if err != nil {
		return nil, err
	}
	allow, err := parseAddresses(EnvUpstreamAllow, rt.Get(EnvUpstreamAllow))
	if err != nil {
		return nil, err
	}
	oidc, err := loadOIDC(rt, baseURL)
	if err != nil {
		return nil, err
	}
	connectors, err := loadConnectors(rt)
	if err != nil {
		return nil, err
	}
	return &Config{
		Connectors:         connectors,
		OIDC:               oidc,
		Listen:             toolkit.GetDefault(rt.Env(), "TOOLRACK_LISTEN", DefaultListen),
		DatabaseURL:        database.URL,
		MigrateDatabaseURL: database.MigrateURL,
		BaseURL:            baseURL,
		TrustedProxies:     proxies,
		BootstrapUser:      strings.TrimSpace(rt.Get(EnvBootstrapUser)),
		BootstrapPassword:  bootstrapPassword,
		DevGallery:         strings.TrimSpace(rt.Get(EnvDevGallery)) == "1",
		Keys:               keys,
		UpstreamAllow:      allow,
	}, nil
}

// Keys are the keys credentials for upstream servers are sealed with.
type Keys struct {
	// Current seals. Empty means no credential can be stored.
	Current Secret
	// Old opens what a replaced key sealed, until `toolrackd secrets
	// rotate` has sealed it again.
	Old Secret
}

// LoadKeys reads the keys and nothing else.
func LoadKeys(rt *toolkit.Runtime) (Keys, error) {
	current, err := loadSecret(rt, EnvSecretKey)
	if err != nil {
		return Keys{}, err
	}
	old, err := loadSecret(rt, EnvSecretKeyOld)
	if err != nil {
		return Keys{}, err
	}
	if current.Empty() && !old.Empty() {
		return Keys{}, fmt.Errorf("config: %s is set without %s: the old key only opens, so set the key that seals too", EnvSecretKeyOld, EnvSecretKey)
	}
	return Keys{Current: current, Old: old}, nil
}

// Database is the part of the configuration that says where the database
// is. A command that only works on the database loads this and nothing
// else, so a mistake in a setting it does not use cannot stop it.
type Database struct {
	// URL is the connection toolrackd serves from; MigrateURL is the one
	// `migrate` uses, which falls back to URL. Either is empty when unset.
	URL, MigrateURL Secret
}

// LoadDatabase reads the database settings from rt's environment and
// removes them from it.
func LoadDatabase(rt *toolkit.Runtime) (Database, error) {
	dbURL, err := loadSecret(rt, EnvDatabaseURL)
	if err != nil {
		return Database{}, err
	}
	migrateURL, err := loadSecret(rt, EnvMigrateDatabaseURL)
	if err != nil {
		return Database{}, err
	}
	if migrateURL.Empty() {
		migrateURL = dbURL
	}
	return Database{URL: dbURL, MigrateURL: migrateURL}, nil
}

// loadConnectors reads the connector services. Each is named by the
// variable that gives its address. A secret with no address, or an address
// with no secret, is an error: half a connector would look like one.
func loadConnectors(rt *toolkit.Runtime) ([]Connector, error) {
	const urlEnd, secretEnd = "_URL", "_SECRET"
	// The middle of each variable's name, and which of the two it had.
	type parts struct{ url, secret bool }
	found := map[string]*parts{}
	note := func(middle string) *parts {
		if found[middle] == nil {
			found[middle] = &parts{}
		}
		return found[middle]
	}
	for _, pair := range rt.Environ() {
		name, value, _ := strings.Cut(pair, "=")
		rest, ok := strings.CutPrefix(name, EnvConnectorPrefix)
		if !ok || strings.TrimSpace(value) == "" {
			continue
		}
		if middle, ok := strings.CutSuffix(rest, urlEnd); ok {
			note(middle).url = true
		} else if middle, ok := strings.CutSuffix(strings.TrimSuffix(rest, "_FILE"), secretEnd); ok {
			note(middle).secret = true
		} else {
			return nil, fmt.Errorf("config: %s is not a setting: a connector has %sNAME%s and %sNAME%s", name, EnvConnectorPrefix, urlEnd, EnvConnectorPrefix, secretEnd)
		}
	}
	middles := make([]string, 0, len(found))
	for middle := range found {
		middles = append(middles, middle)
	}
	slices.Sort(middles)
	out := make([]Connector, 0, len(middles))
	for _, middle := range middles {
		urlKey, secretKey := EnvConnectorPrefix+middle+urlEnd, EnvConnectorPrefix+middle+secretEnd
		// Read first, so the secret leaves the environment whatever follows.
		secret, err := loadSecret(rt, secretKey)
		if err != nil {
			return nil, err
		}
		switch p := found[middle]; {
		case middle == "":
			return nil, fmt.Errorf("config: %s names no connector", urlKey)
		case !p.url:
			return nil, fmt.Errorf("config: %s is set without %s", secretKey, urlKey)
		case !p.secret || secret.Empty():
			return nil, fmt.Errorf("config: %s is set without %s (or its _FILE form): toolrackd presents it to the service", urlKey, secretKey)
		}
		out = append(out, Connector{
			Name:   strings.ToLower(strings.ReplaceAll(middle, "_", "-")),
			URL:    strings.TrimSpace(rt.Get(urlKey)),
			Secret: secret,
		})
	}
	return out, nil
}

// parseAddresses reads the setting called name: a comma-separated list of addresses and CIDR ranges.
func parseAddresses(name, list string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, item := range strings.Split(list, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if addr, err := netip.ParseAddr(item); err == nil {
			out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
			continue
		}
		prefix, err := netip.ParsePrefix(item)
		if err != nil {
			return nil, fmt.Errorf("config: %s: %q is not an address or a CIDR range such as 198.51.100.0/24", name, item)
		}
		out = append(out, prefix.Masked())
	}
	return out, nil
}

// loadOIDC reads the provider settings. Half a configuration is an error:
// it would otherwise look like sign-in through the provider is on.
func loadOIDC(rt *toolkit.Runtime, baseURL string) (OIDC, error) {
	secret, err := loadSecret(rt, EnvOIDCClientSecret)
	if err != nil {
		return OIDC{}, err
	}
	get := func(name string) string { return strings.TrimSpace(rt.Get(name)) }
	o := OIDC{
		Issuer:       strings.TrimRight(get(EnvOIDCIssuer), "/"),
		ClientID:     get(EnvOIDCClientID),
		ClientSecret: secret,
		Label:        toolkit.GetDefault(rt.Env(), EnvOIDCLabel, DefaultOIDCLabel),
		RolesClaim:   toolkit.GetDefault(rt.Env(), EnvOIDCRolesClaim, "roles"),
		AdminRole:    get(EnvOIDCAdminRole),
		RequiredRole: get(EnvOIDCRequiredRole),
	}
	switch {
	case o.Issuer == "" && o.ClientID == "":
		if !secret.Empty() || o.AdminRole != "" || o.RequiredRole != "" {
			return OIDC{}, fmt.Errorf("config: OIDC settings are present, but %s and %s are not: set both, or remove the others", EnvOIDCIssuer, EnvOIDCClientID)
		}
		return OIDC{}, nil
	case o.Issuer == "" || o.ClientID == "":
		return OIDC{}, fmt.Errorf("config: set both %s and %s, or neither", EnvOIDCIssuer, EnvOIDCClientID)
	case baseURL == "":
		return OIDC{}, fmt.Errorf("config: sign-in through a provider needs %s, the address the provider sends people back to", EnvBaseURL)
	}
	if u, err := url.Parse(o.Issuer); err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return OIDC{}, fmt.Errorf("config: %s must be an http or https URL", EnvOIDCIssuer)
	}
	return o, nil
}

// loadSecret reads the secret called name. The file named by name_FILE wins;
// setting both forms is an error, so a stale value cannot hide behind a new
// one. Both variables are unset afterwards.
func loadSecret(rt *toolkit.Runtime, name string) (Secret, error) {
	fileKey := name + "_FILE"
	path, plain := rt.Get(fileKey), rt.Get(name)
	defer func() {
		rt.Unset(name)
		rt.Unset(fileKey)
	}()

	switch {
	case path != "" && plain != "":
		return Secret{}, fmt.Errorf("config: set %s or %s, not both", name, fileKey)
	case path != "":
		data, err := rt.ReadFile(path)
		if err != nil {
			return Secret{}, fmt.Errorf("config: read %s: %w", fileKey, err)
		}
		v := strings.TrimSpace(string(data))
		if v == "" {
			return Secret{}, fmt.Errorf("config: the file named by %s is empty", fileKey)
		}
		return Secret{v: v}, nil
	default:
		return Secret{v: plain}, nil
	}
}

// Secret is a configuration value that must not be printed. Formatting,
// logging, or marshalling it yields a fixed placeholder; Reveal returns the
// value.
type Secret struct{ v string }

// NewSecret wraps v.
func NewSecret(v string) Secret { return Secret{v: v} }

// Reveal returns the secret value. Pass it only to the thing that needs it.
func (s Secret) Reveal() string { return s.v }

// Empty reports whether no value was configured.
func (s Secret) Empty() bool { return s.v == "" }

func (Secret) String() string               { return "redacted" }
func (Secret) GoString() string             { return "config.Secret(redacted)" }
func (Secret) LogValue() slog.Value         { return slog.StringValue("redacted") }
func (Secret) MarshalText() ([]byte, error) { return []byte("redacted"), nil }
