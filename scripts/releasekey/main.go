// Command releasekey manages the key toolrack releases are signed with.
//
//	releasekey keygen                 write a new public key to internal/update/release.pub
//	                                  and print the private key once
//	releasekey sign FILE SIGNATURE    sign FILE with the key in RELEASE_SIGNING_KEY
//
// `toolrack update` installs a release only when its checksums file carries a
// signature made by `sign` under the key in release.pub.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"

	"github.com/jlrickert/toolrack/internal/update"
)

const (
	keyEnv  = "RELEASE_SIGNING_KEY"
	pubPath = "internal/update/release.pub"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "releasekey:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("want a command: keygen or sign")
	}
	switch args[0] {
	case "keygen":
		return keygen(args[1:])
	case "sign":
		return sign(args[1:])
	}
	return fmt.Errorf("unknown command %q: want keygen or sign", args[0])
}

func keygen(args []string) error {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	privateOnly := fs.Bool("private-only", false, "print only a new private key and write no file (for a throwaway key)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	public, private, err := update.GenerateKey()
	if err != nil {
		return err
	}
	if *privateOnly {
		fmt.Println(private)
		return nil
	}

	current, err := os.ReadFile(pubPath)
	if err != nil {
		return fmt.Errorf("run this from the repository root: %w", err)
	}
	if _, err := update.ParsePublicKey(string(current)); err == nil {
		return fmt.Errorf("%s already holds a key. Replacing it stops every released toolrack from updating itself. Remove the key line by hand if that is what you mean", pubPath)
	}
	// Keep the file's comment header; add the key below it.
	out := append(bytes.TrimRight(current, "\n"), []byte("\n"+public+"\n")...)
	if err := os.WriteFile(pubPath, out, 0o644); err != nil { //nolint:gosec // a public key in a tracked file
		return err
	}
	fmt.Fprintf(os.Stderr, `Wrote the public key to %s. Commit that file.

The private key is printed below, once. Store it as the repository secret
%s and nowhere else. Anyone who has it can publish an update that
every toolrack will install.

`, pubPath, keyEnv)
	fmt.Println(private)
	return nil
}

func sign(args []string) error {
	fs := flag.NewFlagSet("sign", flag.ContinueOnError)
	matchEmbedded := fs.Bool("match-embedded", true, "fail unless the signing key matches "+pubPath)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return fmt.Errorf("sign: want FILE and SIGNATURE paths")
	}
	file, sigPath := fs.Arg(0), fs.Arg(1)

	private := os.Getenv(keyEnv)
	if private == "" {
		return fmt.Errorf("sign: %s is not set", keyEnv)
	}
	data, err := os.ReadFile(file) //nolint:gosec // the release tool names the file
	if err != nil {
		return err
	}
	sig, public, err := update.Sign(private, data)
	if err != nil {
		return fmt.Errorf("sign: %w", err)
	}
	if *matchEmbedded {
		embedded, err := update.EmbeddedKey()
		if err != nil {
			return fmt.Errorf("sign: %s holds no key (run `mise run release:keygen`): %w", pubPath, err)
		}
		if !embedded.Equal(public) {
			return fmt.Errorf("sign: %s does not match the key in %s; released binaries would reject this release", keyEnv, pubPath)
		}
	}
	return os.WriteFile(sigPath, []byte(sig), 0o644) //nolint:gosec // a signature is public
}
