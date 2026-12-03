// Package migrations embeds the studio schema DDL. The store applies the
// files in filename order; applied files are recorded in
// studio.schema_migrations.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
