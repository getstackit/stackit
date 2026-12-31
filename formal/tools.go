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
	"strings"
	"time"
)

const (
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

type checker struct{ java, jar string }

func tools() (checker, error) {
	jar, err := jarPath()
	if err != nil {
		return checker{}, err
	}
	if out, err := exec.Command("mise", "install", "--quiet", javaVersion).CombinedOutput(); err != nil {
		return checker{}, fmt.Errorf("install Java: %w\n%s", err, out)
	}
	home, err := exec.Command("mise", "where", javaVersion).Output()
	if err != nil {
		return checker{}, fmt.Errorf("locate Java: %w", err)
	}
	return checker{filepath.Join(strings.TrimSpace(string(home)), "bin", "java"), jar}, nil
}
