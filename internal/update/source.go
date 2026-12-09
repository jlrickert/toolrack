// Package update finds, verifies, and installs toolrack releases for
// `toolrack update`, and decides when to mention that a newer one exists.
//
// A release is trusted through one file. checksums.txt lists the SHA-256 of
// every archive, and checksums.txt.sig is its Ed25519 signature under the
// release key compiled into the CLI (release.pub). The version on offer is
// read from the signed file's archive names, so nothing unsigned decides
// what gets installed.
package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// DefaultReleases is where toolrack's releases are published.
const DefaultReleases = "https://github.com/jlrickert/toolrack/releases"

const (
	checksumsName = "checksums.txt"
	signatureName = "checksums.txt.sig"

	maxChecksumsBytes = 1 << 20
	maxArchiveBytes   = 256 << 20
	maxBinaryBytes    = 256 << 20
)

// Source is a place releases are downloaded from.
type Source struct {
	// Releases is the base URL. Empty means DefaultReleases. Files are read
	// from <Releases>/latest/download/<file> and
	// <Releases>/download/<tag>/<file>.
	Releases string
	// Key is the release key that signatures are checked against.
	Key ed25519.PublicKey
	// HTTP makes the requests. Nil means a client with a 5-minute timeout.
	HTTP *http.Client
	// UserAgent is sent with each request when set.
	UserAgent string
}

// Release is a release whose checksums file carried a valid signature.
type Release struct {
	// Version is the release's version, without a leading "v".
	Version string
	// sums maps an archive's file name to its SHA-256 in hex.
	sums map[string]string
}

var archiveName = regexp.MustCompile(`^toolrack_(.+)_([a-z0-9]+)_([a-z0-9]+)\.tar\.gz$`)

// Latest returns the newest release.
func (s *Source) Latest(ctx context.Context) (*Release, error) {
	return s.release(ctx, "latest/download")
}

// Version returns one specific release, such as "1.2.3" or "v1.2.3".
func (s *Source) Version(ctx context.Context, want string) (*Release, error) {
	want = strings.TrimPrefix(want, "v")
	if !Released(want) {
		return nil, fmt.Errorf("%q is not a release version: want something like 1.2.3", want)
	}
	rel, err := s.release(ctx, "download/v"+want)
	if err != nil {
		return nil, err
	}
	// The signature proves the file is a real release, not that it is the
	// one asked for.
	if rel.Version != want {
		return nil, fmt.Errorf("asked for release %s but the server sent %s", want, rel.Version)
	}
	return rel, nil
}

func (s *Source) release(ctx context.Context, dir string) (*Release, error) {
	if len(s.Key) != ed25519.PublicKeySize {
		return nil, ErrNoKey
	}
	sums, err := s.get(ctx, dir+"/"+checksumsName, maxChecksumsBytes)
	if err != nil {
		return nil, err
	}
	sig, err := s.get(ctx, dir+"/"+signatureName, maxChecksumsBytes)
	if err != nil {
		return nil, fmt.Errorf("the release has no signature to check: %w", err)
	}
	if err := Verify(s.Key, sums, string(sig)); err != nil {
		return nil, err
	}
	return parseChecksums(sums)
}

// parseChecksums reads a verified checksums file. Every archive in it must
// belong to the same version.
func parseChecksums(data []byte) (*Release, error) {
	rel := &Release{sums: map[string]string{}}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		sum, name := strings.ToLower(fields[0]), strings.TrimPrefix(fields[1], "*")
		m := archiveName.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		if raw, err := hex.DecodeString(sum); err != nil || len(raw) != sha256.Size {
			return nil, fmt.Errorf("the release's checksum for %s is malformed", name)
		}
		if rel.Version != "" && rel.Version != m[1] {
			return nil, errors.New("the release's checksums name more than one version")
		}
		rel.Version = m[1]
		rel.sums[name] = sum
	}
	if !Released(rel.Version) {
		return nil, errors.New("the release's checksums list no toolrack archives")
	}
	return rel, nil
}

// Download fetches the release's archive for an operating system and
// architecture, checks it against the signed checksum, and returns the
// binaries in it by name.
func (s *Source) Download(ctx context.Context, rel *Release, goos, goarch string) (map[string][]byte, error) {
	name := fmt.Sprintf("toolrack_%s_%s_%s.tar.gz", rel.Version, goos, goarch)
	want, ok := rel.sums[name]
	if !ok {
		return nil, fmt.Errorf("release %s has no build for %s/%s", rel.Version, goos, goarch)
	}
	archive, err := s.get(ctx, "download/v"+rel.Version+"/"+name, maxArchiveBytes)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(archive)
	if hex.EncodeToString(sum[:]) != want {
		return nil, fmt.Errorf("%s does not match its signed checksum: the download is corrupt or was tampered with", name)
	}
	return extract(archive)
}

// extract returns the toolrack binaries at the top level of a release archive.
func extract(archive []byte) (map[string][]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, fmt.Errorf("read the release archive: %w", err)
	}
	files := map[string][]byte{}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read the release archive: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg || (hdr.Name != "toolrack" && hdr.Name != "toolrackd") {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(tr, maxBinaryBytes+1))
		if err != nil {
			return nil, fmt.Errorf("read %s from the release archive: %w", hdr.Name, err)
		}
		if len(data) > maxBinaryBytes {
			return nil, fmt.Errorf("%s in the release archive is implausibly large", hdr.Name)
		}
		files[hdr.Name] = data
	}
	if len(files["toolrack"]) == 0 {
		return nil, errors.New("the release archive holds no toolrack binary")
	}
	return files, nil
}

// get downloads one file below the releases address, up to limit bytes.
func (s *Source) get(ctx context.Context, path string, limit int64) ([]byte, error) {
	base := s.Releases
	if base == "" {
		base = DefaultReleases
	}
	url := strings.TrimRight(base, "/") + "/" + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if s.UserAgent != "" {
		req.Header.Set("User-Agent", s.UserAgent)
	}
	client := s.HTTP
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Minute}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("download %s: not found", url)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: the server answered %s", url, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", url, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("download %s: the file is implausibly large", url)
	}
	return data, nil
}
