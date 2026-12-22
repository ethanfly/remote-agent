package migrations

import _ "embed"

//go:embed sqlite.sql
var SQLiteSchema string

//go:embed postgres.sql
var PostgresSchema string
