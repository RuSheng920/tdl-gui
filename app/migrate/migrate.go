package migrate

import (
	"context"

	"github.com/fatih/color"
	"github.com/go-faster/errors"

	"github.com/iyear/tdl/pkg/kv"
	"github.com/iyear/tdl/pkg/prompt"
)

func Migrate(ctx context.Context, to map[string]string) error {
	var confirm bool
	var err error
	if confirm, err = prompt.Confirm("It will overwrite the namespace data in the destination storage, continue?", false, "TDL_MIGRATE"); err != nil {
		return errors.Wrap(err, "confirm")
	}
	if !confirm {
		return nil
	}

	meta, err := kv.From(ctx).MigrateTo()
	if err != nil {
		return errors.Wrap(err, "read data")
	}

	dest, err := kv.NewWithMap(to)
	if err != nil {
		return errors.Wrap(err, "create dest storage")
	}

	if err = dest.MigrateFrom(meta); err != nil {
		return errors.Wrap(err, "migrate from")
	}

	color.Green("Migrate successfully.")
	for ns := range meta {
		color.Green(" - %s", ns)
	}
	return nil
}
