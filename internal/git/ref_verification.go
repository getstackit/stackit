package git

import (
	"bufio"
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// Git rejects even read-only checks of both x and x/y in a single
// transaction. A verified existing ref excludes its prefix and descendants.
// When both are absent, lock the shorter name first in a prepared read-only
// transaction. The reverse order would put x/y.lock in the way of locking x.
func splitVerifications(updates []RefUpdate) (skip map[string]bool, guard []string) {
	checks := make(map[string]string)
	for _, u := range updates {
		if u.VerifyOnly {
			checks[u.RefName] = u.OldSHA
		}
	}
	if len(checks) < 2 {
		return nil, nil
	}
	skip = make(map[string]bool)
	prefixes := make(map[string]bool)
	for ref, sha := range checks {
		for i := strings.LastIndexByte(ref, '/'); i > 0; i = strings.LastIndexByte(ref[:i], '/') {
			parent := ref[:i]
			old, ok := checks[parent]
			if !ok {
				continue
			}
			switch {
			case old != "" && sha == "":
				skip[ref] = true
			case old == "" && sha != "":
				skip[parent] = true
			case old == "" && sha == "":
				prefixes[parent] = true
			}
		}
	}
	for parent := range prefixes {
		if !skip[parent] {
			skip[parent] = true
			guard = append(guard, parent)
		}
	}
	return skip, guard
}

// Keep the prepared transaction open until publication finishes. Closing its
// input aborts it and releases the locks without ever writing a ref.
func (r *runner) withAbsentRefs(ctx context.Context, refs []string, publish func() error) (err error) {
	if len(refs) == 0 {
		return publish()
	}
	// Cancellation must not release the locks while the writer is exiting.
	prepare, cancel := context.WithTimeout(ctx, DefaultCommandTimeout)
	defer cancel()
	guard, release := context.WithCancel(context.WithoutCancel(ctx))
	defer release()
	stop := context.AfterFunc(prepare, release)
	defer stop()
	cmd := exec.CommandContext(guard, gitBinary, "update-ref", "--stdin")
	cmd.Dir = r.getRepoRoot()
	var stderr strings.Builder
	cmd.Stderr = &stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = in.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() {
		_ = in.Close()
		if waitErr := cmd.Wait(); err != nil && waitErr != nil {
			err = fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
		}
	}()
	for _, ref := range refs {
		if _, err := fmt.Fprintf(in, "verify %s\n", ref); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(in, "prepare"); err != nil {
		return err
	}
	reply, err := bufio.NewReader(out).ReadString('\n')
	if !stop() {
		return prepare.Err()
	}
	if err != nil || strings.TrimSpace(reply) != "prepare: ok" {
		return fmt.Errorf("cannot verify absent refs %v", refs)
	}
	return publish()
}
