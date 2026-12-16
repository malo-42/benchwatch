// Package migrations holds the SQL migrations of the database, embedded in
// the binaries. Files are named NNNN_description.sql and applied in order by
// store.Migrate, each one in its own transaction. A migration is never
// edited once it has been merged: a change is a new file.
package migrations

import "embed"

// FS contains the migration files.
//
//go:embed *.sql
var FS embed.FS
