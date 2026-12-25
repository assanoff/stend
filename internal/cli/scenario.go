package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/assanoff/stend/internal/hurl"
	"github.com/assanoff/stend/internal/scenario"
)

// scenarioCommand is `stend scenario compile|run <file>`. A scenario ≡ hurl: it
// compiles into .hurl (+vars) and runs on the shared engine.
type scenarioCommand struct {
	Compile scenarioCompileCommand `command:"compile" description:"compile a scenario into .hurl (stdout or --out)"`
	Run     scenarioRunCommand     `command:"run" description:"compile and run a scenario"`
	Import  scenarioImportCommand  `command:"import" description:"import .hurl into a scenario (stdout or --out)"`
}

// scenarioImportCommand is `stend scenario import <file.hurl> [--out f]`: creates
// a bundle with a single step that references this .hurl test.
type scenarioImportCommand struct {
	Out  string `long:"out" description:"output file for the YAML scenario (stdout otherwise)"`
	Args struct {
		File string `positional-arg-name:"file" required:"yes" description:".hurl file"`
	} `positional-args:"yes" required:"yes"`
}

func (c *scenarioImportCommand) Execute(_ []string) error {
	s := scenario.FromRef(c.Args.File)
	data, err := scenario.Marshal(s)
	if err != nil {
		return err
	}
	if c.Out != "" {
		return os.WriteFile(c.Out, data, 0o644)
	}
	fmt.Print(string(data))
	return nil
}

// scenarioCompileCommand is `stend scenario compile <file> [--out f] [--vars-out f]`.
type scenarioCompileCommand struct {
	Out     string `long:"out" description:"output file for .hurl (stdout otherwise)"`
	VarsOut string `long:"vars-out" description:"output file for vars.env"`
	Args    struct {
		File string `positional-arg-name:"file" required:"yes" description:"YAML scenario (*.scenario.yaml)"`
	} `positional-args:"yes" required:"yes"`
}

func (c *scenarioCompileCommand) Execute(_ []string) error {
	out, err := compileScenarioFile(c.Args.File)
	if err != nil {
		return err
	}
	if c.VarsOut != "" && out.Vars != "" {
		if err := os.WriteFile(c.VarsOut, []byte(out.Vars), 0o644); err != nil {
			return err
		}
	}
	if c.Out != "" {
		return os.WriteFile(c.Out, []byte(out.Hurl), 0o644)
	}
	fmt.Print(out.Hurl)
	return nil
}

// scenarioRunCommand is `stend scenario run <file>`: compiles into a temporary
// .hurl (+vars.env) and runs it on the shared hurl engine.
type scenarioRunCommand struct {
	Verbose bool `long:"verbose" short:"v" description:"verbose hurl output"`
	Args    struct {
		File string `positional-arg-name:"file" required:"yes" description:"YAML scenario"`
	} `positional-args:"yes" required:"yes"`
}

func (c *scenarioRunCommand) Execute(_ []string) error {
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
	defer os.RemoveAll(dir)

	hurlPath := filepath.Join(dir, "scenario.hurl")
	if err := os.WriteFile(hurlPath, []byte(compiled.Hurl), 0o644); err != nil {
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

	opts := hurl.Options{Mode: hurl.ModeTest, VarFiles: varFiles}
	if c.Verbose {
		opts.Mode = hurl.ModeVerbose
	}
	passed, err := hurl.Run(ctx, hurlPath, opts, nil)
	if ctx.Err() != nil {
		return fmt.Errorf("interrupted")
	}
	if err != nil {
		return err
	}
	if !passed {
		return fmt.Errorf("scenario failed")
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
		return scenario.Compiled{}, fmt.Errorf("parsing scenario: %w", err)
	}
	// ref steps resolve relative to the service directory: <svc>/scenarios/x.yaml → <svc>.
	serviceDir := filepath.Dir(filepath.Dir(path))
	resolve := func(ref string) (string, error) {
		b, err := os.ReadFile(filepath.Join(serviceDir, ref))
		return string(b), err
	}
	return scenario.Compile(s, resolve)
}
