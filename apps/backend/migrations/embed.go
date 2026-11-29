// Package migrations embeds the numbered SQL files applied by store.Migrator (D-29).
package migrations

import "embed"

// FS holds every NNNN_name.sql file in this directory.
//
//go:embed *.sql
var FS embed.FS
