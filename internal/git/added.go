package git

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Added is one version of a file that a commit brings.
type Added struct {
	Commit Commit
	Path   string
	Hash   string // of the content, for Contents
}

// Added lists the files that commits add or change, in the order of commits. Links and repos
// inside this one are left out: they hold no content. Of a merge it lists only what is in none of
// the commits it joins.
func (g Git) Added(ctx context.Context, dir string, commits []Commit) ([]Added, error) {
	var out []Added
	for some := range slices.Chunk(commits, 1000) { // a command line has an end
		args := []string{"log", "--no-walk=unsorted", "--no-show-signature", "--no-color", "--root", "-c", "--raw", "--no-renames", "--no-abbrev", "-z", "--format=tformat:%H"}
		by := map[string]Commit{}
		for _, c := range some {
			args, by[c.Hash] = append(args, c.Hash), c
		}
		text, stderr, err := g.run(ctx, dir, append(args, "--")...)
		if err != nil {
			return nil, stepError("read the commits of "+dir, err, stderr)
		}
		var at Commit
		fields := strings.Split(string(text), "\x00")
		for i := 0; i < len(fields); i++ {
			f := strings.TrimPrefix(fields[i], "\n")
			if !strings.HasPrefix(f, ":") {
				if c, ok := by[f]; ok {
					at = c
				}
				continue
			}
			// A colon, a mode and a hash for each parent, then the mode, the hash and the letters.
			raw := strings.Fields(strings.TrimLeft(f, ":"))
			parents := len(f) - len(strings.TrimLeft(f, ":"))
			if i++; len(raw) != 2*parents+3 || i == len(fields) {
				return nil, fmt.Errorf("read the commits of %s: git log says %q", dir, f)
			}
			if mode := raw[parents]; strings.HasPrefix(mode, "100") {
				out = append(out, Added{Commit: at, Path: fields[i], Hash: raw[2*parents+1]})
			}
		}
	}
	return out, nil
}

// Contents gives do the size and the content of each hash, in their order. do need not read all.
func (g Git) Contents(ctx context.Context, dir string, hashes []string, do func(i int, size int64, r io.Reader) error) error {
	if len(hashes) == 0 {
		return nil
	}
	bin, err := g.lookPath()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--no-pager", "cat-file", "--batch")
	cmd.Dir, cmd.Env = dir, g.environ()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return killGroup(cmd.Process.Pid) }
	cmd.WaitDelay = 2 * time.Second
	cmd.Stdin = strings.NewReader(strings.Join(hashes, "\n") + "\n")
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	err = eachContent(bufio.NewReaderSize(pipe, 64<<10), hashes, do)
	if err != nil {
		cancel() // git still writes
	}
	ended := cmd.Wait()
	if err == nil {
		err = ended
	}
	if err != nil {
		return fmt.Errorf("read the commits of %s: %w", dir, err)
	}
	return nil
}

func eachContent(out *bufio.Reader, hashes []string, do func(i int, size int64, r io.Reader) error) error {
	for i, hash := range hashes {
		head, err := out.ReadString('\n')
		if err != nil {
			return err
		}
		f := strings.Fields(head) // hash, type and size
		if len(f) != 3 {
			return errors.New("git cat-file says " + strings.TrimSpace(head))
		}
		size, err := strconv.ParseInt(f[2], 10, 64)
		if err != nil {
			return fmt.Errorf("the size of %s: %w", hash, err)
		}
		content := io.LimitReader(out, size)
		if err := do(i, size, content); err != nil {
			return err
		}
		if _, err := io.Copy(io.Discard, content); err != nil {
			return err
		}
		if _, err := out.Discard(1); err != nil { // a line break
			return err
		}
	}
	return nil
}
