// Package daemon assembles toolrackd.
//
// It is toolrack's extension point. A downstream build calls Main with its
// own extensions to produce a toolrackd that carries extra database
// migrations, HTTP routes, admin pages, capabilities, and commands:
//
//	func main() { os.Exit(daemon.Main(version, myExtension{})) }
//
// Everything else in this module lives under internal/ and is not importable.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jlrickert/cli-toolkit/toolkit"
	"github.com/spf13/cobra"

	"github.com/jlrickert/toolrack/internal/api"
	"github.com/jlrickert/toolrack/internal/auth"
	"github.com/jlrickert/toolrack/internal/boot"
	"github.com/jlrickert/toolrack/internal/config"
	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/db"
	"github.com/jlrickert/toolrack/internal/gateway"
	"github.com/jlrickert/toolrack/internal/httpauth"
	"github.com/jlrickert/toolrack/internal/migrations"
	"github.com/jlrickert/toolrack/internal/netguard"
	"github.com/jlrickert/toolrack/internal/server"
	"github.com/jlrickert/toolrack/internal/ui"
)

// Extension adds behavior to toolrackd at build time.
type Extension interface {
	// Name identifies the extension in logs and names its migration version
	// table. It must be unique within a build, start with a lower-case
	// letter, and contain only lower-case letters, digits, and underscores.
	// "core" is reserved.
	Name() string
	// Migrations returns the extension's goose SQL migration files at the
	// root of the filesystem, or nil when it has none. `toolrackd migrate up`
	// applies them after the core's, and versions them separately from the
	// core and from other extensions. An extension keeps its tables in a
	// PostgreSQL schema of its own, which its first migration creates.
	Migrations() fs.FS
	// Init runs once when `serve` starts, after the database schema is known
	// to be current and before Routes. An error stops the daemon.
	Init(ctx context.Context, env Env) error
	// Routes registers HTTP routes on toolrackd's root router. It runs once,
	// after the built-in routes, when `serve` builds its handler.
	Routes(r chi.Router)
	// Commands returns extra subcommands for the toolrackd command.
	Commands(rt *toolkit.Runtime) []*cobra.Command
}

// Env is what toolrackd hands an extension when `serve` starts. Fields may be
// added in later versions.
type Env struct {
	// DB is toolrackd's PostgreSQL pool. toolrackd owns it: an extension
	// must not close it, and it stays open until the HTTP server has drained.
	DB *pgxpool.Pool
	// Logger is toolrackd's logger, tagged with the extension's name.
	Logger *slog.Logger
	// Admin adds the extension's pages to the admin interface at /admin.
	Admin *Admin
	// Pages adds the extension's pages to a person's account and to every
	// namespace.
	Pages *Pages
	// Capabilities declares what the extension lets the toolrack CLI do.
	Capabilities *Capabilities
	// Auth guards the extension's own routes. UserFrom tells a handler who
	// a request is from.
	Auth *Auth
	// People looks accounts up, by id or by username.
	People *People
	// Connectors lists the connector services behind hosted connections,
	// and lets the extension say who may use each.
	Connectors *Connectors
	// Namespaces is asked before a shared namespace is made or somebody
	// is invited to one, when an extension registers a gate, and freezes
	// and thaws shared namespaces.
	Namespaces *Namespaces
}

// Main runs toolrackd with the given extensions and returns the process exit code.
func Main(version string, exts ...Extension) int {
	return boot.Run("toolrackd", func(rt *toolkit.Runtime) *cobra.Command {
		return NewRootCmd(rt, version, exts...)
	})
}

// NewRootCmd returns the root toolrackd command.
func NewRootCmd(rt *toolkit.Runtime, version string, exts ...Extension) *cobra.Command {
	root := &cobra.Command{
		Use:          "toolrackd",
		Short:        "The toolrack daemon: an MCP gateway with direct and draft tool access",
		Version:      version,
		SilenceUsage: true,
		// A build with a bad extension set is broken for every command.
		PersistentPreRunE: func(*cobra.Command, []string) error { return validateExtensions(exts) },
	}
	streams := rt.Stream()
	root.SetIn(streams.In)
	root.SetOut(streams.Out)
	root.SetErr(streams.Err)

	root.AddCommand(serveCmd(rt, version, exts), migrateCmd(rt, exts), userCmd(rt), secretsCmd(rt), boot.VersionCmd("toolrackd", version))
	for _, ext := range exts {
		root.AddCommand(ext.Commands(rt)...)
	}
	return root
}

// validateExtensions rejects extension names that are malformed or repeated.
func validateExtensions(exts []Extension) error {
	seen := make(map[string]bool, len(exts))
	for _, ext := range exts {
		name := ext.Name()
		if !migrations.ValidName(name) {
			return fmt.Errorf("extension name %q is invalid: want lower-case letters, digits, and underscores, starting with a letter, and not %q", name, migrations.CoreName)
		}
		if seen[name] {
			return fmt.Errorf("extension name %q is registered twice", name)
		}
		seen[name] = true
	}
	return nil
}

