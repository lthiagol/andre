// Command world builds the mocked world and runs a command in it, or a shell when none is given.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"andre/e2e/world"
)

func main() {
	dir := flag.String("dir", ".demo", "where to build it; replaced on every run")
	scenario := flag.String("scenario", "synced", "the starting state")
	machine := flag.String("machine", world.Workbench, "the machine to be on: workbench or server")
	bin := flag.String("bin", "bin", "the folder that holds andre")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: world [flags] [command...]")
		flag.PrintDefaults()
		fmt.Fprintln(os.Stderr, "scenarios:")
		for _, s := range world.Scenarios {
			fmt.Fprintf(os.Stderr, "  %-13s %s\n", s.Name, s.About)
		}
	}
	flag.Parse()
	code, err := run(*dir, *scenario, *machine, *bin, flag.Args())
	if err != nil {
		fmt.Fprintln(os.Stderr, "world:", err)
		flag.Usage()
	}
	os.Exit(code)
}

func run(dir, scenario, machine, bin string, args []string) (int, error) {
	if !slices.Contains(world.Machines, machine) {
		return 2, fmt.Errorf("no machine %q", machine)
	}
	bin, err := filepath.Abs(bin)
	if err != nil {
		return 1, err
	}
	w, err := world.Build(dir, scenario)
	if err != nil {
		return 1, err
	}
	if len(args) == 0 {
		fmt.Printf("%s on %s, in %s. exit leaves.\n", scenario, machine, w.Dir)
		args = []string{"bash", "--noprofile", "--norc"}
	}
	path, err := exec.LookPath(args[0])
	if own := filepath.Join(bin, args[0]); isFile(own) {
		path, err = own, nil
	}
	if err != nil {
		return 127, err
	}
	cmd := exec.Command(path, args[1:]...)
	cmd.Dir, cmd.Env = w.Home(machine), w.Env(machine, bin)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}
	if err != nil {
		return 1, err
	}
	return 0, nil
}

func isFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir()
}
