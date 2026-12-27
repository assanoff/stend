package cli

import (
	"context"
	"fmt"
)

// remigrateCommand is `stend remigrate`: the remigrate reset of suite.conf
// from the command line, on the target and through the stand stend suite
// takes. Without a manifest make remigrates.
type remigrateCommand struct {
	Name string `long:"name" value-name:"NAME" description:"with .stend/stend.yaml: recreate the database of the copy of the stand named NAME"`
}

func (c *remigrateCommand) Execute(args []string) error {
	if err := noMore("remigrate", args); err != nil {
		return err
	}
	t, err := findTarget(c.Name, newStands)
	if err != nil {
		return err
	}
	ctx, stop := signalContext()
	defer stop()
	return c.run(ctx, t)
}

// run remigrates the database of the target t.
func (c *remigrateCommand) run(ctx context.Context, t *target) error {
	const reset = "remigrate"
	if t.env == nil {
		st := makeStand{root: t.root, stdout: t.stdout, stderr: t.stderr}
		if err := st.reset(ctx, reset); err != nil {
			return fmt.Errorf("make -C %s remigrate: %w", t.root, err)
		}
		return nil
	}
	ms, err := t.openStand(ctx)
	if err != nil {
		return err
	}
	// hurl does not run: ms leaves nothing to close in the sidecar
	if err := ms.reset(ctx, reset); err != nil {
		return err
	}
	_, err = fmt.Fprintf(t.stdout, "%s: the database is remigrated\n",
		t.env.ID())
	return err
}