// migrationSets returns the core set followed by each extension's, in
// registration order.
func migrationSets(exts []Extension) ([]migrations.Set, error) {
	if err := validateExtensions(exts); err != nil {
		return nil, err
	}
	sets := []migrations.Set{migrations.Core()}
	for _, ext := range exts {
		fsys := ext.Migrations()
		if fsys == nil {
			continue
		}
		set, err := migrations.Extension(ext.Name(), fsys)
		if err != nil {
			return nil, err
		}
		sets = append(sets, set)
	}
	return sets, nil
}

// bootstrapAdmin creates the first administrator from the environment when
// no user exists. Once any user exists the settings are ignored, so leaving
// them set does not bring a deleted password back.
func bootstrapAdmin(ctx context.Context, accounts *auth.Service, cfg *config.Config, log *slog.Logger) error {
	has, err := accounts.HasUsers(ctx)
	if err != nil {
		return err
	}
	if has {
		return nil
	}
	if cfg.BootstrapUser == "" && cfg.BootstrapPassword.Empty() {
		log.Warn("no user exists, so nobody can sign in: set " + config.EnvBootstrapUser + " and " +
			config.EnvBootstrapPassword + " (or its _FILE form) and restart, or run `toolrackd user create --admin`")
		return nil
	}
	if cfg.BootstrapUser == "" || cfg.BootstrapPassword.Empty() {
		return fmt.Errorf("set both %s and %s (or its _FILE form) to create the first administrator", config.EnvBootstrapUser, config.EnvBootstrapPassword)
	}
	if _, err := accounts.Bootstrap(ctx, cfg.BootstrapUser, cfg.BootstrapPassword.Reveal()); err != nil {
		return fmt.Errorf("create the first administrator: %w", err)
	}
	return nil
}

