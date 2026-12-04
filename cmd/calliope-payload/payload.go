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
	return "", fmt.Errorf("platform %q: want linux or windows", string(p))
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
func Assemble(ctx context.Context, o Options) (err error) {
	jarURL, err := o.jarURL()
	if err != nil {
		return err
	}
	pgDir := filepath.Join(o.Out, "pg")
	work := filepath.Join(o.Out, ".work")
	if err := reset(pgDir, work); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(work)) }()
	fmt.Fprintf(o.Log, "fetching %s\n", jarURL)
	jar := filepath.Join(work, "pg.jar")
	if err := download(ctx, o.Client, jarURL, jar); err != nil {
		return err
	}
	txz, err := extractTxz(jar, work)
	if err != nil {
		return err
	}
	if err := o.Run(ctx, "", nil, "tar", "-xJf", txz, "-C", pgDir); err != nil {
		return err
	}
	initdb := filepath.Join(pgDir, "bin", o.Platform.exe("initdb"))
	if _, err := os.Stat(initdb); err != nil {
		return fmt.Errorf("payload malformed: %s missing", initdb)
	}
	if _, err := os.Stat(filepath.Join(o.Chaos, "cmd", "chaos")); err != nil {
		return fmt.Errorf("chaos repo not found at %s (--chaos / CHAOS_REPO)", o.Chaos)
	}
	store := filepath.Join(o.Out, o.Platform.exe("chaosstore"))
	fmt.Fprintf(o.Log, "building chaosstore (%s) from %s\n", o.Platform, o.Chaos)
	var env []string
	if o.Platform == Windows {
		env = []string{"GOOS=windows", "GOARCH=amd64"}
	}
	if err := o.Run(ctx, o.Chaos, env, "go", "build", "-mod=vendor", "-o", store, "./cmd/chaos"); err != nil {
		return err
	}
	fmt.Fprintf(o.Log, "payload ready: %s\n", o.Out)
	return nil
}

// reset leaves each directory existing and empty.
func reset(dirs ...string) error {
	var errs []error
	for _, dir := range dirs {
		errs = append(errs, os.RemoveAll(dir), os.MkdirAll(dir, 0o755))
	}
	return errors.Join(errs...)
}

// download writes the body of url to dest.
func download(ctx context.Context, client *http.Client, url, dest string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", userAgent)
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("pg fetch: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("pg fetch: HTTP %d", res.StatusCode)
	}
	f, err := os.Create(dest)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, res.Body)
	return errors.Join(err, f.Close())
}

// extractTxz writes the jar's .txz entry into dir and returns its path.
func extractTxz(jar, dir string) (string, error) {
	zr, err := zip.OpenReader(jar)
	if err != nil {
		return "", err
	}
	defer zr.Close()
	for _, f := range zr.File {
		if !strings.HasSuffix(f.Name, ".txz") {
			continue
		}
		dest := filepath.Join(dir, filepath.Base(f.Name))
		return dest, copyEntry(f, dest)
	}
	return "", errors.New("no .txz inside the zonky jar")
}

// copyEntry writes the zip entry to dest.
func copyEntry(f *zip.File, dest string) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	out, err := os.Create(dest)
	if err != nil {
		return errors.Join(err, rc.Close())
	}
	_, err = io.Copy(out, rc)
	return errors.Join(err, rc.Close(), out.Close())
}

// execRunner runs the command with this process's environment plus env,
// streaming its output to stderr.
func execRunner(ctx context.Context, dir string, env []string, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return nil
}
