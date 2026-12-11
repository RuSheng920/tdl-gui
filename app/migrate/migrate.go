// Copyright (C) iyear and contributors — upstream tdl (AGPL-3.0).
// Copyright (C) 2026 RuSheng920 — changes for the tdl-gui fork.
//
// Modified by RuSheng920 in 2026 for tdl-gui: see NOTICE section 4.
// Upstream: https://github.com/iyear/tdl (fork point 70c561c).
//
// SPDX-License-Identifier: AGPL-3.0-or-later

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
