package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/assanoff/stend/internal/hurl"
	"github.com/assanoff/stend/internal/scenario"
)

// scenarioCommand is `stend scenario`. A scenario compiles into a .hurl file
// with its variables, which internal/hurl runs as any other.
type scenarioCommand struct {
	Compile scenarioCompileCommand `command:"compile" description:"compile a scenario into .hurl, on stdout or in the file of --out"`
	Run     scenarioRunCommand     `command:"run" description:"compile and run a scenario"`
	Import  scenarioImportCommand  `command:"import" description:"write a one-step scenario of a .hurl file, to stdout or the file of --out"`
}

// scenarioImportCommand is `stend scenario import`: it writes a scenario whose
// single step refers to a .hurl file.
type scenarioImportCommand struct {
	Out  string `long:"out" value-name:"FILE" description:"write the scenario to FILE, not to stdout"`
	Args struct {
		File string `positional-arg-name:"file" required:"yes" description:".hurl file"`
	} `positional-args:"yes" required:"yes"`
}

func (c *scenarioImportCommand) Execute(args []string) error {
	if err := noMore("scenario import", args); err != nil {
		return err
	}
	data, err := scenario.Marshal(scenario.FromRef(c.Args.File))
	if err != nil {
		return err
	}
	return writeOut(c.Out, data)
}

// scenarioCompileCommand is `stend scenario compile`.
type scenarioCompileCommand struct {
	Out     string `long:"out" value-name:"FILE" description:"write the .hurl to FILE, not to stdout"`
	VarsOut string `long:"vars-out" value-name:"FILE" description:"write the variables of the scenario, its vars.env, to FILE"`
	Args    struct {
		File string `positional-arg-name:"file" required:"yes" description:"YAML scenario (*.scenario.yaml)"`
	} `positional-args:"yes" required:"yes"`
}

func (c *scenarioCompileCommand) Execute(args []string) error {
	if err := noMore("scenario compile", args); err != nil {
		return err
	}
	out, err := compileScenarioFile(c.Args.File)
	if err != nil {
		return err
	}
	if c.VarsOut != "" && out.Vars != "" {
		if err := os.WriteFile(c.VarsOut, []byte(out.Vars), 0o644); err != nil {
			return err
		}
	}
	return writeOut(c.Out, []byte(out.Hurl))
}

// writeOut writes data to the file at path, --out, or to stdout without it.
func writeOut(path string, data []byte) error {
	if path != "" {
		return os.WriteFile(path, data, 0o644)
	}
	_, err := os.Stdout.Write(data)
	return err
}

// scenarioRunCommand is `stend scenario run`: it compiles a scenario into a
// temporary directory and runs it from there.
type scenarioRunCommand struct {
	Verbose bool `long:"verbose" short:"v" description:"print verbose hurl output"`
	Args    struct {
		File string `positional-arg-name:"file" required:"yes" description:"YAML scenario"`
	} `positional-args:"yes" required:"yes"`
}

func (c *scenarioRunCommand) Execute(args []string) error {
	if err := noMore("scenario run", args); err != nil {
		return err
	}
	// Ctrl-C or SIGTERM kills hurl, and the temporary files are removed.
	ctx, stop := signalContext()
	defer stop()
	return c.run(ctx)
}

// run compiles the scenario and runs it until ctx ends.
func (c *scenarioRunCommand) run(ctx context.Context) error {
	compiled, err := compileScenarioFile(c.Args.File)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "scenario-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()

	hurlPath := filepath.Join(dir, "scenario.hurl")
	err = os.WriteFile(hurlPath, []byte(compiled.Hurl), 0o644)
	if err != nil {
		return err
	}
	var varFiles []string
	if compiled.Vars != "" {
		varsPath := filepath.Join(dir, "vars.env")
		if err := os.WriteFile(varsPath, []byte(compiled.Vars), 0o644); err != nil {
			return err
		}
		varFiles = []string{varsPath}
	}

	passed, err := hurl.Run(ctx, hurlPath,
		hurlOptions(varFiles, c.Verbose, false), nil)
	if ctx.Err() != nil {
		return errInterrupted
	}
	if err != nil {
		return err
	}
	if !passed {
		return errors.New("scenario failed")
	}
	return nil
}

// compileScenarioFile reads a YAML scenario and compiles it.
func compileScenarioFile(path string) (scenario.Compiled, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return scenario.Compiled{}, err
	}
	s, err := scenario.Parse(data)
	if err != nil {
		return scenario.Compiled{}, fmt.Errorf("parse scenario %s: %w", path,
			err)
	}
	// A ref is relative to the directory that holds scenarios/ and tests/.
	serviceDir := filepath.Dir(filepath.Dir(path))
	resolve := func(ref string) (string, error) {
		b, err := os.ReadFile(filepath.Join(serviceDir, ref))
		return string(b), err
	}
	return scenario.Compile(s, resolve)
}
