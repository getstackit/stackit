package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	tlxVersion  = "github:tlaplus-x/tlx@0.4.1"
	javaVersion = "java@temurin-21.0.11+10.0.LTS"
	jarURL      = "https://github.com/tlaplus/tlaplus/releases/download/v1.8.0/tla2tools.jar"
	digest      = "31fe0a81bb10c68f42b1a3fbfb9b3134122e866bfe6191869291b4d41a55191c"
)

var errChecksum = errors.New("wrong TLC checksum")

func jarPath() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	path := filepath.Join(cache, "stackit", "formal", digest+".jar")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		err = download(path)
	} else if err == nil && fmt.Sprintf("%x", sha256.Sum256(data)) != digest {
		err = fmt.Errorf("%w in %s", errChecksum, path)
	}
	return path, err
}

func download(path string) error {
	client := http.Client{Timeout: time.Minute}
	resp, err := client.Get(jarURL)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("downloading TLC: %s", resp.Status)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// Concurrent checks must never see a partially downloaded jar.
	tmp, err := os.CreateTemp(dir, "tlc-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	hash := sha256.New()
	_, err = io.Copy(io.MultiWriter(tmp, hash), io.LimitReader(resp.Body, 16<<20))
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	if fmt.Sprintf("%x", hash.Sum(nil)) != digest {
		return errChecksum
	}
	return os.Rename(tmp.Name(), path)
}

type checker struct {
	binary string
	args   []string
}

func install(tool string) (string, error) {
	if out, err := exec.Command("mise", "install", "--quiet", tool).CombinedOutput(); err != nil {
		return "", fmt.Errorf("install %s: %w\n%s", tool, err, out)
	}
	home, err := exec.Command("mise", "where", tool).Output()
	if err != nil {
		return "", fmt.Errorf("locate %s: %w", tool, err)
	}
	return strings.TrimSpace(string(home)), nil
}

func tools(reference bool, dir string) (checker, error) {
	// TLX publishes native binaries for these platforms. Never retry a failed
	// check with a different checker.
	native := (runtime.GOOS == "linux" && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64")) ||
		(runtime.GOOS == "darwin" && runtime.GOARCH == "arm64")
	if !reference && native {
		home, err := install(tlxVersion)
		if err != nil {
			return checker{}, err
		}
		// Preserve TLC's exploration order for the Git replay schedules.
		// Compiling each tiny model costs more than interpreting it.
		return checker{binary: filepath.Join(home, "tlx"), args: []string{"check", "-tlc", "-interp"}}, nil
	}

	jar, err := jarPath()
	if err != nil {
		return checker{}, err
	}
	home, err := install(javaVersion)
	if err != nil {
		return checker{}, err
	}
	// Share class data within this invocation, keeping TLC state isolated.
	return checker{
		binary: filepath.Join(home, "bin", "java"),
		args: []string{"-Xmx512m", "-XX:+UseSerialGC", "-XX:TieredStopAtLevel=1",
			"-XX:+AutoCreateSharedArchive", "-XX:SharedArchiveFile=" + filepath.Join(dir, "tlc.jsa"),
			"-cp", jar, "tlc2.TLC", "-fp", "0"},
	}, nil
}
