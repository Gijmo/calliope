package main

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	pgVersion = "17.5.0"
	mavenBase = "https://repo1.maven.org/maven2/io/zonky/test/postgres"
	userAgent = "forge-research/1.0 (https://git.notusmi.com/rob/stellar-core)"

	maxEntryBytes = 1 << 30
)

// Platform is a payload target.
type Platform string

// The targets a payload is assembled for.
const (
	Linux   Platform = "linux"
	Windows Platform = "windows"
)

// flavor is the zonky binaries flavor for the platform.
func (p Platform) flavor() (string, error) {
	switch p {
	case Linux:
		return "linux-amd64", nil
	case Windows:
		return "windows-amd64", nil
	}

	return "", fmt.Errorf("%w %q: want linux or windows", errPlatform, string(p))
}

// exe is name with the platform's executable suffix.
func (p Platform) exe(name string) string {
	if p == Windows {
		return name + ".exe"
	}

	return name
}

// Runner runs an external command in dir with extra environment entries.
type Runner func(ctx context.Context, dir string, env []string, name string, args ...string) error

// Options is one payload assembly.
type Options struct {
	Platform Platform
	// Out is the payload directory: pg/ and the chaosstore binary land in it.
	Out string
	// Chaos is the chaos repository the chaosstore binary is built from.
	Chaos string
	// BaseURL is the Maven repository path holding the zonky binaries.
	BaseURL string
	Client  *http.Client
	Run     Runner
	Log     io.Writer
}

// jarURL is the zonky embedded-postgres jar for the platform.
func (o Options) jarURL() (string, error) {
	flavor, err := o.Platform.flavor()
	if err != nil {
		return "", err
	}

	return fmt.Sprintf("%s/embedded-postgres-binaries-%s/%s/embedded-postgres-binaries-%s-%s.jar",
		o.BaseURL, flavor, pgVersion, flavor, pgVersion), nil
}

// Assemble fetches the Postgres binaries into Out/pg and builds chaosstore
// from the chaos repository beside them.
func Assemble(ctx context.Context, options Options) (err error) {
	jarURL, err := options.jarURL()
	if err != nil {
		return err
	}
	pgDir := filepath.Join(options.Out, "pg")
	work := filepath.Join(options.Out, ".work")
	err = reset(pgDir, work)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(work)) }()
	_, _ = fmt.Fprintf(options.Log, "fetching %s\n", jarURL)
	jar := filepath.Join(work, "pg.jar")
	err = download(ctx, options.Client, jarURL, jar)
	if err != nil {
		return err
	}
	txz, err := extractTxz(jar, work)
	if err != nil {
		return err
	}
	err = options.Run(ctx, "", nil, "tar", "-xJf", txz, "-C", pgDir)
	if err != nil {
		return err
	}
	initdb := filepath.Join(pgDir, "bin", options.Platform.exe(initdb))
	_, err = os.Stat(initdb)
	if err != nil {
		return fmt.Errorf("%w: %s missing", errPayloadMalformed, initdb)
	}
	_, err = os.Stat(filepath.Join(options.Chaos, "cmd", "chaos"))
	if err != nil {
		return fmt.Errorf("%w %s (--chaos / CHAOS_REPO)", errChaosRepoNotFoundAt, options.Chaos)
	}
	store := filepath.Join(options.Out, options.Platform.exe("chaosstore"))
	_, _ = fmt.Fprintf(options.Log, "building chaosstore (%s) from %s\n", options.Platform, options.Chaos)
	var env []string
	if options.Platform == Windows {
		env = []string{"GOOS=windows", "GOARCH=amd64"}
	}
	err = options.Run(ctx, options.Chaos, env, "go", "build", "-mod=vendor", "-o", store, "./cmd/chaos")
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(options.Log, "payload ready: %s\n", options.Out)

	return nil
}

// errsPerDir is the errors reset collects for one directory: its removal and its re-creation.
const errsPerDir = 2

// reset leaves each directory existing and empty.
func reset(dirs ...string) error {
	errs := make([]error, 0, errsPerDir*len(dirs))
	for _, dir := range dirs {
		errs = append(errs, os.RemoveAll(dir), os.MkdirAll(dir, dirMode))
	}

	return errors.Join(errs...)
}

// download writes the body of url to dest.
func download(ctx context.Context, client *http.Client, url, dest string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("http.NewRequestWithContext: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("pg fetch: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%w %d", errPgFetchHTTP, res.StatusCode)
	}
	file, err := os.Create(filepath.Clean(dest))
	if err != nil {
		return fmt.Errorf("os.Create: %w", err)
	}
	_, err = io.Copy(file, res.Body)

	return errors.Join(err, file.Close())
}

// extractTxz writes the jar's .txz entry into dir and returns its path.
func extractTxz(jar, dir string) (string, error) {
	zr, err := zip.OpenReader(jar)
	if err != nil {
		return "", fmt.Errorf("zip.OpenReader: %w", err)
	}
	defer func() { _ = zr.Close() }()
	for _, file := range zr.File {
		if !strings.HasSuffix(file.Name, ".txz") {
			continue
		}
		dest := filepath.Join(dir, filepath.Base(file.Name))

		return dest, copyEntry(file, dest)
	}

	return "", errNoTxzInsideTheZonky
}

// copyEntry writes the zip entry to dest.
func copyEntry(f *zip.File, dest string) error {
	readCloser, err := f.Open()
	if err != nil {
		return fmt.Errorf("zip.File.Open: %w", err)
	}
	out, err := os.Create(filepath.Clean(dest))
	if err != nil {
		return errors.Join(err, readCloser.Close())
	}
	_, err = io.Copy(out, io.LimitReader(readCloser, maxEntryBytes))

	return errors.Join(err, readCloser.Close(), out.Close())
}

// execRunner runs the command with this process's environment plus env,
// streaming its output to stderr.
func execRunner(ctx context.Context, dir string, env []string, name string, args ...string) error {
	path, err := exec.LookPath(name)
	if err != nil {
		return fmt.Errorf("exec.LookPath: %w", err)
	}
	cmd := exec.CommandContext(ctx, "./tool")
	cmd.Path = path
	cmd.Args = append([]string{name}, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	err = cmd.Run()
	if err != nil {
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}

	return nil
}

const dirMode os.FileMode = 0o755
