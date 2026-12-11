package cli

import (
	"errors"
	"fmt"
	"os"
	"runtime"

	"github.com/jlrickert/cli-toolkit/toolkit"
	"github.com/spf13/cobra"

	"github.com/jlrickert/toolrack/internal/update"
)

// releases returns where releases come from.
func (a *app) releases() (*update.Source, error) {
	if a.opts.Releases != nil {
		return a.opts.Releases, nil
	}
	key, err := update.EmbeddedKey()
	if err != nil {
		return nil, err
	}
	// A mirror can serve the files, but not vouch for them: whatever the
	// address, a release still needs the signature of the built-in key.
	return &update.Source{Releases: a.rt.Get(EnvReleases), Key: key, UserAgent: a.userAgent()}, nil
}

func (a *app) updateCmd() *cobra.Command {
	var (
		check bool
		want  string
	)
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Update toolrack to the latest release",
		Long: `Update toolrack to the latest release.

The release is downloaded from toolrack's release page and installed only if
its checksums carry a valid signature from the release key built into this
binary. A toolrackd in the same directory is updated with it.

A toolrack installed with Homebrew is not replaced: update it with
"` + update.BrewUpgrade + `". --check works for every install.`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{quietAnnotation: "true", unattendedAnnotation: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, out := cmd.Context(), cmd.OutOrStdout()

			source, err := a.releases()
			if errors.Is(err, update.ErrNoKey) {
				return errors.New("this build of toolrack cannot check a release's signature, so it cannot update itself: install a released version")
			}
			if err != nil {
				return err
			}
			exe, err := a.executable()
			if err != nil {
				return fmt.Errorf("find the running toolrack: %w", err)
			}
			brew := update.Homebrew(exe)

			var rel *update.Release
			if want != "" {
				rel, err = source.Version(ctx, want)
			} else {
				rel, err = source.Latest(ctx)
			}
			if err != nil {
				return err
			}

			if check {
				switch {
				case !update.Released(a.version):
					_, err = fmt.Fprintf(out, "toolrack %s is a local build; the latest release is %s\n", a.version, rel.Version)
				case update.Newer(rel.Version, a.version):
					how := "toolrack update"
					if brew {
						how = update.BrewUpgrade
					}
					_, err = fmt.Fprintf(out, "toolrack %s is available (this is %s); update with `%s`\n", rel.Version, a.version, how)
				default:
					_, err = fmt.Fprintf(out, "toolrack %s is up to date\n", a.version)
				}
				return err
			}

			switch {
			case brew:
				return fmt.Errorf("this toolrack was installed with Homebrew, which has to do the update: run `%s`", update.BrewUpgrade)
			case !update.Released(a.version):
				return fmt.Errorf("toolrack %s is a local build and does not update itself: install a released version", a.version)
			case want == "" && !update.Newer(rel.Version, a.version):
				_, err = fmt.Fprintf(out, "toolrack %s is up to date\n", a.version)
				return err
			case rel.Version == a.version:
				_, err = fmt.Fprintf(out, "toolrack %s is already installed\n", a.version)
				return err
			}

			goos, goarch := a.opts.GOOS, a.opts.GOARCH
			if goos == "" {
				goos = runtime.GOOS
			}
			if goarch == "" {
				goarch = runtime.GOARCH
			}
			files, err := source.Download(ctx, rel, goos, goarch)
			if err != nil {
				return err
			}
			replaced, err := update.Install(a.rt, exe, files)
			if err != nil {
				return err
			}
			for _, path := range replaced {
				if _, err := fmt.Fprintf(out, "updated %s\n", path); err != nil {
					return err
				}
			}
			_, err = fmt.Fprintf(out, "toolrack %s -> %s\n", a.version, rel.Version)
			return err
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "report whether a newer release exists, and change nothing")
	cmd.Flags().StringVar(&want, "version", "", "install this release instead of the latest, such as 1.2.3")
	return cmd
}

// notice tells the user, after a command, that a newer release exists. It
// stays silent whenever the answer would not be read or is not wanted, and
// it never fails the command.
func (a *app) notice(cmd *cobra.Command) {
	for c := cmd; c != nil; c = c.Parent() {
		if c.Annotations[quietAnnotation] != "" {
			return
		}
	}
	terminal := a.opts.Terminal
	if terminal == nil {
		terminal = func() bool {
			f, ok := a.rt.Stream().Err.(*os.File)
			return ok && toolkit.IsInteractiveTerminal(f)
		}
	}
	if !update.NoticeEnabled(a.rt, a.version, terminal()) {
		return
	}
	source, err := a.releases()
	if err != nil {
		return
	}
	latest := (&update.Checker{RT: a.rt, Source: source}).Latest(cmd.Context())
	exe, err := a.executable()
	if line := update.Notice(a.version, latest, err == nil && update.Homebrew(exe)); line != "" {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), line)
	}
}