func serveCmd(rt *toolkit.Runtime, version string, exts []Extension) *cobra.Command {
	var addr string
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the HTTP server",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			cfg, err := config.Load(rt)
			if err != nil {
				return err
			}
			if addr != "" {
				cfg.Listen = addr
			}
			if cfg.DatabaseURL.Empty() {
				return fmt.Errorf("%w: toolrackd needs a PostgreSQL database", errNoDatabase())
			}
			sets, err := migrationSets(exts)
			if err != nil {
				return err
			}
			log := rt.Logger()

			pool, err := db.Open(ctx, cfg.DatabaseURL.Reveal())
			if err != nil {
				return err
			}
			// Deferred, so it runs after the HTTP server has drained.
			defer pool.Close()

			pending, err := migrations.Pending(ctx, pool, sets...)
			if err != nil {
				return err
			}
			if len(pending) > 0 {
				return fmt.Errorf("the database schema is out of date (pending: %s): run `toolrackd migrate up`", strings.Join(pending, ", "))
			}

			accounts, err := auth.New(pool, auth.Options{Clock: rt.Clock(), Logger: log})
			if err != nil {
				return err
			}
			if err := bootstrapAdmin(ctx, accounts, cfg, log); err != nil {
				return err
			}
			if strings.HasPrefix(cfg.BaseURL, "https://") && len(cfg.TrustedProxies) == 0 {
				log.Warn("failed sign-ins are counted by the address of the connection, which behind a reverse proxy is the proxy's: set " +
					config.EnvTrustedProxies + " to the proxy's address")
			}

			box, err := newBox(cfg.Keys)
			if err != nil {
				return err
			}
			if !box.HasKey() {
				log.Warn("connections cannot store credentials: set " + config.EnvSecretKey + " (or its _FILE form) to " + keyAdvice)
			}
			// Who may use a connector is an extension's to say, from Init,
			// which runs once the gateway is built.
			hosted := &connectorRegistry{}
			connectors := make([]gateway.ConnectorConfig, 0, len(cfg.Connectors))
			for _, c := range cfg.Connectors {
				one := gateway.ConnectorConfig{Name: c.Name, URL: c.URL, Secret: c.Secret.Reveal()}
				if err := gateway.CheckConnector(one); err != nil {
					return fmt.Errorf("%s%s: %w", config.EnvConnectorPrefix, strings.ToUpper(strings.ReplaceAll(c.Name, "-", "_")), err)
				}
				connectors = append(connectors, one)
				log.Info("a connector service is configured", "connector", c.Name)
			}
			tools := gateway.New(pool, gateway.Options{
				Box: box, Guard: netguard.Guard{Allow: cfg.UpstreamAllow},
				Logger: log, Clock: rt.Clock(), Version: version,
				Connectors: connectors, Access: hosted.access(),
			})
			hosted.list = tools.Connectors
			// Deferred after the pool, so it runs before the pool closes.
			defer tools.Close()

			mounts := make([]func(chi.Router), 0, len(exts)+2)
			names := make([]string, 0, len(exts))
			admin := &adminRegistry{}
			caps := newCapabilityRegistry()
			shared := &namespaceRegistry{}
			for _, ext := range exts {
				env := Env{
					DB:           pool,
					Logger:       log.With("extension", ext.Name()),
					Admin:        &Admin{ext: ext.Name(), reg: admin},
					Pages:        &Pages{ext: ext.Name(), reg: admin},
					Capabilities: &Capabilities{ext: ext.Name(), reg: caps},
					Auth:         &Auth{},
					People:       &People{accounts: accounts},
					Connectors:   &Connectors{reg: hosted},
					Namespaces:   &Namespaces{reg: shared, accounts: accounts},
				}
				if err := ext.Init(ctx, env); err != nil {
					return fmt.Errorf("extension %s: init: %w", ext.Name(), err)
				}
				mounts = append(mounts, ext.Routes)
				names = append(names, ext.Name())
			}
			var provider *auth.OIDC
			if cfg.OIDC.Enabled() {
				provider, err = auth.NewOIDC(accounts, auth.OIDCOptions{
					Issuer:       cfg.OIDC.Issuer,
					ClientID:     cfg.OIDC.ClientID,
					ClientSecret: cfg.OIDC.ClientSecret.Reveal(),
					BaseURL:      cfg.BaseURL,
					RolesClaim:   cfg.OIDC.RolesClaim,
					AdminRole:    cfg.OIDC.AdminRole,
					RequiredRole: cfg.OIDC.RequiredRole,
				})
				if err != nil {
					return err
				}
				caps.offered = append(caps.offered, api.CapOIDCLogin)
				log.Info("sign-in through a provider is on", "issuer", cfg.OIDC.Issuer)
			}
			admin.sealed, caps.sealed, hosted.sealed, shared.sealed = true, true, true, true

			// The engines are built above; from here on everything a
			// request can do goes through the core.
			lib := core.New(core.Options{Accounts: accounts, Provider: provider, Gateway: tools, Logger: log, Gate: shared.gate()})
			guard, err := httpauth.New(lib, httpauth.Options{BaseURL: cfg.BaseURL, TrustedProxies: cfg.TrustedProxies, Logger: log})
			if err != nil {
				return err
			}

			// The core's routes mount first; extension routes follow.
			describe := api.Mount(api.ServerInfo{
				Name:         "toolrack",
				Version:      version,
				Extensions:   names,
				Capabilities: caps.offered,
				Retired:      caps.retired,
			})
			account := api.MountAccount(api.AccountOptions{Core: lib, Guard: guard, BaseURL: cfg.BaseURL, Logger: log})
			agents := api.MountGateway(api.GatewayOptions{Core: lib, Version: version, Logger: log})
			relays := api.MountRelay(api.RelayOptions{Core: lib, Logger: log})
			rest := api.MountREST(api.RESTOptions{Core: lib, Logger: log})
			mounts = append([]func(chi.Router){describe, account, agents, relays, rest, ui.Mount(ui.Options{
				Version:      version,
				Extensions:   names,
				Capabilities: caps.offered,
				Pages:        admin.pages,
				Ready:        pool.Ping,
				Migrations: func(ctx context.Context) ([]migrations.SetStatus, error) {
					return migrations.Status(ctx, pool, sets...)
				},
				Core:      lib,
				Guard:     guard,
				OIDCLabel: cfg.OIDC.Label,
				Logger:    log,
				Clock:     rt.Clock(),
				Gallery:   cfg.DevGallery,
				BaseURL:   cfg.BaseURL,
			})}, mounts...)

			srv := &http.Server{
				Handler: server.New(server.Options{
					Logger:     log,
					Ready:      pool.Ping,
					Middleware: []func(http.Handler) http.Handler{guard.Middleware},
					Mounts:     mounts,
					LongLived:  []string{api.RelayPath},
				}),
				ReadHeaderTimeout: 10 * time.Second,
				ReadTimeout:       30 * time.Second,
				IdleTimeout:       120 * time.Second,
				// No WriteTimeout: the handler's own timeout bounds a
				// response, and a fixed write deadline would cut streams.
			}
			var lc net.ListenConfig
			ln, err := lc.Listen(ctx, "tcp", cfg.Listen)
			if err != nil {
				return fmt.Errorf("listen on %s: %w", cfg.Listen, err)
			}
			log.Info("toolrackd listening", "addr", ln.Addr().String(), "extensions", names)

			errc := make(chan error, 1)
			go func() { errc <- srv.Serve(ln) }()

			select {
			case err := <-errc:
				if errors.Is(err, http.ErrServerClosed) {
					return nil
				}
				return err
			case <-ctx.Done():
				// The command context is already cancelled; drain on a fresh one.
				drainCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
				defer cancel()
				log.Info("shutting down")
				return srv.Shutdown(drainCtx)
			}
		},
	}
	cmd.Flags().StringVar(&addr, "addr", "", "host:port to listen on (overrides TOOLRACK_LISTEN, default "+config.DefaultListen+")")
	return cmd
}
